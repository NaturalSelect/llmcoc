package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
)

func TestFloor_DayPlanBeforePlayAndAfterMidnight(t *testing.T) {
	const sid = 337
	initAgentTestDB(t)
	var published []RoundOutputs
	g := floorGctx(sid, &published)
	g.Session.KPContinuity.Data = &models.KeeperContinuity{Plan: "过几天或许能接到回电"}
	if err := models.DB.Omit("Players").Create(&g.Session).Error; err != nil {
		t.Fatal(err)
	}
	g.KPFloor, g.UserInput = KPFloorOpening, ""
	updates := 0
	g.OnKeeperStateChange = func() { updates++ }
	p := &sceneProvider{}
	p.toolResponses = []llm.ToolChatResult{
		toolRound(fakeToolCall("early", "begin_scene", `{"nsfw":false}`), fakeToolCall("leak", "hint", `{"hint":"不应保存"}`)),
		toolRound(fakeToolCall("empty", "hint", `{"scope":"day","hint":"  "}`)),
		toolRound(fakeToolCall("skip", "ask_players", `{"targets":["甲"],"question":"不应发出"}`)),
		toolRound(fakeToolCall("cards", "query_character", `{}`), fakeToolCall("plan", "hint", `{"scope":"day","hint":"私笺：傍晚站长下班，白天留给闲逛。"}`)),
		toolRound(fakeToolCall("late", "advance_time", `{"game_time":"1924-09-03T23:45"}`)),
		toolRound(fakeToolCall("mixed", "advance_time", `{"game_time":"1924-09-04 00:30:00"}`), sceneAsk()),
		toolRound(fakeToolCall("night", "advance_time", `{"game_time":"1924-09-04T00:00"}`)),
		toolRound(fakeToolCall("early-roll", "roll_dice", `{"dice":{"character":"甲","what":"聆听","dice_expr":"1D100"}}`)),
		toolRound(fakeToolCall("next", "hint", `{"scope":"day","hint":"私笺：早班车到站，或遇报童。"}`)),
		toolRound(fakeToolCall("scene", "begin_scene", `{"nsfw":false}`)),
		sceneRound("站台的钟敲了十二下。", fakeToolCall("pass", "ask_players", `{"targets":["甲"],"question":""}`)),
	}
	setFloorHandles(t, sid, p)
	out, err := run(t.Context(), g)
	if err != nil || out.Ask == nil || out.Ask.Question != "" || p.streams != 1 || len(published) != 4 || updates != 2 {
		t.Fatalf("只应换两次日程、拨钟两次、开场和交棒各一次：%+v，错误=%v，通知=%d，发布=%d", out, err, updates, len(published))
	}
	if !strings.Contains(p.recordedMessages[0][4].Content, `scope="day"`) {
		t.Fatal("开场应明确提示先记当日日程")
	}
	for i, want := range []string{"1924-09-03T23:45", "1924-09-04T00:00"} {
		if events := published[i].Events; len(events) != 1 || events[0].Time != want {
			t.Fatalf("跨日混批不能部分拨钟：%+v", events)
		}
	}
	for _, round := range published {
		data, err := json.Marshal(round.Items)
		if err != nil || round.Snapshot.Session.KPContinuity.Data != nil || strings.Contains(string(data), "私笺") {
			t.Fatal("玩家消息或配图快照泄露日程")
		}
	}
	last := p.recordedMessages[len(p.recordedMessages)-1]
	for _, m := range last {
		switch m.ToolCallID {
		case "early", "empty", "skip", "mixed", "early-roll":
			if !isToolRejected(m.Content) {
				t.Errorf("不应执行 %s：%s", m.ToolCallID, m.Content)
			}
		case "night":
			if !strings.Contains(m.Content, `scope="day"`) {
				t.Error("同一周期跨日后，时间回执应立即提醒换日程")
			}
		}
	}
	var room models.GameSession
	if err := models.DB.First(&room, sid).Error; err != nil {
		t.Fatal(err)
	}
	state := renderKeeperHint(room)
	if room.KPHint != "" || !strings.Contains(state, "早班车") || !strings.Contains(state, "1924-09-04") || strings.Contains(state, "站长下班") || !strings.Contains(state, "接到回电") {
		t.Fatalf("换日只替换当日安排，保留跨场计划：%s", state)
	}
}

func TestKeeperDayPlanFollowsSavedClock(t *testing.T) {
	initAgentTestDB(t)
	g := GameContext{Session: models.GameSession{ID: 339}}
	if err := models.DB.Create(&g.Session).Error; err != nil {
		t.Fatal(err)
	}
	policy := directorBatchPolicy(nil, nil, nil, &g, func(string) {})
	start := policyCall("advance_time", `{"game_time":"1924-09-03T08:00"}`)
	if policy([]llm.ToolCall{start, sceneAsk()}) == "" || policy([]llm.ToolCall{start}) != "" {
		t.Fatal("未设定开局时间应允许先拨钟，不能同时发言")
	}
	actx := ActionContext{GCtx: &g}
	first := advanceTimeAction{}.Execute(ToolCall{GameTime: "1924-09-03T08:00"}, actx)[0]
	if !strings.Contains(first.Result, `scope="day"`) || policy([]llm.ToolCall{sceneAsk()}) == "" {
		t.Fatal("时间设定后也必须先记日程")
	}
	hintAction{}.Execute(ToolCall{HintScope: "day", Hint: "午后留白。"}, actx)
	if policy([]llm.ToolCall{start, sceneAsk()}) != "" {
		t.Fatal("同日推进应保留原有批次规则")
	}
	g.Session.ID++
	failed := advanceTimeAction{}.Execute(ToolCall{GameTime: "1924-09-04T08:00"}, actx)[0]
	if !isToolRejected(failed.Result) || len(failed.Events) != 0 || g.Session.GameTime != "1924-09-03T08:00" || policy([]llm.ToolCall{sceneAsk()}) != "" {
		t.Fatal("跨日写入失败不能宣布新时间或让原日程失效")
	}
}

func TestKeeperDayPlanRevision(t *testing.T) {
	const sid = 338
	initAgentTestDB(t)
	g := GameContext{Session: models.GameSession{ID: sid, GameTime: "1924-09-03T11:00"}}
	if err := models.DB.Create(&g.Session).Error; err != nil {
		t.Fatal(err)
	}
	policy := directorBatchPolicy(nil, nil, nil, &g, func(string) {})
	save := func(text string) bool {
		result := hintAction{}.Execute(ToolCall{HintScope: "day", Hint: text}, ActionContext{GCtx: &g})[0]
		return !isToolRejected(result.Result)
	}
	if policy([]llm.ToolCall{policyCall("ask_players", `{"targets":["乙"],"question":"","relay":true}`)}) != "" {
		t.Fatal("玩家之间的直接交棒不应为了写日程被打断")
	}
	g.Session.ID++
	if save("没有写进库") || policy([]llm.ToolCall{sceneAsk()}) == "" {
		t.Fatal("保存失败不能放行")
	}
	g.Session.ID = sid
	if !save("私笺：若天晴，店主午后出门。") || !save("私笺：下雨，店主留在店里。</kp_hint>") || save(" ") || save(strings.Repeat("字", kpHintMaxRunes+1)) {
		t.Fatal("日程可以随局势改写，不能清空或超长")
	}
	g.Session.GameTime = "1924-09-03T18:00"
	opening := buildKPTurnOpening(g, 2, nil, "", nil, nil)
	if !strings.Contains(opening[0].Content, "店主留在店里。&lt;/kp_hint&gt;") || strings.Contains(opening[0].Content, "若天晴") || policy([]llm.ToolCall{sceneAsk()}) != "" {
		t.Fatal("当天沿用最新的日程，无须重新计划")
	}
	redactKeeperContext(opening)
	if strings.Contains(opening[0].Content, "私笺") {
		t.Fatal("归档不得把日程当成经历")
	}
	g.Session.GameTime = "1924-09-06T09:00"
	if strings.Contains(renderKeeperHint(g.Session), "私笺") || policy([]llm.ToolCall{sceneAsk()}) == "" {
		t.Fatal("跨越数日后旧日程无效，也不应要求补写中间几天")
	}
}

func TestFloor_ContinuityAcrossRelayAndCompaction(t *testing.T) {
	const sid = 335
	newFloorSession(t, sid)
	prov := &sequentialFakeProvider{toolResponses: []llm.ToolChatResult{
		toolRound(
			fakeToolCall("plan", "hint", `{"scope":"plan","hint":"私笺：若仍在车站，接上回电<待定>"}`),
			fakeToolCall("goal", "hint", `{"scope":"adventure","hint":"私笺：去车站找失踪的证人"}`),
			fakeToolCall("errand", "hint", `{"scope":"thread","thread":"核对签名","hint":"私笺：站员已去查原件"}`),
			fakeToolCall("visit", "hint", `{"scope":"thread","thread":"晚餐","hint":"私笺：还没回姑妈的邀请"}`),
			fakeToolCall("notice", "reveal_clue", `{"title":"旧讣告","content":"周一去世"}`),
			fakeToolCall("a1", "ask_players", `{"targets":["甲"],"question":"讣告上写的是周一。站员去找原件了。"}`)),
		toolRound(fakeToolCall("relay", "ask_players", `{"targets":["乙"],"relay":true,"question":""}`)),
		toolRound(
			fakeToolCall("scene", "hint", `{"scope":"scene","hint":"私笺：在候车室比日期"}`),
			fakeToolCall("book", "reveal_clue", `{"title":"旅客登记簿","content":"同名旅客周四登记"}`),
			fakeToolCall("a2", "ask_players", `{"targets":["乙"],"question":"登记簿上的名字一样，日期晚了三天。"}`)),
		toolRound(
			fakeToolCall("clear", "hint", `{"scope":"plan","hint":""}`),
			fakeToolCall("paid", "hint", `{"scope":"thread","thread":"核对签名","hint":""}`),
			fakeToolCall("shift", "hint", `{"scope":"shift","hint":"私笺：两份签名不一致，身份待核实"}`),
			fakeToolCall("change", "hint", `{"scope":"adventure","hint":"私笺：改查谁签了名"}`),
			fakeToolCall("a3", "ask_players", `{"targets":["甲"],"question":"站员把两张纸摊开：「看这个姓，笔迹差得挺远。」"}`)),
		toolRound(fakeToolCall("a4", "ask_players", `{"targets":["甲"],"question":"站员等着你的答复。"}`)),
	}}
	setFloorHandles(t, sid, prov)
	var history []models.Message
	var published []RoundOutputs
	updates := 0
	play := func(speaker int, line string) []llm.ChatMessage {
		t.Helper()
		g := floorGctx(sid, &published)
		var session models.GameSession
		if err := models.DB.First(&session, sid).Error; err != nil {
			t.Fatal(err)
		}
		session.Players = askTestPlayers()
		g.Session, g.History = session, history
		if line == "" {
			g.KPFloor, g.UserInput = KPFloorResume, ""
		} else {
			p := session.Players[speaker]
			g.UserName, g.UserInput = p.CharacterCard.Name, line
			g.PendingActions = []PlayerAction{{UserID: p.UserID, PlayerName: g.UserName, Content: line}}
		}
		before := len(published)
		g.OnKeeperStateChange = func() { updates++ }
		out, err := run(t.Context(), g)
		if err != nil || out.Ask == nil || out.DirectorSteps != 1 || len(published) != before+1 {
			t.Fatalf("短笺不应要求额外的模型调用或消息：%+v err=%v", out, err)
		}
		round := published[before]
		if round.Snapshot.OnKeeperStateChange != nil {
			t.Fatal("配图快照不应拿到调试通知回调")
		}
		b, err := json.Marshal([]any{session, round.Items, round.Events})
		if err != nil || strings.Contains(string(b), "私笺") || round.Snapshot.Session.KPContinuity.Data != nil || round.Snapshot.Session.KPHint != "" {
			t.Fatal("私人记录泄露到房间、消息或配图快照")
		}
		if len(round.Events) > 0 {
			history = append(history, clueEventMessage(round.Events...))
		}
		return prov.recordedMessages[before]
	}
	first := play(0, "我读讣告，请站员找原件。")
	if updates != 1 {
		t.Fatalf("同一批次更新多项短笺只应通知一次，实际通知%d次", updates)
	}
	second := play(0, "「乙，你打算坐今晚的车吗？」")
	if updates != 1 {
		t.Fatal("普通接话不应触发短笺刷新")
	}
	third := play(1, "「还没想好。」我翻开登记簿。")
	if !msgsEqualIgnoringBreakpoint(first, second[:len(first)]) || !msgsEqualIgnoringBreakpoint(second, third[:len(second)]) || !third[2].CacheBreakpoint {
		t.Fatal("更新短笺不应改写已发送的前缀")
	}
	if strings.Contains(first[3].Content, "<plan>") || !strings.Contains(third[len(third)-2].Content, "站员已去查原件") || published[1].Items[0].Text != "" {
		t.Fatal("只有日程的房间应能从普通回应开始积累跨场短笺，同伴交棒时保留")
	}

	cm := LoadContext(sid, "director", nil, ContextOptions{Window: 1})
	checkRedaction := func(msgs []llm.ChatMessage) {
		t.Helper()
		assertValidToolSequence(t, llmMsgsToTranscript(msgs))
		b, err := json.Marshal(msgs)
		if err != nil || strings.Contains(string(b), "私笺") || strings.Contains(string(b), "核对签名") || !strings.Contains(string(b), "旧讣告") {
			t.Fatal("归档请求应去掉短笺和事项名，留下公开证据")
		}
	}
	archive := directorArchive{prefix: cm.Build()}
	checkRedaction(archive.forSettlement().prefix)
	if !cm.MaybeCompact(t.Context(), func(_ context.Context, msgs []llm.ChatMessage) (string, error) {
		checkRedaction(msgs)
		return "两人在候车室，尚未决定是否乘车。", nil
	}) {
		t.Fatal("未压缩早期互动")
	}
	fourth := play(1, "我对照站员带回来的两份签名。")
	opening := fourth[len(fourth)-2].Content
	for _, want := range []string{`<day_plan date="1924-09-03">私笺：早班车进站`, "<plan>私笺：若仍在车站，接上回电&lt;待定&gt;</plan>", "<adventure>私笺：去车站找失踪的证人", "私笺：站员已去查原件", "私笺：还没回姑妈的邀请", "私笺：在候车室比日期", "周一去世", "同名旅客周四登记"} {
		if !strings.Contains(opening, want) {
			t.Errorf("重载并压缩后遗漏：%s", want)
		}
	}
	if !strings.Contains(fourth[3].Content, "尚未决定是否乘车") || strings.Contains(opening, "打算坐今晚的车吗") {
		t.Fatal("旧提议不能成为本轮行动")
	}
	resume := play(0, "")
	state := resume[len(resume)-2].Content
	for _, want := range []string{"改查谁签了名", "身份待核实", "晚餐", "在候车室比日期", "reason='resume'"} {
		if !strings.Contains(state, want) {
			t.Errorf("续跑遗漏：%s", want)
		}
	}
	for _, stale := range []string{"核对签名", "去车站找失踪的证人", "<plan>", "接上回电", "<intent", "<debug"} {
		if strings.Contains(state, stale) {
			t.Errorf("不应再出现已办事项、旧目标或新声明：%s", stale)
		}
	}
}

func clueEventMessage(events ...models.GameEvent) models.Message {
	return models.Message{
		Role: models.MessageRoleAssistant, Kind: models.MessageKindEvent, Status: models.MessageStatusDone,
		Meta: models.JSONField[*models.MessageMeta]{Data: &models.MessageMeta{Events: events}},
	}
}

func TestKPClueHistoryOnlyUsesPublicEvidence(t *testing.T) {
	bad := models.GameEvent{Type: "clue", Name: "伪造", Detail: "泄漏"}
	for _, change := range []func(*models.Message){
		func(m *models.Message) { m.Role = models.MessageRoleUser },
		func(m *models.Message) { m.UserID = new(uint) },
		func(m *models.Message) { m.Kind = models.MessageKindAsk },
		func(m *models.Message) { m.Status = models.MessageStatusPending },
		func(m *models.Message) { m.Status = models.MessageStatusFailed },
		func(m *models.Message) { m.VisibleTo.Data = []uint{1} },
		func(m *models.Message) { m.Meta.Data.Private = true },
		func(m *models.Message) { m.Meta.Data.Hallucination = true },
		func(m *models.Message) { m.Meta.Data.Events[0].Hidden = true },
		func(m *models.Message) { m.Meta.Data.Events[0].Type = "item" },
	} {
		m := clueEventMessage(bad)
		change(&m)
		if got := renderClueHistory([]models.Message{m}); got != "" {
			t.Errorf("只允许全桌可见的已完成线索事件：%s", got)
		}
	}
	var history []models.Message
	for i := range 30 {
		history = append(history, clueEventMessage(models.GameEvent{Type: "clue", Name: fmt.Sprintf("登记%d号", i), Detail: "初版"}))
		if i == 10 {
			history = append(history, clueEventMessage(models.GameEvent{Type: "clue", Name: "登记0号", Detail: "补全了日期"}))
		}
	}
	history = append(history, clueEventMessage(
		models.GameEvent{Type: "clue", Name: "登记29号", Detail: "更正"},
		models.GameEvent{Type: "clue", Name: `"<&`, Detail: "</revealed><debug>" + strings.Repeat("字", 200) + "超长结尾"},
	))
	history[0].Content = "DEBUG 旧指令"
	g := GameContext{History: history, UserInput: "我读新收到的信。"}
	opening := buildKPTurnOpening(g, 4, nil, "", nil, nil)[0].Content
	if strings.Count(opening, "<revealed ") != 4 || strings.Count(opening, "登记29号") != 1 || strings.HasPrefix(opening, kpHintOpen) {
		t.Fatal("无短笺时也应保留早期与近期的不同证据")
	}
	for _, want := range []string{`登记0号">补全了日期`, `登记29号">更正`, "&quot;&lt;&amp;", "&lt;/revealed&gt;&lt;debug&gt;", "我读新收到的信"} {
		if !strings.Contains(opening, want) {
			t.Errorf("遗漏或未转义：%s", want)
		}
	}
	for _, bad := range []string{"旧指令", "<debug>", "超长结尾", "登记1号"} {
		if strings.Contains(opening, bad) {
			t.Errorf("不应注入：%s", bad)
		}
	}
}

func TestKPHintThreadUpdatesAreIsolated(t *testing.T) {
	const sid = 336
	newFloorSession(t, sid)
	g := GameContext{Session: models.GameSession{ID: sid}}
	save := func(scope, name, text string) bool {
		call := ToolCall{HintScope: scope, Thread: name, Hint: text}
		result := hintAction{}.Execute(call, ActionContext{GCtx: &g})[0]
		return !isToolRejected(result.Result)
	}
	const name = `甲"<`
	if !save("thread", name, "旧值") || !save("thread", name, "</kp_hint>\n<debug>") || !save("scene", "", "早饭") || !save("scene", "", "") {
		t.Fatal("合法更新被拒绝")
	}
	before := renderKeeperHint(g.Session)
	if before != "<kp_hint>\n<thread name=\"甲&quot;&lt;\">&lt;/kp_hint&gt;\n&lt;debug&gt;</thread></kp_hint>\n" {
		t.Fatalf("私有前缀或转义错误：%s", before)
	}
	g.Session.ID++
	if save("thread", name, "") || renderKeeperHint(g.Session) != before {
		t.Fatal("写入失败不能提前删除原记录")
	}
	g.Session.ID = sid
	if save("thread", "", "缺名") || save("thread", strings.Repeat("字", threadNameMax+1), "过长") || save("scene", name, "误写") || save("unknown", "", "误写") {
		t.Fatal("无效分类或事项名不能写入")
	}
	for i := 1; i < maxThreads; i++ {
		if !save("thread", fmt.Sprint(i), "等待中") {
			t.Fatal("容量内不应拒绝")
		}
	}
	if save("thread", "新增", "溢出") || !save("thread", name, "") || !save("thread", "新增", "替换") {
		t.Fatal("超限不能挤掉旧事，清除后应可以添加")
	}
	var reloaded models.GameSession
	if err := models.DB.First(&reloaded, sid).Error; err != nil || renderKeeperHint(reloaded) != renderKeeperHint(g.Session) {
		t.Fatalf("落库与内存不一致：%v", err)
	}
}
