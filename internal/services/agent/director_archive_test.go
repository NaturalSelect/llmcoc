package agent

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
)

func assertArchivePrefix(t *testing.T, p *sequentialFakeProvider, idx int, prefix []llm.ChatMessage) {
	t.Helper()
	defs, _, _ := buildToolState(directorTools())
	if len(p.recordedTools) <= idx || !reflect.DeepEqual(p.recordedTools[idx], defs) {
		t.Fatalf("归档请求 %d 未使用完整的 Director 工具声明", idx)
	}
	if p.recordedKeys[idx] != p.recordedKeys[0] || !strings.Contains(p.recordedKeys[idx], ":director") {
		t.Fatalf("归档缓存键不一致：%v", p.recordedKeys)
	}
	msgs := p.recordedMessages[idx]
	if len(msgs) != len(prefix)+1 || !reflect.DeepEqual(msgs[:len(prefix)], prefix) {
		t.Fatalf("归档请求 %d 应保持消息和缓存断点不变，仅追加末尾指令", idx)
	}
	if task := msgs[len(prefix)]; task.Role != "user" || task.CacheBreakpoint || !strings.Contains(task.Content, "不调用任何工具") {
		t.Fatalf("归档末尾不是只读 user 指令：%+v", task)
	}
}

func assertDiaryPrefix(t *testing.T, p *sequentialFakeProvider, summary int) {
	t.Helper()
	msgs := p.recordedMessages[summary]
	assertArchivePrefix(t, p, summary+1, msgs[:len(msgs)-1])
	if !strings.Contains(p.recordedMessages[summary+1][len(msgs)-1].Content, fmt.Sprintf(extractDiaryPrompt, models.DefaultRelationJournalLimits().Draft.Target)) {
		t.Fatal("压缩后的请求未提取日记")
	}
}

func TestEndGameArchivesWithActiveDirector(t *testing.T) {
	const sid = 315
	newRouteSession(t, sid, true)
	if err := models.DB.AutoMigrate(&models.User{}, &models.GameEvaluation{}, &models.SessionTurnAction{}); err != nil {
		t.Fatal(err)
	}
	uid := newEndSessionUser(t, "player")
	card := newTestCard(t, "甲", 30)
	card.SocialRelations.Data = []models.SocialRelation{sr("海伦", "旧友", "欠人情")}
	var published []RoundOutputs
	g := routeFloorGctx(sid, true, &published)
	g.Session.Players[0] = models.SessionPlayer{UserID: uid, CharacterCard: *card}
	seedFloorHistory(sid, 2)
	dir, nsfw := archiveFake(), &sequentialFakeProvider{toolResponses: []llm.ToolChatResult{
		{Content: "<summary>甲在旧港救下海伦</summary>"},
		{Content: fmt.Sprintf(`{"records":[{"card_id":%d,"npc_name":"海伦","entry":"我暗中保留了借据"}]}`, card.ID)},
		{ToolCalls: []llm.ToolCall{fakeToolCall("o", "begin_scene", `{"nsfw":false}`), fakeToolCall("h", "hint", `{"hint":"最后的线索"}`)}, Usage: llm.Usage{PromptTokens: 100}},
		sceneRound("海伦收起了伞。", fakeToolCall("end", "end_game", `{"reply":"大雾散了。","win":false,"end_summary":"结局","settlement":[{"character_name":"甲","score":70}]}`)),
		{Content: `{"records":[{"id":1,"entry":"我救下海伦"}]}`},
		{Content: `{"records":[{"id":1,"entry":"我一直留着那张借据"}]}`},
	}}
	setRouteHandles(t, sid, dir, nsfw, false)
	handles, err := getCachedAgents(sid)
	if err != nil {
		t.Fatal(err)
	}
	handles[models.AgentRoleDirectorNSFW].config.ContextWindow = 1000
	classifier := useFakeClassifier(t, nsfwRouteNSFW)
	out, err := Run(t.Context(), g)
	if err != nil || !out.Ended || len(nsfw.recordedMessages) != 6 || len(dir.recordedKeys) != 0 || classifier.Load() != 1 {
		t.Fatalf("结团或路由错误：%+v err=%v calls=%v / %v", out, err, dir.recordedKeys, nsfw.recordedKeys)
	}
	assertDiaryPrefix(t, nsfw, 0)
	prefix := nsfw.recordedMessages[3]
	if nsfw.recordedKeys[3] != "315:director_nsfw" || !reflect.DeepEqual(nsfw.recordedMessages[0][:3], prefix[:3]) || prefix[len(prefix)-1].ToolCallID != "h" {
		t.Fatal("总结和结团必须使用实际主持的角色、head 和未落库的最后一轮结果")
	}
	safe := append([]llm.ChatMessage(nil), prefix...)
	_, safe[len(safe)-5].Content, _ = strings.Cut(safe[len(safe)-5].Content, kpHintClose)
	safe[len(safe)-3].ToolCalls = []llm.ToolCall{fakeToolCall("o", "begin_scene", `{}`), fakeToolCall("h", "hint", `{}`)}
	safe[len(safe)-1].Content = renderDirectorToolResult(safe[len(safe)-3].ToolCalls[1], toolOutcome{result: "主持短笺已省略。"})
	safe = append(safe, llm.ChatMessage{Role: "assistant", Content: "<scene>海伦收起了伞。</scene>"})
	for _, idx := range []int{4, 5} {
		assertArchivePrefix(t, nsfw, idx, safe)
		task := nsfw.recordedMessages[idx][len(safe)].Content
		if !strings.Contains(task, "大雾散了。") || strings.Contains(task, "暗中保留了借据") != (idx == 5) {
			t.Fatalf("结束语缺失或草稿归属错误：%s", task)
		}
	}
	var saved models.CharacterCard
	if err := models.DB.First(&saved, card.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got := saved.NPCDiaries.Data["海伦"].Entries; len(got) != 1 || got[0].Text != "我一直留着那张借据" {
		t.Fatalf("未将早期草稿和结尾合成一条日记：%+v", got)
	}
	history := loadTranscript(t, sid, "director")
	contents := []any{saved, flattenTranscriptTurns(history.Turns)}
	for _, round := range published {
		contents = append(contents, round.Items, round.Events)
	}
	visible, err := json.Marshal(contents)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(visible), "借据") || strings.Contains(string(visible), "后台归档") {
		t.Fatal("归档请求或私记被追加到普通历史或发布内容里")
	}
}

func TestKPHintRedactedFromAuxiliaryRequests(t *testing.T) {
	hint := fakeToolCall("h", "hint", `{"hint":"私密参数"}`)
	move := fakeToolCall("m", "update_location", `{"scene_id":"私密地点","new_location":"厨房"}`)
	for _, receipt := range []string{
		"私密旧回执",
		renderDirectorToolResult(hint, toolOutcome{result: "私密回显"}),
		renderDirectorToolResult(hint, toolOutcome{reject: "私密拒绝原因"}),
	} {
		msgs := []llm.ChatMessage{
			{Role: "assistant", ToolCalls: []llm.ToolCall{hint, move}, Content: "私密说明", Reasoning: "私密推理", ReasoningBlocks: []llm.ReasoningBlock{{Text: "私密内容"}}},
			ckTool(hint.ID, receipt), ckTool(move.ID, "已进厨房"),
			{Role: "assistant", Content: "私密后续"},
		}
		turns := []models.TranscriptTurn{{Messages: llmMsgsToTranscript(msgs)}}
		archive := directorArchive{prefix: msgs}
		for _, view := range [][]llm.ChatMessage{directorSummaryFormat.messages(&ContextManager{}, turns), archive.forSettlement().prefix} {
			assertValidToolSequence(t, llmMsgsToTranscript(view))
			b, err := json.Marshal(view)
			if err != nil || strings.Contains(string(b), "私密") || !strings.Contains(view[0].ToolCalls[1].Arguments, "厨房") || view[1].ToolCallID != hint.ID || isToolRejected(view[1].Content) != isToolRejected(receipt) {
				t.Fatal("短笺或进度泄露，或丢失了公开地点、回执状态与配对")
			}
		}
		summary := directorSummaryFormat.wrap(turns, "公开摘要")
		short := []llm.ChatMessage{{Role: "user", Content: summary}, msgs[3]}
		redactKeeperContext(short)
		if strings.Contains(short[1].Content, "私密") || !strings.Contains(short[0].Content, "公开摘要") {
			t.Fatal("短笺被总结后，后续消息仍可能引用它")
		}
		if !reflect.DeepEqual(llmMsgsToTranscript(msgs), turns[0].Messages) {
			t.Fatal("脱敏改写了主持历史")
		}
	}
}

func TestSettlementRedactsPrivateHistoryWithoutChangingDirector(t *testing.T) {
	call := fakeToolCall("q", string(ToolQueryRelationHistory), `{}`)
	whisper := fakeToolCall("w", string(ToolWhisper), `{"content":"密讯内容"}`)
	history := renderDirectorToolResult(call, toolOutcome{result: "公开经历<npc_diary>私人日记</npc_diary>"})
	a := directorArchive{prefix: []llm.ChatMessage{
		ckAssistant(call), ckTool(call.ID, history),
		{Role: "assistant", Content: "私密推断", Reasoning: "私密推断", ToolCalls: []llm.ToolCall{whisper}},
		ckTool(whisper.ID, "已发送"),
	}}
	got := a.forSettlement().prefix
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"私人日记", "私密推断", "密讯内容"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("结算请求含有 %s", secret)
		}
	}
	if !strings.Contains(got[1].Content, "公开经历") || got[2].ToolCalls[0].ID != whisper.ID || a.prefix[1].Content != history || a.prefix[2].ToolCalls[0].Arguments != whisper.Arguments {
		t.Fatal("脱敏不应破坏工具配对或改写原始历史")
	}
}

func TestDiaryDraftsSurviveCompactionAndManualSettlement(t *testing.T) {
	const sid = 316
	initEndSessionTestDB(t)
	if err := models.DB.AutoMigrate(&models.SessionNPC{}); err != nil {
		t.Fatal(err)
	}
	session, card := newBackstoryEndSessionFixture(t, sid, "甲")
	session.EnableNSFW = true
	player := &session.Players[0]
	player.CharacterCard.SocialRelations.Data = []models.SocialRelation{sr("海伦", "旧友", "旧备注")}
	player.SessionRelations.Data = []models.SessionRelation{{SocialRelation: sr("小贩", "路人", "")}}
	g := GameContext{Session: *session, DirectorRole: models.AgentRoleDirectorNSFW}
	dir, nsfw := archiveFake(), archiveFake("<summary>旧港</summary>", fmt.Sprintf(`{"records":[{"card_id":%d,"npc_name":"海伦","entry":"私人草稿"},{"card_id":%d,"npc_name":"小贩","entry":"路人草稿"},{"card_id":999,"npc_name":"海伦","entry":"串卡"}]}`, card.ID, card.ID))
	setRouteHandles(t, sid, dir, nsfw, false)
	handles, err := getCachedAgents(sid)
	if err != nil {
		t.Fatal(err)
	}
	handles[g.DirectorRole].config.ContextWindow = 1000
	cm := LoadContext(sid, "director", nil, ContextOptions{})
	a := configureDirector(cm, g, handles, nil)
	summarize := newSummarizer(a.handle, a.cacheKey, a.tools)
	if cm.MaybeCompact(t.Context(), summarize) || len(nsfw.recordedKeys) != 0 {
		t.Fatal("空历史不应提取日记")
	}
	cm.Checkpoint(1, append(cm.Build(), llm.ChatMessage{Role: "assistant", Content: "早期互动"}))
	if !cm.MaybeCompact(t.Context(), summarize) {
		t.Fatal("第一次压缩未发生")
	}
	cm = LoadContext(sid, "director", nil, ContextOptions{})
	a = configureDirector(cm, g, handles, nil)
	if len(a.drafts) != 1 || a.drafts[card.ID]["海伦"] != "私人草稿" {
		t.Fatalf("草稿未按卡保存：%v", a.drafts)
	}
	if cm.MaybeCompact(t.Context(), summarize) || len(nsfw.recordedKeys) != 2 {
		t.Fatal("只有摘要时不应再次提取")
	}
	cm.Checkpoint(2, append(cm.Build(), llm.ChatMessage{Role: "assistant", Content: "新的互动"}))
	nsfw.toolResponses = append(nsfw.toolResponses,
		llm.ToolChatResult{Content: "<summary>第二次总结</summary>"},
		llm.ToolChatResult{Content: fmt.Sprintf(`{"records":[{"card_id":%d,"npc_name":"海伦","entry":"不该覆盖"}]}`, card.ID), ToolCalls: []llm.ToolCall{fakeToolCall("bad", "end_game", `{}`)}},
	)
	if !cm.MaybeCompact(t.Context(), summarize) || len(nsfw.recordedKeys) != 4 {
		t.Fatal("日记提取返回工具调用时也应完成总结，且不重试日记")
	}
	assertDiaryPrefix(t, nsfw, 2)
	for _, idx := range []int{2, 3} {
		request, _ := json.Marshal(nsfw.recordedMessages[idx])
		if strings.Contains(string(request), "私人草稿") != (idx == 3) {
			t.Fatal("上次草稿只应进入下一次日记提取")
		}
	}
	cm.Checkpoint(3, append(cm.Build(), llm.ChatMessage{Role: "assistant", Content: "结团前的记录"}))
	nsfw.toolResponses = append(nsfw.toolResponses,
		llm.ToolChatResult{Content: `{"records":[]}`},
		llm.ToolChatResult{Content: `{"records":[{"id":1,"entry":"合成私记"},{"id":2,"entry":"不应转正"}]}`},
	)
	if _, err := RunEndSession(t.Context(), session, nil, false, nil); err != nil {
		t.Fatal(err)
	}
	if len(dir.recordedKeys) != 0 || len(nsfw.recordedKeys) != 6 {
		t.Fatalf("手动结束未沿用上次 Director：%v / %v", dir.recordedKeys, nsfw.recordedKeys)
	}
	prefix := cm.Build()
	for _, idx := range []int{4, 5} {
		assertArchivePrefix(t, nsfw, idx, prefix)
		task := nsfw.recordedMessages[idx][len(prefix)].Content
		if strings.Contains(task, "私人草稿") != (idx == 5) || strings.Contains(task, "路人草稿") || strings.Contains(task, "不该覆盖") {
			t.Fatalf("提取失败后未保留原草稿或误用未入选关系：%s", task)
		}
	}
	if rels := player.CharacterCard.SocialRelations.Data; len(rels) != 1 || rels[0].Journal != nil || rels[0].Note != "旧备注" {
		t.Fatalf("私记不应改写公开关系：%+v", rels)
	}
	if entries := player.CharacterCard.NPCDiaries.Data["海伦"].Entries; len(entries) != 1 || entries[0].Text != "合成私记" {
		t.Fatalf("未保留早期私记：%+v", entries)
	}
}
