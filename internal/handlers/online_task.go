package handlers

// NOTE: 线上模组的后台任务和管理员实时推送。下载、上传提取（含慢速的 OCR）和编译都在后台协程里跑，
// 进度经 GET /api/admin/online-modules/ws 推给所有在线的管理员页面。推送协议很简单：
// 连接后第一帧是快照，之后推送 module（更新）、deleted（删除）、cleared（批量清空）、download_failed（下载失败并移除）和 log（编译日志），没有序号和重放，
// 掉线重连就拿一份新快照，日志另走 GET /:id/compile-log 补拉。客户端不会发数据帧，读循环只负责控制帧和超时（复用房间 WebSocket 的实现）。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/onlinemod"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	onlineSubscriberQueue = 64
	// onlineSnapshotRecent 是快照里按最近更新时间带上的条目数；进行中的任务不论多旧都会带上。
	onlineSnapshotRecent = 50
	onlineStageNoteRunes = 100

	onlineInterruptedMessage = "服务重启导致任务中断，请重新下载或上传"
)

var errOnlineShuttingDown = errors.New("服务正在关闭")

type onlineFrame struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

type onlineSub struct {
	ch   chan onlineFrame
	done chan struct{}
	slow bool
}

// onlineHub 把条目变化广播给所有订阅者。
// NOTE: 发布时在锁内读库、订阅时在锁内取快照：这样订阅前的变化一定已经体现在快照里，
// 订阅后的变化一定会按顺序送到，快照之后不会再收到比快照更旧的状态。
type onlineHub struct {
	mu   sync.Mutex
	subs map[*onlineSub]struct{}
}

var onlineHubInst = &onlineHub{subs: map[*onlineSub]struct{}{}}

func loadOnlineSnapshot() ([]models.OnlineModule, error) {
	mods := make([]models.OnlineModule, 0, onlineSnapshotRecent)
	if err := models.DB.Order("updated_at DESC, id DESC").Limit(onlineSnapshotRecent).Find(&mods).Error; err != nil {
		return nil, err
	}
	seen := make(map[uint]bool, len(mods))
	for _, m := range mods {
		seen[m.ID] = true
	}
	var active []models.OnlineModule
	if err := models.DB.Where("status = ?", models.OnlineModuleStatusDownloading).Find(&active).Error; err != nil {
		return nil, err
	}
	for _, m := range active {
		if !seen[m.ID] {
			mods = append(mods, m)
		}
	}
	return mods, nil
}

func (h *onlineHub) subscribe() (*onlineSub, onlineFrame, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	mods, err := loadOnlineSnapshot()
	if err != nil {
		return nil, onlineFrame{}, err
	}
	s := &onlineSub{ch: make(chan onlineFrame, onlineSubscriberQueue), done: make(chan struct{})}
	h.subs[s] = struct{}{}
	return s, onlineFrame{Type: "snapshot", Data: gin.H{"modules": mods}}, nil
}

func (h *onlineHub) unsubscribe(s *onlineSub) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.removeLocked(s)
}

func (h *onlineHub) removeLocked(s *onlineSub) {
	if _, ok := h.subs[s]; !ok {
		return
	}
	delete(h.subs, s)
	close(s.done)
}

func (h *onlineHub) closeAll() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs {
		h.removeLocked(s)
	}
}

func (h *onlineHub) broadcastLocked(f onlineFrame) {
	for s := range h.subs {
		select {
		case s.ch <- f:
		default:
			s.slow = true
			h.removeLocked(s)
		}
	}
}

func (h *onlineHub) publishModule(id uint) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.subs) == 0 {
		return
	}
	var m models.OnlineModule
	if err := models.DB.First(&m, id).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			onlineLog.Error("load online module for push failed", "id", id, "err", err)
		}
		return
	}
	h.broadcastLocked(onlineFrame{Type: "module", Data: m})
}

func (h *onlineHub) publishDeleted(id uint) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.broadcastLocked(onlineFrame{Type: "deleted", Data: gin.H{"id": id}})
}

// NOTE: 一次清空只推一帧，逐条推送会挤满订阅队列。
func (h *onlineHub) publishCleared(ids []uint) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.broadcastLocked(onlineFrame{Type: "cleared", Data: gin.H{"ids": ids}})
}

// publishDownloadFailed 推送「下载失败，条目已被移除」：带上来源条目 id 和标题，前端据此提示原因并把列表行还原成可重新下载。
func (h *onlineHub) publishDownloadFailed(m models.OnlineModule, message string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.broadcastLocked(onlineFrame{Type: "download_failed", Data: gin.H{
		"id": m.ID, "source_key": m.SourceKey, "title": m.Title, "error": message,
	}})
}

// publishLog 推送一行编译日志。index 是该条目日志的绝对行号，客户端按它去重和合并。
func (h *onlineHub) publishLog(id uint, index int, line string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.subs) == 0 {
		return
	}
	h.broadcastLocked(onlineFrame{Type: "log", Data: gin.H{"id": id, "index": index, "line": line}})
}

func publishOnlineModuleID(id uint) { onlineHubInst.publishModule(id) }

// OnlineModuleWS 升级为 WebSocket 并推送线上模组的任务进度：GET /api/admin/online-modules/ws?token=。
// 管理员鉴权由路由上的中间件在升级前完成。
func OnlineModuleWS(c *gin.Context) {
	conn, err := wsUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		wsLog.Debug("online ws upgrade failed", "err", err)
		return
	}
	sub, snapshot, err := onlineHubInst.subscribe()
	if err != nil {
		onlineLog.Error("online ws snapshot failed", "err", err)
		msg := websocket.FormatCloseMessage(websocket.CloseInternalServerErr, "snapshot failed")
		_ = conn.WriteControl(websocket.CloseMessage, msg, time.Now().Add(wsWriteTimeout))
		_ = conn.Close()
		return
	}

	pumpDone := make(chan struct{})
	go func() {
		defer close(pumpDone)
		onlineWritePump(conn, sub, snapshot)
	}()
	wsReadLoop(conn)

	onlineHubInst.unsubscribe(sub)
	_ = conn.Close()
	<-pumpDone
}

// onlineWritePump 是连接唯一的写者：先写快照，再转发变化并定时 ping。退出时关闭连接，读循环随之返回。
func onlineWritePump(conn *websocket.Conn, sub *onlineSub, snapshot onlineFrame) {
	defer conn.Close()
	if !onlineWriteFrame(conn, snapshot) {
		return
	}
	ticker := time.NewTicker(wsPingInterval)
	defer ticker.Stop()
	for {
		select {
		case f := <-sub.ch:
			if !onlineWriteFrame(conn, f) {
				return
			}
		case <-ticker.C:
			if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(wsWriteTimeout)); err != nil {
				return
			}
		case <-sub.done:
			if sub.slow {
				onlineLog.Warn("online ws subscriber too slow, dropped")
				msg := websocket.FormatCloseMessage(websocket.CloseTryAgainLater, "slow consumer")
				_ = conn.WriteControl(websocket.CloseMessage, msg, time.Now().Add(wsWriteTimeout))
			}
			return
		}
	}
}

// onlineWriteFrame 写一帧，返回 false 表示连接已不可用。序列化失败只丢这一帧，不断开连接。
func onlineWriteFrame(conn *websocket.Conn, f onlineFrame) bool {
	payload, err := json.Marshal(f)
	if err != nil {
		onlineLog.Error("online ws marshal failed", "type", f.Type, "err", err)
		return true
	}
	_ = conn.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
	return conn.WriteMessage(websocket.TextMessage, payload) == nil
}

// onlineTaskRunner 管理后台任务的生命周期：关机时取消正在跑的任务并等它们写完状态。
type onlineTaskRunner struct {
	mu      sync.Mutex
	ctx     context.Context
	cancel  context.CancelFunc
	stopped bool
	wg      sync.WaitGroup
}

func newOnlineTaskRunner() *onlineTaskRunner {
	ctx, cancel := context.WithCancel(context.Background())
	return &onlineTaskRunner{ctx: ctx, cancel: cancel}
}

var onlineRunner = newOnlineTaskRunner()

// start 在后台协程里执行 fn。失败时把条目置为 failStatus 并写入失败原因，成功时 fn 自己已经落好状态，这里只负责推送。
// 调用方必须已经用 claimOnlineModule 抢到了下载状态。
func (r *onlineTaskRunner) start(claim onlineClaim, failStatus string, fn func(ctx context.Context) error) error {
	return r.startWithFailure(claim.module.ID, func(err error) {
		finishOnlineTask(claim, failStatus, onlineFailureMessage(err))
	}, fn)
}

// startWithFailure 在 fn 失败时调用 onFail 收尾；成功时 fn 自己已经落好状态，这里只负责推送。
func (r *onlineTaskRunner) startWithFailure(id uint, onFail func(error), fn func(ctx context.Context) error) error {
	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		return errOnlineShuttingDown
	}
	r.wg.Add(1)
	r.mu.Unlock()

	go func() {
		defer r.wg.Done()
		if err := runOnlineTaskSafely(r.ctx, fn); err != nil {
			onlineLog.Warn("online module task failed", "id", id, "err", err)
			onFail(err)
			return
		}
		publishOnlineModuleID(id)
	}()
	return nil
}

// stop 拒绝新任务、取消运行中的任务，最多等 wait 让它们写完状态，然后断开所有推送连接。
func (r *onlineTaskRunner) stop(wait time.Duration) {
	r.mu.Lock()
	r.stopped = true
	r.mu.Unlock()
	r.cancel()

	done := make(chan struct{})
	go func() {
		r.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(wait):
		onlineLog.Warn("online module tasks did not finish before shutdown deadline")
	}
	onlineHubInst.closeAll()
}

// NOTE: 后台协程里的 panic 不会被 gin 的 Recovery 接住，会直接让整个进程退出，所以这里自己兜底。
func runOnlineTaskSafely(ctx context.Context, fn func(ctx context.Context) error) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("内部错误: %v", p)
		}
	}()
	return fn(ctx)
}

// StopOnlineTasks 在优雅退出时调用。
func StopOnlineTasks(wait time.Duration) { onlineRunner.stop(wait) }

// setOnlineStage 更新进行中任务的阶段并推送。条目已不在下载状态（被别的任务接管或已结束）时不动它。
// NOTE: 这里用 Updates 而不是 UpdateColumns：刷新 updated_at 相当于任务心跳，抢占判断靠它识别僵死任务。
func setOnlineStage(claim onlineClaim, stage, note string) bool {
	if r := []rune(note); len(r) > onlineStageNoteRunes {
		note = string(r[:onlineStageNoteRunes])
	}
	res := claim.current(models.DB).Updates(map[string]any{"stage": stage, "stage_note": note})
	if res.Error != nil {
		onlineLog.Error("update online module stage failed", "id", claim.module.ID, "stage", stage, "err", res.Error)
		return false
	}
	if res.RowsAffected == 0 {
		return false
	}
	publishOnlineModuleID(claim.module.ID)
	return true
}

// finishOnlineTask 结束进行中的任务：写最终状态和说明，清掉阶段字段并推送。只作用于仍在下载状态的条目。
func finishOnlineTask(claim onlineClaim, status, message string) bool {
	res := claim.current(models.DB).Updates(map[string]any{
		"status":          status,
		"error":           message,
		"stage":           "",
		"stage_note":      "",
		"task_started_at": nil,
	})
	if res.Error != nil {
		onlineLog.Error("finish online module task failed", "id", claim.module.ID, "err", res.Error)
		return false
	}
	if res.RowsAffected == 0 {
		return false
	}
	publishOnlineModuleID(claim.module.ID)
	return true
}

// rollbackOnlineDownload 结束失败的下载任务，不把失败留在库里，方便直接重新下载。
// 从未提取过正文的条目整条删除，原因只经 download_failed 帧推给在线的管理员；已有正文的条目恢复为 extracted，
// 正文原样保留，失败原因写在 error 里（与上传提取失败的处理一致）。只作用于仍在下载状态的条目。
func rollbackOnlineDownload(claim onlineClaim, message string) {
	id := claim.module.ID
	var removed models.OnlineModule
	deleted := false
	err := models.DB.Transaction(func(tx *gorm.DB) error {
		if err := claim.current(tx).Clauses(clause.Locking{Strength: "UPDATE"}).First(&removed).Error; err != nil {
			return err
		}
		var docs int64
		if err := tx.Model(&models.OnlineModuleDocument{}).Where("online_module_id = ?", id).Count(&docs).Error; err != nil {
			return err
		}
		if docs > 0 {
			return claim.current(tx).Updates(map[string]any{
				"status":          models.OnlineModuleStatusExtracted,
				"error":           message,
				"stage":           "",
				"stage_note":      "",
				"task_started_at": nil,
			}).Error
		}
		deleted = true
		return claim.current(tx).Delete(&models.OnlineModule{}).Error
	})
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		// 条目已被别的任务接管或删除，不归这个任务收尾。
	case err != nil:
		onlineLog.Error("roll back online download failed", "id", id, "err", err)
	case deleted:
		onlineHubInst.publishDownloadFailed(removed, message)
	default:
		publishOnlineModuleID(id)
	}
}

// FailOrphanOnlineTasks 在启动时调用：上次进程退出时还在跑的任务已经不存在了。
// 编译任务不动文档，一定恢复成 extracted；其余任务按下载失败回滚（有文档的恢复成 extracted，否则条目被移除）。
func FailOrphanOnlineTasks() {
	var rows []models.OnlineModule
	if err := models.DB.Select("id, stage, task_started_at, archive_sha256").Where("status = ?", models.OnlineModuleStatusDownloading).Find(&rows).Error; err != nil {
		onlineLog.Error("list orphan online module tasks failed", "err", err)
		return
	}
	for _, r := range rows {
		if r.Stage == models.OnlineStageCompile {
			finishOnlineTask(onlineClaim{module: r}, models.OnlineModuleStatusExtracted, onlineCompileInterruptedMessage)
		} else {
			rollbackOnlineDownload(onlineClaim{module: r}, onlineInterruptedMessage)
		}
		onlineLog.Warn("online module task interrupted by restart", "id", r.ID, "stage", r.Stage)
	}
}

// stageOCR 包一层 OCR：识别开始时把阶段切到 ocr 并带上文件名，结束后切回 extract。
type stageOCR struct {
	inner onlinemod.OCR
	claim onlineClaim
}

func (s stageOCR) ParsePDF(ctx context.Context, name string, data []byte) (string, error) {
	if !setOnlineStage(s.claim, models.OnlineStageOCR, name) {
		return "", errOnlineClaimLost
	}
	defer setOnlineStage(s.claim, models.OnlineStageExtract, "")
	return s.inner.ParsePDF(ctx, name, data)
}
