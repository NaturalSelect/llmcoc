// NOTE: 验证标题判据、重试和标题黑名单。
package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/llmcoc/server/internal/models"
)

// titleJSON 把标题包成取标题环节约定的返回格式。
func titleJSON(title string) string {
	return `{"title": "` + title + `"}`
}

// countTitleCalls 统计 fake provider 上属于取标题环节的调用次数（cache key 带 :title 后缀）。
func countTitleCalls(p *sequentialFakeProvider) int {
	n := 0
	for _, key := range p.recordedKeys {
		if strings.HasSuffix(key, ":title") {
			n++
		}
	}
	return n
}

func TestValidateScenarioTitle(t *testing.T) {
	blacklist := []string{"马什家的账本", "《旧钟楼》"}
	cases := []struct {
		name   string
		title  string
		wantOK bool
	}{
		// 用户报告的劣化形态：主谓宾齐全的事件陈述句
		{"事件陈述句", "布里格斯农场赔了三栏羊", false},
		{"滥用氛围词", "深渊的低语", false},
		{"公文腔", "码头失踪事件", false},
		{"空标题", "", false},
		{"过短", "井", false},
		{"过长", "一个非常长的超过十二个汉字的剧本标题", false},
		{"含句读标点", "马什家的账本，一九二三", false},
		{"与黑名单重名", "马什家的账本", false},
		{"与黑名单重名（黑名单侧带书名号）", "旧钟楼", false},
		{"专名加具体物件", "布里格斯农场的羊圈", true},
		{"单独器物专名", "灰岩镇的铜钥匙", true},
		{"时节加具体事物", "霜降前的渡船", true},
		{"最短合法长度", "旧钟楼上", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reason := validateScenarioTitle(tc.title, blacklist)
			if tc.wantOK && reason != "" {
				t.Errorf("validateScenarioTitle(%q) = %q, 期望合格", tc.title, reason)
			}
			if !tc.wantOK && reason == "" {
				t.Errorf("validateScenarioTitle(%q) 判为合格, 期望不合格", tc.title)
			}
		})
	}
}

// TestScenarioTitleRulesContainsKey 验证共享规则常量声明了核心约束：形式是名词性短语、
// 带长度区间、且给出了用户报告的那类流水句反例。
func TestScenarioTitleRulesContainsKey(t *testing.T) {
	for _, keyword := range []string{"名词性短语", "不是一句话", "4到12个汉字", "布里格斯农场赔了三栏羊"} {
		if !strings.Contains(scenarioTitleRules, keyword) {
			t.Errorf("scenarioTitleRules 缺少关键约束语句 %q", keyword)
		}
	}
	if !strings.Contains(titleAgentSystemPrompt, scenarioTitleRules) {
		t.Error("titleAgentSystemPrompt 应内嵌 scenarioTitleRules 共享常量")
	}
}

// newTitleTestRoom 构造只配置 architect provider 的最小 room，供取标题环节测试使用。
func newTitleTestRoom(sessionID string, fake *sequentialFakeProvider, titleSamples []string) *scripterRoom {
	return &scripterRoom{
		sessionID:    sessionID,
		titleSamples: titleSamples,
		architect: agentHandle{
			provider: fake,
			config:   &models.AgentConfig{Role: models.AgentRoleArchitect, IsActive: true},
			enabled:  true,
		},
	}
}

// TestRunTitleAgent_RejectedThenRetried 验证首个候选不合格时会带着原因发回重写，
// 重提后的合格标题被采纳。
func TestRunTitleAgent_RejectedThenRetried(t *testing.T) {
	fake := &sequentialFakeProvider{
		callerName: "architect",
		jsonResponses: []string{
			titleJSON("布里格斯农场赔了三栏羊"),
			titleJSON("布里格斯农场的羊圈"),
		},
	}
	room := newTitleTestRoom("test-session-title-retry", fake, nil)
	draft := ScenarioDraft{Name: "农场的羊圈", Content: models.ScenarioContent{Setting: "布里格斯农场"}}

	title, err := runTitleAgent(context.Background(), room, &draft)
	if err != nil {
		t.Fatalf("runTitleAgent failed: %v", err)
	}
	if title != "布里格斯农场的羊圈" {
		t.Errorf("title = %q, want 重提后的合格标题", title)
	}
	if got := countTitleCalls(fake); got != 2 {
		t.Errorf("首个候选不合格应触发一次重写, 取标题调用次数 got %d, want 2", got)
	}
	// 重写指令须把具体原因回传给模型，而不是只说"不合格"
	lastMsgs := fake.recordedMessages[len(fake.recordedMessages)-1]
	lastContent := lastMsgs[len(lastMsgs)-1].Content
	if !strings.Contains(lastContent, "SYSTEM REJECT") || !strings.Contains(lastContent, "陈述句") {
		t.Errorf("重写指令未回传具体原因, got %q", lastContent)
	}
}

// NOTE: 重试用尽后不采用不合格标题，由开团设置保留原题。
func TestRunTitleAgent_RejectsInvalidCandidates(t *testing.T) {
	fake := &sequentialFakeProvider{
		callerName: "architect",
		jsonResponses: []string{
			titleJSON("深渊的低语"),
			titleJSON("阴影中的凝视"),
			titleJSON("码头失踪事件"),
		},
	}
	room := newTitleTestRoom("test-session-title-exhausted", fake, nil)
	draft := ScenarioDraft{Name: "农场的羊圈", Content: models.ScenarioContent{Setting: "布里格斯农场"}}

	title, err := runTitleAgent(context.Background(), room, &draft)
	if err == nil || title != "" {
		t.Error("重试用尽后不应采用无效候选")
	}
	if got := countTitleCalls(fake); got != maxTitleRetries {
		t.Errorf("取标题调用次数 got %d, want %d", got, maxTitleRetries)
	}
}

// NOTE: 无可用模型时返回错误，由调用方保留原题。
func TestRunTitleAgent_NoProviderAvailable(t *testing.T) {
	room := &scripterRoom{sessionID: "test-session-title-noprovider"}
	draft := ScenarioDraft{Name: "农场的羊圈", Content: models.ScenarioContent{Setting: "布里格斯农场"}}
	if _, err := runTitleAgent(context.Background(), room, &draft); err == nil {
		t.Fatal("architect/compiler 均不可用时应返回错误")
	}
}

// TestRunTitleAgent_BlacklistInjected 验证近期已有标题作为黑名单注入提示词，
// 且与黑名单重名的候选会被判据拦下重写。
func TestRunTitleAgent_BlacklistInjected(t *testing.T) {
	fake := &sequentialFakeProvider{
		callerName: "architect",
		jsonResponses: []string{
			titleJSON("马什家的账本"),
			titleJSON("布里格斯农场的羊圈"),
		},
	}
	room := newTitleTestRoom("test-session-title-blacklist", fake, []string{"马什家的账本"})
	draft := ScenarioDraft{Name: "农场的羊圈", Content: models.ScenarioContent{Setting: "布里格斯农场"}}

	title, err := runTitleAgent(context.Background(), room, &draft)
	if err != nil {
		t.Fatalf("runTitleAgent failed: %v", err)
	}
	if title != "布里格斯农场的羊圈" {
		t.Errorf("title = %q, 与黑名单重名的候选应被拦下", title)
	}
	firstUserMsg := fake.recordedMessages[0][1].Content
	if !strings.Contains(firstUserMsg, "<scenario_title_blacklist>") || !strings.Contains(firstUserMsg, "马什家的账本") {
		t.Errorf("取标题提示词未注入标题黑名单, got %q", firstUserMsg)
	}
}
