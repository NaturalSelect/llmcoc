package agent

import (
	"encoding/xml"
	"strings"
	"testing"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
)

func TestQueryRelationHistoryScopeAndVisibility(t *testing.T) {
	const name = `海伦"<&`
	r := sr(name, "旧友", "旧备注")
	r.Journal = &models.RelationJournal{Summary: "共同旧事", Entries: []models.RelationEntry{{SessionID: 9, GameTime: "1925-03-11T08:20", Text: "我见到了她</shared>"}}}
	card := models.CharacterCard{Name: "甲"}
	card.SocialRelations.Data = []models.SocialRelation{r}
	card.NPCDiaries.Data = map[string]models.RelationJournal{name: {Summary: "私人旧事", Entries: []models.RelationEntry{{Text: "记得她</npc_diary>私密尾巴"}}}}
	session := makeTestSession(11, 1, card)
	p := &session.Players[0]
	p.SessionRelations.Data = upsertSessionRelation(nil, sr(name, "盟友", "更新后的近况"), false)
	actx := ActionContext{GCtx: &GameContext{Session: *session}}
	call := fakeToolCall("history", "query_relation_history", `{"character_name":"甲","npc_name":"海伦\"<&"}`)
	decoded, err := decodeDirectorToolCall(call)
	if err != nil {
		t.Fatal(err)
	}
	if !noSideEffectActions[decoded.Action] || narrateCompatibleActions[decoded.Action] {
		t.Fatal("查询历史必须为先读结果的只读工具")
	}
	for _, enabled := range []bool{true, false} {
		found := false
		for _, tool := range directorTools(enabled) {
			if tool.def.Name == call.Name {
				found = true
			}
		}
		if !found {
			t.Fatal("Director 没有查阅工具")
		}
	}
	if noEncounterBatchPolicy()([]llm.ToolCall{call, policyCall("narrate", `{"reply":"结束"}`)}) == "" {
		t.Fatal("不能与回复同批")
	}
	results := actionRegistry[decoded.Action].Execute(decoded, actx)
	if len(results) != 1 || len(results[0].Events) != 0 {
		t.Fatalf("结果不应发布：%+v", results)
	}
	content := renderDirectorToolResult(call, toolOutcome{result: results[0].Result, cached: true})
	if err := xml.Unmarshal([]byte(content), new(struct{})); err != nil {
		t.Fatalf("XML 格式错误：%v，%s", err, content)
	}
	for _, expected := range []string{`npc="海伦&quot;&lt;&amp;"`, `note="更新后的近况"`, "共同旧事", "我见到了她&lt;/shared&gt;", "私人旧事", "私密尾巴", `game_time="1925-03-11T08:20"`} {
		if !strings.Contains(content, expected) {
			t.Fatalf("查询结果缺少 %q：%s", expected, content)
		}
	}
	brief := buildCharacterDetail("甲", session.Players)
	if !strings.Contains(brief, `history="true"`) || !strings.Contains(brief, "更新后的近况") || strings.Contains(brief, "旧事") || strings.Contains(renderRouteRelations(session.Players), "旧事") {
		t.Fatalf("查卡和分类只能拿到近况：%s", brief)
	}
	for _, pair := range [][2]string{{"", name}, {"甲", ""}, {"乙", name}, {"甲", "海伦"}} {
		if !isToolRejected(relationHistory(session.Players, pair[0], pair[1])) {
			t.Fatalf("不应允许模糊或批量查询：%v", pair)
		}
	}
	p.SessionRelations.Data[0].Removed = true
	if !isToolRejected(relationHistory(session.Players, "甲", name)) {
		t.Fatal("不应查到已移除的关系")
	}

	msgs := []llm.ChatMessage{
		{Role: "assistant", ToolCalls: []llm.ToolCall{call}},
		{Role: "tool", ToolCallID: call.ID, Content: content},
		{Role: "assistant", ToolCalls: []llm.ToolCall{fakeToolCall("w", "write", `{}`)}, Content: "私密尾巴", Reasoning: "私密尾巴", ReasoningBlocks: []llm.ReasoningBlock{{Text: "私密尾巴"}}},
	}
	turns := []models.TranscriptTurn{{Messages: llmMsgsToTranscript(msgs)}}
	for _, view := range [][]llm.ChatMessage{directorChainForWriter(msgs), directorSummaryFormat.messages(&ContextManager{}, turns)} {
		if !strings.Contains(view[1].Content, "共同旧事") || view[1].ToolCallID != call.ID || len(view[2].ToolCalls) != 1 {
			t.Fatalf("丢失公开记录或工具配对：%+v", view)
		}
		if strings.Contains(view[1].Content, "私人旧事") || strings.Contains(view[1].Content, "私密尾巴") || view[2].Content != "" || view[2].Reasoning != "" || len(view[2].ReasoningBlocks) != 0 {
			t.Fatalf("Writer 或历史总结看到了私人日记：%+v", view)
		}
	}
	summary := directorSummaryFormat.wrap(turns, "公开摘要")
	for range 2 {
		shortened := []llm.ChatMessage{{Role: "user", Content: summary}, msgs[2], {Role: "assistant", Content: "私密尾巴"}}
		view := directorChainForWriter(shortened)
		if !strings.Contains(view[0].Content, "公开摘要") || view[1].Reasoning != "" || view[1].Content != "" || strings.Contains(view[2].Content, "私密尾巴") {
			t.Fatal("旧查询已被压缩，保留下来的推理仍不能暴露给 Writer")
		}
		summary = directorSummaryFormat.wrap([]models.TranscriptTurn{{Kind: "summary", Messages: llmMsgsToTranscript(shortened[:1])}}, "公开摘要")
	}
	if msgs[1].Content != content || msgs[2].Reasoning == "" || turns[0].Messages[1].Content != content {
		t.Fatal("隔离不应改写 Director 历史")
	}
}
