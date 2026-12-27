package handlers

// NOTE: Director 发布的 writer 消息先以 pending 落库，这里负责补全正文。Director 的工具循环不等它：write 立即返回回执，
// 写完的正文由之后某一轮 LLM 调用前的提醒带回 Director 历史（见 agent/writer_notice.go）。
// 玩家侧靠会话出站队列保证顺序：event/writer/kp/ask 按落库 id 的顺序放出，排在未写完的 writer 后面的消息先扣住，
// 玩家先读到叙事再被提问；writer 轮到时才广播 message_new，再靠 message_update 补全。
// 出站队列每个会话一个 FIFO：一条 writer 消息对应一次 RunWriterStream，请求里带着 Director 在发布那一轮时的消息链快照，
// 队列串行保证前一条正文先落库、下一条再从消息表补上它(WriterRequest.ProseAfter)。
// Writer 写正文时可以调用 paint 配图：每次调用立即拿到 illust://<slot> 占位地址，图片在后台并发出图（不排队、不随 kp-stop 取消），
// 画完后写进这条消息的 meta.illustrations 并广播 illustration 事件，正文里的占位由前端按 meta 解析；kp/ask 不等配图。
// 房主打断（kp-stop）不会取消这里的任务，因为对应的消息已经落库。
// 流式正文按 writerTokenFlushInterval 合并成 writer_token 帧，帧里带 UTF-16 偏移；连接建立时 WS 会补发正在生成的全文，
// 断线重连或进房时客户端都能接上，不会因为漏了中间的 token 就停在半截。

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/agent"
	"github.com/llmcoc/server/internal/services/imagestore"
)

const (
	writerJobTimeout  = 600 * time.Second
	painterJobTimeout = 600 * time.Second

	writerFailedText = "叙事生成失败"

	illustrationDone   = "done"
	illustrationFailed = "failed"

	// NOTE: 网关常把几百个 token 一次性吐出来，逐 token 广播会瞬间塞满订阅者队列(hubSubscriberQueue)，
	// 整个房间的连接都被当成慢消费者踢掉。合并后每个连接每秒最多收到约 10 帧正文。
	writerTokenFlushInterval = 100 * time.Millisecond
)

type writerTask struct {
	messageID uint
	gctx      agent.GameContext
	req       agent.WriterRequest
}

// outboxTask 是会话出站队列里的一项：先广播 msgs 里每条消息的 message_new，再(如果带 writer)跑这条 writer，
// 结束之后才轮到下一项，所以排在未写完的 writer 后面的消息被扣住。
type outboxTask struct {
	msgs   []models.Message
	writer *writerTask // 非空时 msgs 恰好是这条 writer 的消息
	after  func()      // 广播之后调用，例如通知客户端刷新人物卡
	done   chan struct{}
}

type outboxQueue struct {
	tasks   []outboxTask // 还没开始的任务；正在跑的那一项已经出队
	running bool
	last    chan struct{} // 最后入队任务的 done：它关闭时队列里此前的任务都已结束
}

var outboxQueues = struct {
	mu sync.Mutex
	m  map[uint]*outboxQueue
}{m: make(map[uint]*outboxQueue)}

var settleMu sync.Mutex

// writerTokenEvent 是 writer_token 事件的载荷：Text 从正文的第 Offset 个 UTF-16 码元开始(与浏览器字符串下标一致)。
type writerTokenEvent struct {
	MessageID uint   `json:"message_id"`
	Offset    int    `json:"offset"`
	Text      string `json:"text"`
}

// writerResetEvent 是 writer_reset 事件的载荷：这条消息已广播的流式正文有一部分作废，客户端只保留前 Offset 个 UTF-16 码元。
// Offset 为 0 表示整段清空(流中途断开后整段重新请求)；大于 0 表示只撤回当前续写轮，此前各轮已经写出的正文保留。
type writerResetEvent struct {
	MessageID uint `json:"message_id"`
	Offset    int  `json:"offset"`
}

// liveWriter 是会话里正在生成的那条 writer 消息的已生成正文，供合并广播和新连接补发。
type liveWriter struct {
	mu        sync.Mutex
	sessionID uint
	messageID uint
	text      strings.Builder
	units     int // text 的 UTF-16 长度
	sentBytes int // 已广播部分在 text 里的字节数
	sentUnits int // 已广播部分的 UTF-16 长度
}

// liveWriters 按会话记录正在生成的 writer；同一会话的 writer 串行执行，所以每个会话至多一条。
var liveWriters = struct {
	mu sync.Mutex
	m  map[uint]*liveWriter
}{m: make(map[uint]*liveWriter)}

func startLiveWriter(sessionID, messageID uint) *liveWriter {
	lw := &liveWriter{sessionID: sessionID, messageID: messageID}
	liveWriters.mu.Lock()
	liveWriters.m[sessionID] = lw
	liveWriters.mu.Unlock()
	return lw
}

func (lw *liveWriter) stop() {
	liveWriters.mu.Lock()
	if liveWriters.m[lw.sessionID] == lw {
		delete(liveWriters.m, lw.sessionID)
	}
	liveWriters.mu.Unlock()
}

func (lw *liveWriter) append(token string) {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	lw.text.WriteString(token)
	for _, r := range token {
		lw.units += utf16.RuneLen(r)
	}
}

// resetTo 把已生成的正文截断到前 keepBytes 个字节并通知客户端：流中途断开后 Writer 会重新请求(整段或只重发当前续写轮)，
// 半截正文不能和重试的正文拼在一起。keepBytes 为 0 就是整段清空。
func (lw *liveWriter) resetTo(keepBytes int) {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	s := lw.text.String()
	if keepBytes > len(s) {
		keepBytes = len(s)
	}
	for keepBytes > 0 && keepBytes < len(s) && !utf8.RuneStart(s[keepBytes]) {
		keepBytes--
	}
	kept := s[:keepBytes]
	lw.text.Reset()
	lw.text.WriteString(kept)
	lw.units = utf16Len(kept)
	if lw.sentBytes > keepBytes {
		lw.sentBytes, lw.sentUnits = keepBytes, lw.units
	}
	// NOTE: 持锁广播，和 flush 一样保证 reset 与前后的 writer_token 帧按顺序进入 hub。
	hubFor(lw.sessionID).Ephemeral("writer_reset", writerResetEvent{MessageID: lw.messageID, Offset: lw.units})
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

// flush 把还没广播的正文作为一帧 writer_token 发出去。
func (lw *liveWriter) flush() {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	if lw.sentBytes == lw.text.Len() {
		return
	}
	ev := writerTokenEvent{MessageID: lw.messageID, Offset: lw.sentUnits, Text: lw.text.String()[lw.sentBytes:]}
	lw.sentBytes, lw.sentUnits = lw.text.Len(), lw.units
	// NOTE: 持锁广播，保证同一条消息的帧按偏移顺序进入 hub。
	hubFor(lw.sessionID).Ephemeral("writer_token", ev)
}

// writerCatchUp 返回会话里正在生成的 writer 的已生成全文(offset=0)，供新连接接上流式正文。
func writerCatchUp(sessionID uint) (roomEvent, bool) {
	liveWriters.mu.Lock()
	lw := liveWriters.m[sessionID]
	liveWriters.mu.Unlock()
	if lw == nil {
		return roomEvent{}, false
	}
	lw.mu.Lock()
	defer lw.mu.Unlock()
	if lw.text.Len() == 0 {
		return roomEvent{}, false
	}
	return roomEvent{Type: "writer_token", Data: writerTokenEvent{MessageID: lw.messageID, Text: lw.text.String()}}, true
}

// messageUpdateEvent 是 message_update 事件的载荷：只有出现的字段才需要更新。
type messageUpdateEvent struct {
	ID      uint                 `json:"id"`
	Status  models.MessageStatus `json:"status"`
	Content *string              `json:"content,omitempty"`
	Error   string               `json:"error,omitempty"`
}

// enqueueOutbox 把一项放进会话的出站队列，立即返回；队列空闲时才会起 worker，worker 排空后退出。
func (h *SessionHandlers) enqueueOutbox(sessionID uint, task outboxTask) {
	outboxQueues.mu.Lock()
	defer outboxQueues.mu.Unlock()
	q := outboxQueues.m[sessionID]
	if q == nil {
		q = &outboxQueue{}
		outboxQueues.m[sessionID] = q
	}
	task.done = make(chan struct{})
	q.tasks = append(q.tasks, task)
	q.last = task.done
	if !q.running {
		q.running = true
		go h.drainOutbox(sessionID, q)
	}
}

func (h *SessionHandlers) drainOutbox(sessionID uint, q *outboxQueue) {
	for {
		outboxQueues.mu.Lock()
		if len(q.tasks) == 0 {
			q.running = false
			delete(outboxQueues.m, sessionID)
			outboxQueues.mu.Unlock()
			return
		}
		task := q.tasks[0]
		q.tasks = q.tasks[1:]
		outboxQueues.mu.Unlock()

		h.runOutboxTask(sessionID, task)
		close(task.done)
	}
}

func (h *SessionHandlers) runOutboxTask(sessionID uint, task outboxTask) {
	hub := hubFor(sessionID)
	for _, m := range task.msgs {
		hub.PublishTo("message_new", gin.H{"message": newMessageResponse(m)}, m.VisibleTo.Data)
	}
	if task.writer != nil {
		h.runWriterTask(sessionID, *task.writer)
	}
	if task.after != nil {
		task.after()
	}
}

// outboxDone 返回一个 chan，会话里此刻已入队的任务全部结束时关闭；队列为空时返回 nil。
func outboxDone(sessionID uint) <-chan struct{} {
	outboxQueues.mu.Lock()
	defer outboxQueues.mu.Unlock()
	if q := outboxQueues.m[sessionID]; q != nil {
		return q.last
	}
	return nil
}

// NOTE: 先查消息再检查队列，避免在取到待发 ID 后又落库一批新消息。
func publishedMessages(sessionID uint, messages []models.Message) []models.Message {
	if af := getActiveFloor(sessionID); af != nil {
		af.publishing.Lock()
		defer af.publishing.Unlock()
	}
	held := heldMessageIDs(sessionID)
	// NOTE: 查库时还在写的正文可能在检查队列前已经写完。这份快照仍不能越过它；玩家消息不走队列。
	pending := false
	visible := messages[:0]
	for _, m := range messages {
		if pending && m.Role == models.MessageRoleAssistant || slices.Contains(held, m.ID) {
			continue
		}
		if m.Kind == models.MessageKindWriter && m.Status == models.MessageStatusPending {
			pending = true
		}
		visible = append(visible, m)
	}
	return visible
}

// heldMessageIDs 返回已落库但还没有广播的消息 id（队列里还没轮到的任务）：
// 重连拉快照时要排除它们，否则 KP 的话会跑到还没写完的叙事前面。
func heldMessageIDs(sessionID uint) []uint {
	outboxQueues.mu.Lock()
	defer outboxQueues.mu.Unlock()
	q := outboxQueues.m[sessionID]
	if q == nil {
		return nil
	}
	var ids []uint
	for _, t := range q.tasks {
		for _, m := range t.msgs {
			ids = append(ids, m.ID)
		}
	}
	return ids
}

// FailOrphanWriters 在启动时把上次进程退出时还没写完的 writer 标成失败：出站队列在内存里，
// 重启后没有任何东西会再去写它们，留着 pending 会让 Director 的正文投递永远停在这一条。
func FailOrphanWriters() {
	var ids []uint
	if err := models.DB.Model(&models.Message{}).
		Where("kind = ? AND status = ?", models.MessageKindWriter, models.MessageStatusPending).
		Pluck("id", &ids).Error; err != nil {
		chatLog.Error("scan orphan writers failed", "err", err)
		return
	}
	for _, id := range ids {
		if _, err := settleMessage(id, func(m *models.Message) {
			m.Status = models.MessageStatusFailed
			setMessageError(m, writerFailedText)
		}); err != nil {
			chatLog.Error("fail orphan writer failed", "message", id, "err", err)
		}
	}
	if len(ids) > 0 {
		chatLog.Warn("marked orphan writers as failed", "count", len(ids))
	}
}

func (h *SessionHandlers) runWriterTask(sessionID uint, task writerTask) {
	ctx, cancel := context.WithTimeout(context.Background(), writerJobTimeout)
	defer cancel()
	start := time.Now()
	lw := startLiveWriter(sessionID, task.messageID)
	stopTicker, tickerDone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(tickerDone)
		ticker := time.NewTicker(writerTokenFlushInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				lw.flush()
			case <-stopTicker:
				return
			}
		}
	}()
	ctx = agent.WithWriterRestart(ctx, lw.resetTo)
	sink := &illustrationSink{h: h, sessionID: sessionID, messageID: task.messageID, gctx: task.gctx}
	ctx = agent.WithWriterIllustrator(ctx, sink.start)
	text, err := h.Runner.RunWriterStream(ctx, task.gctx, task.req, func(token string) {
		if token != "" {
			lw.append(token)
		}
	})
	close(stopTicker)
	<-tickerDone
	// NOTE: 剩余正文先于 message_update 发出，客户端看到的流式正文与终态一致。
	lw.flush()
	defer lw.stop()
	if err != nil {
		chatLog.Error("writer task failed", "session", sessionID, "message", task.messageID,
			"elapsed_ms", float64(time.Since(start).Milliseconds()), "err", err)
	}
	finishWriterMessage(task.messageID, text, err)
}

// finishWriterMessage 写入 Writer 正文并广播 message_update。没有正文就标记 failed；
// 出错但已经有部分正文时保留这部分正文，比整条丢失更有用。
func finishWriterMessage(messageID uint, text string, runErr error) {
	text = strings.TrimSpace(text)
	status := models.MessageStatusDone
	errText := ""
	if text == "" {
		status = models.MessageStatusFailed
		errText = writerFailedText
	}
	msg, err := settleMessage(messageID, func(m *models.Message) {
		m.Content = text
		m.Status = status
		setMessageError(m, errText)
	})
	if err != nil {
		chatLog.Error("writer message update failed", "message", messageID, "err", err)
		return
	}
	hubFor(msg.SessionID).Publish("message_update", messageUpdateEvent{ID: messageID, Status: status, Content: &text, Error: errText})
	if runErr != nil && text != "" {
		chatLog.Warn("writer message kept partial text", "message", messageID, "err", runErr)
	}
}

// illustrationSink 给一条 writer 消息分配配图占位：Writer 每调用一次 paint，就在后台起一个出图任务并返回 illust://<slot>。
type illustrationSink struct {
	h         *SessionHandlers
	sessionID uint
	messageID uint
	gctx      agent.GameContext

	mu   sync.Mutex
	next int
}

func (s *illustrationSink) start(req agent.ImagePromptRequest) string {
	s.mu.Lock()
	s.next++
	slot := s.next
	s.mu.Unlock()
	go s.h.runIllustration(s.sessionID, s.messageID, slot, s.gctx, req)
	return agent.IllustrationPlaceholder(slot)
}

// illustrationEvent 是 illustration 事件的载荷：正文里 illust://<Slot> 的配图画完(Status=done，带 Hash)或失败。
type illustrationEvent struct {
	MessageID uint   `json:"message_id"`
	Slot      int    `json:"slot"`
	Status    string `json:"status"`
	Hash      string `json:"hash,omitempty"`
}

// runIllustration 画一张配图并把结果写进消息的 meta.illustrations，再广播 illustration 事件。
// 它不随 kp-stop 取消：对应的 writer 消息已经对玩家可见，正文里的占位总要有个结果。
func (h *SessionHandlers) runIllustration(sessionID, messageID uint, slot int, gctx agent.GameContext, req agent.ImagePromptRequest) {
	ctx, cancel := context.WithTimeout(context.Background(), painterJobTimeout)
	defer cancel()
	start := time.Now()
	ill := models.Illustration{Slot: slot, Status: illustrationDone, NSFW: req.NSFW}
	ref, err := h.paint(ctx, gctx, req)
	if err != nil {
		chatLog.Error("illustration failed", "session", sessionID, "message", messageID, "slot", slot,
			"elapsed_ms", float64(time.Since(start).Milliseconds()), "err", err)
		ill.Status = illustrationFailed
	} else {
		ill.Hash = ref.Hash
	}
	if _, err := settleMessage(messageID, func(m *models.Message) { setIllustration(m, ill) }); err != nil {
		chatLog.Error("illustration save failed", "session", sessionID, "message", messageID, "slot", slot, "err", err)
		return
	}
	hubFor(sessionID).Publish("illustration", illustrationEvent{MessageID: messageID, Slot: slot, Status: ill.Status, Hash: ill.Hash})
}

func setIllustration(m *models.Message, ill models.Illustration) {
	meta := m.Meta.Data
	if meta == nil {
		meta = &models.MessageMeta{}
	}
	for i := range meta.Illustrations {
		if meta.Illustrations[i].Slot == ill.Slot {
			meta.Illustrations[i] = ill
			m.Meta.Data = meta
			return
		}
	}
	meta.Illustrations = append(meta.Illustrations, ill)
	m.Meta.Data = meta
}

func (h *SessionHandlers) paint(ctx context.Context, gctx agent.GameContext, request agent.ImagePromptRequest) (storedImageRef, error) {
	request.Prompt = strings.TrimSpace(request.Prompt)
	if request.Prompt == "" {
		return storedImageRef{}, fmt.Errorf("painter prompt is empty")
	}
	dataURL, err := h.Runner.RunPainter(ctx, gctx, request)
	if err != nil {
		return storedImageRef{}, err
	}
	dataURL = strings.TrimSpace(dataURL)
	if !isValidImageDataURL(dataURL) {
		return storedImageRef{}, fmt.Errorf("painter returned invalid image data")
	}
	stored, err := imagestore.DefaultStore().SaveDataURL(dataURL)
	if err != nil {
		return storedImageRef{}, fmt.Errorf("persist painter image: %w", err)
	}
	return storedImageRef{Hash: stored.Hash, MIME: stored.MIME}, nil
}

// settleMessage 读出消息、交给 apply 修改，再只回写 content/status/meta 三列，返回修改后的消息。
// NOTE: Writer 收尾和各张配图完成会对同一条消息的 meta 做读-改-写，必须串行，否则后写的会覆盖先写的。
func settleMessage(messageID uint, apply func(m *models.Message)) (models.Message, error) {
	settleMu.Lock()
	defer settleMu.Unlock()
	var msg models.Message
	if err := models.DB.First(&msg, messageID).Error; err != nil {
		return msg, err
	}
	apply(&msg)
	err := models.DB.Model(&models.Message{}).Where("id = ?", messageID).
		Updates(map[string]any{"content": msg.Content, "status": msg.Status, "meta": msg.Meta}).Error
	return msg, err
}

func setMessageError(m *models.Message, errText string) {
	meta := m.Meta.Data
	if meta == nil {
		if errText == "" {
			return
		}
		meta = &models.MessageMeta{}
	}
	meta.Error = errText
	m.Meta.Data = meta
}
