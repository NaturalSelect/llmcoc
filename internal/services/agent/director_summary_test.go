package agent

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
)

func summaryTestTurns(n int) []models.TranscriptTurn {
	var turns []models.TranscriptTurn
	for f := 1; f <= n; f++ {
		turns = append(turns, models.TranscriptTurn{
			Seq: f - 1, Floor: f, Unit: 1,
			Messages: []models.TranscriptMsg{
				{Role: "user", Content: fmt.Sprintf("<player_turn floor=%d>行动%d</player_turn>", f, f)},
				{Role: "assistant", ToolCalls: []models.TranscriptToolCall{
					{ID: fmt.Sprintf("u%d", f), Name: "update_characters", Arguments: `{}`},
					{ID: fmt.Sprintf("r%d", f), Name: "narrate", Arguments: fmt.Sprintf(`{"reply":"回复%d"}`, f)},
				}},
				{Role: "tool", ToolCallID: fmt.Sprintf("u%d", f), Content: fmt.Sprintf("HP变化%d", f)},
				{Role: "tool", ToolCallID: fmt.Sprintf("r%d", f), Content: "已发给玩家"},
			},
		})
	}
	return turns
}

func newSummaryTestManager(turns []models.TranscriptTurn, window int64, lastCtx int64) *ContextManager {
	cm := &ContextManager{
		sessionID: 90,
		agentKey:  "director",
		head:      cm0Head(),
		opts:      ContextOptions{Window: window, Strategy: TrimSummarize},
		data:      models.TranscriptData{NextSeq: len(turns), NextFloor: len(turns) + 1, Turns: turns},
	}
	if lastCtx > 0 {
		cm.data.Stats = []models.TurnCacheStat{{LastContextTokens: lastCtx}}
	}
	return cm
}

func cm0Head() []llm.ChatMessage { return []llm.ChatMessage{{Role: "system", Content: "sys"}} }

func TestMaybeCompact_BelowThresholdDoesNothing(t *testing.T) {
	initAgentTestDB(t)
	cm := newSummaryTestManager(summaryTestTurns(6), 100_000, 1_000)
	if cm.MaybeCompact(context.Background(), func(context.Context, []llm.ChatMessage) (string, error) {
		t.Fatal("未超阈值不应调用总结")
		return "", nil
	}) || len(cm.data.Turns) != 6 {
		t.Fatal("未超阈值不应改写历史")
	}
}

func TestMaybeCompact_WindowZeroNeverTriggers(t *testing.T) {
	cm := newSummaryTestManager(summaryTestTurns(6), 0, 999_999_999)
	if cm.MaybeCompact(context.Background(), func(context.Context, []llm.ChatMessage) (string, error) {
		t.Fatal("window=0 时不应调用总结")
		return "", nil
	}) {
		t.Fatal("window=0 时不应改写历史")
	}
}

func TestMaybeCompact_SummarizesOldestBeatsDownToLowWater(t *testing.T) {
	initAgentTestDB(t)
	turns := summaryTestTurns(6)
	var perTurn int64
	for _, tt := range turns {
		perTurn = max(perTurn, transcriptTurnRunes(tt))
	}
	// NOTE: 低水位约 1.75 个单元，只应保留最近 1 个单元。
	window := perTurn * 7 / 2
	cm := newSummaryTestManager(turns, window, perTurn*6+chatMessagesRuneCount(cm0Head()))

	var gotInput []llm.ChatMessage
	ok := cm.MaybeCompact(context.Background(), func(_ context.Context, in []llm.ChatMessage) (string, error) {
		gotInput = in
		return "前五个周期的摘要", nil
	})
	if !ok {
		t.Fatal("应改写历史")
	}
	if len(cm.data.Turns) != 2 {
		t.Fatalf("应为 1 个总结 + 1 个保留的单元, got %d: %+v", len(cm.data.Turns), cm.data.Turns)
	}
	s := cm.data.Turns[0]
	if s.Kind != "summary" || s.Messages[0].Role != "user" ||
		!strings.Contains(s.Messages[0].Content, `<story_so_far floors="1-5">`) ||
		!strings.Contains(s.Messages[0].Content, "前五个周期的摘要") {
		t.Errorf("总结 turn 错误: %+v", s)
	}
	if !reflect.DeepEqual(cm.data.Turns[1], turns[5]) {
		t.Error("应原样保留 floor 6")
	}
	want := append(cm0Head(), flattenTranscriptTurns(turns[:5])...)
	if len(gotInput) != len(want)+1 || !msgsEqualIgnoringBreakpoint(gotInput[:len(want)], want) {
		t.Error("总结只应收到 head、前五个周期的原生消息和末尾指令")
	}
	if saved := loadTranscript(t, 90, "director"); len(saved.Turns) != 2 || saved.Turns[0].Kind != "summary" {
		t.Errorf("总结后的历史应已落库: %+v", saved.Turns)
	}
	if cm.stat.CompactedTurns != 5 {
		t.Errorf("CompactedTurns = %d, want 5", cm.stat.CompactedTurns)
	}
	if last := cm.data.Stats[len(cm.data.Stats)-1].LastContextTokens; last >= perTurn*6 {
		t.Errorf("总结后应覆盖旧的 LastContextTokens，避免下个周期重复触发: %d", last)
	}
}

func TestMaybeCompact_MergesExistingSummaryIntoNewOne(t *testing.T) {
	initAgentTestDB(t)
	turns := append([]models.TranscriptTurn{{
		Kind:      "summary",
		Compacted: true,
		Messages:  []models.TranscriptMsg{{Role: "user", Content: "<story_so_far floors=\"1-2\">更早的摘要</story_so_far>"}},
	}}, summaryTestTurns(6)[2:]...)
	cm := newSummaryTestManager(turns, 1_000, 900)

	if !cm.MaybeCompact(context.Background(), func(_ context.Context, in []llm.ChatMessage) (string, error) {
		if in[len(cm.head)].Content != turns[0].Messages[0].Content {
			t.Error("已有总结应在 head 之后原样保留")
		}
		return "合并后的摘要", nil
	}) {
		t.Fatal("应改写历史")
	}
	if n := countKind(cm.data.Turns, "summary"); n != 1 || cm.data.Turns[0].Kind != "summary" {
		t.Errorf("总结 turn 应只有 1 个且在最前面: %+v", cm.data.Turns)
	}
}

func countKind(turns []models.TranscriptTurn, kind string) int {
	n := 0
	for _, t := range turns {
		if t.Kind == kind {
			n++
		}
	}
	return n
}

func TestMaybeCompact_OnlyASummaryDoesNothing(t *testing.T) {
	turns := []models.TranscriptTurn{{
		Kind: "summary", Compacted: true,
		Messages: []models.TranscriptMsg{{Role: "user", Content: "<story_so_far floors=\"1-2\">x</story_so_far>"}},
	}}
	cm := newSummaryTestManager(turns, 1_000, 900)
	if cm.MaybeCompact(context.Background(), func(context.Context, []llm.ChatMessage) (string, error) {
		t.Fatal("只有一个旧总结时不应再总结它")
		return "", nil
	}) {
		t.Fatal("不应改写历史")
	}
}

func TestMaybeCompact_FailureKeepsHistoryUnchanged(t *testing.T) {
	initAgentTestDB(t)
	cm := newSummaryTestManager(summaryTestTurns(6), 1_000, 900)
	before := len(cm.data.Turns)
	if cm.MaybeCompact(context.Background(), func(context.Context, []llm.ChatMessage) (string, error) {
		return "", errors.New("gateway down")
	}) {
		t.Fatal("总结失败不应报告已改写")
	}
	if len(cm.data.Turns) != before || countKind(cm.data.Turns, "summary") != 0 {
		t.Errorf("总结失败应保持原样: %+v", cm.data.Turns)
	}
}

func TestCompactHistory_NeverSplitsABeat(t *testing.T) {
	initAgentTestDB(t)
	mk := func(floor, unit int, tool, args string) models.TranscriptTurn {
		return models.TranscriptTurn{Floor: floor, Unit: unit, Messages: []models.TranscriptMsg{
			{Role: "assistant", ToolCalls: []models.TranscriptToolCall{{ID: tool, Name: tool, Arguments: args}}},
			{Role: "tool", ToolCallID: tool, Content: "ok"},
		}}
	}
	turns := []models.TranscriptTurn{
		mk(1, 1, "write", `{"direction":"拍1叙事"}`),
		mk(1, 2, "narrate", `{"reply":"拍1回复"}`),
		mk(1, 3, "write", `{"direction":"拍2叙事"}`),
		mk(1, 4, "narrate", `{"reply":"拍2回复"}`),
	}
	cm := newSummaryTestManager(turns, 1_000, 0)

	// NOTE: tokensPerRune 极大，任何保留的单元都放不进低水位，应取 limit 内最大的边界。
	changed, err := cm.compactHistory(context.Background(), func(_ context.Context, in []llm.ChatMessage) (string, error) {
		if !msgsEqualIgnoringBreakpoint(in[len(cm.head):len(in)-1], flattenTranscriptTurns(turns[:2])) {
			t.Error("limit=3 时只能总结第一拍，不能带上第二拍的 write")
		}
		return "摘要", nil
	}, 3, 1000, 0)
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if len(cm.data.Turns) != 3 || cm.data.Turns[0].Kind != "summary" || cm.data.Turns[1].Unit != 3 {
		t.Errorf("应为 总结 + 拍2 的两个单元: %+v", cm.data.Turns)
	}
}

func TestCompactHistory_RejectedResponseIsNotABoundary(t *testing.T) {
	initAgentTestDB(t)
	turns := []models.TranscriptTurn{
		{Floor: 1, Unit: 1, Messages: []models.TranscriptMsg{
			{Role: "assistant", ToolCalls: []models.TranscriptToolCall{{ID: "r", Name: "narrate", Arguments: `{"reply":"x"}`}}},
			{Role: "tool", ToolCallID: "r", Content: "SYSTEM REJECT: empty"},
		}},
		{Floor: 1, Unit: 2, Messages: []models.TranscriptMsg{
			{Role: "assistant", ToolCalls: []models.TranscriptToolCall{{ID: "w", Name: "write", Arguments: `{"direction":"d"}`}}},
			{Role: "tool", ToolCallID: "w", Content: "ok"},
		}},
	}
	cm := newSummaryTestManager(turns, 1_000, 0)
	changed, err := cm.compactHistory(context.Background(), func(context.Context, []llm.ChatMessage) (string, error) {
		t.Fatal("被拒绝的 narrate 不是拍边界，limit=1 内没有可切的位置")
		return "", nil
	}, 1, 1, 0)
	if err != nil || changed {
		t.Fatalf("changed=%v err=%v, want false/nil", changed, err)
	}
}

func TestLegacyResponseCallStillClosesBeat(t *testing.T) {
	unit := models.TranscriptTurn{Floor: 1, Unit: 1, Messages: []models.TranscriptMsg{
		{Role: "assistant", ToolCalls: []models.TranscriptToolCall{{ID: "r", Name: "response", Arguments: `{"reply":"旧名回复"}`}}},
		{Role: "tool", ToolCallID: "r", Content: "已发给玩家"},
	}}
	if !turnClosesBeat(unit) {
		t.Error("老会话里名为 response 的调用仍应视为收尾了一拍")
	}
}

func TestDirectorSummarizer_RetriesAndExtractsTag(t *testing.T) {
	prov := &sequentialFakeProvider{toolResponses: []llm.ToolChatResult{
		{Content: "<summary>不能采纳</summary>", ToolCalls: []llm.ToolCall{ckCall("w", "write", `{}`)}},
		{Content: "没有标签的输出"},
		{Content: "前言\n<summary>\n  事件A\n事件B\n</summary>\n后记"},
	}}
	h := agentHandle{provider: prov, config: &models.AgentConfig{Role: models.AgentRoleDirectorNSFW}}
	cm := newSummaryTestManager(summaryTestTurns(1), 1_000, 900)
	msgs := directorSummaryFormat.messages(cm, cm.data.Turns)
	summarize := newSummarizer(h, h.cacheKey("1"), directorTools(false))
	got, err := summarize(t.Context(), msgs)
	if err != nil || got != "事件A\n事件B" {
		t.Fatalf("总结 = %q, err = %v", got, err)
	}
	if len(prov.recordedMessages) != 3 {
		t.Fatalf("应重试到第 3 次成功, calls=%d", len(prov.recordedMessages))
	}
	for i, sent := range prov.recordedMessages {
		if prov.recordedKeys[i] != "1:director_nsfw" || !reflect.DeepEqual(sent, msgs) || !reflect.DeepEqual(prov.recordedTools[i], prov.recordedTools[0]) {
			t.Errorf("第 %d 次请求改变了缓存键、消息或工具", i+1)
		}
	}
}

func TestDirectorSummarizer_GivesUpAfterMaxAttempts(t *testing.T) {
	prov := &sequentialFakeProvider{toolResponses: []llm.ToolChatResult{{Content: "a"}, {Content: "b"}, {Content: "c"}, {Content: "<summary>late</summary>"}}}
	summarize := newSummarizer(agentHandle{provider: prov}, "1:director", directorTools(false))
	if _, err := summarize(t.Context(), cm0Head()); err == nil {
		t.Fatal("连续 3 次没有标签应失败")
	}
	if len(prov.recordedMessages) != summaryMaxAttempts {
		t.Errorf("calls=%d, want %d", len(prov.recordedMessages), summaryMaxAttempts)
	}
}

func TestDirectorSummarizer_StopsOnCancelledContext(t *testing.T) {
	prov := &sequentialFakeProvider{}
	summarize := newSummarizer(agentHandle{provider: prov}, "1:director", directorTools(false))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := summarize(ctx, cm0Head()); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if len(prov.recordedMessages) != 0 {
		t.Error("已取消时不应调用 provider")
	}
}

func TestDirectorSummary_UsesSameHistoryAsBuild(t *testing.T) {
	prose, ok := attachWriterOutput("已发布", "走廊尽头的灯忽明忽暗。")
	if !ok {
		t.Fatal("attachWriterOutput 应成功")
	}
	turns := []models.TranscriptTurn{
		{Messages: []models.TranscriptMsg{{Role: "user", Content: "老会话的扁平历史文本"}}},
		reasoningTurn("", "dir"),
		reasoningTurn(string(models.AgentRoleDirectorNSFW), "nsfw"),
		{Messages: []models.TranscriptMsg{
			{Role: "user", Content: "<system-reminder>开场提醒</system-reminder>"},
			{Role: "assistant", ToolCalls: []models.TranscriptToolCall{
				{ID: "a", Name: "narrate", Arguments: `{"reply":"被拒绝的回复"}`},
				{ID: "b", Name: "write", Arguments: `{"direction":"走廊很暗"}`},
				{ID: "c", Name: "act_npc", Arguments: `{"npc_name":"老管家"}`},
				{ID: "d", Name: "check_rule", Arguments: `{}`},
			}},
			{Role: "tool", ToolCallID: "a", Content: "SYSTEM REJECT: options"},
			{Role: "tool", ToolCallID: "b", Content: prose},
			{Role: "tool", ToolCallID: "c", Content: "管家低声说他什么也没看见"},
			{Role: "tool", ToolCallID: "d", Content: "规则原文"},
		}},
	}
	cm := newSummaryTestManager(turns, 1_000, 900)
	cm.opts.StripForeignReasoning = true
	want := cm.Build()
	got := directorSummaryFormat.messages(cm, turns)
	if len(got) != len(want)+1 || !reflect.DeepEqual(got[:len(want)], want) {
		t.Fatal("总结应复用原生历史，包括旧版工具、拒绝回执、正文、提醒和缓存断点")
	}
	if !hasReasoning(got[2]) || hasReasoning(got[3]) {
		t.Error("总结应保留本模型的推理，去掉其他模型的推理和签名")
	}
}
