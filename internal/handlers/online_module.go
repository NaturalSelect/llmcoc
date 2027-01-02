// NOTE: 线上模组：管理员从 cnmods 下载模组压缩包，服务端提取正文并做版权声明筛查后存档，
// 确认后再交给故事编译流水线。下载只经受限的 onlinemod 客户端（主机白名单、体积上限）。
package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/llmcoc/server/internal/logging"
	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/agent"
	"github.com/llmcoc/server/internal/services/onlinemod"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var onlineLog = logging.For("online_module")

// onlineSource 是 handlers 用到的抓取能力，测试里替换成假实现，避免联网。
type onlineSource interface {
	List(ctx context.Context, q onlinemod.ListQuery) (onlinemod.ListPage, error)
	ResolveLanzou(ctx context.Context, shareURL string) (direct, filename string, err error)
	Download(ctx context.Context, direct string, maxBytes int64) ([]byte, error)
}

var (
	onlineClient        onlineSource = onlinemod.NewClient()
	onlineValidShareURL              = onlinemod.ValidShareURL
)

// onlineOCR 是 PDF 本地抽取为空或乱码时的兜底识别服务。
// NOTE: nil 表示未配置，不会把任何 PDF 发到外部；赋值时必须是真正的 nil 接口，不要包一个 nil 指针。
var onlineOCR onlinemod.OCR

// ConfigureOnlineOCR 设置线上模组 PDF 的 OCR 后备；传 nil 关闭。启动时调用一次。
func ConfigureOnlineOCR(ocr onlinemod.OCR) { onlineOCR = ocr }

const (
	onlineArchiveMaxBytes = 50 << 20
	onlineCompileMaxBytes = 512 * 1024
	onlineDownloadTimeout = 4 * time.Minute
	// NOTE: OCR 的总预算：MinerU 单个 PDF 最多等 8 分钟，这里只保证一个压缩包不会无限占着下载状态。
	// 预算耗尽后剩下的 PDF 不再识别，按乱码标记，其余内容照常入库。
	onlineOCRTimeout  = 12 * time.Minute
	onlineListTimeout = 20 * time.Second
	// NOTE: 必须大于下载超时加 OCR 预算，否则识别还在跑时状态就被别的请求抢走。
	onlineDownloadStaleAfter = 20 * time.Minute
	onlinePreviewRunes       = 300
	onlineTitleMaxRunes      = 100
)

// flexString 接受来源站忽略类型的字段：字符串、数字、null 都收成字符串。
type flexString string

func (f *flexString) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "null" {
		*f = ""
		return nil
	}
	if strings.HasPrefix(s, `"`) {
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		*f = flexString(strings.TrimSpace(v))
		return nil
	}
	*f = flexString(s)
	return nil
}

// flexInt 接受数字、数字字符串和 null，无法解析的按 0 处理。
type flexInt int

func (f *flexInt) UnmarshalJSON(b []byte) error {
	s := strings.Trim(strings.TrimSpace(string(b)), `"`)
	n, err := strconv.ParseFloat(s, 64)
	if err != nil {
		*f = 0
		return nil
	}
	*f = flexInt(n)
	return nil
}

type onlineDownloadReq struct {
	KeyID           flexString `json:"keyId"`
	Title           string     `json:"title"`
	Article         string     `json:"article"`
	URL             string     `json:"url"`
	ModuleAge       string     `json:"moduleAge"`
	Structure       string     `json:"structure"`
	MinAmount       flexInt    `json:"minAmount"`
	MaxAmount       flexInt    `json:"maxAmount"`
	MinDuration     flexInt    `json:"minDuration"`
	MaxDuration     flexInt    `json:"maxDuration"`
	ModuleVersion   string     `json:"moduleVersion"`
	OccurrencePlace string     `json:"occurrencePlace"`
	Opinion         string     `json:"opinion"`
}

func (r onlineDownloadReq) meta() models.OnlineModuleMeta {
	return models.OnlineModuleMeta{
		ModuleAge:   r.ModuleAge,
		Structure:   r.Structure,
		MinAmount:   int(r.MinAmount),
		MaxAmount:   int(r.MaxAmount),
		MinDuration: int(r.MinDuration),
		MaxDuration: int(r.MaxDuration),
		Version:     r.ModuleVersion,
		Place:       r.OccurrencePlace,
		Opinion:     r.Opinion,
	}
}

type onlineLocalRef struct {
	ID         uint   `json:"id"`
	Status     string `json:"status"`
	Stage      string `json:"stage"`
	ScenarioID *uint  `json:"scenario_id"`
}

type onlineBrowseItem struct {
	onlinemod.CnmodsItem
	Local *onlineLocalRef `json:"local"`
}

type onlineBrowseResponse struct {
	Items         []onlineBrowseItem `json:"items"`
	Page          int                `json:"page"`
	TotalPages    int                `json:"total_pages"`
	TotalElements int                `json:"total_elements"`
}

// onlineDocRow 带上正文前缀预览，列表和详情不读整篇正文。
type onlineDocRow struct {
	models.OnlineModuleDocument
	Preview     string `gorm:"column:preview" json:"preview"`
	DirectPDF   bool   `json:"direct_pdf"`
	HasOriginal bool   `json:"has_original"`
	TextBytes   int    `json:"text_bytes"`
}

type onlineModuleDetail struct {
	Module    models.OnlineModule `json:"module"`
	Documents []onlineDocRow      `json:"documents"`
}

type onlineDocFull struct {
	onlineDocRow
	Text string `json:"text"`
}

type onlineCompileReq struct {
	DocumentID               uint   `json:"document_id" binding:"required"`
	SupplementaryDocumentIDs []uint `json:"supplementary_document_ids"`
	ReviewedDocumentIDs      []uint `json:"reviewed_document_ids"`
	ArchiveSHA256            string `json:"archive_sha256"`
	ConfirmReview            bool   `json:"confirm_review"`
	Name                     string `json:"name"`
	ConfirmPDFReview         bool   `json:"confirm_pdf_review"`
}

func onlineModuleFromParam(c *gin.Context) (models.OnlineModule, bool) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "线上模组ID无效"})
		return models.OnlineModule{}, false
	}
	var m models.OnlineModule
	if err := models.DB.First(&m, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "线上模组不存在"})
		} else {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "查询线上模组失败"})
		}
		return models.OnlineModule{}, false
	}
	return m, true
}

// NOTE: 详情和预览共用同一份元数据，不能为了判断原件是否存在就读取整个二进制列。
func onlineDocColumns(db *gorm.DB) string {
	textLength := "octet_length(text)"
	if db.Dialector.Name() == "sqlite" {
		textLength = "length(cast(text AS blob))"
	}
	return `id, online_module_id, path, kind, runes, candidate, ocr, garbled, truncated, parent_path, page, media_note, license_hits, created_at,
		coalesce(length(pdf), 0) > 0 AS direct_pdf, (coalesce(length(original_bytes), 0) > 0 OR coalesce(length(pdf), 0) > 0) AS has_original, ` + textLength + ` AS text_bytes`
}

func loadOnlineDocRows(moduleID uint) ([]onlineDocRow, error) {
	rows := make([]onlineDocRow, 0)
	err := models.DB.Model(&models.OnlineModuleDocument{}).
		Select(onlineDocColumns(models.DB)+", substr(text, 1, ?) AS preview", onlinePreviewRunes).
		Where("online_module_id = ?", moduleID).
		Order("runes DESC, id ASC").
		Find(&rows).Error
	for i := range rows {
		if rows[i].LicenseHits.Data == nil {
			rows[i].LicenseHits.Data = []string{}
		}
	}
	return rows, err
}

func respondOnlineDetail(c *gin.Context, m models.OnlineModule) {
	c.Header("Cache-Control", "no-store")
	rows, err := loadOnlineDocRows(m.ID)
	if err != nil {
		onlineLog.Error("load online module documents failed", "id", m.ID, "err", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询文档失败"})
		return
	}
	c.JSON(http.StatusOK, onlineModuleDetail{Module: m, Documents: rows})
}

// OnlineModuleBrowse 代理 cnmods 列表，并附上每条在本地的状态。
func OnlineModuleBrowse(c *gin.Context) {
	page, ok := parsePositiveIntQuery(c, "page", 1)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "page must be a positive integer"})
		return
	}
	title := strings.TrimSpace(c.Query("title"))
	if len([]rune(title)) > onlineTitleMaxRunes {
		c.JSON(http.StatusBadRequest, gin.H{"error": "搜索词过长"})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), onlineListTimeout)
	defer cancel()
	list, err := onlineClient.List(ctx, onlinemod.ListQuery{Page: page, Title: title})
	if err != nil {
		onlineLog.Warn("browse cnmods failed", "err", err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "访问 cnmods 失败: " + err.Error()})
		return
	}

	keys := make([]string, 0, len(list.Items))
	for _, it := range list.Items {
		keys = append(keys, it.KeyID)
	}
	local := map[string]onlineLocalRef{}
	if len(keys) > 0 {
		var rows []models.OnlineModule
		if err := models.DB.Select("id, source_key, status, stage, scenario_id").
			Where("source = ? AND source_key IN ?", models.OnlineModuleSourceCnmods, keys).
			Find(&rows).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "查询本地状态失败"})
			return
		}
		for _, r := range rows {
			local[r.SourceKey] = onlineLocalRef{ID: r.ID, Status: r.Status, Stage: r.Stage, ScenarioID: r.ScenarioID}
		}
	}

	items := make([]onlineBrowseItem, 0, len(list.Items))
	for _, it := range list.Items {
		entry := onlineBrowseItem{CnmodsItem: it}
		if ref, found := local[it.KeyID]; found {
			ref := ref
			entry.Local = &ref
		}
		items = append(items, entry)
	}
	c.JSON(http.StatusOK, onlineBrowseResponse{
		Items:         items,
		Page:          list.Page,
		TotalPages:    list.TotalPages,
		TotalElements: list.TotalElements,
	})
}

// OnlineModuleList 返回本地已记录的线上模组，不含正文。
func OnlineModuleList(c *gin.Context) {
	page, pageSize, ok := parseAdminPagination(c)
	if !ok {
		return
	}
	var total int64
	if err := models.DB.Model(&models.OnlineModule{}).Count(&total).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询线上模组总数失败"})
		return
	}
	items := make([]models.OnlineModule, 0)
	if err := models.DB.Order("updated_at DESC, id DESC").
		Limit(pageSize).Offset((page - 1) * pageSize).
		Find(&items).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询线上模组列表失败"})
		return
	}
	c.JSON(http.StatusOK, newPaginatedResponse(items, page, pageSize, total))
}

// OnlineModuleGet 返回条目详情和文档列表（每篇只带预览）。
func OnlineModuleGet(c *gin.Context) {
	m, ok := onlineModuleFromParam(c)
	if !ok {
		return
	}
	respondOnlineDetail(c, m)
}

// OnlineModuleDocument 返回单篇文档全文。
func OnlineModuleDocument(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	m, ok := onlineModuleFromParam(c)
	if !ok {
		return
	}
	query := onlineDocumentQuery(c, m.ID)
	if query == nil {
		return
	}
	var doc onlineDocRow
	if err := query.Model(&models.OnlineModuleDocument{}).Select(onlineDocColumns(query) + ", text").First(&doc).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "文档不存在"})
		return
	}
	if doc.LicenseHits.Data == nil {
		doc.LicenseHits.Data = []string{}
	}
	c.JSON(http.StatusOK, onlineDocFull{onlineDocRow: doc, Text: doc.Text})
}

func onlineDocumentQuery(c *gin.Context, moduleID uint) *gorm.DB {
	docID, err := strconv.ParseUint(c.Param("docId"), 10, 64)
	if err != nil || docID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "文档ID无效"})
		return nil
	}
	return models.DB.Where("id = ? AND online_module_id = ?", docID, moduleID)
}

func OnlineModulePDF(c *gin.Context) {
	serveOnlineOriginal(c, true)
}

func OnlineModuleOriginal(c *gin.Context) {
	serveOnlineOriginal(c, false)
}

func serveOnlineOriginal(c *gin.Context, directOnly bool) {
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	m, ok := onlineModuleFromParam(c)
	if !ok {
		return
	}
	query := onlineDocumentQuery(c, m.ID)
	if query == nil {
		return
	}
	var doc models.OnlineModuleDocument
	if err := query.Select("path", "kind", "pdf", "original_bytes").First(&doc).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "文档不存在"})
		return
	}
	data := doc.Original()
	if len(data) == 0 || directOnly && len(doc.PDF) == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "原件不存在，请重新提取"})
		return
	}
	contentType := "application/octet-stream"
	switch doc.Kind {
	case "pdf":
		contentType = "application/pdf"
	case "png", "jpeg":
		contentType = "image/" + doc.Kind
	case "docx":
		contentType = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	case "txt":
		contentType = "text/plain"
	case "md":
		contentType = "text/markdown"
	}
	c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(doc.Path)}))
	c.Data(http.StatusOK, contentType, data)
}

var errOnlineClaimLost = errors.New("任务已被接管或原件已更新，请刷新后重新确认")

// NOTE: PostgreSQL 会截断时间精度，必须以数据库实际保存的开始时间标识任务，不能用写入前的 time.Now()。
type onlineClaim struct {
	module models.OnlineModule
}

func (claim onlineClaim) current(db *gorm.DB) *gorm.DB {
	m := claim.module
	q := db.Model(&models.OnlineModule{}).Where("id = ? AND status = ?", m.ID, models.OnlineModuleStatusDownloading).
		Where(map[string]any{"task_started_at": m.TaskStartedAt}).
		Where("coalesce(archive_sha256, '') = ?", m.ArchiveSHA256)
	if m.Stage == models.OnlineStageCompile {
		return q.Where("stage = ?", models.OnlineStageCompile)
	}
	return q.Where("coalesce(stage, '') <> ?", models.OnlineStageCompile)
}

func claimOnlineModule(db *gorm.DB, id uint, stage, note string) (onlineClaim, error) {
	cutoff := time.Now().Add(-onlineDownloadStaleAfter)
	var claim onlineClaim
	res := db.Model(&claim.module).Clauses(clause.Returning{}).
		Where("id = ? AND (status <> ? OR updated_at < ?)", id, models.OnlineModuleStatusDownloading, cutoff).
		Updates(map[string]any{
			"status":          models.OnlineModuleStatusDownloading,
			"error":           "",
			"stage":           stage,
			"stage_note":      note,
			"task_started_at": time.Now(),
		})
	if res.Error != nil {
		return onlineClaim{}, res.Error
	}
	if res.RowsAffected != 1 || claim.module.TaskStartedAt == nil {
		return onlineClaim{}, errOnlineClaimLost
	}
	return claim, nil
}

// onlineDownloadFailureMessage 是自动下载失败的提示：失败的条目会被移除，没有手动上传的入口，所以文案只指向重新下载。
func onlineDownloadFailureMessage(err error) string {
	switch {
	case errors.Is(err, onlinemod.ErrChallenge):
		return "下载被蓝奏云拦截，请稍后重新下载"
	case errors.Is(err, onlinemod.ErrUnsupportedArchive):
		return "压缩包是 rar / 7z，暂不支持提取"
	case errors.Is(err, context.DeadlineExceeded):
		return "下载超时，请稍后重新下载"
	}
	return onlineFailureMessage(err)
}

func onlineFailureMessage(err error) string {
	switch {
	case errors.Is(err, onlinemod.ErrChallenge):
		return "下载被蓝奏云拦截，请打开分享页手动下载后上传"
	case errors.Is(err, onlinemod.ErrUnsupportedArchive):
		return "不支持 rar / 7z 压缩包，请解压后重新打包成 zip 再上传"
	case errors.Is(err, onlinemod.ErrNoDocument):
		return "压缩包里没有可提取的文档（支持 docx、pdf、txt、md、png、jpeg）"
	case errors.Is(err, context.DeadlineExceeded):
		return "下载超时，请稍后重试或手动下载后上传"
	case errors.Is(err, context.Canceled), errors.Is(err, errOnlineShuttingDown):
		return onlineInterruptedMessage
	default:
		return "下载或提取失败: " + err.Error()
	}
}

// NOTE: 原件和版权筛查结果一起替换，变更后必须重新放行。直传 PDF 不参加 OCR。
func ingestOnlineArchive(ctx context.Context, claim onlineClaim, name string, data []byte) error {
	id := claim.module.ID
	ctx, cancel := context.WithTimeout(ctx, onlineOCRTimeout)
	defer cancel()
	var ocr onlinemod.OCR
	if onlineOCR != nil {
		ocr = stageOCR{inner: onlineOCR, claim: claim}
	}
	docs, err := onlinemod.ExtractDocuments(ctx, data, name, onlinemod.ExtractOptions{
		OCR: ocr, MaxDirectPDFSize: agent.CompileStoryPDFLimit(),
	})
	if err != nil {
		return err
	}
	rows := make([]models.OnlineModuleDocument, 0, len(docs))
	for _, d := range docs {
		hits := onlinemod.ScanLicense(d.Text)
		if hits == nil {
			hits = []string{}
		}
		if len(d.PDF) > 0 {
			d.OriginalBytes = nil
		}
		rows = append(rows, models.OnlineModuleDocument{
			OnlineModuleID: id,
			Path:           d.Path,
			Kind:           d.Kind,
			Runes:          d.Runes,
			Candidate:      d.Candidate,
			OCR:            d.OCR,
			Garbled:        d.Garbled,
			Text:           d.Text,
			OriginalBytes:  d.OriginalBytes,
			PDF:            d.PDF,
			Truncated:      d.Truncated,
			ParentPath:     d.ParentPath,
			Page:           d.Page,
			PageLines:      models.JSONField[[]int]{Data: d.PageLines},
			MediaNote:      d.MediaNote,
			LicenseHits:    models.JSONField[[]string]{Data: hits},
		})
	}
	sum := sha256.Sum256(data)
	return models.DB.Transaction(func(tx *gorm.DB) error {
		// NOTE: 先锁定并校验任务归属，再替换子表。任何一步失败，旧文件和原审核状态一起保留。
		res := claim.current(tx).Updates(map[string]any{
			"status":              models.OnlineModuleStatusExtracted,
			"error":               "",
			"stage":               "",
			"stage_note":          "",
			"task_started_at":     nil,
			"archive_name":        name,
			"archive_size":        len(data),
			"archive_sha256":      hex.EncodeToString(sum[:]),
			"license_override_by": nil,
			"license_override_at": nil,
		})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return errOnlineClaimLost
		}
		if err := tx.Where("online_module_id = ?", id).Delete(&models.OnlineModuleDocument{}).Error; err != nil {
			return err
		}
		return tx.CreateInBatches(rows, 8).Error
	})
}

// NOTE: 认领失败时连同来源信息一起回滚，否则并发下载即使被拒绝也能覆盖正在处理的标题和链接。
func claimOnlineDownload(req onlineDownloadReq) (onlineClaim, error) {
	m := models.OnlineModule{
		Source:    models.OnlineModuleSourceCnmods,
		SourceKey: string(req.KeyID),
		Title:     req.Title,
		Author:    strings.TrimSpace(req.Article),
		ShareURL:  req.URL,
		Meta:      models.JSONField[models.OnlineModuleMeta]{Data: req.meta()},
		Status:    models.OnlineModuleStatusPending,
	}
	var claim onlineClaim
	err := models.DB.Transaction(func(tx *gorm.DB) error {
		onConflict := clause.OnConflict{
			Columns:   []clause.Column{{Name: "source"}, {Name: "source_key"}},
			DoUpdates: clause.AssignmentColumns([]string{"title", "author", "share_url", "meta"}),
		}
		if err := tx.Clauses(onConflict, clause.Returning{Columns: []clause.Column{{Name: "id"}}}).Create(&m).Error; err != nil {
			return err
		}
		var err error
		claim, err = claimOnlineModule(tx, m.ID, models.OnlineStageResolve, "")
		return err
	})
	return claim, err
}

// OnlineModuleDownload 抢占下载状态后立即返回 202，「解析分享页 → 下载 → 提取 → 版权筛查 → 存档」在后台完成。
// 进度和结果经 WebSocket 推送；下载或提取失败不是请求错误，也不留失败记录（见 rollbackOnlineDownload），直接重新下载即可。
func OnlineModuleDownload(c *gin.Context) {
	var req onlineDownloadReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	req.Title = strings.TrimSpace(req.Title)
	if req.KeyID == "" || req.Title == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少条目 id 或标题"})
		return
	}
	if !onlineValidShareURL(req.URL) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "分享链接不在允许的下载站范围内"})
		return
	}

	claim, err := claimOnlineDownload(req)
	if errors.Is(err, errOnlineClaimLost) {
		c.JSON(http.StatusConflict, gin.H{"error": "该模组正在处理中"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "更新下载状态失败"})
		return
	}

	id := claim.module.ID
	err = onlineRunner.startWithFailure(id,
		func(err error) { rollbackOnlineDownload(claim, onlineDownloadFailureMessage(err)) },
		func(ctx context.Context) error { return runOnlineDownload(ctx, claim) })
	if err != nil {
		rollbackOnlineDownload(claim, onlineFailureMessage(err))
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "服务正在关闭，请稍后重试"})
		return
	}
	respondOnlineAccepted(c, id)
}

// respondOnlineAccepted 返回 202 和条目的最新状态，并把「任务开始」推给其他管理员页面。
func respondOnlineAccepted(c *gin.Context, id uint) {
	publishOnlineModuleID(id)
	var fresh models.OnlineModule
	err := models.DB.First(&fresh, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// NOTE: 下载失败得很快时，条目在这里读库之前就已被回滚移除；原因已经经 download_failed 帧推送，这里只确认任务受理过。
		c.JSON(http.StatusAccepted, gin.H{"id": id})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取线上模组记录失败"})
		return
	}
	c.JSON(http.StatusAccepted, fresh)
}

func runOnlineDownload(ctx context.Context, claim onlineClaim) error {
	dctx, cancel := context.WithTimeout(ctx, onlineDownloadTimeout)
	defer cancel()
	direct, filename, err := onlineClient.ResolveLanzou(dctx, claim.module.ShareURL)
	if err != nil {
		return err
	}
	if !setOnlineStage(claim, models.OnlineStageDownload, "") {
		return errOnlineClaimLost
	}
	data, err := onlineClient.Download(dctx, direct, onlineArchiveMaxBytes)
	if err != nil {
		return err
	}
	if strings.TrimSpace(filename) == "" {
		filename = "download.zip"
	}
	if !setOnlineStage(claim, models.OnlineStageExtract, "") {
		return errOnlineClaimLost
	}
	return ingestOnlineArchive(ctx, claim, filename, data)
}

// OnlineModuleUploadArchive 是自动下载失败后的兜底：管理员手动下载压缩包后上传，走同一套提取流程。
// 校验通过后立即返回 202，提取在后台进行，结果经 WebSocket 推送。
func OnlineModuleUploadArchive(c *gin.Context) {
	m, ok := onlineModuleFromParam(c)
	if !ok {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, onlineArchiveMaxBytes+(1<<20))
	fh, err := c.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请上传压缩包或文档(字段名 file)，大小不超过 50MB"})
		return
	}
	// NOTE: multipart 已对 fh.Filename 取过主机文件名，路径校验必须使用原始字段。
	_, params, err := mime.ParseMediaType(fh.Header.Get("Content-Disposition"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "上传文件名无效"})
		return
	}
	name, err := models.NormalizeSourcePath(params["filename"])
	if err != nil || len([]rune(name)) > 300 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "上传文件名须为不超过 300 字的包内相对路径"})
		return
	}
	if fh.Size > onlineArchiveMaxBytes {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "文件超过 50MB"})
		return
	}
	f, err := fh.Open()
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "打开上传文件失败"})
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, onlineArchiveMaxBytes+1))
	if err != nil || int64(len(data)) > onlineArchiveMaxBytes {
		c.JSON(http.StatusBadRequest, gin.H{"error": "读取上传文件失败或文件超过 50MB"})
		return
	}

	claim, err := claimOnlineModule(models.DB, m.ID, models.OnlineStageExtract, "")
	if errors.Is(err, errOnlineClaimLost) {
		c.JSON(http.StatusConflict, gin.H{"error": "该模组正在处理中"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "更新下载状态失败"})
		return
	}

	// NOTE: 失败时恢复认领前的状态，之前已提取的内容不受影响；失败原因写在 error 里。
	restore := m.Status
	if claim.module.ArchiveSHA256 != "" {
		restore = models.OnlineModuleStatusExtracted
	} else if restore == models.OnlineModuleStatusDownloading {
		restore = models.OnlineModuleStatusFailed
	}
	id := m.ID
	if err := onlineRunner.start(claim, restore, func(ctx context.Context) error {
		return ingestOnlineArchive(ctx, claim, name, data)
	}); err != nil {
		finishOnlineTask(claim, restore, onlineFailureMessage(err))
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "服务正在关闭，请稍后重试"})
		return
	}
	respondOnlineAccepted(c, id)
}

// OnlineModuleLicenseOverride 记录管理员放行了版权筛查命中的内容。只有确实存在命中时才可放行。
func OnlineModuleLicenseOverride(c *gin.Context) {
	m, ok := onlineModuleFromParam(c)
	if !ok {
		return
	}
	if m.Status != models.OnlineModuleStatusExtracted {
		c.JSON(http.StatusConflict, gin.H{"error": "尚未提取正文"})
		return
	}
	rows, err := loadOnlineDocRows(m.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询文档失败"})
		return
	}
	hit := false
	for _, r := range rows {
		if len(r.LicenseHits.Data) > 0 {
			hit = true
			break
		}
	}
	if !hit {
		c.JSON(http.StatusBadRequest, gin.H{"error": "没有需要放行的版权筛查命中"})
		return
	}

	now := time.Now()
	uid := c.GetUint("user_id")
	res := models.DB.Model(&models.OnlineModule{}).
		Where("id = ? AND status = ? AND archive_sha256 = ? AND updated_at = ?", m.ID, m.Status, m.ArchiveSHA256, m.UpdatedAt).
		Updates(map[string]any{"license_override_by": uid, "license_override_at": now})
	if res.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "记录放行失败"})
		return
	}
	if res.RowsAffected == 0 {
		c.JSON(http.StatusConflict, gin.H{"error": "线上模组已更新，请重新审阅"})
		return
	}
	onlineLog.Info("online module license override", "id", m.ID, "title", m.Title, "user_id", uid)
	publishOnlineModuleID(m.ID)

	var fresh models.OnlineModule
	if err := models.DB.First(&fresh, m.ID).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取线上模组记录失败"})
		return
	}
	c.JSON(http.StatusOK, fresh)
}

// NOTE: 在同一个事务中认领任务并复制已审核的文件，后台编译不回读可替换的暂存文档。
func OnlineModuleCompile(c *gin.Context) {
	m, ok := onlineModuleFromParam(c)
	if !ok {
		return
	}
	var req onlineCompileReq
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 32<<10)
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请选择一份主文档并提交有效的审核信息"})
		return
	}
	if m.Status != models.OnlineModuleStatusExtracted {
		c.JSON(http.StatusConflict, gin.H{"error": "尚未提取正文"})
		return
	}
	if err := req.validateReview(m); err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = strings.TrimSpace(m.Title)
	}
	if err := validateScenarioName(name); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	var dup int64
	if err := models.DB.Model(&models.Scenario{}).Where("name = ?", name).Count(&dup).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询模组失败"})
		return
	}
	if dup > 0 {
		c.JSON(http.StatusConflict, gin.H{"error": fmt.Sprintf("已存在同名模组「%s」，请换一个名称", name)})
		return
	}

	job, err := claimOnlineCompile(m.ID, name, req)
	if err != nil {
		var invalid *onlineReviewError
		switch {
		case errors.Is(err, errOnlineClaimLost):
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		case errors.As(err, &invalid):
			c.JSON(invalid.status, gin.H{"error": invalid.Error()})
		default:
			onlineLog.Error("认领线上模组编译任务失败", "id", m.ID, "err", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "读取文档或更新编译状态失败"})
		}
		return
	}
	onlineLog.Info("线上模组原件审核已确认", "id", m.ID, "user_id", c.GetUint("user_id"), "document_id", req.DocumentID, "reviewed", req.ReviewedDocumentIDs, "pdf_review", req.ConfirmPDFReview)
	author := strings.TrimSpace(job.claim.module.Author)
	if author == "" {
		author = "cnmods"
	} else {
		author += "（cnmods）"
	}
	prepare := func(s *models.Scenario) {
		s.Name = name
		s.Author = author
	}
	if err := onlineRunner.startWithFailure(m.ID, job.fail, func(ctx context.Context) error {
		return job.run(ctx, prepare)
	}); err != nil {
		job.fail(err)
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "服务正在关闭，请稍后重试"})
		return
	}
	respondOnlineAccepted(c, m.ID)
}

// NOTE: 只删除已锁定的条目和暂存文档，不碰并发新建的下载或已发布的模组原件。
func deleteLockedOnlineModules(tx *gorm.DB, modules []models.OnlineModule) ([]uint, error) {
	ids := make([]uint, 0, len(modules))
	cutoff := time.Now().Add(-onlineDownloadStaleAfter)
	for _, m := range modules {
		if m.Status == models.OnlineModuleStatusDownloading && m.UpdatedAt.After(cutoff) {
			return nil, errOnlineClaimLost
		}
		ids = append(ids, m.ID)
	}
	for batch := range slices.Chunk(ids, 500) {
		if err := tx.Where("online_module_id IN ?", batch).Delete(&models.OnlineModuleDocument{}).Error; err != nil {
			return nil, err
		}
		if err := tx.Where("id IN ?", batch).Delete(&models.OnlineModule{}).Error; err != nil {
			return nil, err
		}
	}
	return ids, nil
}

func OnlineModuleClear(c *gin.Context) {
	var ids []uint
	err := models.DB.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		var modules []models.OnlineModule
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id, status, updated_at").Order("id").Find(&modules).Error; err != nil {
			return err
		}
		var err error
		ids, err = deleteLockedOnlineModules(tx, modules)
		return err
	})
	if errors.Is(err, errOnlineClaimLost) {
		c.JSON(http.StatusConflict, gin.H{"error": "有线上模组正在下载、提取或编译，本次未清空，请在任务结束后重试"})
		return
	}
	if err != nil {
		onlineLog.Error("清空线上模组失败", "err", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "清空线上模组失败"})
		return
	}
	if len(ids) > 0 {
		onlineLogs.drop(ids...)
		onlineHubInst.publishCleared(ids)
	}
	c.JSON(http.StatusOK, gin.H{"count": len(ids), "ids": ids})
}

// OnlineModuleDelete 删除条目和提取出的文档，不影响已编译入库的模组。
func OnlineModuleDelete(c *gin.Context) {
	m, ok := onlineModuleFromParam(c)
	if !ok {
		return
	}
	err := models.DB.Transaction(func(tx *gorm.DB) error {
		var current models.OnlineModule
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, m.ID).Error; err != nil {
			return err
		}
		_, err := deleteLockedOnlineModules(tx, []models.OnlineModule{current})
		return err
	})
	if errors.Is(err, errOnlineClaimLost) {
		c.JSON(http.StatusConflict, gin.H{"error": "该模组正在处理中，暂时不能删除"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "删除线上模组失败"})
		return
	}
	onlineLogs.drop(m.ID)
	onlineHubInst.publishDeleted(m.ID)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
