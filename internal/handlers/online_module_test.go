package handlers

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/agent"
	"github.com/llmcoc/server/internal/services/onlinemod"
)

type fakeOnlineSource struct {
	list     func(q onlinemod.ListQuery) (onlinemod.ListPage, error)
	resolve  func(shareURL string) (string, string, error)
	download func(direct string) ([]byte, error)
}

func (f *fakeOnlineSource) List(_ context.Context, q onlinemod.ListQuery) (onlinemod.ListPage, error) {
	if f.list == nil {
		return onlinemod.ListPage{}, errors.New("list not stubbed")
	}
	return f.list(q)
}

func (f *fakeOnlineSource) ResolveLanzou(_ context.Context, shareURL string) (string, string, error) {
	if f.resolve == nil {
		return "", "", errors.New("resolve not stubbed")
	}
	return f.resolve(shareURL)
}

func (f *fakeOnlineSource) Download(_ context.Context, direct string, _ int64) ([]byte, error) {
	if f.download == nil {
		return nil, errors.New("download not stubbed")
	}
	return f.download(direct)
}

const onlineTestAdminID = 7

// waitOnlineTasks 等所有后台任务结束；任务结束时状态已经落库。
func waitOnlineTasks(t *testing.T) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		onlineRunner.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("后台任务没有在 10 秒内结束")
	}
}

func initOnlineTest(t *testing.T, src *fakeOnlineSource) *gin.Engine {
	t.Helper()
	initTestDB(t)
	if err := models.DB.AutoMigrate(&models.OnlineModule{}, &models.OnlineModuleDocument{}); err != nil {
		t.Fatalf("auto-migrate online module: %v", err)
	}
	// NOTE: 每个用例的库都从 id 1 开始，进程内的编译日志按 id 存放，不清掉会串到下一个用例。
	onlineLogs.mu.Lock()
	onlineLogs.bufs = map[uint]*onlineLogBuf{}
	onlineLogs.mu.Unlock()

	prevClient, prevValid := onlineClient, onlineValidShareURL
	onlineClient = src
	onlineValidShareURL = func(raw string) bool { return strings.HasPrefix(raw, "https://share.test/") }
	// NOTE: 后台任务会在请求返回后继续读这些全局变量，还原之前必须等它们结束，否则既有数据竞争，也会写到下一个用例的库里。
	t.Cleanup(func() {
		waitOnlineTasks(t)
		onlineClient, onlineValidShareURL = prevClient, prevValid
	})
	// NOTE: Cleanup 后注册先执行：这个等待在用例开头注册，所以排在所有连接关闭之后，
	// 保证服务端的读循环都退出了、订阅表是空的，下一个用例才不会收到上一个用例遗留的推送。
	t.Cleanup(func() { waitOnlineSubscribers(t, 0) })

	r := gin.New()
	g := r.Group("/admin", withAuth(onlineTestAdminID, "root", "admin"))
	g.GET("/online-modules/browse", OnlineModuleBrowse)
	g.GET("/online-modules/ws", OnlineModuleWS)
	g.GET("/online-modules", OnlineModuleList)
	g.POST("/online-modules/download", OnlineModuleDownload)
	g.GET("/online-modules/:id", OnlineModuleGet)
	g.GET("/online-modules/:id/documents/:docId", OnlineModuleDocument)
	g.GET("/online-modules/:id/documents/:docId/pdf", OnlineModulePDF)
	g.GET("/online-modules/:id/documents/:docId/original", OnlineModuleOriginal)
	g.GET("/online-modules/:id/compile-log", OnlineModuleCompileLog)
	g.POST("/online-modules/:id/archive", OnlineModuleUploadArchive)
	g.POST("/online-modules/:id/license-override", OnlineModuleLicenseOverride)
	g.POST("/online-modules/:id/compile", OnlineModuleCompile)
	g.DELETE("/online-modules", OnlineModuleClear)
	g.DELETE("/online-modules/:id", OnlineModuleDelete)
	return r
}

// onlineStory 返回一段超过候选阈值的中文正文，extra 附在末尾。
func onlineStory(extra string) string {
	return strings.Repeat("雨夜里庄园的钟声敲了十二下。", 400) + extra
}

func onlineZip(t *testing.T, name, body string) []byte {
	t.Helper()
	return onlineZipFiles(t, map[string][]byte{name: []byte(body)})
}

func onlineZipFiles(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func serveOnline(r *gin.Engine, req *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func onlineUpload(t *testing.T, path, filename string, data []byte) *http.Request {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	_, _ = fw.Write(data)
	_ = mw.Close()
	req, _ := http.NewRequest(http.MethodPost, path, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req
}

func downloadBody(keyID any, shareURL string) map[string]any {
	return map[string]any{
		"keyId":     keyID,
		"title":     "雨夜庄园",
		"article":   "某作者",
		"url":       shareURL,
		"minAmount": "2",
		"maxAmount": 4,
	}
}

func seedOnlineModule(t *testing.T, status string, mutate func(*models.OnlineModule)) models.OnlineModule {
	t.Helper()
	m := models.OnlineModule{
		Source:    models.OnlineModuleSourceCnmods,
		SourceKey: fmt.Sprintf("k%d", time.Now().UnixNano()),
		Title:     "雨夜庄园",
		Author:    "某作者",
		ShareURL:  "https://share.test/abc",
		Status:    status,
	}
	if status == models.OnlineModuleStatusExtracted {
		m.ArchiveSHA256 = strings.Repeat("a", 64)
	}
	if mutate != nil {
		mutate(&m)
	}
	if err := models.DB.Create(&m).Error; err != nil {
		t.Fatalf("seed online module: %v", err)
	}
	return m
}

func seedOnlineDoc(t *testing.T, moduleID uint, text string, hits []string) models.OnlineModuleDocument {
	t.Helper()
	if hits == nil {
		hits = []string{}
	}
	d := models.OnlineModuleDocument{
		OnlineModuleID: moduleID,
		Path:           "module.txt",
		Kind:           "txt",
		Runes:          len([]rune(text)),
		Candidate:      true,
		Text:           text,
		OriginalBytes:  []byte(text),
		LicenseHits:    models.JSONField[[]string]{Data: hits},
	}
	if err := models.DB.Create(&d).Error; err != nil {
		t.Fatalf("seed online doc: %v", err)
	}
	return d
}

func loadOnlineModule(t *testing.T, id uint) models.OnlineModule {
	t.Helper()
	var m models.OnlineModule
	if err := models.DB.First(&m, id).Error; err != nil {
		t.Fatalf("load online module: %v", err)
	}
	return m
}

func TestOnlineModuleOriginalAndPreview(t *testing.T) {
	r := initOnlineTest(t, &fakeOnlineSource{})
	m := seedOnlineModule(t, models.OnlineModuleStatusFailed, nil)
	url := fmt.Sprintf("/admin/online-modules/%d", m.ID)
	original := []byte("\ufeff原件\r\n中文")
	if w := serveOnline(r, onlineUpload(t, url+"/archive", "../文档.md", original)); w.Code != http.StatusBadRequest {
		t.Fatalf("不能先取文件名再校验路径：%d %s", w.Code, w.Body.String())
	}
	if w := serveOnline(r, onlineUpload(t, url+"/archive", "文档.md", original)); w.Code != http.StatusAccepted {
		t.Fatalf("上传失败：%d %s", w.Code, w.Body.String())
	}
	waitOnlineTasks(t)
	var detail onlineModuleDetail
	resp := serveOnline(r, jsonReq("GET", url, nil))
	if err := json.Unmarshal(resp.Body.Bytes(), &detail); err != nil || len(detail.Documents) != 1 {
		t.Fatalf("读取详情失败：%v %s", err, resp.Body.String())
	}
	doc := detail.Documents[0]
	text := "原件\n中文"
	if doc.TextBytes != len(text) || doc.Runes != 5 || doc.Preview != text || !doc.HasOriginal || doc.Truncated || doc.DirectPDF {
		t.Fatalf("预览元数据错误：%+v", doc)
	}
	docURL := fmt.Sprintf("%s/documents/%d", url, doc.ID)
	full := serveOnline(r, jsonReq("GET", docURL, nil))
	var fields map[string]any
	if err := json.Unmarshal(full.Body.Bytes(), &fields); err != nil || fields["text"] != text || fields["text_bytes"] != float64(len(text)) || fields["has_original"] != true || fields["direct_pdf"] != false || fields["truncated"] != false {
		t.Fatalf("全文元数据错误：%s", full.Body.String())
	}
	for _, key := range []string{"original_bytes", "pdf", "page_lines"} {
		if _, found := fields[key]; found {
			t.Fatalf("全文接口泄漏暂存字段：%s", key)
		}
	}
	w := serveOnline(r, jsonReq("GET", docURL+"/original", nil))
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), original) || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("原件内容或下载响应头错误：%d %v", w.Code, w.Header())
	}
	other := seedOnlineModule(t, models.OnlineModuleStatusExtracted, nil)
	if w := serveOnline(r, jsonReq("GET", fmt.Sprintf("/admin/online-modules/%d/documents/%d/original", other.ID, doc.ID), nil)); w.Code != http.StatusNotFound {
		t.Fatalf("不能下载其他条目的原件：%d", w.Code)
	}
}

func TestOnlineModuleDownload_Success(t *testing.T) {
	var gotShare, gotDirect string
	src := &fakeOnlineSource{
		resolve: func(shareURL string) (string, string, error) {
			gotShare = shareURL
			return "https://cdn.test/file/x", "module.zip", nil
		},
		download: func(direct string) ([]byte, error) {
			gotDirect = direct
			return onlineZip(t, "module.txt", onlineStory("")), nil
		},
	}
	r := initOnlineTest(t, src)

	w := serveOnline(r, jsonReq("POST", "/admin/online-modules/download", downloadBody(5051, "https://share.test/abc")))
	if w.Code != http.StatusAccepted {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	var accepted models.OnlineModule
	if err := json.Unmarshal(w.Body.Bytes(), &accepted); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if accepted.Status != models.OnlineModuleStatusDownloading || accepted.TaskStartedAt == nil {
		t.Fatalf("202 响应应是进行中的条目: status=%q started=%v", accepted.Status, accepted.TaskStartedAt)
	}
	waitOnlineTasks(t)
	m := loadOnlineModule(t, accepted.ID)
	if m.Status != models.OnlineModuleStatusExtracted || m.Error != "" {
		t.Fatalf("status = %q, error = %q", m.Status, m.Error)
	}
	if m.Stage != "" || m.StageNote != "" || m.TaskStartedAt != nil {
		t.Fatalf("任务结束后阶段字段应清空: %+v", m)
	}
	if m.SourceKey != "5051" || m.Author != "某作者" || m.ArchiveName != "module.zip" || len(m.ArchiveSHA256) != 64 {
		t.Fatalf("unexpected module: %+v", m)
	}
	if m.Meta.Data.MinAmount != 2 || m.Meta.Data.MaxAmount != 4 {
		t.Fatalf("meta = %+v", m.Meta.Data)
	}
	if gotShare != "https://share.test/abc" || gotDirect != "https://cdn.test/file/x" {
		t.Fatalf("share = %q, direct = %q", gotShare, gotDirect)
	}

	var docs []models.OnlineModuleDocument
	models.DB.Where("online_module_id = ?", m.ID).Find(&docs)
	if len(docs) != 1 || !docs[0].Candidate || docs[0].Kind != "txt" || len(docs[0].LicenseHits.Data) != 0 {
		t.Fatalf("unexpected documents: %+v", docs)
	}
}

func TestOnlineModuleDownload_RedownloadClearsOverride(t *testing.T) {
	src := &fakeOnlineSource{
		resolve:  func(string) (string, string, error) { return "https://cdn.test/f", "module.zip", nil },
		download: func(string) ([]byte, error) { return onlineZip(t, "module.txt", onlineStory("")), nil },
	}
	r := initOnlineTest(t, src)
	now := time.Now()
	uid := uint(onlineTestAdminID)
	m := seedOnlineModule(t, models.OnlineModuleStatusExtracted, func(m *models.OnlineModule) {
		m.SourceKey = "5051"
		m.LicenseOverrideBy = &uid
		m.LicenseOverrideAt = &now
	})
	seedOnlineDoc(t, m.ID, "旧正文", []string{"禁止投喂AI"})

	w := serveOnline(r, jsonReq("POST", "/admin/online-modules/download", downloadBody("5051", "https://share.test/abc")))
	if w.Code != http.StatusAccepted {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	waitOnlineTasks(t)
	got := loadOnlineModule(t, m.ID)
	if got.LicenseOverrideAt != nil || got.LicenseOverrideBy != nil {
		t.Fatalf("override should be cleared, got %+v", got)
	}
	var count int64
	models.DB.Model(&models.OnlineModuleDocument{}).Where("online_module_id = ?", m.ID).Count(&count)
	if count != 1 {
		t.Fatalf("documents = %d, want 1 (old ones replaced)", count)
	}
}

func TestOnlineModuleDownload_ChallengeLeavesNoRecord(t *testing.T) {
	src := &fakeOnlineSource{
		resolve: func(string) (string, string, error) {
			return "", "", fmt.Errorf("share page: %w", onlinemod.ErrChallenge)
		},
	}
	r := initOnlineTest(t, src)

	w := serveOnline(r, jsonReq("POST", "/admin/online-modules/download", downloadBody(5051, "https://share.test/abc")))
	if w.Code != http.StatusAccepted {
		t.Fatalf("download failure must not fail the request, got %d: %s", w.Code, w.Body.String())
	}
	waitOnlineTasks(t)
	var count int64
	models.DB.Model(&models.OnlineModule{}).Count(&count)
	if count != 0 {
		t.Fatalf("下载失败不应留下记录，实际 %d 条", count)
	}
}

func TestOnlineModuleDownload_UnsupportedArchiveLeavesNoRecord(t *testing.T) {
	src := &fakeOnlineSource{
		resolve:  func(string) (string, string, error) { return "https://cdn.test/f", "module.rar", nil },
		download: func(string) ([]byte, error) { return []byte("Rar!\x1a\x07\x00rest"), nil },
	}
	r := initOnlineTest(t, src)

	serveOnline(r, jsonReq("POST", "/admin/online-modules/download", downloadBody(5051, "https://share.test/abc")))
	waitOnlineTasks(t)
	var count int64
	models.DB.Model(&models.OnlineModule{}).Count(&count)
	if count != 0 {
		t.Fatalf("下载失败不应留下记录，实际 %d 条", count)
	}
}

// 重试失败的下载：之前遗留的 failed 记录（没有正文）同样被移除，而不是再标一次 failed。
func TestOnlineModuleDownload_RetryFailureRemovesLegacyFailedRecord(t *testing.T) {
	src := &fakeOnlineSource{
		resolve: func(string) (string, string, error) { return "", "", errors.New("boom") },
	}
	r := initOnlineTest(t, src)
	seedOnlineModule(t, models.OnlineModuleStatusFailed, func(m *models.OnlineModule) {
		m.SourceKey, m.Error = "5051", "旧的失败原因"
	})

	serveOnline(r, jsonReq("POST", "/admin/online-modules/download", downloadBody(5051, "https://share.test/abc")))
	waitOnlineTasks(t)
	var count int64
	models.DB.Model(&models.OnlineModule{}).Count(&count)
	if count != 0 {
		t.Fatalf("重试失败后遗留的 failed 记录应被移除，实际 %d 条", count)
	}
}

// 已有正文的条目重新下载失败：正文原样保留，条目回到 extracted，原因写在 error 里。
func TestOnlineModuleDownload_FailureKeepsExtractedContent(t *testing.T) {
	src := &fakeOnlineSource{
		resolve: func(string) (string, string, error) { return "", "", errors.New("boom") },
	}
	r := initOnlineTest(t, src)
	m := seedOnlineModule(t, models.OnlineModuleStatusExtracted, func(m *models.OnlineModule) { m.SourceKey = "5051" })
	seedOnlineDoc(t, m.ID, "旧正文", nil)

	serveOnline(r, jsonReq("POST", "/admin/online-modules/download", downloadBody(5051, "https://share.test/abc")))
	waitOnlineTasks(t)
	got := loadOnlineModule(t, m.ID)
	if got.Status != models.OnlineModuleStatusExtracted || !strings.Contains(got.Error, "boom") || got.Stage != "" || got.TaskStartedAt != nil {
		t.Fatalf("应恢复为 extracted 并记下失败原因: %+v", got)
	}
	var count int64
	models.DB.Model(&models.OnlineModuleDocument{}).Where("online_module_id = ?", m.ID).Count(&count)
	if count != 1 {
		t.Fatalf("已提取的正文必须保留，实际 %d 篇", count)
	}
}

func TestOnlineDownloadFailureMessage_DoesNotPointToUpload(t *testing.T) {
	for _, err := range []error{
		fmt.Errorf("x: %w", onlinemod.ErrChallenge),
		fmt.Errorf("x: %w", onlinemod.ErrUnsupportedArchive),
		context.DeadlineExceeded,
	} {
		if msg := onlineDownloadFailureMessage(err); strings.Contains(msg, "上传") {
			t.Errorf("条目失败后会被移除，没有上传入口，文案不应引导上传: %q", msg)
		}
	}
}

func TestOnlineModuleDownload_RejectsBadInput(t *testing.T) {
	r := initOnlineTest(t, &fakeOnlineSource{})
	cases := map[string]map[string]any{
		"url not allowed": downloadBody(1, "https://evil.example.com/x"),
		"missing key":     {"title": "雨夜庄园", "url": "https://share.test/abc"},
		"missing title":   {"keyId": 1, "url": "https://share.test/abc"},
	}
	for name, body := range cases {
		w := serveOnline(r, jsonReq("POST", "/admin/online-modules/download", body))
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400 (%s)", name, w.Code, w.Body.String())
		}
	}
	var count int64
	models.DB.Model(&models.OnlineModule{}).Count(&count)
	if count != 0 {
		t.Fatalf("rejected requests must not create records, got %d", count)
	}
}

func TestOnlineModuleDownload_ConcurrentReturns409(t *testing.T) {
	src := &fakeOnlineSource{}
	r := initOnlineTest(t, src)
	m := seedOnlineModule(t, models.OnlineModuleStatusDownloading, func(m *models.OnlineModule) { m.SourceKey = "5051" })

	w := serveOnline(r, jsonReq("POST", "/admin/online-modules/download", downloadBody(5051, "https://share.test/other")))
	if current := loadOnlineModule(t, m.ID); current.ShareURL != m.ShareURL {
		t.Fatal("未认领的任务不能覆盖已有分享链接")
	}
	if w.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 (%s)", w.Code, w.Body.String())
	}
}

func TestOnlineModuleDownload_StaleDownloadingCanRetry(t *testing.T) {
	src := &fakeOnlineSource{
		resolve:  func(string) (string, string, error) { return "https://cdn.test/f", "module.zip", nil },
		download: func(string) ([]byte, error) { return onlineZip(t, "module.txt", onlineStory("")), nil },
	}
	r := initOnlineTest(t, src)
	m := seedOnlineModule(t, models.OnlineModuleStatusDownloading, func(m *models.OnlineModule) { m.SourceKey = "5051" })
	old := time.Now().Add(-time.Hour)
	models.DB.Model(&models.OnlineModule{}).Where("id = ?", m.ID).UpdateColumn("updated_at", old)

	w := serveOnline(r, jsonReq("POST", "/admin/online-modules/download", downloadBody(5051, "https://share.test/abc")))
	if w.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (%s)", w.Code, w.Body.String())
	}
	waitOnlineTasks(t)
	if got := loadOnlineModule(t, m.ID); got.Status != models.OnlineModuleStatusExtracted {
		t.Fatalf("status = %q, want extracted", got.Status)
	}
}

func TestOnlineModuleUploadArchive(t *testing.T) {
	r := initOnlineTest(t, &fakeOnlineSource{})
	m := seedOnlineModule(t, models.OnlineModuleStatusFailed, func(m *models.OnlineModule) { m.Error = "被拦截" })

	data := onlineZip(t, "module.txt", onlineStory("本模组禁止投喂给AI使用。"))
	w := serveOnline(r, onlineUpload(t, fmt.Sprintf("/admin/online-modules/%d/archive", m.ID), "manual.zip", data))
	if w.Code != http.StatusAccepted {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	var accepted models.OnlineModule
	if err := json.Unmarshal(w.Body.Bytes(), &accepted); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if accepted.Status != models.OnlineModuleStatusDownloading || accepted.Stage != models.OnlineStageExtract {
		t.Fatalf("202 响应应是提取中的条目: %+v", accepted)
	}
	waitOnlineTasks(t)

	w = serveOnline(r, jsonReq("GET", fmt.Sprintf("/admin/online-modules/%d", m.ID), nil))
	var detail struct {
		Module    models.OnlineModule `json:"module"`
		Documents []struct {
			ID          uint     `json:"id"`
			Runes       int      `json:"runes"`
			Candidate   bool     `json:"candidate"`
			LicenseHits []string `json:"license_hits"`
			Preview     string   `json:"preview"`
		} `json:"documents"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if detail.Module.Status != models.OnlineModuleStatusExtracted || detail.Module.Error != "" || detail.Module.ArchiveName != "manual.zip" {
		t.Fatalf("unexpected module: %+v", detail.Module)
	}
	if len(detail.Documents) != 1 || !detail.Documents[0].Candidate {
		t.Fatalf("unexpected documents: %+v", detail.Documents)
	}
	if len(detail.Documents[0].LicenseHits) == 0 {
		t.Fatalf("expected license hits for the 投喂 AI sentence")
	}
	if n := len([]rune(detail.Documents[0].Preview)); n == 0 || n > onlinePreviewRunes {
		t.Fatalf("preview runes = %d, want 1..%d", n, onlinePreviewRunes)
	}
}

func TestOnlineModuleUploadArchive_BadFileKeepsPreviousState(t *testing.T) {
	r := initOnlineTest(t, &fakeOnlineSource{})
	m := seedOnlineModule(t, models.OnlineModuleStatusExtracted, nil)
	seedOnlineDoc(t, m.ID, "已有正文", nil)

	w := serveOnline(r, onlineUpload(t, fmt.Sprintf("/admin/online-modules/%d/archive", m.ID), "bad.rar", []byte("Rar!\x1a\x07\x00rest")))
	if w.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (%s)", w.Code, w.Body.String())
	}
	waitOnlineTasks(t)
	got := loadOnlineModule(t, m.ID)
	if got.Status != models.OnlineModuleStatusExtracted || !strings.Contains(got.Error, "rar") {
		t.Fatalf("应恢复为 extracted 并记下失败原因: status=%q error=%q", got.Status, got.Error)
	}
	if got.Stage != "" || got.TaskStartedAt != nil {
		t.Fatalf("失败后阶段字段应清空: %+v", got)
	}
	var count int64
	models.DB.Model(&models.OnlineModuleDocument{}).Where("online_module_id = ?", m.ID).Count(&count)
	if count != 1 {
		t.Fatalf("existing documents must survive a failed upload, got %d", count)
	}
}

func TestOnlineModuleUploadArchive_NoFile(t *testing.T) {
	r := initOnlineTest(t, &fakeOnlineSource{})
	m := seedOnlineModule(t, models.OnlineModuleStatusFailed, nil)

	w := serveOnline(r, jsonReq("POST", fmt.Sprintf("/admin/online-modules/%d/archive", m.ID), nil))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
	if got := loadOnlineModule(t, m.ID); got.Status != models.OnlineModuleStatusFailed {
		t.Fatalf("status = %q, want failed unchanged", got.Status)
	}
}

func TestOnlineModuleLicenseOverride(t *testing.T) {
	r := initOnlineTest(t, &fakeOnlineSource{})

	clean := seedOnlineModule(t, models.OnlineModuleStatusExtracted, nil)
	seedOnlineDoc(t, clean.ID, onlineStory(""), nil)
	w := serveOnline(r, jsonReq("POST", fmt.Sprintf("/admin/online-modules/%d/license-override", clean.ID), nil))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("no hits: status = %d, want 400", w.Code)
	}

	pending := seedOnlineModule(t, models.OnlineModuleStatusFailed, nil)
	w = serveOnline(r, jsonReq("POST", fmt.Sprintf("/admin/online-modules/%d/license-override", pending.ID), nil))
	if w.Code != http.StatusConflict {
		t.Fatalf("not extracted: status = %d, want 409", w.Code)
	}

	hit := seedOnlineModule(t, models.OnlineModuleStatusExtracted, nil)
	seedOnlineDoc(t, hit.ID, onlineStory(""), []string{"禁止投喂AI"})
	w = serveOnline(r, jsonReq("POST", fmt.Sprintf("/admin/online-modules/%d/license-override", hit.ID), nil))
	if w.Code != http.StatusOK {
		t.Fatalf("with hits: status = %d, body = %s", w.Code, w.Body.String())
	}
	got := loadOnlineModule(t, hit.ID)
	if got.LicenseOverrideAt == nil || got.LicenseOverrideBy == nil || *got.LicenseOverrideBy != onlineTestAdminID {
		t.Fatalf("override not recorded: %+v", got)
	}
}

func TestOnlineModuleCompile_Validation(t *testing.T) {
	r := initOnlineTest(t, &fakeOnlineSource{})
	compile := func(id uint, body map[string]any) *httptest.ResponseRecorder {
		return serveOnline(r, jsonReq("POST", fmt.Sprintf("/admin/online-modules/%d/compile", id), body))
	}

	failed := seedOnlineModule(t, models.OnlineModuleStatusFailed, nil)
	if w := compile(failed.ID, map[string]any{"document_id": 1}); w.Code != http.StatusConflict {
		t.Errorf("not extracted: status = %d, want 409", w.Code)
	}

	m := seedOnlineModule(t, models.OnlineModuleStatusExtracted, nil)
	if w := compile(m.ID, map[string]any{}); w.Code != http.StatusBadRequest {
		t.Errorf("missing document_id: status = %d, want 400", w.Code)
	}
	if w := compile(m.ID, reviewedDocuments(m.ID, 9999)); w.Code != http.StatusNotFound {
		t.Errorf("unknown document: status = %d, want 404", w.Code)
	}

	other := seedOnlineModule(t, models.OnlineModuleStatusExtracted, nil)
	foreign := seedOnlineDoc(t, other.ID, onlineStory(""), nil)
	if w := compile(m.ID, reviewedDocuments(m.ID, foreign.ID)); w.Code != http.StatusNotFound {
		t.Errorf("document of another module: status = %d, want 404", w.Code)
	}

	seedScenario(t, "已存在的模组")
	ok := seedOnlineDoc(t, m.ID, onlineStory(""), nil)
	body := reviewedDocuments(m.ID, ok.ID)
	body["name"] = "已存在的模组"
	if w := compile(m.ID, body); w.Code != http.StatusConflict {
		t.Errorf("duplicate name: status = %d, want 409 (%s)", w.Code, w.Body.String())
	}
}

func TestOnlineModuleCompile_LicenseGateThenOverride(t *testing.T) {
	r := initOnlineTest(t, &fakeOnlineSource{})
	m := seedOnlineModule(t, models.OnlineModuleStatusExtracted, nil)
	// 正文超过编译上限：放行后应该越过版权闸门、落在体积校验上，而不是启动后台编译。
	huge := seedOnlineDoc(t, m.ID, strings.Repeat("a", onlineCompileMaxBytes+1), []string{"禁止投喂AI"})
	path := fmt.Sprintf("/admin/online-modules/%d/compile", m.ID)

	w := serveOnline(r, jsonReq("POST", path, reviewedDocuments(m.ID, huge.ID)))
	if w.Code != http.StatusConflict {
		t.Fatalf("before override: status = %d, want 409 (%s)", w.Code, w.Body.String())
	}

	w = serveOnline(r, jsonReq("POST", fmt.Sprintf("/admin/online-modules/%d/license-override", m.ID), nil))
	if w.Code != http.StatusOK {
		t.Fatalf("override: status = %d (%s)", w.Code, w.Body.String())
	}

	w = serveOnline(r, jsonReq("POST", path, reviewedDocuments(m.ID, huge.ID)))
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("after override: status = %d, want 413 (%s)", w.Code, w.Body.String())
	}
}

func TestOnlineModuleBrowse_AttachesLocalStatus(t *testing.T) {
	var gotQuery onlinemod.ListQuery
	src := &fakeOnlineSource{
		list: func(q onlinemod.ListQuery) (onlinemod.ListPage, error) {
			gotQuery = q
			return onlinemod.ListPage{
				Items: []onlinemod.CnmodsItem{
					{KeyID: "5051", Title: "已下载", URL: "https://share.test/a"},
					{KeyID: "5052", Title: "未下载", URL: "https://share.test/b"},
				},
				Page: 2, TotalPages: 473, TotalElements: 4730,
			}, nil
		},
	}
	r := initOnlineTest(t, src)
	seedOnlineModule(t, models.OnlineModuleStatusExtracted, func(m *models.OnlineModule) { m.SourceKey = "5051" })

	w := serveOnline(r, jsonReq("GET", "/admin/online-modules/browse?page=2&title=%E9%9B%A8%E5%A4%9C", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if gotQuery.Page != 2 || gotQuery.Title != "雨夜" {
		t.Fatalf("query = %+v", gotQuery)
	}
	var resp struct {
		Items []struct {
			KeyID string `json:"keyId"`
			Local *struct {
				ID     uint   `json:"id"`
				Status string `json:"status"`
			} `json:"local"`
		} `json:"items"`
		Page          int `json:"page"`
		TotalPages    int `json:"total_pages"`
		TotalElements int `json:"total_elements"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Items) != 2 || resp.Page != 2 || resp.TotalPages != 473 || resp.TotalElements != 4730 {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if resp.Items[0].Local == nil || resp.Items[0].Local.Status != "extracted" {
		t.Fatalf("first item should carry local status: %+v", resp.Items[0])
	}
	if resp.Items[1].Local != nil {
		t.Fatalf("second item should have no local record: %+v", resp.Items[1])
	}
}

func TestOnlineModuleBrowse_UpstreamFailureIs502(t *testing.T) {
	r := initOnlineTest(t, &fakeOnlineSource{list: func(onlinemod.ListQuery) (onlinemod.ListPage, error) {
		return onlinemod.ListPage{}, errors.New("boom")
	}})
	w := serveOnline(r, jsonReq("GET", "/admin/online-modules/browse", nil))
	if w.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", w.Code)
	}
}

func TestOnlineModuleListGetDocumentDelete(t *testing.T) {
	r := initOnlineTest(t, &fakeOnlineSource{})
	m := seedOnlineModule(t, models.OnlineModuleStatusExtracted, nil)
	text := onlineStory("")
	doc := seedOnlineDoc(t, m.ID, text, nil)

	w := serveOnline(r, jsonReq("GET", "/admin/online-modules?page=1&page_size=10", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"total":1`) {
		t.Fatalf("list: status = %d, body = %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "庄园的钟声") {
		t.Fatalf("list must not include document text")
	}

	w = serveOnline(r, jsonReq("GET", fmt.Sprintf("/admin/online-modules/%d", m.ID), nil))
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), strings.Repeat("雨夜里庄园的钟声敲了十二下。", 30)) {
		t.Fatalf("detail should only carry a preview: status = %d", w.Code)
	}

	w = serveOnline(r, jsonReq("GET", fmt.Sprintf("/admin/online-modules/%d/documents/%d", m.ID, doc.ID), nil))
	var full struct {
		Text        string   `json:"text"`
		LicenseHits []string `json:"license_hits"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &full); err != nil || full.Text != text || full.LicenseHits == nil {
		t.Fatalf("full document mismatch: err = %v, hits = %v, textLen = %d", err, full.LicenseHits, len(full.Text))
	}

	w = serveOnline(r, jsonReq("GET", "/admin/online-modules/9999", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("missing module: status = %d, want 404", w.Code)
	}

	w = serveOnline(r, jsonReq("DELETE", fmt.Sprintf("/admin/online-modules/%d", m.ID), nil))
	if w.Code != http.StatusOK {
		t.Fatalf("delete: status = %d (%s)", w.Code, w.Body.String())
	}
	var left int64
	models.DB.Model(&models.OnlineModule{}).Count(&left)
	var leftDocs int64
	models.DB.Model(&models.OnlineModuleDocument{}).Count(&leftDocs)
	if left != 0 || leftDocs != 0 {
		t.Fatalf("delete left %d modules and %d documents", left, leftDocs)
	}
}

func TestOnlineModuleClear(t *testing.T) {
	r := initOnlineTest(t, &fakeOnlineSource{})
	stubCompilePipeline(t, func(_ context.Context, req agent.CompileStoryRequest, _ agent.ScripterProgressFunc) (agent.ScenarioCreationOutput, error) {
		return compileOutput(req.Name), nil
	})
	m, doc := seedCompilable(t)
	if w := startCompile(r, m.ID, doc.ID, "雨夜档案"); w.Code != http.StatusAccepted {
		t.Fatal(w.Body.String())
	}
	waitOnlineTasks(t)
	published := loadOnlineModule(t, m.ID)
	if published.ScenarioID == nil {
		t.Fatal("未能发布模组", published.Error)
	}
	ids := []uint{m.ID}
	for range onlineSubscriberQueue {
		other := seedOnlineModule(t, models.OnlineModuleStatusFailed, nil)
		ids = append(ids, other.ID)
	}
	stale := seedOnlineModule(t, models.OnlineModuleStatusDownloading, func(m *models.OnlineModule) {
		m.UpdatedAt = time.Now().Add(-2 * onlineDownloadStaleAfter)
	})
	seedOnlineDoc(t, stale.ID, "过期任务的暂存原件", nil)
	ids = append(ids, stale.ID)
	sub, _, err := onlineHubInst.subscribe()
	if err != nil {
		t.Fatal(err)
	}
	defer onlineHubInst.unsubscribe(sub)

	w := serveOnline(r, jsonReq("DELETE", "/admin/online-modules", nil))
	var result struct {
		Count int    `json:"count"`
		IDs   []uint `json:"ids"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Count != len(ids) || !slices.Equal(result.IDs, ids) {
		t.Fatalf("应跨页清空全部条目：%d %s", w.Code, w.Body.String())
	}
	if len(sub.ch) != 1 {
		t.Fatalf("批量清空应只推送一帧，实际 %d 帧", len(sub.ch))
	}
	frame := <-sub.ch
	data, err := json.Marshal(frame.Data)
	var pushed struct {
		IDs []uint `json:"ids"`
	}
	if err != nil || frame.Type != "cleared" || json.Unmarshal(data, &pushed) != nil || !slices.Equal(pushed.IDs, ids) {
		t.Fatalf("清空推送与实际删除的编号不符：%+v", frame)
	}
	for _, table := range []any{&models.OnlineModule{}, &models.OnlineModuleDocument{}} {
		var count int64
		if err := models.DB.Model(table).Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("%T 仍有 %d 条记录：%v", table, count, err)
		}
	}
	if _, lines := onlineLogs.snapshot(m.ID); len(lines) != 0 {
		t.Fatal("清空后仍有编译日志")
	}
	source, err := models.OpenScenarioSource(models.DB, *published.ScenarioID)
	if err != nil {
		t.Fatal(err)
	}
	if text, err := source.Text(doc.Path); err != nil || text != doc.Text {
		t.Fatal("清空不应改变已发布的模组原文", err)
	}
	w = serveOnline(r, jsonReq("DELETE", "/admin/online-modules", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"count":0`) || len(sub.ch) != 0 {
		t.Fatalf("重复清空不应产生额外推送：%s", w.Body.String())
	}
}

func TestOnlineModuleClearAllOrNothing(t *testing.T) {
	r := initOnlineTest(t, &fakeOnlineSource{})
	m, doc := seedCompilable(t)
	logOnlineCompile(m.ID, "应保留的日志")
	t.Cleanup(func() { onlineLogs.drop(m.ID) })
	active := seedOnlineModule(t, models.OnlineModuleStatusDownloading, func(m *models.OnlineModule) {
		m.Stage = models.OnlineStageCompile
	})
	sub, _, err := onlineHubInst.subscribe()
	if err != nil {
		t.Fatal(err)
	}
	defer onlineHubInst.unsubscribe(sub)
	checkFailure := func(status int) {
		t.Helper()
		w := serveOnline(r, jsonReq("DELETE", "/admin/online-modules", nil))
		if w.Code != status {
			t.Fatalf("清空应返回 %d，实际 %d：%s", status, w.Code, w.Body.String())
		}
		loadOnlineModule(t, m.ID)
		loadOnlineModule(t, active.ID)
		if err := models.DB.First(&models.OnlineModuleDocument{}, doc.ID).Error; err != nil {
			t.Fatal("清空失败时不能丢失暂存文档", err)
		}
		if _, lines := onlineLogs.snapshot(m.ID); len(lines) != 1 || len(sub.ch) != 0 {
			t.Fatal("清空失败时不能丢失日志或发送清空推送")
		}
	}
	checkFailure(http.StatusConflict)
	if err := models.DB.Model(&active).Update("status", models.OnlineModuleStatusExtracted).Error; err != nil {
		t.Fatal(err)
	}
	if err := models.DB.Exec(`CREATE TRIGGER reject_clear BEFORE DELETE ON online_modules BEGIN SELECT RAISE(ABORT, '模拟删除失败'); END`).Error; err != nil {
		t.Fatal(err)
	}
	checkFailure(http.StatusInternalServerError)
}

func TestOnlineModuleDelete_RefusesActiveDownload(t *testing.T) {
	r := initOnlineTest(t, &fakeOnlineSource{})
	m := seedOnlineModule(t, models.OnlineModuleStatusDownloading, nil)
	w := serveOnline(r, jsonReq("DELETE", fmt.Sprintf("/admin/online-modules/%d", m.ID), nil))
	if w.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", w.Code)
	}
}

type fakeOnlineOCR struct {
	calls []string
	text  string
	err   error
}

func (f *fakeOnlineOCR) ParsePDF(_ context.Context, name string, _ []byte) (string, error) {
	f.calls = append(f.calls, name)
	return f.text, f.err
}

func useOnlineOCR(t *testing.T, ocr onlinemod.OCR) {
	t.Helper()
	prev := onlineOCR
	onlineOCR = ocr
	t.Cleanup(func() {
		waitOnlineTasks(t)
		onlineOCR = prev
	})
}

// emptyTextPDF 是没有任何文字的合法 PDF：本地抽不出内容，相当于扫描件。
// NOTE: 头部后面垫一段 PDF 注释，让文件体积超过候选正文的 2000 字节门槛，真实的扫描件都比这大得多。
func emptyTextPDF() []byte { return onlinePDF("") }

func onlinePDF(text string) []byte {
	var b bytes.Buffer
	var offs []int
	b.WriteString("%PDF-1.4\n")
	b.WriteString("%" + strings.Repeat("x", 2500) + "\n")
	add := func(body string) {
		offs = append(offs, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", len(offs), body)
	}
	add("<< /Type /Catalog /Pages 2 0 R >>")
	add("<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	add("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>")
	stream := ""
	if text != "" {
		stream = fmt.Sprintf("BT /F1 12 Tf 72 720 Td (%s) Tj ET", text)
	}
	add(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream))
	add("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(offs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offs)+1, xref)
	return b.Bytes()
}

func TestOnlineModuleUploadArchive_OCRFillsScannedPDF(t *testing.T) {
	r := initOnlineTest(t, &fakeOnlineSource{})
	ocr := &fakeOnlineOCR{text: onlineStory("")}
	useOnlineOCR(t, ocr)
	m := seedOnlineModule(t, models.OnlineModuleStatusFailed, nil)

	w := serveOnline(r, onlineUpload(t, fmt.Sprintf("/admin/online-modules/%d/archive", m.ID), "scan.pdf", emptyTextPDF()))
	if w.Code != http.StatusAccepted {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	waitOnlineTasks(t)
	if got := loadOnlineModule(t, m.ID); got.Status != models.OnlineModuleStatusExtracted || got.Error != "" {
		t.Fatalf("status = %q error = %q", got.Status, got.Error)
	}
	var docs []models.OnlineModuleDocument
	models.DB.Where("online_module_id = ?", m.ID).Find(&docs)
	if len(docs) != 1 || !docs[0].OCR || docs[0].Garbled || !docs[0].Candidate {
		t.Fatalf("unexpected documents: %+v", docs)
	}
	if len(ocr.calls) != 1 || ocr.calls[0] != "scan.pdf" {
		t.Fatalf("OCR calls = %v", ocr.calls)
	}
}

func TestOnlineModulePDF_DirectSizeLimit(t *testing.T) {
	pdf := make([]byte, agent.MaxDirectPDFBytes+1)
	copy(pdf, "%PDF")
	doc := models.OnlineModuleDocument{Kind: "pdf", PDF: pdf}
	if err := validateOnlineFile(doc, true); err == nil || !strings.Contains(err.Error(), "20 MiB") {
		t.Fatalf("直传 PDF 即使仅供补充查阅也不能超限：%v", err)
	}
}

func TestOnlineModulePDF_SkipsOCRAndRequiresReview(t *testing.T) {
	r := initOnlineTest(t, &fakeOnlineSource{})
	ocr := &fakeOnlineOCR{text: onlineStory("")}
	useOnlineOCR(t, ocr)
	provider := models.LLMProviderConfig{Name: "PDF provider", Provider: "openai-responses", APIKey: "test-key"}
	if err := models.DB.Create(&provider).Error; err != nil {
		t.Fatal(err)
	}
	for _, role := range []models.AgentRole{models.AgentRoleArchitect, models.AgentRoleCompiler, models.AgentRoleLawyer} {
		cfg := models.AgentConfig{Role: role, ProviderConfigID: &provider.ID, ModelName: "test-model", SupportsPDFInput: true}
		if err := models.DB.Create(&cfg).Error; err != nil {
			t.Fatal(err)
		}
	}
	m := seedOnlineModule(t, models.OnlineModuleStatusFailed, nil)
	pdf := onlinePDF("Document")
	moduleURL := fmt.Sprintf("/admin/online-modules/%d", m.ID)
	if w := serveOnline(r, onlineUpload(t, moduleURL+"/archive", "scan.pdf", pdf)); w.Code != http.StatusAccepted {
		t.Fatalf("upload status = %d: %s", w.Code, w.Body.String())
	}
	waitOnlineTasks(t)
	if len(ocr.calls) != 0 {
		t.Fatalf("direct PDF must not invoke OCR: %v", ocr.calls)
	}
	detail := serveOnline(r, jsonReq("GET", moduleURL, nil))
	var result onlineModuleDetail
	if err := json.Unmarshal(detail.Body.Bytes(), &result); err != nil || len(result.Documents) != 1 || !result.Documents[0].DirectPDF {
		t.Fatalf("document detail = %s (decode err = %v)", detail.Body.String(), err)
	}
	doc := result.Documents[0]
	if !strings.Contains(doc.Preview, "Document") || doc.Runes == 0 || !doc.HasOriginal || len(doc.PDF) != 0 || len(doc.OriginalBytes) != 0 {
		t.Fatalf("详情应带本地提取的正文预览，不带原件：%+v", doc)
	}
	var stored models.OnlineModuleDocument
	if err := models.DB.First(&stored, doc.ID).Error; err != nil || len(stored.OriginalBytes) != 0 || !bytes.Equal(stored.PDF, pdf) {
		t.Fatalf("暂存直传 PDF 不应重复保存原件：%v", err)
	}
	original := serveOnline(r, jsonReq("GET", fmt.Sprintf("%s/documents/%d/original", moduleURL, doc.ID), nil))
	if original.Code != http.StatusOK || !bytes.Equal(original.Body.Bytes(), pdf) {
		t.Fatal("通用原件入口未返回直传 PDF")
	}
	docURL := fmt.Sprintf("%s/documents/%d/pdf", moduleURL, doc.ID)
	download := serveOnline(r, jsonReq("GET", docURL, nil))
	if download.Code != http.StatusOK || download.Header().Get("Content-Type") != "application/pdf" || !bytes.Equal(download.Body.Bytes(), pdf) {
		t.Fatalf("original not returned: status=%d type=%s", download.Code, download.Header().Get("Content-Type"))
	}
	other := seedOnlineModule(t, models.OnlineModuleStatusExtracted, func(m *models.OnlineModule) { m.SourceKey = "other-source" })
	otherURL := fmt.Sprintf("/admin/online-modules/%d/documents/%d/pdf", other.ID, doc.ID)
	if w := serveOnline(r, jsonReq("GET", otherURL, nil)); w.Code != http.StatusNotFound {
		t.Fatalf("unrelated module PDF status = %d, want 404", w.Code)
	}
	if w := startCompile(r, m.ID, doc.ID, ""); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "版权") {
		t.Fatalf("unreviewed PDF status = %d: %s", w.Code, w.Body.String())
	}

	requests := make(chan agent.CompileStoryRequest, 1)
	stubCompilePipeline(t, func(_ context.Context, req agent.CompileStoryRequest, _ agent.ScripterProgressFunc) (agent.ScenarioCreationOutput, error) {
		requests <- req
		return compileOutput(req.Name), nil
	})
	body := reviewedDocuments(m.ID, doc.ID)
	body["confirm_pdf_review"] = true
	w := serveOnline(r, jsonReq("POST", moduleURL+"/compile", body))
	if w.Code != http.StatusAccepted {
		t.Fatalf("reviewed PDF status = %d: %s", w.Code, w.Body.String())
	}
	waitOnlineTasks(t)
	select {
	case req := <-requests:
		if req.StoryDocument != doc.Preview || !bytes.Equal(req.PDF, pdf) || req.PDFName != "scan.pdf" {
			t.Fatalf("unexpected compile input: text=%q filename=%q", req.StoryDocument, req.PDFName)
		}
	default:
		t.Fatal("compile did not reach the pipeline")
	}
	if err := models.DB.Model(&models.AgentConfig{}).Where("role IN ?", []models.AgentRole{models.AgentRoleArchitect, models.AgentRoleCompiler}).Update("supports_pdf_input", false).Error; err != nil {
		t.Fatal(err)
	}
	primary := seedOnlineDoc(t, m.ID, "仅此正文", nil)
	additional := reviewedDocuments(m.ID, primary.ID, doc.ID)
	additional["name"] = "附带直传材料"
	if w := serveOnline(r, jsonReq("POST", moduleURL+"/compile", additional)); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "版权") {
		t.Fatalf("直传 PDF 作为附件也须审核：%d %s", w.Code, w.Body.String())
	}
	additional["confirm_pdf_review"] = true
	if w := serveOnline(r, jsonReq("POST", moduleURL+"/compile", additional)); w.Code != http.StatusAccepted {
		t.Fatalf("关闭 PDF 输入不应阻止已审核的补充材料入库：%d %s", w.Code, w.Body.String())
	}
	waitOnlineTasks(t)
	select {
	case req := <-requests:
		if req.StoryDocument != primary.Text || len(req.PDF) != 0 || req.PDFName != "" {
			t.Fatal("补充 PDF 不应作为设置请求的模型附件")
		}
	default:
		t.Fatal("未调用编译流水线")
	}
	published := loadOnlineModule(t, m.ID)
	if published.ScenarioID == nil || published.Error != "" {
		t.Fatalf("未能发布含补充 PDF 的模组：%s", published.Error)
	}
	var supplement models.ScenarioSourceFile
	if err := models.DB.Where("scenario_id = ? AND path = ?", *published.ScenarioID, doc.Path).First(&supplement).Error; err != nil || !bytes.Equal(supplement.OriginalBytes, pdf) {
		t.Fatalf("关闭 PDF 输入后仍须保留已审核的补充原件：%v", err)
	}
	body["name"] = "重试"
	w = serveOnline(r, jsonReq("POST", moduleURL+"/compile", body))
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "无法接收此 PDF") {
		t.Fatalf("unsupported PDF status = %d: %s", w.Code, w.Body.String())
	}
}

func TestOnlineModuleUploadArchive_NoOCRConfiguredSendsNothing(t *testing.T) {
	r := initOnlineTest(t, &fakeOnlineSource{})
	useOnlineOCR(t, nil)
	m := seedOnlineModule(t, models.OnlineModuleStatusFailed, nil)

	w := serveOnline(r, onlineUpload(t, fmt.Sprintf("/admin/online-modules/%d/archive", m.ID), "scan.pdf", emptyTextPDF()))
	if w.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (%s)", w.Code, w.Body.String())
	}
	waitOnlineTasks(t)
	got := loadOnlineModule(t, m.ID)
	if got.Status != models.OnlineModuleStatusExtracted || got.Error != "" {
		t.Fatalf("没有文字也应保留扫描件：%+v", got)
	}
	var doc models.OnlineModuleDocument
	if err := models.DB.Where("online_module_id = ?", m.ID).First(&doc).Error; err != nil || !bytes.Equal(doc.OriginalBytes, emptyTextPDF()) || doc.OCR || len(doc.PDF) != 0 || !strings.Contains(doc.MediaNote, "可读文字") {
		t.Fatalf("扫描件应标出无文字，且不能开启直传：%v", err)
	}
	if w := startCompile(r, m.ID, doc.ID, ""); w.Code != http.StatusConflict {
		t.Fatalf("扫描件不能当主文档：%d", w.Code)
	}
}

func TestOnlineModuleUploadArchive_OCRFailureKeepsOriginal(t *testing.T) {
	r := initOnlineTest(t, &fakeOnlineSource{})
	ocr := &fakeOnlineOCR{err: errors.New("boom")}
	useOnlineOCR(t, ocr)
	m := seedOnlineModule(t, models.OnlineModuleStatusFailed, func(m *models.OnlineModule) { m.Error = "旧错误" })

	w := serveOnline(r, onlineUpload(t, fmt.Sprintf("/admin/online-modules/%d/archive", m.ID), "scan.pdf", emptyTextPDF()))
	if w.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (%s)", w.Code, w.Body.String())
	}
	waitOnlineTasks(t)
	got := loadOnlineModule(t, m.ID)
	if got.Status != models.OnlineModuleStatusExtracted || got.Error != "" {
		t.Fatalf("未识别出正文仍应保留原件：%+v", got)
	}
	if len(ocr.calls) != 1 {
		t.Fatalf("OCR calls = %v", ocr.calls)
	}
}

func TestOnlineModuleCompile_RefusesGarbledDocument(t *testing.T) {
	r := initOnlineTest(t, &fakeOnlineSource{})
	m := seedOnlineModule(t, models.OnlineModuleStatusExtracted, nil)
	doc := seedOnlineDoc(t, m.ID, onlineStory(""), nil)
	if err := models.DB.Model(&doc).Update("garbled", true).Error; err != nil {
		t.Fatal(err)
	}

	w := serveOnline(r, jsonReq("POST", fmt.Sprintf("/admin/online-modules/%d/compile", m.ID), reviewedDocuments(m.ID, doc.ID)))
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "乱码") {
		t.Fatalf("status = %d, body = %s, want 409 mentioning 乱码", w.Code, w.Body.String())
	}
}
