package handlers

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/agent"
	"gorm.io/gorm"
)

func TestManualScenarioSourceFields(t *testing.T) {
	initTestDB(t)
	admin := scenarioRouter(seedUser(t, "admin", "admin", 0, 3), true)
	for _, field := range []string{`"source_backed":true`, `"source_backed":false`, `"source_backed":null`, `"files":[]`} {
		body := json.RawMessage(`{"name":"手写",` + field + `,"content":{}}`)
		scenarioHTTP(t, admin, jsonReq("POST", "/scenarios", body), 400)
		scenarioHTTP(t, admin, onlineUpload(t, "/scenarios/upload", "scenario.json", body), 400)
	}
	admin.GET("/scenarios/template", DownloadScenarioTemplate)
	template := scenarioHTTP(t, admin, jsonReq("GET", "/scenarios/template", nil), 200)
	scenarioHTTP(t, admin, onlineUpload(t, "/scenarios/upload", "scenario.json", []byte(template)), 201)
}

func TestStorySourcePublication(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "reader", "user", 0, 3)
	const original = "\n# 潮汐\r\n  私藏手稿\n\n"
	stubCompilePipeline(t, func(_ context.Context, req agent.CompileStoryRequest, _ agent.ScripterProgressFunc) (agent.ScenarioCreationOutput, error) {
		if req.StoryDocument != original {
			return agent.ScenarioCreationOutput{}, errors.New("原文变动")
		}
		return agent.ScenarioCreationOutput{
			Draft:         agent.ScenarioDraft{Name: "潮汐", Content: models.ScenarioContent{Setting: "海港", MythosCore: "私藏真相", PlaythroughOutline: "私藏路线"}},
			StoryDocument: "模型回传不作原文", RecommendedSkills: []string{"聆听"}, GenerationLog: "私藏日志",
			EndingSAN: []models.EndingSAN{{Name: "私藏奖惩", Sign: -1, Expression: "3"}}, Reward: &models.ScenarioReward{Name: "私藏奖励"},
		}, nil
	})
	ws := scenarioWSServer(t, "admin", nil)
	c, _ := scenarioWSDial(t, ws, "/scenarios/compile-story/ws", map[string]any{"story_document": original})
	if f := wsRead(t, c); f.Type != "done" {
		t.Fatalf("未发布：%s %s", f.Type, f.Data)
	}
	wsExpectClosed(t, c)
	var scenario models.Scenario
	if err := models.DB.First(&scenario).Error; err != nil || !scenario.SourceBacked {
		t.Fatalf("未按原文版保存：%v", err)
	}
	source, err := models.OpenScenarioSource(models.DB, scenario.ID)
	if err != nil {
		t.Fatal(err)
	}
	if text, err := source.Text(source.Header.PrimaryPath); err != nil || text != original || source.Header.Reward.Data.Name != "私藏奖励" || source.Header.EndingSAN.Data[0].Name != "私藏奖惩" {
		t.Fatalf("原文或规则不完整：%q %v", text, err)
	}
	path := fmt.Sprintf("/scenarios/%d", scenario.ID)
	r := scenarioRouter(uid, false)
	for _, url := range []string{"/scenarios", path, path + "/module"} {
		body := scenarioHTTP(t, r, jsonReq("GET", url, nil), 200)
		if strings.Contains(body, "私藏") || !strings.Contains(body, "海港") || !strings.Contains(body, "聆听") {
			t.Errorf("公开预览错误：%s", body)
		}
	}
	admin := scenarioRouter(uid, true)
	scenarioHTTP(t, admin, jsonReq("POST", "/admin"+path+"/revisions", json.RawMessage(`{"name":"复制","scenes":[],"clue_rules":[]}`)), 409)
	log := scenarioHTTP(t, adminRouter(), jsonReq("GET", "/admin"+path+"/generation-log", nil), 200)
	if !strings.Contains(log, "私藏手稿") || strings.Contains(log, "模型回传") {
		t.Fatalf("管理端原文错误：%s", log)
	}
	session := models.GameSession{ScenarioID: scenario.ID, CreatedBy: uid, Name: "港口", Status: models.SessionStatusEnded}
	if err := models.DB.Create(&session).Error; err != nil {
		t.Fatal(err)
	}
	card := seedCard(t, uid, "调查员")
	if err := models.DB.Create(&models.SessionPlayer{SessionID: session.ID, UserID: uid, CharacterCardID: card}).Error; err != nil {
		t.Fatal(err)
	}
	if err := models.DB.Create(&[]models.SessionClue{{SessionID: session.ID, Title: "票根", Content: "昨日的船票"}, {SessionID: session.ID, Title: "玩家推断", UserID: &uid}}).Error; err != nil {
		t.Fatal(err)
	}
	r = sessionTableRouter(uid, "reader", "user")
	room := scenarioHTTP(t, r, jsonReq("GET", fmt.Sprintf("/sessions/%d", session.ID), nil), 200)
	if strings.Contains(room, "私藏") || !strings.Contains(room, `"source_backed":true`) || !strings.Contains(room, "聆听") {
		t.Fatal("房间预览未隔离模组资料或遗漏推荐技能")
	}
	debrief := scenarioHTTP(t, r, jsonReq("GET", fmt.Sprintf("/sessions/%d/debrief", session.ID), nil), 200)
	if !strings.Contains(debrief, `"total_clues":null`) || !strings.Contains(debrief, "昨日的船票") || strings.Contains(debrief, "玩家推断") || strings.Contains(debrief, "私藏") {
		t.Fatalf("复盘未按实际发现展示：%s", debrief)
	}
	softDeleteScenario(t, scenario.ID)
	if n, err := purgeUnusedScenarios(); err != nil || n != 0 {
		t.Fatalf("不应删除仍在使用的版本：%d %v", n, err)
	}
	if _, err := models.OpenScenarioSource(models.DB, scenario.ID); err != nil {
		t.Fatal(err)
	}
}

// NOTE: 暂存区已被替换并删除，两个周期都必须从已发布的版本读取，不能借用测试进程内的文档。
func checkReviewedStoryPlay(t *testing.T, scenarioID uint, image []byte) {
	t.Helper()
	encoded := []byte(base64.StdEncoding.EncodeToString(image))
	var step atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := step.Add(1)
		data, err := io.ReadAll(r.Body)
		if err != nil || !bytes.Contains(data, []byte("Main text")) || bytes.Contains(data, []byte("未选.docx")) || bytes.Contains(data, []byte("不同正文")) {
			t.Errorf("第 %d 轮取错原件或读取了未选文件", n)
		}
		if bytes.Contains(data, encoded) != (n == 9) {
			t.Errorf("第 %d 轮的私有附件不符", n)
		}
		var calls []map[string]any
		call := func(name, args string) {
			calls = append(calls, map[string]any{
				"index": len(calls), "id": fmt.Sprintf("call_%d_%d", n, len(calls)), "type": "function",
				"function": map[string]string{"name": name, "arguments": args},
			})
		}
		const ask = `{"targets":["甲"],"question":"你说呢？"}`
		const picture = `{"path":"人物.docx.media/map.png"}`
		switch n {
		case 1:
			call("list_story_files", `{}`)
			call("grep_story", `{"pattern":"补充"}`)
		case 2:
			if !bytes.Contains(data, []byte("人物.docx.media/map.png")) || !bytes.Contains(data, []byte("1:补充")) {
				t.Error("未列出随附图片或检索到补充正文")
			}
			call("read_story_image", picture)
		case 3:
			if !bytes.Contains(data, []byte("当前主持无法查看此图")) {
				t.Error("未开启图片输入时必须说明无法查看")
			}
			call("advance_time", `{"game_time":"1924-09-03T08:00"}`)
		case 4:
			call("hint", `{"scope":"day","hint":"私笺：早班车停靠。"}`)
			call("read_story", `{"path":"人物.docx"}`)
		case 5:
			call("begin_scene", `{"nsfw":false}`)
		case 6:
			call("read_story", `{}`)
			call("ask_players", ask)
		case 7:
			if !bytes.Contains(data, []byte("整批未执行")) || !bytes.Contains(data, []byte("汽笛响了。")) {
				t.Error("正文应先独立发布，再拒绝混批查询和点名")
			}
			call("ask_players", ask)
		case 8:
			if !bytes.Contains(data, []byte("汽笛响了。")) || !bytes.Contains(data, []byte("私笺：早班车停靠。")) {
				t.Error("重新加载后丢失正文或日程")
			}
			call("read_story_image", picture)
		case 9:
			call("query_clues", `{}`)
		default:
			call("ask_players", ask)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 6 {
			fmt.Fprint(w, `data: {"id":"test","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"<scene>汽笛响了。</scene>"}}]}`+"\n\n")
		}
		payload, _ := json.Marshal(calls)
		fmt.Fprintf(w, `data: {"id":"test","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"tool_calls":%s}}]}`+"\n\n", payload)
		fmt.Fprint(w, `data: {"id":"test","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	provider := models.LLMProviderConfig{Name: "本地测试", Provider: "openai", BaseURL: server.URL, APIKey: "test"}
	if err := models.DB.Create(&provider).Error; err != nil {
		t.Fatal(err)
	}
	for _, role := range []models.AgentRole{models.AgentRoleDirector, models.AgentRoleLawyer} {
		if err := models.DB.Create(&models.AgentConfig{Role: role, ProviderConfigID: &provider.ID, ModelName: "test-model", IsActive: true}).Error; err != nil {
			t.Fatal(err)
		}
	}
	room := models.GameSession{ScenarioID: scenarioID, Status: models.SessionStatusPlaying, TurnRound: 1}
	if err := models.DB.Create(&room).Error; err != nil {
		t.Fatal(err)
	}
	var visible []string
	publish := func(ro agent.RoundOutputs) error {
		for _, item := range ro.Items {
			visible = append(visible, item.Text)
		}
		if ro.Snapshot.Session.KPContinuity.Data != nil || len(ro.Events) > 0 && ro.Events[0].Type != "time" {
			t.Error("查阅原件不应公布计划或产生结算")
		}
		return nil
	}
	defer agent.ClearAllCachedAgents()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for _, vision := range []bool{false, true} {
		if vision {
			if err := models.DB.Model(&models.AgentConfig{}).Where("role = ?", models.AgentRoleDirector).Update("supports_image_input", true).Error; err != nil {
				t.Fatal(err)
			}
		}
		agent.ClearAllCachedAgents()
		var session models.GameSession
		if err := models.DB.Preload("Scenario").First(&session, room.ID).Error; err != nil {
			t.Fatal(err)
		}
		session.Players = []models.SessionPlayer{{UserID: 1, CharacterCard: models.CharacterCard{Name: "甲"}}}
		g := agent.GameContext{Session: session, KPFloor: agent.KPFloorOpening, Publish: publish}
		if vision {
			g.KPFloor, g.UserInput = "", "我在站台等候。"
		}
		out, err := agent.Run(ctx, g)
		if err != nil || out.Stop != agent.StopNone || out.Ask == nil || out.Ask.Question != "你说呢？" {
			t.Fatalf("第 %d 轮未正常交棒：%+v，%v", step.Load(), out, err)
		}
	}
	if step.Load() != 10 || strings.Join(visible, "|") != "汽笛响了。|你说呢？|你说呢？" {
		t.Fatalf("额外请求、遗漏或重复发布：%d，%q", step.Load(), visible)
	}
	transcript, found, err := models.LoadTranscript(room.ID, "director")
	stored, _ := json.Marshal(transcript.Data)
	if err != nil || !found || bytes.Contains(stored, encoded) || bytes.Contains(stored, []byte("附件按本批")) {
		t.Fatalf("私有附件不能写入历史：%v", err)
	}
}

func TestSourcePublishingRollbackAndPurge(t *testing.T) {
	newScenarioPurgeFixture(t)
	gen := agent.ScenarioCreationOutput{Draft: agent.ScenarioDraft{Name: "档案馆"}}
	files := storyFiles("正文")
	files = append(files, models.ScenarioSourceFile{Path: `目录\图例.txt`, Kind: "txt", OriginalBytes: []byte("图例"), Text: "图例"})
	bad := append(files, models.ScenarioSourceFile{Path: "目录/图例.txt", Kind: "txt", OriginalBytes: []byte("重复"), Text: "重复"})
	if _, err := publishSourceScenario(t.Context(), gen, bad, nil, nil); err == nil {
		t.Fatal("重名文件应导致回滚")
	}
	fail := func(tx *gorm.DB, id uint) error {
		if _, err := models.OpenScenarioSource(tx, id); err != nil {
			t.Fatalf("应在同一事务内读到原件：%v", err)
		}
		return errors.New("任务已失效")
	}
	if _, err := publishSourceScenario(t.Context(), gen, files, nil, fail); err == nil {
		t.Fatal("回填失败应回滚")
	}
	for _, table := range []any{&models.ScenarioSource{}, &models.ScenarioSourceFile{}, &models.ScenarioGenerationLog{}} {
		var n int64
		if err := models.DB.Model(table).Count(&n).Error; err != nil || n != 0 {
			t.Fatalf("回滚后仍有 %T：%d %v", table, n, err)
		}
	}
	scenario, err := publishSourceScenario(t.Context(), gen, files, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := publishSourceScenario(t.Context(), gen, files, nil, nil); !errors.Is(err, errScenarioNameConflict) {
		t.Fatalf("同名版本不得覆盖：%v", err)
	}
	softDeleteScenario(t, scenario.ID)
	if n, err := purgeUnusedScenarios(); n != 1 || err != nil {
		t.Fatalf("回收数量错误：%d %v", n, err)
	}
	for _, table := range []any{&models.ScenarioSource{}, &models.ScenarioSourceFile{}, &models.ScenarioGenerationLog{}} {
		var n int64
		if err := models.DB.Model(table).Where("scenario_id = ?", scenario.ID).Count(&n).Error; err != nil || n != 0 {
			t.Fatalf("回收后仍有 %T：%d %v", table, n, err)
		}
	}
}
