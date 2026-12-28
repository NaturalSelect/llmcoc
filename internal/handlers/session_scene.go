package handlers

// NOTE: Director 只把公开正文交给 SceneToken。沿用 writer 消息和事件协议，流式草稿只存在内存里。
// 定稿由 Publish 与本拍的发现一起提交；配图在提交后独立运行，不阻塞下一拍。

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/gin-gonic/gin"
	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/agent"
	"github.com/llmcoc/server/internal/services/imagestore"
	"gorm.io/gorm"
)

const (
	painterJobTimeout = 600 * time.Second
	writerFailedText  = "叙事生成失败"

	illustrationDone   = "done"
	illustrationFailed = "failed"

	// NOTE: 合并突发的 token，避免瞬间塞满房间订阅者的队列。
	writerTokenFlushInterval = 100 * time.Millisecond
)

// NOTE: 偏移按 UTF-16 码元计算，与浏览器字符串下标一致。
type writerTokenEvent struct {
	MessageID uint   `json:"message_id"`
	Offset    int    `json:"offset"`
	Text      string `json:"text"`
}

type writerResetEvent struct {
	MessageID uint `json:"message_id"`
	Offset    int  `json:"offset"`
}

type messageUpdateEvent struct {
	ID      uint                 `json:"id"`
	Status  models.MessageStatus `json:"status"`
	Content *string              `json:"content,omitempty"`
	Error   string               `json:"error,omitempty"`
	NSFW    bool                 `json:"nsfw,omitempty"`
}

type liveWriter struct {
	mu         sync.Mutex
	sessionID  uint
	messageID  uint
	text       strings.Builder
	units      int
	sentBytes  int
	sentUnits  int
	retried    bool
	stopTicker chan struct{}
	tickerDone chan struct{}
}

// NOTE: 首段非空增量到达时才创建占位，不能把半截正文写入历史。重试复用同一个消息 ID。
func (af *activeFloor) sceneToken(text string) error {
	if text == "" {
		return nil
	}
	if af.scene == nil {
		af.publishing.Lock()
		defer af.publishing.Unlock()
		msg := models.Message{
			SessionID: af.sessionID, Floor: int(af.floor.Load()), Username: "KP",
			Role: models.MessageRoleAssistant, Kind: models.MessageKindWriter, Status: models.MessageStatusPending,
		}
		if err := models.DB.Create(&msg).Error; err != nil {
			return fmt.Errorf("start scene: %w", err)
		}
		hubFor(af.sessionID).Publish("message_new", gin.H{"message": newMessageResponse(msg)})
		af.scene = &liveWriter{sessionID: af.sessionID, messageID: msg.ID}
		af.scene.startFlushing()
	}
	af.scene.append(text)
	return nil
}

func (lw *liveWriter) startFlushing() {
	lw.stopTicker, lw.tickerDone = make(chan struct{}), make(chan struct{})
	go func() {
		defer close(lw.tickerDone)
		ticker := time.NewTicker(writerTokenFlushInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				lw.flush()
			case <-lw.stopTicker:
				return
			}
		}
	}()
}

func (lw *liveWriter) append(token string) {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	lw.text.WriteString(token)
	for _, r := range token {
		lw.units += utf16.RuneLen(r)
	}
}

func (af *activeFloor) sceneReset() {
	lw := af.scene
	if lw == nil {
		return
	}
	lw.mu.Lock()
	defer lw.mu.Unlock()
	lw.text.Reset()
	lw.units, lw.sentBytes, lw.sentUnits = 0, 0, 0
	lw.retried = true
	// NOTE: 与 flush 同锁，保证旧增量不会越过重置帧。
	hubFor(lw.sessionID).Ephemeral("writer_reset", writerResetEvent{MessageID: lw.messageID})
}

func (lw *liveWriter) flush() {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	if lw.sentBytes == lw.text.Len() {
		return
	}
	ev := writerTokenEvent{MessageID: lw.messageID, Offset: lw.sentUnits, Text: lw.text.String()[lw.sentBytes:]}
	lw.sentBytes, lw.sentUnits = lw.text.Len(), lw.units
	hubFor(lw.sessionID).Ephemeral("writer_token", ev)
}

func writerCatchUp(sessionID uint) []roomEvent {
	af := getActiveFloor(sessionID)
	if af == nil {
		return nil
	}
	af.publishing.RLock()
	defer af.publishing.RUnlock()
	lw := af.scene
	if lw == nil {
		return nil
	}
	lw.mu.Lock()
	defer lw.mu.Unlock()
	var frames []roomEvent
	// NOTE: 断线期间可能错过重置。旧稿比新稿长时，客户端会把偏移为零的短稿当作重复帧丢弃。
	if lw.retried {
		frames = append(frames, roomEvent{Type: "writer_reset", Data: writerResetEvent{MessageID: lw.messageID}})
	}
	if lw.text.Len() > 0 {
		frames = append(frames, roomEvent{Type: "writer_token", Data: writerTokenEvent{MessageID: lw.messageID, Text: lw.text.String()}})
	}
	return frames
}

func (lw *liveWriter) updatePending(tx *gorm.DB, msg *models.Message) error {
	msg.ID = lw.messageID
	result := tx.Model(&models.Message{}).Where("id = ? AND status = ?", msg.ID, models.MessageStatusPending).
		Updates(map[string]any{"content": msg.Content, "status": msg.Status, "meta": msg.Meta})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return fmt.Errorf("pending scene %d not found", msg.ID)
	}
	return nil
}

// NOTE: 持有 publishing 时调用。成功时最后一帧增量先于定稿；没有定稿就丢弃草稿，不能带入自动续跑。
func (af *activeFloor) finishScene(msg *models.Message) {
	lw := af.scene
	af.scene = nil
	close(lw.stopTicker)
	<-lw.tickerDone
	if msg != nil {
		lw.flush()
	} else {
		msg = &models.Message{}
		failScene(msg)
		if err := lw.updatePending(models.DB, msg); err != nil {
			chatLog.Error("fail interrupted scene", "session", af.sessionID, "message", lw.messageID, "err", err)
		}
	}
	hubFor(af.sessionID).Publish("message_update", messageUpdateEvent{
		ID: msg.ID, Status: msg.Status, Content: &msg.Content, Error: msg.Meta.Data.Error, NSFW: msg.Meta.Data.NSFW,
	})
}

func failScene(m *models.Message) {
	m.Content = ""
	m.Status = models.MessageStatusFailed
	if m.Meta.Data == nil {
		m.Meta.Data = &models.MessageMeta{}
	}
	m.Meta.Data.Error = writerFailedText
}

// NOTE: 启动时统一清理上次进程中断的公开场景和旧版 Writer 留下的占位。
func FailOrphanWriters() {
	var ids []uint
	if err := models.DB.Model(&models.Message{}).
		Where("kind = ? AND status = ?", models.MessageKindWriter, models.MessageStatusPending).
		Pluck("id", &ids).Error; err != nil {
		chatLog.Error("scan orphan writers failed", "err", err)
		return
	}
	for _, id := range ids {
		if _, err := settleMessage(id, failScene); err != nil {
			chatLog.Error("fail orphan writer failed", "message", id, "err", err)
		}
	}
	if len(ids) > 0 {
		chatLog.Warn("marked orphan writers as failed", "count", len(ids))
	}
}

type illustrationEvent struct {
	MessageID uint   `json:"message_id"`
	Slot      int    `json:"slot"`
	Status    string `json:"status"`
	Hash      string `json:"hash,omitempty"`
	NSFW      bool   `json:"nsfw,omitempty"`
}

// NOTE: 正文已经对玩家可见，配图不随 kp-stop 取消。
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
	hubFor(sessionID).Publish("illustration", illustrationEvent{MessageID: messageID, Slot: slot, Status: ill.Status, Hash: ill.Hash, NSFW: ill.NSFW})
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

// NOTE: 多张配图可能同时完成，读改写同一条消息的 meta 时不能互相覆盖。
var settleMu sync.Mutex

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
