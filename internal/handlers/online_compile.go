package handlers

// NOTE: 线上模组的编译任务。故事编译流水线在 onlineRunner 的后台协程里跑，进度写进进程内的日志缓冲，
// 同时经管理员 WebSocket 以 log 帧推送；关掉弹窗、刷新页面或换一台管理员设备都不会丢日志（服务重启除外）。
// 编译期间条目沿用 downloading 状态，用 stage=compile 区分；结束后回到 extracted，失败原因写在 error 里，正文不受影响。

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/agent"
	"github.com/llmcoc/server/internal/services/onlinemod"
	"gorm.io/gorm"
)

const (
	onlineLogMaxLines  = 1000
	onlineLogLineRunes = 500
	// NOTE: 编译没有固定时长，而且要先等全局的生成锁；定时刷新 updated_at，避免超过 onlineDownloadStaleAfter 后被当成僵死任务抢走。
	onlineCompileHeartbeat = 2 * time.Minute

	onlineCompileInterruptedMessage = "服务重启导致编译中断，请重新编译"
)

type onlineCompileJob struct {
	claim onlineClaim
	story agent.CompileStoryRequest
	files []models.ScenarioSourceFile
}

type onlineReviewError struct {
	status  int
	message string
}

func (e *onlineReviewError) Error() string { return e.message }

func (r onlineCompileReq) validateReview(m models.OnlineModule) error {
	if !r.ConfirmReview {
		return errors.New("请先审阅主文档、补充材料及其内嵌图片，并确认可以使用")
	}
	if len(r.ArchiveSHA256) != 64 || r.ArchiveSHA256 != m.ArchiveSHA256 {
		return errors.New("原件摘要缺失或已变化，请刷新后重新审阅")
	}
	if len(r.SupplementaryDocumentIDs) >= onlinemod.MaxDocuments {
		return errors.New("所选文档数量超出上限")
	}
	// NOTE: 只有主文档会交给设置模型，不能在确认后与补充材料对调。
	if len(r.ReviewedDocumentIDs) == 0 || r.ReviewedDocumentIDs[0] != r.DocumentID {
		return errors.New("主文档与审阅清单不符，请重新确认")
	}
	selected := map[uint]bool{r.DocumentID: true}
	for _, id := range r.SupplementaryDocumentIDs {
		if id == 0 || selected[id] {
			return errors.New("所选主文档和补充材料的编号无效或重复")
		}
		selected[id] = true
	}
	for _, id := range r.ReviewedDocumentIDs {
		if !selected[id] {
			return errors.New("审阅清单与所选文档不符或有重复，请重新确认")
		}
		delete(selected, id)
	}
	if len(selected) != 0 {
		return errors.New("审阅清单不完整，请确认所有选中的文档")
	}
	return nil
}

func claimOnlineCompile(id uint, name string, req onlineCompileReq) (onlineCompileJob, error) {
	// NOTE: 查询 Agent 配置使用全局连接，必须在事务外完成。
	setupPDFLimit := 0
	if req.ConfirmPDFReview {
		setupPDFLimit = agent.CompileStoryPDFLimit()
	}
	var job onlineCompileJob
	err := models.DB.Transaction(func(tx *gorm.DB) error {
		q := tx.Where("status = ? AND archive_sha256 = ?", models.OnlineModuleStatusExtracted, req.ArchiveSHA256)
		claim, err := claimOnlineModule(q, id, models.OnlineStageCompile, "准备编译")
		if err != nil {
			return err
		}
		job.claim = claim
		job.story.Name = name
		// NOTE: 文档替换也先锁同一条模组记录。即使重复上传了相同内容，也必须按新文档编号重新审核。
		ids := append([]uint{req.DocumentID}, req.SupplementaryDocumentIDs...)
		var docs []models.OnlineModuleDocument
		if err := tx.Where("online_module_id = ? AND id IN ?", id, ids).Find(&docs).Error; err != nil {
			return err
		}
		if len(docs) != len(ids) {
			return &onlineReviewError{http.StatusNotFound, "所选文档不存在或已被替换，请刷新后重新审阅"}
		}
		byID := make(map[uint]models.OnlineModuleDocument, len(docs))
		var parents []string
		for _, doc := range docs {
			if doc.ParentPath != "" {
				return &onlineReviewError{http.StatusConflict, "内嵌图片不能单独选择，请选择对应的原文档"}
			}
			if doc.Kind == "pdf" || doc.Kind == "docx" {
				parents = append(parents, doc.Path)
			}
			byID[doc.ID] = doc
		}
		ordered := make([]models.OnlineModuleDocument, 0, len(ids))
		for _, docID := range ids {
			ordered = append(ordered, byID[docID])
		}
		if len(parents) > 0 {
			var children []models.OnlineModuleDocument
			if err := tx.Where("online_module_id = ? AND parent_path IN ?", id, parents).Order("id").
				Limit(onlinemod.MaxDocuments - len(ids) + 1).Find(&children).Error; err != nil {
				return err
			}
			ordered = append(ordered, children...)
		}
		return job.copySelection(ordered, req.ConfirmPDFReview, setupPDFLimit)
	})
	return job, err
}

func (job *onlineCompileJob) copySelection(docs []models.OnlineModuleDocument, pdfConfirmed bool, setupPDFLimit int) error {
	if len(docs) > onlinemod.MaxDocuments {
		return &onlineReviewError{http.StatusRequestEntityTooLarge, "所选文件和嵌入图片总数超出上限"}
	}
	seen := make(map[string]bool, len(docs))
	var originalBytes, derivedBytes int
	for i, d := range docs {
		name, err := models.NormalizeSourcePath(d.Path)
		if err != nil || name != d.Path || seen[name] {
			return &onlineReviewError{http.StatusConflict, "文件路径无效或重复，请重新提取"}
		}
		seen[name] = true
		if len(d.LicenseHits.Data) > 0 && job.claim.module.LicenseOverrideAt == nil {
			return &onlineReviewError{http.StatusConflict, "所选文档命中版权声明筛查，需管理员确认放行后才能编译"}
		}
		original := d.Original()
		if len(original) == 0 {
			return &onlineReviewError{http.StatusConflict, "缺少原件，请重新下载或上传：" + name}
		}
		originalBytes += len(original)
		derivedBytes += len(d.Text)
		if d.ParentPath != "" {
			derivedBytes += len(original)
		}
		if len(original) > onlineArchiveMaxBytes || originalBytes > onlinemod.MaxExpandedBytes || derivedBytes > onlinemod.MaxExpandedBytes {
			return &onlineReviewError{http.StatusRequestEntityTooLarge, "所选原件、正文或图片体积超限"}
		}
		if err := validateOnlineFile(d, pdfConfirmed); err != nil {
			return err
		}
		if i == 0 {
			switch {
			case d.Kind == "png" || d.Kind == "jpeg":
				return &onlineReviewError{http.StatusConflict, "图片不能作为主文档"}
			case d.Garbled:
				return &onlineReviewError{http.StatusConflict, "主文档疑似乱码，请换用可读文字版本"}
			case d.Truncated:
				return &onlineReviewError{http.StatusConflict, "主文档已截断，请换用完整文字版本"}
			case strings.TrimSpace(d.Text) == "" || d.Runes != utf8.RuneCountInString(d.Text):
				return &onlineReviewError{http.StatusConflict, "主文档缺少完整可读的正文，请重新提取"}
			}
			if len(d.PDF) > setupPDFLimit {
				return &onlineReviewError{http.StatusConflict, "当前开团模型无法接收此 PDF，请检查 PDF 输入设置"}
			}
			if len(d.PDF) == 0 && len(d.Text) > onlineCompileMaxBytes {
				return &onlineReviewError{http.StatusRequestEntityTooLarge, "主文档正文超过 512 KiB，无法编译"}
			}
			// NOTE: 只有直传主文档才能作为模型附件；普通 PDF 和补充材料仅保留在私有原件快照中。
			job.story.StoryDocument = d.Text
			if len(d.PDF) > 0 {
				job.story.PDF, job.story.PDFName = d.PDF, path.Base(d.Path)
			}
		}
		if d.Garbled {
			d.Text, d.PageLines.Data = "", nil
		}
		job.files = append(job.files, models.ScenarioSourceFile{
			Path: name, Kind: d.Kind, OriginalBytes: original, Text: d.Text,
			Origin: d.ParentPath, Page: d.Page, PageLines: d.PageLines, OCR: d.OCR,
		})
	}
	return nil
}

func validateOnlineFile(d models.OnlineModuleDocument, pdfConfirmed bool) error {
	if len(d.PDF) != 0 {
		if d.Kind != "pdf" || len(d.OriginalBytes) > 0 || !bytes.HasPrefix(d.PDF, []byte("%PDF")) {
			return &onlineReviewError{http.StatusConflict, "直传 PDF 和原件不符，请重新提取"}
		}
		if !pdfConfirmed {
			return &onlineReviewError{http.StatusConflict, "请查阅所选直传 PDF 原件并确认版权及模型使用许可"}
		}
		if len(d.PDF) > agent.MaxDirectPDFBytes {
			return &onlineReviewError{http.StatusConflict, "直传 PDF 超过 20 MiB，请重新提取"}
		}
	}
	switch d.Kind {
	case "png", "jpeg":
		if kind, err := models.CheckSourceImage(d.OriginalBytes); err != nil || kind != d.Kind {
			return &onlineReviewError{http.StatusConflict, "图片格式或大小不符合要求：" + d.Path}
		}
	case "pdf", "docx", "txt", "md":
		if d.ParentPath != "" || !utf8.ValidString(d.Text) || strings.ContainsRune(d.Text, 0) {
			return &onlineReviewError{http.StatusConflict, "文档记录不完整，请重新提取：" + d.Path}
		}
		if !d.Truncated && len(d.Text) > onlinemod.MaxTextBytes {
			return &onlineReviewError{http.StatusRequestEntityTooLarge, "提取的文档文字超过上限：" + d.Path}
		}
	default:
		return &onlineReviewError{http.StatusConflict, "不支持的文档类型：" + d.Path}
	}
	return nil
}

type onlineLogBuf struct {
	// base 是 lines[0] 的绝对行号；行号从 0 开始、只增不减，缓冲溢出时丢最旧的行，base 随之前移。
	base  int
	lines []string
}

// onlineLogStore 按条目保存编译日志，只在内存里：日志是临时的进度信息，重启后清空。
type onlineLogStore struct {
	mu   sync.Mutex
	bufs map[uint]*onlineLogBuf
}

var onlineLogs = &onlineLogStore{bufs: map[uint]*onlineLogBuf{}}

// append 追加一行并返回它的绝对行号。
func (s *onlineLogStore) append(id uint, line string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.bufs[id]
	if b == nil {
		b = &onlineLogBuf{}
		s.bufs[id] = b
	}
	index := b.base + len(b.lines)
	b.lines = append(b.lines, line)
	if over := len(b.lines) - onlineLogMaxLines; over > 0 {
		b.lines = append([]string(nil), b.lines[over:]...)
		b.base += over
	}
	return index
}

func (s *onlineLogStore) snapshot(id uint) (int, []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.bufs[id]
	if b == nil {
		return 0, []string{}
	}
	return b.base, append([]string(nil), b.lines...)
}

func (s *onlineLogStore) drop(ids ...uint) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range ids {
		delete(s.bufs, id)
	}
}

// logOnlineCompile 给日志行加上时间前缀，写进缓冲并推送给在线的管理员页面。
func logOnlineCompile(id uint, text string) {
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > onlineLogLineRunes {
		text = string(r[:onlineLogLineRunes]) + "…"
	}
	line := "[" + time.Now().Format("15:04:05") + "] " + text
	index := onlineLogs.append(id, line)
	onlineHubInst.publishLog(id, index, line)
}

// compileProgressText 把流水线的进度事件渲染成一行日志。
func compileProgressText(stage, status, detail string) string {
	if stage == "exchange" {
		return "· LLM 交互 [" + status + "] " + detail
	}
	if detail != "" {
		return detail
	}
	return stage + " " + status
}

func compileFailureMessage(err error) string {
	if errors.Is(err, context.Canceled) || errors.Is(err, errOnlineShuttingDown) {
		return onlineCompileInterruptedMessage
	}
	return err.Error()
}

func (job onlineCompileJob) fail(err error) {
	msg := compileFailureMessage(err)
	if finishOnlineTask(job.claim, models.OnlineModuleStatusExtracted, msg) {
		logOnlineCompile(job.claim.module.ID, "❌ "+msg)
	}
}

// touchOnlineCompile 只刷新 updated_at，不改展示内容，所以也不用推送。
func touchOnlineCompile(claim onlineClaim) {
	if err := claim.current(models.DB).Update("stage", models.OnlineStageCompile).Error; err != nil {
		onlineLog.Warn("touch online module compile task failed", "id", claim.module.ID, "err", err)
	}
}

// NOTE: 必须在发布事务里回填。若任务已被接管，连同模组、快照和生成记录一并回滚。
func (job onlineCompileJob) finalize(tx *gorm.DB, scenarioID uint) error {
	res := job.claim.current(tx).Updates(map[string]any{
		"status":          models.OnlineModuleStatusExtracted,
		"error":           "",
		"stage":           "",
		"stage_note":      "",
		"task_started_at": nil,
		"scenario_id":     scenarioID,
	})
	if res.Error != nil {
		return fmt.Errorf("回填线上模组记录失败: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return errOnlineClaimLost
	}
	return nil
}

// NOTE: 只记日志、不更新阶段的事件也要核验任务归属，迟到的模型响应不能写进下一次任务的日志。
func (job onlineCompileJob) active() bool {
	var count int64
	return job.claim.current(models.DB).Count(&count).Error == nil && count == 1
}

func (job onlineCompileJob) run(ctx context.Context, prepare func(*models.Scenario)) error {
	if !job.active() {
		return errOnlineClaimLost
	}
	id := job.claim.module.ID
	logOnlineCompile(id, fmt.Sprintf("—— 开始编译《%s》（文档：%s）——", job.story.Name, job.files[0].Path))

	stopBeat := make(chan struct{})
	beatDone := make(chan struct{})
	go func() {
		defer close(beatDone)
		ticker := time.NewTicker(onlineCompileHeartbeat)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				touchOnlineCompile(job.claim)
			case <-stopBeat:
				return
			}
		}
	}()
	defer func() {
		close(stopBeat)
		<-beatDone
	}()

	progress := func(stage, status, detail string) {
		text := compileProgressText(stage, status, detail)
		if stage == "exchange" {
			if !job.active() {
				return
			}
		} else if !setOnlineStage(job.claim, models.OnlineStageCompile, text) {
			return
		}
		logOnlineCompile(id, text)
	}
	scenario, err := compileSourceScenario(ctx, job.story, job.files, prepare, job.finalize, progress)
	if err != nil {
		return err
	}
	logOnlineCompile(id, fmt.Sprintf("✅ 编译完成：《%s》，已入库", scenario.Name))
	return nil
}

// OnlineModuleCompileLog 返回条目当前缓冲里的编译日志：lines[i] 的绝对行号是 base+i。
// 实时的新行经 WebSocket 的 log 帧推送，客户端按行号合并两路数据。
func OnlineModuleCompileLog(c *gin.Context) {
	m, ok := onlineModuleFromParam(c)
	if !ok {
		return
	}
	base, lines := onlineLogs.snapshot(m.ID)
	c.JSON(http.StatusOK, gin.H{"base": base, "lines": lines})
}
