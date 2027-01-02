// scripter_conversation_test.go 覆盖 scripterConversation 消息链复用原语的核心行为：
// append/markDraft/supersedePriorDrafts 对历史成稿的原地替换、runeLen 统计、reset
// 降级重建、branch 的三索引切片隔离，以及续接时只统计新增消息。
package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/llmcoc/server/internal/services/llm"
)

func TestScripterConversation_SupersedePriorDrafts(t *testing.T) {
	c := newScripterConversation(
		llm.ChatMessage{Role: "system", Content: "system prompt"},
	)
	c.append(llm.ChatMessage{Role: "assistant", Content: "第一版正文"})
	c.markDraft()
	c.append(llm.ChatMessage{Role: "user", Content: "must_fix: 修一下"})
	c.append(llm.ChatMessage{Role: "assistant", Content: "第二版正文"})
	c.markDraft()

	c.supersedePriorDrafts()

	if c.msgs[1].Content != scripterDraftSupersededPlaceholder {
		t.Errorf("旧版正文应被替换为占位符，实际 = %q", c.msgs[1].Content)
	}
	if c.msgs[3].Content != "第二版正文" {
		t.Errorf("最新一版正文不应被替换，实际 = %q", c.msgs[3].Content)
	}
}

func TestScripterConversation_SupersedePriorDrafts_SingleDraftNoop(t *testing.T) {
	c := newScripterConversation()
	c.append(llm.ChatMessage{Role: "assistant", Content: "唯一一版正文"})
	c.markDraft()

	c.supersedePriorDrafts()

	if c.msgs[0].Content != "唯一一版正文" {
		t.Errorf("只有一版成稿时不应替换，实际 = %q", c.msgs[0].Content)
	}
}

func TestScripterConversation_RuneLen(t *testing.T) {
	c := newScripterConversation(
		llm.ChatMessage{Role: "system", Content: "12345"},
	)
	c.append(llm.ChatMessage{
		Role: "assistant",
		ToolCalls: []llm.ToolCall{
			{Name: "ask_lawyer", Arguments: `{"question":"食尸鬼"}`},
		},
	})
	want := len([]rune("12345")) + len([]rune(`{"question":"食尸鬼"}`))
	if got := c.runeLen(); got != want {
		t.Errorf("runeLen() = %d, want %d", got, want)
	}
}

func TestScripterConversation_Reset(t *testing.T) {
	c := newScripterConversation(llm.ChatMessage{Role: "system", Content: "old"})
	c.append(llm.ChatMessage{Role: "assistant", Content: "old draft"})
	c.markDraft()
	c.logged = 2

	c.reset(llm.ChatMessage{Role: "system", Content: "new"})

	if len(c.msgs) != 1 || c.msgs[0].Content != "new" {
		t.Errorf("reset后消息链应只含新消息, msgs = %v", c.msgs)
	}
	if c.logged != 0 {
		t.Errorf("reset后logged应清零, got %d", c.logged)
	}
	if len(c.draftIdxs) != 0 {
		t.Errorf("reset后draftIdxs应清空, got %v", c.draftIdxs)
	}
}

// TestScripterConversation_BranchIsolation 验证 branch 使用三索引切片钉死容量：
// 分支上的追加不影响原链，原链后续追加也不会因共享底层数组而覆盖分支已写入的内容。
func TestScripterConversation_BranchIsolation(t *testing.T) {
	c := newScripterConversation(
		llm.ChatMessage{Role: "system", Content: "system"},
		llm.ChatMessage{Role: "user", Content: "user"},
	)
	b := c.branch()

	b.append(llm.ChatMessage{Role: "assistant", Content: "branch-only"})
	if len(c.msgs) != 2 {
		t.Errorf("分支追加不应影响原链长度, got %d", len(c.msgs))
	}

	c.append(llm.ChatMessage{Role: "assistant", Content: "main-chain"})
	if b.msgs[2].Content != "branch-only" {
		t.Errorf("原链追加不应覆盖分支已写入的内容, branch msg[2] = %q", b.msgs[2].Content)
	}
}

func TestRoomConversationIsolationAndEviction(t *testing.T) {
	const first, second = 371, 372
	t.Cleanup(ClearAllCachedAgents)
	director := roomConversation(first, "director")
	nsfw := roomConversation(first, "director_nsfw")
	companion := roomConversation(first, "companion")
	otherRoom := roomConversation(second, "director")
	if director != roomConversation(first, "director") {
		t.Fatal("the same room and role must retain its continuation")
	}
	if director == nsfw || director == companion || nsfw == companion || director == otherRoom {
		t.Fatal("sharing a provider must not share continuation state across rooms or roles")
	}
	deleteCachedAgents(first)
	if director == roomConversation(first, "director") || companion == roomConversation(first, "companion") {
		t.Fatal("ending a room must discard all its continuation state")
	}
	if otherRoom != roomConversation(second, "director") {
		t.Fatal("ending another room must not discard this room's continuation")
	}
	ClearAllCachedAgents()
	if otherRoom == roomConversation(second, "director") {
		t.Fatal("clearing agent configuration must discard continuation in every room")
	}
}

// NOTE: 通过真实循环验证对话续接时只记录新增消息数，不记录内容。
func TestScripterConversation_Record(t *testing.T) {
	logbook := newScripterGenerationLog("sess")
	ctx := contextWithScripterGenerationLog(context.Background(), logbook)

	c := newScripterConversation(
		llm.ChatMessage{Role: "system", Content: "system prompt"},
		llm.ChatMessage{Role: "user", Content: "first user turn"},
	)
	fake := &sequentialFakeProvider{toolResponses: []llm.ToolChatResult{{Content: "第一版私稿"}, {Content: "修订私稿"}}}
	for i, stage := range []string{"stage_one", "stage_two"} {
		if i == 1 {
			c.append(llm.ChatMessage{Role: "user", Content: "second user turn"})
		}
		_, err := runToolLoop(ctx, toolLoopOptions{
			handle: agentHandle{provider: fake}, conv: c, stage: stage, maxRounds: 1,
			onPlainText: func(string) (bool, string) { return true, "" },
		})
		if err != nil || c.logged != len(c.msgs) {
			t.Fatalf("记录调用失败：%v，计数游标 %d", err, c.logged)
		}
	}

	text := logbook.text()
	if !strings.Contains(text, "stage_one_round_1，新增消息 2 条") || !strings.Contains(text, "stage_two_round_1，新增消息 1 条") {
		t.Error("两轮应分别记录两条和一条新增消息")
	}
	if strings.Contains(text, "user turn") || strings.Contains(text, "私稿") {
		t.Error("日志不得保存输入或输出正文")
	}
}
