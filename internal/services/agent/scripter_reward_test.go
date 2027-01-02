package agent

import (
	"strings"
	"testing"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
)

func TestSetupRewardAndTitleIsolation(t *testing.T) {
	initSiteSettingTestDB(t)
	compiler := &sequentialFakeProvider{toolResponses: []llm.ToolChatResult{
		setupResponse(`{"name":"古塔","public_setting":"来客正在等船。","reward_concept":"铜质罗盘","ending_san":[{"name":"深海返航","expression":"+3"}]}`),
	}}
	architect := &sequentialFakeProvider{
		toolResponses: []llm.ToolChatResult{
			{ToolCalls: []llm.ToolCall{fakeToolCall("ask", toolNameAskLawyer, `{"question":"罗盘的使用代价？"}`)}},
			{ToolCalls: []llm.ToolCall{fakeToolCall("done", toolNameRespond, `{"reward":{"name":"铜质罗盘","type":"artifact","description":"黄铜外壳","mechanics_note":"使用消耗 1 MP"}}`)}},
		},
		jsonResponses: []string{titleJSON("古塔的来客")},
	}
	lawyer := &sequentialFakeProvider{toolResponses: lawyerDirectResponseToolResponses("使用消耗 1 MP")}
	room := &scripterRoom{
		architect: setupTestHandle(models.AgentRoleArchitect, architect),
		compiler:  setupTestHandle(models.AgentRoleCompiler, compiler),
		lawyer:    setupTestHandle(models.AgentRoleLawyer, lawyer),
	}
	story := StoryOutput{Document: "未公开的地点。深海返航：理智恢复3点，获得铜质罗盘。", MythosAnchor: "未公开的锚点"}
	var progress strings.Builder
	ctx := room.start(t.Context(), func(_, _, detail string) { progress.WriteString(detail) })
	out, err := room.setupScenario(ctx, story)
	if err != nil {
		t.Fatal(err)
	}
	if out.Reward == nil || out.Reward.Name != "铜质罗盘" || out.Draft.Content.Reward != nil || out.Draft.Name != "古塔的来客" {
		t.Fatal("应保留独立的私有奖励与公开标题")
	}
	if len(architect.recordedMessages) != 3 || !strings.Contains(architect.recordedMessages[0][1].Content, "铜质罗盘") {
		t.Fatal("奖励设计只应依据原文明示的物品概念")
	}
	for _, requests := range [][][]llm.ChatMessage{architect.recordedMessages, lawyer.recordedMessages} {
		for _, request := range requests {
			for _, msg := range request {
				if strings.Contains(msg.Content, "未公开的") || strings.Contains(msg.Content, "深海返航") || len(msg.Files) != 0 {
					t.Error("奖励、规则核验或拟题收到了原文、锚点或结局")
				}
			}
		}
	}
	titleInput := architect.recordedMessages[2][1].Content
	if strings.Contains(titleInput, "罗盘") || !strings.Contains(titleInput, "古塔") || !strings.Contains(titleInput, "来客正在等船") {
		t.Error("拟题只能使用原题和公开简介")
	}
	for _, private := range []string{"未公开的", "深海返航", "铜质罗盘", "1 MP"} {
		if strings.Contains(out.GenerationLog+progress.String(), private) {
			t.Error("生成日志或进度泄露私有材料")
		}
	}
}
