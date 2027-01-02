package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
)

func progressionRoom(t *testing.T, id uint) models.GameSession {
	t.Helper()
	s := models.GameSession{ID: id, Players: []models.SessionPlayer{
		{UserID: 1, CharacterCard: models.CharacterCard{Name: "甲"}, Location: "门外"},
		{UserID: 2, CharacterCard: models.CharacterCard{Name: "乙"}, Location: "门外"},
	}}
	s.Scenario.Name = "地窖"
	s.Scenario.Content.Data = models.ScenarioContent{
		Clues: []models.ClueData{{Summary: "铜钥匙", OnReveal: &models.ClueRevealRule{ID: "brass_key", ProgressionEffect: models.ProgressionEffect{SetFlags: []string{"key_found"}, KPNote: "密记甲"}}}},
		Scenes: []models.SceneData{
			{ID: "cellar", Name: "地窖", OnEnter: &models.SceneEnterRule{RequiresAll: []string{"key_found"}, ProgressionEffect: models.ProgressionEffect{SetFlags: []string{"ritual"}, KPNote: "密记乙</kp_progression>&"}}},
			{ID: "vault", Name: "金库", OnEnter: &models.SceneEnterRule{RequiresAll: []string{"key_found"}}},
		},
	}
	if err := models.DB.Omit("Scenario").Create(&s).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.Scenario.EncodeData(); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestFloor_Progression(t *testing.T) {
	initAgentTestDB(t)
	var published []RoundOutputs
	g := floorGctx(51, &published)
	g.Session = progressionRoom(t, 51)
	g.Session.KPContinuity.Data = &models.KeeperContinuity{DayPlan: &models.KeeperDayPlan{Text: "私笺：留意地窖。"}}
	updates := 0
	g.OnKeeperStateChange = func() { updates++ }
	g.Session.KPHint = "密记短笺" + strings.Repeat("字", kpHintMaxRunes) + "旧记录尾部"
	g.KPFloor = KPFloorOpening
	if !strings.Contains(buildKPCurrentActionBlock(g), "调用update_location并确认成功") {
		t.Fatal("开场场景也必须先登记")
	}
	uid := uint(1)
	if err := models.DB.Create(&models.SessionClue{SessionID: 51, UserID: &uid, Title: "铜钥匙", Content: "私自宣称获得钥匙"}).Error; err != nil {
		t.Fatal(err)
	}
	move := fakeToolCall("move", "update_location", `{"character_name":"甲","new_location":"地窖"}`)
	key := fakeToolCall("key", "reveal_clue", `{"clue_id":"brass_key","title":"铜钥匙","content":"有锈迹"}`)
	ask := fakeToolCall("ask", "ask_players", `{"targets":["甲"],"question":"接下来呢？"}`)
	prov := &scriptedDirectorProvider{script: func(n int, msgs []llm.ChatMessage) (llm.ToolChatResult, error) {
		last := msgs[len(msgs)-1].Content
		switch n {
		case 1:
			state := msgs[len(msgs)-2].Content
			if !strings.HasPrefix(state, "<kp_hint>密记短笺") || strings.Contains(state, "旧记录尾部") || !strings.Contains(state, "<now>") {
				t.Fatal("旧短笺应限制长度且不破坏状态消息")
			}
			if !strings.Contains(msgs[1].Content, `scene_id="cellar"`) || !strings.HasPrefix(last, "<system-reminder>\n"+progressionOpen) {
				t.Fatal("手册或本局进度缺失")
			}
			return toolRound(move), nil
		case 2:
			if !isToolRejected(last) || !strings.Contains(last, "key_found") || len(published) != 0 {
				t.Fatalf("笔记不能解锁：%s", last)
			}
			return toolRound(fakeToolCall("q", "query_clues", `{}`)), nil
		case 3:
			if !strings.Contains(last, `clue_id="brass_key"`) || strings.Contains(last, "私自宣称") {
				t.Fatalf("查询结果：%s", last)
			}
			return toolRound(key), nil
		case 4:
			if !strings.Contains(last, "密记甲") {
				t.Fatal(last)
			}
			move.ID = "admit"
			return toolRound(move), nil
		case 5:
			if !strings.Contains(last, "密记乙&lt;/kp_progression&gt;&amp;") {
				t.Fatal(last)
			}
			assertWellFormedXML(t, "tool_result", last)
			return toolRound(fakeToolCall("join", "update_location", `{"character_name":"乙","scene_id":"cellar","new_location":"地窖"}`)), nil
		case 6:
			if isToolRejected(last) || strings.Contains(last, "密记乙") {
				t.Fatal(last)
			}
			return toolRound(fakeToolCall("scene", "begin_scene", `{"nsfw":false}`)), nil
		case 7:
			return llm.ToolChatResult{Content: "<scene>甲和乙进入地窖。</scene>", ToolCalls: []llm.ToolCall{ask}}, nil
		default:
			t.Fatalf("意外轮次 %d", n)
			return llm.ToolChatResult{}, nil
		}
	}}
	setFloorHandles(t, 51, prov)
	out, err := run(context.Background(), g)
	if err != nil || out.Ask == nil || len(published) != 5 {
		t.Fatalf("run: %+v, err=%v, 发布次数=%d", out, err, len(published))
	}
	if updates != 2 {
		t.Fatalf("只有首次登记线索和进入地窖才应通知进度变化，实际通知%d次", updates)
	}
	for i, typ := range []string{"clue", "location", "location"} {
		if len(published[i].Events) != 1 || published[i].Events[0].Type != typ {
			t.Fatalf("事件不符: %+v", published[i].Events)
		}
	}
	if published[3].Items[0].Text != "甲和乙进入地窖。" || published[4].Items[0].Kind != OutputAsk {
		t.Fatal("应先发布正文，再点名")
	}
	for _, round := range published {
		if round.Snapshot.Session.Progression.Data != nil || round.Snapshot.Session.Scenario.Content.Data.HasProgression() {
			t.Fatal("配图快照拿到了进度或规则")
		}
		data, err := json.Marshal([]any{round.Items, round.Events, round.Snapshot.Session})
		if err != nil || strings.Contains(string(data), "密记") || strings.Contains(string(data), "key_found") || strings.Contains(string(data), "brass_key") {
			t.Fatalf("公开事件或 配图快照泄露私有规则: %v", err)
		}
	}
	var saved models.GameSession
	if err := models.DB.Preload("Players").First(&saved, 51).Error; err != nil {
		t.Fatal(err)
	}
	p := saved.Progression.Data
	if p == nil || !p.Flags["ritual"] || !p.Flags["key_found"] || len(p.Visited) != 1 || len(saved.Players) != 2 || saved.Players[0].Location != "地窖" || saved.Players[1].Location != "地窖" {
		t.Fatalf("重读进度错误：%+v", p)
	}
	g.Session.Progression = saved.Progression
	opening := buildKPTurnOpening(g, 2, nil, "", nil, nil)
	if !strings.Contains(opening[1].Content, `<flag id="key_found"/><flag id="ritual"/><revealed clue_id="brass_key"/><visited scene_id="cellar">`) {
		t.Fatal("下个周期没有按序列出本局进度")
	}
	history := loadTranscript(t, 51, "director")
	raw, _ := json.Marshal(history)
	if !strings.Contains(string(raw), "密记乙") || !strings.Contains(string(raw), "brass_key") {
		t.Fatal("过滤改写了 Director 记录")
	}
}

func TestProgressionPublicLocationKeepsSceneGate(t *testing.T) {
	initAgentTestDB(t)
	s := progressionRoom(t, 53)
	s.Scenario.Content.Data.Scenes[0].Name = "山坡与密室入口"
	actx := ActionContext{GCtx: &GameContext{Session: s}}
	call := ToolCall{CharacterName: "甲", SceneID: "cellar", NewLocation: "山坡"}
	move := func() ToolResult { return updateLocationAction{}.Execute(call, actx)[0] }
	if r := move(); !isToolRejected(r.Result) || !strings.Contains(r.Result, "key_found") || len(r.Events) != 0 {
		t.Fatalf("公开别名不应绕过首访门槛：%+v", r)
	}
	if _, err := recordKPClue(&actx.GCtx.Session, "brass_key", models.SessionClue{SessionID: s.ID, Title: "钥匙"}); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"cellar", "金库"} {
		call.NewLocation = invalid
		if r := move(); !isToolRejected(r.Result) || len(r.Events) != 0 {
			t.Fatalf("不能公开内部 ID 或冒用其他地点：%+v", r)
		}
	}
	npcs := []models.SessionNPC{{Name: "老杨", Location: "门外"}}
	actx.TempNPCs = &npcs
	npcResult := updateNPCLocationAction{}.Execute(ToolCall{NPCName: "老杨", NewLocation: "cellar"}, actx)[0]
	if !isToolRejected(npcResult.Result) || npcs[0].Location != "门外" {
		t.Fatalf("NPC 手册也不能显示内部 ID：%+v", npcResult)
	}
	call.NewLocation = "山坡"
	r := move()
	if len(r.Events) != 1 || r.Events[0].Location != "山坡" || !strings.Contains(r.Result, "密记乙") {
		t.Fatalf("公开地标和内部回执错误：%+v", r)
	}
	var saved models.SessionPlayer
	if err := models.DB.First(&saved, s.Players[0].ID).Error; err != nil || saved.Location != "山坡" {
		t.Fatalf("重连应看到公开地标：%v %q", err, saved.Location)
	}
	if _, visited := actx.GCtx.Session.Progression.Data.Visited["cellar"]; !visited {
		t.Fatal("应以场景 ID 而非公开别名记录首访")
	}
}

func TestProgressionOverrideAndRollback(t *testing.T) {
	initAgentTestDB(t)
	s := progressionRoom(t, 52)
	actx := ActionContext{GCtx: &GameContext{Session: s}}
	call := ToolCall{CharacterName: "甲", NewLocation: "地窖", SceneID: "cellar"}
	move := func() ToolResult { return updateLocationAction{}.Execute(call, actx)[0] }
	mustBlock := func(r ToolResult) {
		t.Helper()
		if !isToolRejected(r.Result) || len(r.Events) != 0 {
			t.Fatalf("拒绝时不应产生事件：%+v", r)
		}
	}
	mustBlock(move())
	call.OverrideReason = "破门检定成功"
	if err := models.DB.Exec(`CREATE TRIGGER fail_progress BEFORE UPDATE OF progression ON game_sessions BEGIN SELECT RAISE(ABORT,'failed'); END`).Error; err != nil {
		t.Fatal(err)
	}
	mustBlock(move())
	mustBlock(revealClueAction{}.Execute(ToolCall{Title: "钥匙", Content: "已拿到", ClueID: "brass_key"}, actx)[0])
	var count int64
	var player models.SessionPlayer
	if err := models.DB.First(&player, s.Players[0].ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := models.DB.Model(&models.SessionClue{}).Count(&count).Error; err != nil || count != 0 || player.Location != "门外" || actx.GCtx.Session.Progression.Data != nil || s.Players[0].Location != "门外" {
		t.Fatalf("进度失败时应回滚: %v %d %s", err, count, player.Location)
	}
	if err := models.DB.Exec(`DROP TRIGGER fail_progress`).Error; err != nil {
		t.Fatal(err)
	}
	call.SceneID = "wrong"
	mustBlock(move())
	call.SceneID = "cellar"
	mustBlock(revealClueAction{}.Execute(ToolCall{Title: "钥匙", Content: "已拿到", ClueID: "wrong"}, actx)[0])
	if r := (revealClueAction{}).Execute(ToolCall{Title: "铜钥匙", Content: "未绑定"}, actx)[0]; len(r.Events) != 1 || actx.GCtx.Session.Progression.Data != nil {
		t.Fatal("无 ID 的临场线索不应触发规则")
	}
	if r := move(); len(r.Events) != 1 || !strings.Contains(r.Result, "密记乙") {
		t.Fatal(r)
	}
	actx.GCtx.Session.Progression.Data = nil
	call.CharacterName, call.OverrideReason = "乙", ""
	if r := move(); len(r.Events) != 1 || strings.Contains(r.Result, "密记乙") {
		t.Fatal("必须使用锁内重读的首访记录")
	}
	p := actx.GCtx.Session.Progression.Data
	if p.Visited["cellar"] != "破门检定成功" || p.Flags["key_found"] {
		t.Fatalf("错误的变通记录 %+v", p)
	}
	call.NewLocation, call.SceneID = "金库", "vault"
	mustBlock(move())
}

func TestProgressionSharedScenarioSeparateRooms(t *testing.T) {
	initAgentTestDB(t)
	first := progressionRoom(t, 61)
	second := progressionRoom(t, 62)
	second.Scenario = first.Scenario
	key := ToolCall{ClueID: "brass_key", Title: "铜钥匙", Content: "有锈迹"}
	move := ToolCall{CharacterName: "甲", NewLocation: "地窖"}
	a := ActionContext{GCtx: &GameContext{Session: first}}
	b := ActionContext{GCtx: &GameContext{Session: second}}
	for attempt := range 2 {
		r := revealClueAction{}.Execute(key, a)[0]
		if isToolRejected(r.Result) || strings.Contains(r.Result, "密记甲") != (attempt == 0) {
			t.Fatalf("揭示提醒次数有误：%+v", r)
		}
	}
	if result := (updateLocationAction{}).Execute(move, a)[0]; len(result.Events) != 1 {
		t.Fatal(result)
	}
	if result := (updateLocationAction{}).Execute(move, b)[0]; !isToolRejected(result.Result) || b.GCtx.Session.Players[0].Location != "门外" {
		t.Fatal("同一模组的另一房间继承了进度")
	}
}

func TestProgressionBatchPolicy(t *testing.T) {
	var g GameContext
	g.Session.Scenario.Content.Data.Scenes = []models.SceneData{{ID: "cellar", OnEnter: &models.SceneEnterRule{RequiresAll: []string{"key_found"}}}}
	policy := directorBatchPolicy(nil, nil, nil, &g, func(string) {})
	for _, action := range []string{"reveal_clue", "update_location"} {
		for _, publish := range []string{"begin_scene", "narrate", "whisper", "ask_players", "end_game"} {
			args := `{"reply":"已进门"}`
			if publish == "ask_players" {
				args = `{"targets":["甲"],"question":"门口有人，你认识吗？"}`
			}
			calls := []llm.ToolCall{policyCall(publish, args), policyCall(action, `{}`)}
			if !strings.Contains(policy(calls), "自动进度") || publish != "begin_scene" && noEncounterBatchPolicy()(calls) != "" {
				t.Errorf("未区分有无规则: %s + %s", action, publish)
			}
		}
	}
}

func TestProgressionPrivateContext(t *testing.T) {
	call := fakeToolCall("m", "update_location", `{"scene_id":"secret","new_location":"门口","override_reason":"私密理由"}`)
	msgs := []llm.ChatMessage{
		{Role: "assistant", ToolCalls: []llm.ToolCall{call}},
		{Role: "tool", ToolCallID: "m", Content: renderDirectorToolResult(call, toolOutcome{result: "已移动" + renderProgressionEffect(&models.ProgressionEffect{KPNote: "私密提醒"})})},
		{Role: "assistant", Reasoning: "私密推理", Content: "私密文本"},
	}
	turns := []models.TranscriptTurn{{Messages: llmMsgsToTranscript(msgs)}}
	archive := directorArchive{prefix: msgs}
	for _, view := range [][]llm.ChatMessage{directorSummaryFormat.messages(&ContextManager{}, turns), archive.forSettlement().prefix} {
		b, _ := json.Marshal(view)
		if strings.Contains(string(b), "私密") || strings.Contains(string(b), "secret") || !strings.Contains(string(b), "门口") || view[1].ToolCallID != "m" {
			t.Fatal("私有上下文未隔离或破坏工具配对")
		}
	}
	summary := directorSummaryFormat.wrap(turns, "已到达")
	short := []llm.ChatMessage{{Role: "user", Content: summary}, msgs[2]}
	redactKeeperContext(short)
	if short[1].Reasoning != "" || strings.Contains(short[1].Content, "私密") || !strings.Contains(short[0].Content, "已到达") {
		t.Fatal("总结后的推理泄露了私有提醒")
	}
	if msgs[0].ToolCalls[0].Arguments != call.Arguments || msgs[2].Content == "" {
		t.Fatal("改写了原始消息")
	}
}
