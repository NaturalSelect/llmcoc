package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
)

func TestRegenerateTraits_ExcludesBackstory(t *testing.T) {
	initSiteSettingTestDB(t)
	card := &models.CharacterCard{Backstory: "她曾在海边的灯塔值夜。"}
	guidance := "遇事沉着\n说话简短"
	p := &sequentialFakeProvider{jsonResponses: []string{`{"traits":"她遇事沉着，说话简短。"}`}}
	if _, err := regenerateTraitsWith(t.Context(), newChoreTestHandle(p), card, guidance); err != nil {
		t.Fatal(err)
	}
	for _, msg := range p.recordedMessages[0] {
		if strings.Contains(msg.Content, card.Backstory) || strings.Contains(msg.Content, "背景故事") {
			t.Fatalf("重造性格不应传入或要求参考个人经历：%s", msg.Content)
		}
	}
	if !strings.Contains(p.recordedMessages[0][1].Content, guidance) {
		t.Fatal("重造性格应保留完整的玩家指导语")
	}
}

func TestGenerateCharacterPromptCacheKeys(t *testing.T) {
	initSiteSettingTestDB(t)
	chore := &sequentialFakeProvider{toolResponses: []llm.ToolChatResult{
		{ToolCalls: []llm.ToolCall{fakeToolCall("ask", toolNameAskLawyer, `{"question":"体格如何？"}`)}},
		{ToolCalls: []llm.ToolCall{fakeToolCall("done", toolNameRespond, `{"backstory":"记者","appearance":"短发","traits":"她很守时。","stats":{}}`)}},
	}}
	lawyer := &sequentialFakeProvider{toolResponses: lawyerDirectResponseToolResponses("体格匀称。")}
	_, err := generateCharacterWith(t.Context(), newChoreTestHandle(chore), newLawyerTestHandle(lawyer), GenerateCharacterReq{})
	if err != nil {
		t.Fatal(err)
	}
	if keys := chore.recordedKeys; len(keys) != 2 || keys[0] != "nosession:chore" || keys[1] != keys[0] {
		t.Errorf("整卡生成各轮应复用同一缓存键：%v", keys)
	}
	if keys := lawyer.recordedKeys; len(keys) != 2 || !strings.HasPrefix(keys[0], "nosession:lawyer:q") || keys[1] != keys[0] {
		t.Errorf("同一次规则查询应复用独立的缓存键：%v", keys)
	}
}

func TestCharacterTextLimits_Generation(t *testing.T) {
	initSiteSettingTestDB(t)
	if err := models.SetSiteSetting(models.CharacterAppearanceMaxCharsKey, "3"); err != nil {
		t.Fatal(err)
	}
	if err := models.SetSiteSetting(models.CharacterTraitsMaxCharsKey, "5"); err != nil {
		t.Fatal(err)
	}
	ask := llm.ToolChatResult{ToolCalls: []llm.ToolCall{fakeToolCall("ask", toolNameAskLawyer, `{"question":"体格如何？"}`)}}
	respond := func(id, args string) llm.ToolChatResult {
		return llm.ToolChatResult{ToolCalls: []llm.ToolCall{fakeToolCall(id, toolNameRespond, args)}}
	}
	lawyer := func() agentHandle {
		return newLawyerTestHandle(&sequentialFakeProvider{toolResponses: lawyerDirectResponseToolResponses("体格匀称。")})
	}
	checkRules := func(p *sequentialFakeProvider, rules ...string) {
		t.Helper()
		prompt := p.recordedMessages[0][0].Content
		schema := p.recordedTools[0][1].Parameters
		if !json.Valid(schema) {
			t.Fatalf("提交工具参数格式不合法：%s", schema)
		}
		for _, rule := range rules {
			if !strings.Contains(prompt, rule) || !strings.Contains(string(schema), rule) {
				t.Errorf("系统提示与提交工具必须同时包含 %q", rule)
			}
		}
	}
	t.Run("整卡生成退回超长描述和标签，接收完整陈述句", func(t *testing.T) {
		p := &sequentialFakeProvider{toolResponses: []llm.ToolChatResult{
			ask,
			respond("a", `{"backstory":"记者","appearance":"灰色短发","traits":"她很守时。","stats":{}}`),
			respond("b", `{"backstory":"记者","appearance":"短发","traits":"她十分守时。","stats":{}}`),
			respond("c", `{"backstory":"记者","appearance":"短发","traits":"守时 谨慎","stats":{}}`),
			respond("d", `{"backstory":"记者","appearance":" 短卷发 ","traits":" 她很守时。 ","stats":{}}`),
		}}
		card, err := generateCharacterWith(t.Context(), newChoreTestHandle(p), lawyer(), GenerateCharacterReq{})
		if err != nil || card.Appearance != "短卷发" || card.Traits != "她很守时。" {
			t.Fatalf("未接受修正后的描述：%+v，%v", card, err)
		}
		checkRules(p, "外貌描述不超过3字", "性格特征不超过5字", "完整陈述句")
	})
	t.Run("重造外貌使用同一上限，不直接截断", func(t *testing.T) {
		p := &sequentialFakeProvider{toolResponses: []llm.ToolChatResult{
			ask,
			respond("a", `{"appearance":"灰色短发"}`),
			respond("b", `{"appearance":"短卷发"}`),
		}}
		got, err := regenerateAppearanceWith(t.Context(), newChoreTestHandle(p), lawyer(), &models.CharacterCard{}, "")
		if err != nil || got != "短卷发" {
			t.Fatalf("未接受修正后的外貌：%q，%v", got, err)
		}
		checkRules(p, "外貌描述不超过3字")
	})
	t.Run("重造性格拒绝标签和超长描述，修改配置后立即生效", func(t *testing.T) {
		p := &sequentialFakeProvider{jsonResponses: []string{
			`{"traits":"守时 谨慎"}`, `{"traits":"她十分守时。"}`, `{"traits":"她十分守时。"}`,
		}}
		run := func() (string, error) {
			return regenerateTraitsWith(t.Context(), newChoreTestHandle(p), &models.CharacterCard{}, "守时")
		}
		for _, reason := range []string{"陈述句", "5字"} {
			if got, err := run(); err == nil || !strings.Contains(err.Error(), reason) || got != "" {
				t.Fatalf("应拒绝不合要求的性格描述：%q，%v", got, err)
			}
		}
		if err := models.SetSiteSetting(models.CharacterTraitsMaxCharsKey, "6"); err != nil {
			t.Fatal(err)
		}
		if got, err := run(); err != nil || got != "她十分守时。" {
			t.Fatalf("未按新上限接受性格描述：%q，%v", got, err)
		}
		prompt := p.recordedMessages[2][1].Content
		if !strings.Contains(prompt, "性格特征不超过6字") || !strings.Contains(prompt, "完整陈述句") || strings.Contains(prompt, "1-5个标签") {
			t.Fatalf("性格提示未更新：%s", prompt)
		}
	})
}
