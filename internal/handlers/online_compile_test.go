package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/agent"
	"github.com/llmcoc/server/internal/services/onlinemod"
)

type compileStub func(ctx context.Context, req agent.CompileStoryRequest, progress agent.ScripterProgressFunc) (agent.ScenarioCreationOutput, error)

// gate 是测试里卡住流水线的闸门。用例中途失败时也要放行，否则后台任务一直不结束，会拖垮后面所有用例。
type gate struct {
	ch   chan struct{}
	once sync.Once
}

func newGate() *gate { return &gate{ch: make(chan struct{})} }

func (g *gate) open() { g.once.Do(func() { close(g.ch) }) }

// NOTE: Cleanup 后注册先执行：必须在 stubCompilePipeline 之后调用，才能赶在它等待后台任务之前放行。
func (g *gate) openOnCleanup(t *testing.T) { t.Cleanup(g.open) }

// stubCompilePipeline 替换故事编译流水线。还原前必须等后台任务结束，它们会在请求返回后继续读这个全局变量。
func stubCompilePipeline(t *testing.T, fn compileStub) {
	t.Helper()
	prev := compileStoryPipeline
	compileStoryPipeline = fn
	t.Cleanup(func() {
		waitOnlineTasks(t)
		compileStoryPipeline = prev
	})
}

func compileOutput(name string) agent.ScenarioCreationOutput {
	return agent.ScenarioCreationOutput{
		Draft:         agent.ScenarioDraft{Name: name, Description: "简介"},
		GenerationLog: "LLM 记录",
		StoryDocument: "故事全文",
	}
}

type compileLogBody struct {
	Base  int      `json:"base"`
	Lines []string `json:"lines"`
}

func getCompileLog(t *testing.T, r http.Handler, id uint) compileLogBody {
	t.Helper()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", fmt.Sprintf("/admin/online-modules/%d/compile-log", id), nil))
	if w.Code != http.StatusOK {
		t.Fatalf("compile-log status = %d (%s)", w.Code, w.Body.String())
	}
	var out compileLogBody
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode compile-log: %v", err)
	}
	return out
}

func reviewedDocuments(moduleID, primary uint, supplements ...uint) map[string]any {
	var m models.OnlineModule
	models.DB.First(&m, moduleID)
	return map[string]any{
		"document_id": primary, "archive_sha256": m.ArchiveSHA256, "confirm_review": true,
		"supplementary_document_ids": append([]uint{}, supplements...),
		"reviewed_document_ids":      append([]uint{primary}, supplements...),
	}
}

func startCompile(r http.Handler, id, docID uint, name string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	body := reviewedDocuments(id, docID)
	if name != "" {
		body["name"] = name
	}
	r.ServeHTTP(w, jsonReq("POST", fmt.Sprintf("/admin/online-modules/%d/compile", id), body))
	return w
}

func seedCompilable(t *testing.T) (models.OnlineModule, models.OnlineModuleDocument) {
	t.Helper()
	m := seedOnlineModule(t, models.OnlineModuleStatusExtracted, nil)
	return m, seedOnlineDoc(t, m.ID, onlineStory(""), nil)
}

var compileLinePrefix = regexp.MustCompile(`^\[\d{2}:\d{2}:\d{2}\] `)

func TestOnlineModuleCompile_RunsInBackgroundAndBackfillsScenario(t *testing.T) {
	r := initOnlineTest(t, &fakeOnlineSource{})
	release := newGate()
	stubCompilePipeline(t, func(ctx context.Context, req agent.CompileStoryRequest, progress agent.ScripterProgressFunc) (agent.ScenarioCreationOutput, error) {
		progress("compile", "start", "Compiler 编译结构化数据…")
		progress("exchange", "compile", "  第一轮\n工具调用 ")
		<-release.ch
		if req.StoryDocument == "" || req.Name != "雨夜档案" {
			return agent.ScenarioCreationOutput{}, errors.New("请求不对")
		}
		return compileOutput("流水线给的名字"), nil
	})
	release.openOnCleanup(t)
	m, doc := seedCompilable(t)

	w := startCompile(r, m.ID, doc.ID, "雨夜档案")
	if w.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (%s)", w.Code, w.Body.String())
	}
	var accepted models.OnlineModule
	if err := json.Unmarshal(w.Body.Bytes(), &accepted); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if accepted.Status != models.OnlineModuleStatusDownloading || accepted.Stage != models.OnlineStageCompile || accepted.TaskStartedAt == nil {
		t.Fatalf("202 响应应是编译中的条目: %+v", accepted)
	}

	// 任务还在跑时，日志已经能读到，阶段说明跟着流水线走。
	deadline := time.Now().Add(2 * time.Second)
	var logs compileLogBody
	for time.Now().Before(deadline) {
		if logs = getCompileLog(t, r, m.ID); len(logs.Lines) >= 3 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(logs.Lines) != 3 || logs.Base != 0 {
		t.Fatalf("运行中的日志 = %+v", logs)
	}
	for _, l := range logs.Lines {
		if !compileLinePrefix.MatchString(l) {
			t.Errorf("日志行缺少时间前缀: %q", l)
		}
	}
	if !strings.Contains(logs.Lines[0], "开始编译《雨夜档案》") || !strings.Contains(logs.Lines[1], "Compiler 编译结构化数据") {
		t.Errorf("日志内容不对: %v", logs.Lines)
	}
	if !strings.Contains(logs.Lines[2], "· LLM 交互 [compile] 第一轮 工具调用") {
		t.Errorf("exchange 行应压成一行: %q", logs.Lines[2])
	}
	running := loadOnlineModule(t, m.ID)
	if running.Status != models.OnlineModuleStatusDownloading || running.Stage != models.OnlineStageCompile || running.StageNote != "Compiler 编译结构化数据…" {
		t.Fatalf("运行中的状态 = %+v", running)
	}

	release.open()
	waitOnlineTasks(t)

	done := loadOnlineModule(t, m.ID)
	if done.Status != models.OnlineModuleStatusExtracted || done.Error != "" || done.Stage != "" || done.StageNote != "" || done.TaskStartedAt != nil {
		t.Fatalf("完成后应回到 extracted 并清空阶段: %+v", done)
	}
	if done.ScenarioID == nil {
		t.Fatalf("scenario_id 没有回填: %+v", done)
	}
	var sc models.Scenario
	if err := models.DB.First(&sc, *done.ScenarioID).Error; err != nil {
		t.Fatalf("load scenario: %v", err)
	}
	if sc.Name != "雨夜档案" || sc.Author != "某作者（cnmods）" || !sc.IsActive {
		t.Fatalf("入库的模组 = %+v", sc)
	}
	var genLog models.ScenarioGenerationLog
	if err := models.DB.Where("scenario_id = ?", sc.ID).First(&genLog).Error; err != nil || genLog.StoryDocument != "" || genLog.LogText != "LLM 记录" {
		t.Fatalf("生成记录 = %+v, err = %v", genLog, err)
	}
	logs = getCompileLog(t, r, m.ID)
	if last := logs.Lines[len(logs.Lines)-1]; !strings.Contains(last, "✅ 编译完成：《雨夜档案》") {
		t.Errorf("最后一行 = %q", last)
	}
}

func TestOnlineModuleCompile_IndependentReviewedSnapshot(t *testing.T) {
	r := initOnlineTest(t, &fakeOnlineSource{})
	m := seedOnlineModule(t, models.OnlineModuleStatusFailed, nil)
	url := fmt.Sprintf("/admin/online-modules/%d", m.ID)
	var imageData bytes.Buffer
	if err := png.Encode(&imageData, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	img := imageData.Bytes()
	docx := onlineZipFiles(t, map[string][]byte{
		"word/document.xml":  []byte("<w:document><w:p><w:r><w:t>补充</w:t></w:r></w:p></w:document>"),
		"word/media/map.png": img,
	})
	pdf := onlinePDF("Main text")
	archive := onlineZipFiles(t, map[string][]byte{
		"正文.pdf": pdf, "人物.docx": docx, "未选.docx": docx, "地图.png": img,
		"许可证.md": []byte("本模组禁止投喂AI。"),
	})
	if w := serveOnline(r, onlineUpload(t, url+"/archive", "原件.zip", archive)); w.Code != http.StatusAccepted {
		t.Fatalf("上传失败：%s", w.Body.String())
	}
	waitOnlineTasks(t)
	rows, err := loadOnlineDocRows(m.ID)
	if err != nil || len(rows) != 7 {
		t.Fatalf("暂存文件数量=%d：%v", len(rows), err)
	}
	ids := make(map[string]uint)
	for _, d := range rows {
		ids[d.Path] = d.ID
		if !d.HasOriginal || d.DirectPDF {
			t.Fatalf("普通提取应保留原件且不标直传：%s", d.Path)
		}
	}
	primary, extra, child := ids["正文.pdf"], ids["人物.docx"], ids["人物.docx.media/map.png"]
	if child == 0 {
		t.Fatal("应提取内嵌图")
	}
	post := func(body any) *httptest.ResponseRecorder {
		return serveOnline(r, jsonReq("POST", url+"/compile", body))
	}
	if w := post(reviewedDocuments(m.ID, primary, child)); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "内嵌") {
		t.Fatalf("不能显式选择内嵌图片：%d %s", w.Code, w.Body.String())
	}
	if w := post(reviewedDocuments(m.ID, primary, ids["许可证.md"])); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "版权") {
		t.Fatalf("补充材料也须检查版权：%d %s", w.Code, w.Body.String())
	}
	stubCompilePipeline(t, func(_ context.Context, req agent.CompileStoryRequest, _ agent.ScripterProgressFunc) (agent.ScenarioCreationOutput, error) {
		if req.StoryDocument != "Main text" || len(req.PDF) != 0 || req.PDFName != "" {
			return agent.ScenarioCreationOutput{}, errors.New("普通 PDF 只应传正文，补充材料不进入设置请求")
		}
		return compileOutput(req.Name), nil
	})
	body := reviewedDocuments(m.ID, primary, extra, ids["地图.png"])
	body["reviewed_document_ids"] = []uint{primary, ids["地图.png"], extra}
	if w := post(body); w.Code != http.StatusAccepted {
		t.Fatalf("未受理：%d %s", w.Code, w.Body.String())
	}
	waitOnlineTasks(t)
	published := loadOnlineModule(t, m.ID)
	if published.ScenarioID == nil {
		t.Fatalf("没有发布模组：%+v", published)
	}
	if w := serveOnline(r, onlineUpload(t, url+"/archive", "替换.txt", []byte("不同正文"))); w.Code != http.StatusAccepted {
		t.Fatalf("替换失败：%s", w.Body.String())
	}
	waitOnlineTasks(t)
	if w := serveOnline(r, jsonReq("DELETE", url, nil)); w.Code != http.StatusOK {
		t.Fatalf("删除失败：%s", w.Body.String())
	}
	var header models.ScenarioSource
	if err := models.DB.First(&header, *published.ScenarioID).Error; err != nil || header.PrimaryPath != "正文.pdf" {
		t.Fatalf("应按提交指定的主文档发布：%+v %v", header, err)
	}
	var files []models.ScenarioSourceFile
	if err := models.DB.Where("scenario_id = ?", *published.ScenarioID).Find(&files).Error; err != nil || len(files) != 4 {
		t.Fatalf("快照应仅包含三个审核文件和一个内嵌图，实得 %d 个：%v", len(files), err)
	}
	want := map[string][]byte{"正文.pdf": pdf, "人物.docx": docx, "人物.docx.media/map.png": img, "地图.png": img}
	for _, file := range files {
		if !bytes.Equal(want[file.Path], file.OriginalBytes) {
			t.Fatalf("不应丢失、改写或混入未选材料：%s", file.Path)
		}
		if file.Path == "正文.pdf" && (file.Text != "Main text" || len(file.PageLines.Data) != 1 || file.PageLines.Data[0] != 1) {
			t.Fatal("快照缺少 PDF 正文或页码")
		}
		if file.Path == "人物.docx.media/map.png" && file.Origin != "人物.docx" {
			t.Fatal("快照缺少内嵌图片来源")
		}
	}
	checkReviewedStoryPlay(t, *published.ScenarioID, img)
}

func TestOnlineModuleCompile_ReviewGuardsAndStaleIDs(t *testing.T) {
	r := initOnlineTest(t, &fakeOnlineSource{})
	m, doc := seedCompilable(t)
	extra := seedOnlineDoc(t, m.ID, "附件", nil)
	if err := models.DB.Model(&extra).Update("path", "附件.txt").Error; err != nil {
		t.Fatal(err)
	}
	_, foreign := seedCompilable(t)
	url := fmt.Sprintf("/admin/online-modules/%d", m.ID)
	stubCompilePipeline(t, func(context.Context, agent.CompileStoryRequest, agent.ScripterProgressFunc) (agent.ScenarioCreationOutput, error) {
		t.Error("审核失败不能进入模型流水线")
		return agent.ScenarioCreationOutput{}, errors.New("不应执行")
	})
	for _, tc := range []struct {
		name   string
		modify func(map[string]any)
		status int
	}{
		{"没有确认", func(b map[string]any) { delete(b, "confirm_review") }, 409},
		{"摘要不匹配", func(b map[string]any) { b["archive_sha256"] = strings.Repeat("b", 64) }, 409},
		{"主文档与补充材料对调", func(b map[string]any) { b["reviewed_document_ids"] = []uint{extra.ID, doc.ID} }, 409},
		{"审核不全", func(b map[string]any) { b["reviewed_document_ids"] = []uint{doc.ID} }, 409},
		{"额外审核", func(b map[string]any) { b["reviewed_document_ids"] = []uint{doc.ID, extra.ID, foreign.ID} }, 409},
		{"重复审核", func(b map[string]any) { b["reviewed_document_ids"] = []uint{doc.ID, doc.ID} }, 409},
		{"主文档也是补充", func(b map[string]any) { b["supplementary_document_ids"] = []uint{doc.ID} }, 409},
		{"重复附件", func(b map[string]any) { b["supplementary_document_ids"] = []uint{extra.ID, extra.ID} }, 409},
		{"附件不属于本模组", func(b map[string]any) {
			b["supplementary_document_ids"] = []uint{foreign.ID}
			b["reviewed_document_ids"] = []uint{doc.ID, foreign.ID}
		}, 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := reviewedDocuments(m.ID, doc.ID, extra.ID)
			tc.modify(body)
			if w := serveOnline(r, jsonReq("POST", url+"/compile", body)); w.Code != tc.status {
				t.Fatalf("应拒绝：%d %s", w.Code, w.Body.String())
			}
		})
	}
	if err := models.DB.Model(&extra).Update("original_bytes", nil).Error; err != nil {
		t.Fatal(err)
	}
	if w := serveOnline(r, jsonReq("POST", url+"/compile", reviewedDocuments(m.ID, doc.ID, extra.ID))); w.Code != 409 || !strings.Contains(w.Body.String(), "原件") {
		t.Fatalf("旧记录缺少原件应拒绝：%d %s", w.Code, w.Body.String())
	}
	if err := models.DB.Model(&doc).Update("truncated", true).Error; err != nil {
		t.Fatal(err)
	}
	if w := startCompile(r, m.ID, doc.ID, ""); w.Code != 409 || !strings.Contains(w.Body.String(), "截断") {
		t.Fatalf("主文档已截断：%d %s", w.Code, w.Body.String())
	}
	if current := loadOnlineModule(t, m.ID); current.Status != models.OnlineModuleStatusExtracted || current.TaskStartedAt != nil || !current.UpdatedAt.Equal(m.UpdatedAt) {
		t.Fatalf("审核失败不得更改任务状态：%+v", current)
	}
	for i := 0; i < 2; i++ {
		if w := serveOnline(r, onlineUpload(t, url+"/archive", "新正文.txt", []byte("相同原件"))); w.Code != 202 {
			t.Fatalf("上传失败：%s", w.Body.String())
		}
		waitOnlineTasks(t)
		if i == 0 {
			var replacement models.OnlineModuleDocument
			if err := models.DB.Where("online_module_id = ?", m.ID).First(&replacement).Error; err != nil {
				t.Fatal(err)
			}
			doc = replacement
		}
	}
	if w := startCompile(r, m.ID, doc.ID, ""); w.Code != 404 {
		t.Fatalf("同摘要重新提取后也不能沿用旧编号：%d %s", w.Code, w.Body.String())
	}
}

func TestOnlineModuleCompile_LostClaimRollsBackPublication(t *testing.T) {
	r := initOnlineTest(t, &fakeOnlineSource{})
	m, doc := seedCompilable(t)
	started, release := make(chan struct{}), newGate()
	stubCompilePipeline(t, func(_ context.Context, _ agent.CompileStoryRequest, progress agent.ScripterProgressFunc) (agent.ScenarioCreationOutput, error) {
		close(started)
		<-release.ch
		progress("compile", "done", "过期进度")
		progress("exchange", "compile", "过期回复")
		return compileOutput("旧任务"), nil
	})
	release.openOnCleanup(t)
	if w := startCompile(r, m.ID, doc.ID, ""); w.Code != 202 {
		t.Fatalf("启动失败：%d %s", w.Code, w.Body.String())
	}
	<-started
	old := onlineClaim{module: loadOnlineModule(t, m.ID)}
	if err := models.DB.Model(&m).UpdateColumn("updated_at", time.Now().Add(-2*onlineDownloadStaleAfter)).Error; err != nil {
		t.Fatal(err)
	}
	current, err := claimOnlineModule(models.DB, m.ID, models.OnlineStageCompile, "新任务")
	if err != nil {
		t.Fatal(err)
	}
	touchOnlineCompile(old)
	release.open()
	waitOnlineTasks(t)
	got := loadOnlineModule(t, m.ID)
	if got.TaskStartedAt == nil || !got.TaskStartedAt.Equal(*current.module.TaskStartedAt) || !got.UpdatedAt.Equal(current.module.UpdatedAt) || got.StageNote != "新任务" || got.ScenarioID != nil || got.Error != "" {
		t.Fatalf("旧任务的心跳、进度或失败收尾覆盖了新任务：%+v", got)
	}
	if _, lines := onlineLogs.snapshot(m.ID); len(lines) != 1 || !strings.Contains(lines[0], "开始编译") {
		t.Fatalf("旧任务不得继续推送进度和错误：%v", lines)
	}
	for _, table := range []any{&models.Scenario{}, &models.ScenarioSource{}, &models.ScenarioSourceFile{}, &models.ScenarioGenerationLog{}} {
		var count int64
		if err := models.DB.Model(table).Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("失去发布权应回滚 %T，实得 %d 行，%v", table, count, err)
		}
	}
}

func TestOnlineModuleCompile_FailureRestoresExtractedWithError(t *testing.T) {
	r := initOnlineTest(t, &fakeOnlineSource{})
	stubCompilePipeline(t, func(context.Context, agent.CompileStoryRequest, agent.ScripterProgressFunc) (agent.ScenarioCreationOutput, error) {
		return agent.ScenarioCreationOutput{}, errors.New("模型没有返回内容")
	})
	m, doc := seedCompilable(t)
	oldScenario := uint(99)
	models.DB.Model(&models.OnlineModule{}).Where("id = ?", m.ID).Update("scenario_id", oldScenario)

	if w := startCompile(r, m.ID, doc.ID, ""); w.Code != http.StatusAccepted {
		t.Fatalf("status = %d (%s)", w.Code, w.Body.String())
	}
	waitOnlineTasks(t)

	got := loadOnlineModule(t, m.ID)
	if got.Status != models.OnlineModuleStatusExtracted || got.Stage != "" || got.TaskStartedAt != nil {
		t.Fatalf("失败后应回到 extracted: %+v", got)
	}
	if got.Error != "模组编译失败: 模型没有返回内容" {
		t.Fatalf("error = %q", got.Error)
	}
	if got.ScenarioID == nil || *got.ScenarioID != oldScenario {
		t.Fatalf("失败不应改动已有的 scenario_id: %v", got.ScenarioID)
	}
	var docs int64
	models.DB.Model(&models.OnlineModuleDocument{}).Where("online_module_id = ?", m.ID).Count(&docs)
	if docs != 1 {
		t.Fatalf("编译失败不应动文档, docs = %d", docs)
	}
	logs := getCompileLog(t, r, m.ID)
	if last := logs.Lines[len(logs.Lines)-1]; !strings.Contains(last, "❌ 模组编译失败: 模型没有返回内容") {
		t.Errorf("失败应写进日志: %v", logs.Lines)
	}
}

func TestOnlineModuleCompile_RejectsSecondRunWhileRunning(t *testing.T) {
	r := initOnlineTest(t, &fakeOnlineSource{})
	release := newGate()
	stubCompilePipeline(t, func(ctx context.Context, _ agent.CompileStoryRequest, _ agent.ScripterProgressFunc) (agent.ScenarioCreationOutput, error) {
		<-release.ch
		return compileOutput("甲"), nil
	})
	release.openOnCleanup(t)
	m, doc := seedCompilable(t)

	if w := startCompile(r, m.ID, doc.ID, "甲"); w.Code != http.StatusAccepted {
		t.Fatalf("first status = %d (%s)", w.Code, w.Body.String())
	}
	// 运行中状态是 downloading，不再满足「已提取」前置条件，同样得到 409。
	if w := startCompile(r, m.ID, doc.ID, "乙"); w.Code != http.StatusConflict {
		t.Fatalf("second status = %d, want 409 (%s)", w.Code, w.Body.String())
	}
	if w := serveOnline(r, jsonReq("DELETE", fmt.Sprintf("/admin/online-modules/%d", m.ID), nil)); w.Code != http.StatusConflict {
		t.Fatalf("编译中不能删除: status = %d", w.Code)
	}
	release.open()
	waitOnlineTasks(t)
}

func TestOnlineModuleCompile_ClaimRaceHasSingleWinner(t *testing.T) {
	initOnlineTest(t, &fakeOnlineSource{})
	m, _ := seedCompilable(t)
	first, err := claimOnlineModule(models.DB, m.ID, models.OnlineStageCompile, "")
	if err != nil || first.module.TaskStartedAt == nil {
		t.Fatalf("首次认领失败：%v", err)
	}
	if _, err := claimOnlineModule(models.DB, m.ID, models.OnlineStageCompile, ""); !errors.Is(err, errOnlineClaimLost) {
		t.Fatalf("重复认领应被拒绝：%v", err)
	}
}

func TestOnlineModuleCompile_ServiceShuttingDown(t *testing.T) {
	r := initOnlineTest(t, &fakeOnlineSource{})
	stubCompilePipeline(t, func(context.Context, agent.CompileStoryRequest, agent.ScripterProgressFunc) (agent.ScenarioCreationOutput, error) {
		t.Error("关闭中不应启动流水线")
		return agent.ScenarioCreationOutput{}, nil
	})
	m, doc := seedCompilable(t)
	prev := onlineRunner
	onlineRunner = newOnlineTaskRunner()
	onlineRunner.stop(time.Second)
	t.Cleanup(func() { onlineRunner = prev })

	if w := startCompile(r, m.ID, doc.ID, ""); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 (%s)", w.Code, w.Body.String())
	}
	got := loadOnlineModule(t, m.ID)
	if got.Status != models.OnlineModuleStatusExtracted || got.Stage != "" {
		t.Fatalf("关闭中不应把条目留在进行中: %+v", got)
	}
}

func TestOnlineModuleCompile_CancelledByShutdownIsReportedAsInterrupted(t *testing.T) {
	r := initOnlineTest(t, &fakeOnlineSource{})
	started := make(chan struct{})
	stubCompilePipeline(t, func(ctx context.Context, _ agent.CompileStoryRequest, _ agent.ScripterProgressFunc) (agent.ScenarioCreationOutput, error) {
		close(started)
		<-ctx.Done()
		return agent.ScenarioCreationOutput{}, ctx.Err()
	})
	m, doc := seedCompilable(t)
	prev := onlineRunner
	onlineRunner = newOnlineTaskRunner()
	t.Cleanup(func() { onlineRunner = prev })

	if w := startCompile(r, m.ID, doc.ID, ""); w.Code != http.StatusAccepted {
		t.Fatalf("status = %d (%s)", w.Code, w.Body.String())
	}
	<-started
	onlineRunner.stop(5 * time.Second)

	got := loadOnlineModule(t, m.ID)
	if got.Status != models.OnlineModuleStatusExtracted || got.Error != onlineCompileInterruptedMessage {
		t.Fatalf("关机取消后的状态 = %+v", got)
	}
}

func TestOnlineModuleCompile_PanicIsReportedNotCrashing(t *testing.T) {
	r := initOnlineTest(t, &fakeOnlineSource{})
	stubCompilePipeline(t, func(context.Context, agent.CompileStoryRequest, agent.ScripterProgressFunc) (agent.ScenarioCreationOutput, error) {
		panic("boom")
	})
	m, doc := seedCompilable(t)

	if w := startCompile(r, m.ID, doc.ID, ""); w.Code != http.StatusAccepted {
		t.Fatalf("status = %d (%s)", w.Code, w.Body.String())
	}
	waitOnlineTasks(t)
	got := loadOnlineModule(t, m.ID)
	if got.Status != models.OnlineModuleStatusExtracted || !strings.Contains(got.Error, "内部错误") {
		t.Fatalf("panic 应转成失败: %+v", got)
	}
}

func TestOnlineModuleCompile_PushesLogAndStageFramesOverWS(t *testing.T) {
	r := initOnlineTest(t, &fakeOnlineSource{})
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	release := newGate()
	stubCompilePipeline(t, func(ctx context.Context, _ agent.CompileStoryRequest, progress agent.ScripterProgressFunc) (agent.ScenarioCreationOutput, error) {
		progress("compile", "start", "第一步")
		<-release.ch
		return compileOutput("雨夜档案"), nil
	})
	release.openOnCleanup(t)
	m, doc := seedCompilable(t)

	c := onlineWSDial(t, srv)
	readOnlineSnapshot(t, c)
	if w := startCompile(r, m.ID, doc.ID, "雨夜档案"); w.Code != http.StatusAccepted {
		t.Fatalf("status = %d (%s)", w.Code, w.Body.String())
	}

	type logData struct {
		ID    uint   `json:"id"`
		Index int    `json:"index"`
		Line  string `json:"line"`
	}
	var lines []logData
	sawCompileModule := false
	for len(lines) < 2 {
		f := wsRead(t, c)
		switch f.Type {
		case "log":
			var d logData
			if err := json.Unmarshal(f.Data, &d); err != nil {
				t.Fatalf("decode log: %v", err)
			}
			lines = append(lines, d)
		case "module":
			var mod models.OnlineModule
			if err := json.Unmarshal(f.Data, &mod); err != nil {
				t.Fatalf("decode module: %v", err)
			}
			if mod.Stage == models.OnlineStageCompile && mod.StageNote == "第一步" {
				sawCompileModule = true
			}
		}
	}
	if lines[0].Index != 0 || lines[1].Index != 1 || lines[0].ID != m.ID || !compileLinePrefix.MatchString(lines[1].Line) || !strings.Contains(lines[1].Line, "第一步") {
		t.Fatalf("log 帧 = %+v", lines)
	}

	release.open()
	var final models.OnlineModule
	for {
		f := wsRead(t, c)
		if f.Type != "module" {
			continue
		}
		if err := json.Unmarshal(f.Data, &final); err != nil {
			t.Fatalf("decode module: %v", err)
		}
		// NOTE: 服务端先推日志帧再推阶段帧，所以阶段帧可能在上面的循环结束之后才到。
		if final.Stage == models.OnlineStageCompile && final.StageNote == "第一步" {
			sawCompileModule = true
		}
		if final.Status == models.OnlineModuleStatusExtracted {
			break
		}
	}
	if final.ScenarioID == nil || final.Stage != "" {
		t.Fatalf("最终的 module 帧 = %+v", final)
	}
	if !sawCompileModule {
		t.Error("没有收到带阶段说明的 module 帧")
	}
}

func TestOnlineModuleCompileLog_UnknownModuleAndEmpty(t *testing.T) {
	r := initOnlineTest(t, &fakeOnlineSource{})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/admin/online-modules/9999/compile-log", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("unknown module: status = %d, want 404", w.Code)
	}
	m, _ := seedCompilable(t)
	if got := getCompileLog(t, r, m.ID); got.Base != 0 || got.Lines == nil || len(got.Lines) != 0 {
		t.Fatalf("没有日志时应返回 base 0 和空数组: %+v", got)
	}
}

func TestOnlineLogStore_KeepsLatestLinesWithAbsoluteIndex(t *testing.T) {
	s := &onlineLogStore{bufs: map[uint]*onlineLogBuf{}}
	total := onlineLogMaxLines + 25
	for i := 0; i < total; i++ {
		if got := s.append(1, fmt.Sprintf("行%d", i)); got != i {
			t.Fatalf("append #%d 返回的行号 = %d", i, got)
		}
	}
	base, lines := s.snapshot(1)
	if base != 25 || len(lines) != onlineLogMaxLines {
		t.Fatalf("base = %d, len = %d", base, len(lines))
	}
	if lines[0] != "行25" || lines[len(lines)-1] != fmt.Sprintf("行%d", total-1) {
		t.Fatalf("保留的应是最新的行: %q ... %q", lines[0], lines[len(lines)-1])
	}
	// 快照是副本，改它不影响缓冲。
	lines[0] = "被改了"
	if _, again := s.snapshot(1); again[0] != "行25" {
		t.Fatal("snapshot 应返回副本")
	}
	// 另一个条目互不影响，删除后从头开始。
	if got := s.append(2, "x"); got != 0 {
		t.Fatalf("另一个条目的行号 = %d", got)
	}
	s.drop(1)
	if base, lines := s.snapshot(1); base != 0 || len(lines) != 0 {
		t.Fatalf("drop 后应为空: %d %v", base, lines)
	}
}

func TestLogOnlineCompile_CollapsesWhitespaceAndTruncates(t *testing.T) {
	initOnlineTest(t, &fakeOnlineSource{})
	const id = 4242
	t.Cleanup(func() { onlineLogs.drop(id) })

	logOnlineCompile(id, "a \n\t b")
	logOnlineCompile(id, strings.Repeat("长", onlineLogLineRunes+50))
	_, lines := onlineLogs.snapshot(id)
	if len(lines) != 2 || !strings.HasSuffix(lines[0], "] a b") {
		t.Fatalf("空白应压成单个空格: %q", lines)
	}
	body := compileLinePrefix.ReplaceAllString(lines[1], "")
	if n := len([]rune(body)); n != onlineLogLineRunes+1 || !strings.HasSuffix(body, "…") {
		t.Fatalf("超长行应截断并加省略号, runes = %d", n)
	}
}

func TestOnlineModuleDelete_DropsCompileLog(t *testing.T) {
	r := initOnlineTest(t, &fakeOnlineSource{})
	m, _ := seedCompilable(t)
	logOnlineCompile(m.ID, "残留")
	t.Cleanup(func() { onlineLogs.drop(m.ID) })

	if w := serveOnline(r, jsonReq("DELETE", fmt.Sprintf("/admin/online-modules/%d", m.ID), nil)); w.Code != http.StatusOK {
		t.Fatalf("delete status = %d (%s)", w.Code, w.Body.String())
	}
	if base, lines := onlineLogs.snapshot(m.ID); base != 0 || len(lines) != 0 {
		t.Fatalf("删除条目后日志应清掉: %d %v", base, lines)
	}
}

func TestFailOrphanOnlineTasks_CompileAlwaysRestoresExtracted(t *testing.T) {
	initOnlineTest(t, &fakeOnlineSource{})
	started := time.Now()
	// 编译任务即使一份文档都查不到，也不能标成 failed：它从来没动过文档。
	m := seedOnlineModule(t, models.OnlineModuleStatusDownloading, func(m *models.OnlineModule) {
		m.Stage, m.StageNote, m.TaskStartedAt = models.OnlineStageCompile, "编译中", &started
	})

	FailOrphanOnlineTasks()

	got := loadOnlineModule(t, m.ID)
	if got.Status != models.OnlineModuleStatusExtracted || got.Error != onlineCompileInterruptedMessage || got.Stage != "" || got.TaskStartedAt != nil {
		t.Fatalf("编译任务的孤儿应恢复为 extracted: %+v", got)
	}
}

func TestOnlineCompileHeartbeatRefreshesUpdatedAt(t *testing.T) {
	initOnlineTest(t, &fakeOnlineSource{})
	m := seedOnlineModule(t, models.OnlineModuleStatusDownloading, func(m *models.OnlineModule) { m.Stage = models.OnlineStageCompile })
	old := time.Now().Add(-onlineDownloadStaleAfter - time.Minute)
	models.DB.Model(&models.OnlineModule{}).Where("id = ?", m.ID).UpdateColumn("updated_at", old)

	touchOnlineCompile(onlineClaim{module: m})

	got := loadOnlineModule(t, m.ID)
	if !got.UpdatedAt.After(old.Add(time.Minute)) || got.Stage != models.OnlineStageCompile {
		t.Fatalf("心跳应刷新 updated_at 且不改阶段: %+v", got)
	}
	if _, err := claimOnlineModule(models.DB, m.ID, models.OnlineStageCompile, ""); !errors.Is(err, errOnlineClaimLost) {
		t.Fatalf("心跳之后不应被当成僵死任务抢走: %v", err)
	}
}

func TestOnlineBrowse_LocalRefCarriesStage(t *testing.T) {
	src := &fakeOnlineSource{}
	src.list = func(onlinemod.ListQuery) (onlinemod.ListPage, error) {
		return onlinemod.ListPage{Items: []onlinemod.CnmodsItem{{KeyID: "7001", Title: "编译中的"}}}, nil
	}
	r := initOnlineTest(t, src)
	seedOnlineModule(t, models.OnlineModuleStatusDownloading, func(m *models.OnlineModule) {
		m.SourceKey, m.Stage = "7001", models.OnlineStageCompile
	})

	w := serveOnline(r, jsonReq("GET", "/admin/online-modules/browse", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d (%s)", w.Code, w.Body.String())
	}
	var resp struct {
		Items []struct {
			Local *struct {
				Status string `json:"status"`
				Stage  string `json:"stage"`
			} `json:"local"`
		} `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Items) != 1 || resp.Items[0].Local == nil || resp.Items[0].Local.Stage != models.OnlineStageCompile {
		t.Fatalf("浏览结果的 local 应带 stage: %+v", resp)
	}
}
