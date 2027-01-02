// NOTE: scripter_story_test.go 验证 runStoryArchitectLoop 的 ask_lawyer 工具分发：
// story architect 在写作过程中调用 ask_lawyer 时应查询 lawyer provider，并把规则书
// 裁定结果作为 tool 消息回传，供其在下一轮据此完成正文。
// 禁止真实网络/真实LLM；复用 testhelpers_test.go 中的 sequentialFakeProvider。
package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
)

func TestScripterGeneratedFinalStory(t *testing.T) {
	initSiteSettingTestDB(t)
	if err := models.DB.AutoMigrate(&models.Scenario{}); err != nil {
		t.Fatal(err)
	}
	base := "# 导入\n## 调查地点\n### 守密人信息\n" + strings.Repeat("守密人私密材料，调查员不会直接看到。", 40)
	final := "\n" + base + "最终修订稿。 \n"
	architect := &sequentialFakeProvider{toolResponses: []llm.ToolChatResult{
		{ToolCalls: []llm.ToolCall{fakeToolCall("ask", toolNameAskLawyer, `{"question":"规则书核验"}`)}},
		{ToolCalls: []llm.ToolCall{fakeToolCall("anchor", toolNameConfirmAnchor, `{"anchor":"私有创作锚点"}`)}},
		{Content: base + "初稿。"},
		{Content: base + "文字修订稿。"},
		{Content: final},
	}}
	report := func(args string) llm.ToolChatResult {
		return llm.ToolChatResult{ToolCalls: []llm.ToolCall{fakeToolCall("report", toolNameReportIssues, args)}}
	}
	qa := &sequentialFakeProvider{toolResponses: []llm.ToolChatResult{
		report(`{"issues":["私有文风建议"]}`), report(`{"issues":[]}`),
		report(`{"issues":["私有逻辑建议"]}`), report(`{"issues":[]}`),
	}}
	compiler := &sequentialFakeProvider{toolResponses: []llm.ToolChatResult{
		setupResponse(`{"name":"原题","public_setting":"请到车站迎接旅客。","min_players":1,"max_players":4,"difficulty":"hard"}`),
	}}
	lawyer := &sequentialFakeProvider{toolResponses: lawyerDirectResponseToolResponses("已核实")}
	room := &scripterRoom{
		architect: setupTestHandle(models.AgentRoleArchitect, architect),
		qa:        setupTestHandle(models.AgentRoleQAGuard, qa),
		compiler:  setupTestHandle(models.AgentRoleCompiler, compiler),
		lawyer:    setupTestHandle(models.AgentRoleLawyer, lawyer),
		req:       normalizeScenarioCreationRequest(ScenarioCreationRequest{Name: "指定题名", MinPlayers: 2, MaxPlayers: 3, Difficulty: "easy", Brief: "私有创作要求"}),
	}
	var progress strings.Builder
	ctx := room.start(t.Context(), func(stage, status, detail string) {
		progress.WriteString(stage + ":" + status + ":" + detail + "\n")
	})
	out, err := room.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if out.StoryDocument != final || out.GeneratedAnchor != "私有创作锚点" || out.Iterations != 3 || out.Reward != nil {
		t.Fatal("应逐字保留最后一版成稿，私有保存锚点，且不得以锚点合成奖励")
	}
	if len(qa.recordedTools) != 4 || len(architect.recordedKeys) != 5 || len(compiler.recordedMessages) != 1 || compiler.recordedMessages[0][1].Content != final {
		t.Fatal("两种故事审查各修复一次，之后只对定稿提取一次设置")
	}
	if out.Draft.Name != "指定题名" || out.Draft.MinPlayers != 2 || out.Draft.MaxPlayers != 3 || out.Draft.Difficulty != "easy" || out.Draft.Content.MythosAnchor != "" {
		t.Error("生成时应以用户指定的名称、人数、难度为准，不公开锚点")
	}
	for _, forbidden := range []string{"私有", "私密材料", "最终修订稿", "\nlogic_review:", "reward_agent:", "compile:", "normalize:"} {
		if strings.Contains(out.GenerationLog+progress.String(), forbidden) {
			t.Errorf("生成记录或进度不应包含 %s", forbidden)
		}
	}
}

// TestStoryArchitectLoop_AskLawyer 验证 story architect 调用 ask_lawyer 后，规则书裁定
// 结果会经 scripterAskLawyer 回传给 architect，且最终裸文本回复被采纳为故事文档。
// initialAnchor 非空以跳过 confirm_anchor，聚焦验证 ask_lawyer 这一条分发路径。
func TestStoryArchitectLoop_AskLawyer(t *testing.T) {
	initSiteSettingTestDB(t)

	document := "# 导入\n## 调查地点\n### 守密人信息\n" + strings.Repeat("这是故事文档的正文内容，涵盖表层情境、KP内部真相、地点、NPC、线索、时间线与结局。", 20)
	askArgs, _ := json.Marshal(map[string]string{"question": "食尸鬼的移动速度和负重规则是什么？"})
	architectFake := &sequentialFakeProvider{
		callerName: "architect",
		toolResponses: []llm.ToolChatResult{
			{ToolCalls: []llm.ToolCall{fakeToolCall("call_1", toolNameAskLawyer, string(askArgs))}},
			{Content: document},
		},
	}
	lawyerFake := &sequentialFakeProvider{
		callerName:    "lawyer",
		toolResponses: lawyerDirectResponseToolResponses("食尸鬼移动速度按规则书裁定为9，可拖拽物品重量不超过其STR×2。"),
	}
	room := &scripterRoom{
		sessionID: "test-session-story-asklawyer",
		architect: agentHandle{
			provider: architectFake,
			config:   &models.AgentConfig{Role: models.AgentRoleArchitect, IsActive: true},
			enabled:  true,
		},
		lawyer: agentHandle{
			provider: lawyerFake,
			config:   &models.AgentConfig{Role: models.AgentRoleLawyer, IsActive: true},
			enabled:  true,
		},
	}

	conv := newScripterConversation(
		llm.ChatMessage{Role: "system", Content: storySystemPrompt()},
		llm.ChatMessage{Role: "user", Content: "请写一份故事文档"},
	)
	story, err := runStoryArchitectLoop(context.Background(), room, conv, "story_test", "食尸鬼（Ghoul）：COC7规则书已收录", 0)
	if err != nil {
		t.Fatalf("runStoryArchitectLoop failed: %v", err)
	}
	if story.Document != document {
		t.Errorf("story.Document = %q, want %q", story.Document, document)
	}
	if story.MythosAnchor != "食尸鬼（Ghoul）：COC7规则书已收录" {
		t.Errorf("story.MythosAnchor = %q, want 沿用 initialAnchor", story.MythosAnchor)
	}
	if len(lawyerFake.recordedKeys) == 0 {
		t.Fatal("ask_lawyer 应触发 lawyer provider 调用")
	}

	lastRoundMsgs := architectFake.recordedMessages[len(architectFake.recordedMessages)-1]
	found := false
	for _, m := range lastRoundMsgs {
		if m.Role == "tool" && strings.Contains(m.Content, "拖拽物品重量") {
			found = true
			break
		}
	}
	if !found {
		t.Error("ask_lawyer 的规则书裁定结果应作为 tool 消息回传给 architect")
	}
}
