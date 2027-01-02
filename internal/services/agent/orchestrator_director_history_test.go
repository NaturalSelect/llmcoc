// NOTE: orchestrator_director_history_test.go 用一个只返回终止性ask_players调用的假
// Provider,端到端跑run()两轮,验证Director跨轮ContextManager(context_transcript.go)
// 的核心回归行为:①下一轮第1次调用收到的msgs,以上一轮最后一次调用的msgs+其assistant
// 输出为逐字段相同的前缀(发送版=归档版,prompt cache前缀跨轮稳定);②reasoning在下一轮
// 仍然原样保留;③超阈值时较早的拍被LLM总结成<story_so_far>单元,而不是被确定性剥离或
// 整轮丢弃;④CacheBreakpoint只打在head末尾和上一轮末尾;⑤round<=1硬失败
// 不落库,transcript保持不变。不涉及真实游戏业务逻辑,ask_players之外的工具都不会被调用。
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
)

// directorHistoryFakeProvider 只实现ChatWithTools:每次调用都记录收到的msgs快照,
// 返回一个终止性的ask_players工具调用(question/tool_call_id里嵌入调用序号,便于断言
// 区分是哪一轮产生的),并附带用例配置好的usage/reasoning,用于驱动阈值判断与
// reasoning透传断言。failFirstCall非nil时下一次调用直接返回该error,不产生任何
// assistant消息,用于模拟round<=1硬失败。
type directorHistoryFakeProvider struct {
	mu              sync.Mutex
	calls           [][]llm.ChatMessage
	usage           llm.Usage
	reasoningBlocks []llm.ReasoningBlock
	reasoning       string
	failFirstCall   error
}

func (p *directorHistoryFakeProvider) Chat(context.Context, string, []llm.ChatMessage) (string, error) {
	return "", errors.New("directorHistoryFakeProvider: Chat not supported")
}

func (p *directorHistoryFakeProvider) ChatStream(context.Context, string, []llm.ChatMessage, []llm.ToolDefinition) (<-chan string, <-chan error, error) {
	return nil, nil, fmt.Errorf("directorHistoryFakeProvider: ChatStream not supported")
}

func (p *directorHistoryFakeProvider) JsonChat(context.Context, string, []llm.ChatMessage) (string, error) {
	return "", nil
}

// resultFor 构造第n次调用(1-indexed)应该返回的ToolChatResult;测试断言复用同一个
// 方法构造期望值,避免与ChatWithTools内部拼装逻辑重复一份容易失步的字符串格式化。
func (p *directorHistoryFakeProvider) resultFor(n int) llm.ToolChatResult {
	args, _ := json.Marshal(map[string]any{"targets": []string{"甲"}, "question": fmt.Sprintf("KP回复第%d次调用", n)})
	return llm.ToolChatResult{
		ToolCalls:       []llm.ToolCall{{ID: fmt.Sprintf("call-%d", n), Name: string(ToolAskPlayers), Arguments: string(args)}},
		ReasoningBlocks: p.reasoningBlocks,
		Reasoning:       p.reasoning,
		Usage:           p.usage,
	}
}

func (p *directorHistoryFakeProvider) ChatWithTools(_ context.Context, _ string, msgs []llm.ChatMessage, _ []llm.ToolDefinition) (llm.ToolChatResult, error) {
	p.mu.Lock()
	n := len(p.calls) + 1
	p.calls = append(p.calls, append([]llm.ChatMessage(nil), msgs...))
	failErr := p.failFirstCall
	p.mu.Unlock()

	// NOTE: failFirstCall一旦设置就对"下一次"调用生效(不要求是全局第1次调用)，
	// 用于模拟某一次run()内round<=1硬失败——调用方在两次run()之间设置该字段。
	if failErr != nil {
		return llm.ToolChatResult{}, failErr
	}
	return p.resultFor(n), nil
}

func (p *directorHistoryFakeProvider) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.calls)
}

func (p *directorHistoryFakeProvider) msgsAt(i int) []llm.ChatMessage {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls[i]
}

var _ llm.Provider = (*directorHistoryFakeProvider)(nil)

// newDirectorRunGctx 构造一次run()所需的最小GameContext。round既是本轮
// gctx.Session.TurnRound,也是持久化后TranscriptTurn.Round的取值。
func newDirectorRunGctx(sessionID uint, round int, userInput string) GameContext {
	session := plannedTestSession(sessionID)
	session.TurnRound = round
	session.Players = []models.SessionPlayer{{UserID: 1, CharacterCard: models.CharacterCard{Name: "甲"}}}
	return GameContext{
		Session:   session,
		UserInput: userInput,
		UserName:  "玩家甲",
	}
}

// setDirectorFakeHandle 把只含一个Director假provider的agentHandle塞进sessionAgents
// 缓存,绕开batchLoadAgents真实查DB/校验Provider绑定的路径。
func setDirectorFakeHandle(t *testing.T, sessionID uint, prov llm.Provider, contextWindow int) {
	t.Helper()
	sessionAgents.Store(sessionID, map[models.AgentRole]agentHandle{
		models.AgentRoleDirector: {provider: prov, config: &models.AgentConfig{Role: models.AgentRoleDirector, IsActive: true, ContextWindow: contextWindow}, enabled: true},
	})
	t.Cleanup(func() { deleteCachedAgents(sessionID) })
}

// loadTranscript 读取(session_id, agent_key)对应的持久化TranscriptData,不存在时
// 直接Fatal——调用方应仅在预期已经Commit过的场景下使用。
func loadTranscript(t *testing.T, sessionID uint, agentKey string) models.TranscriptData {
	t.Helper()
	rec, found, err := models.LoadTranscript(sessionID, agentKey)
	if err != nil || !found {
		t.Fatalf("load agent transcript(session=%d agent_key=%s): found=%v err=%v", sessionID, agentKey, found, err)
	}
	return rec.Data.Data
}

// TestRun_DirectorContextPrefixStableAcrossTurns 是本次重设计的核心回归测试:
// 验证ContextManager让"发送版=归档版",上一轮的原生assistant输出(含tool_calls与
// reasoning)原样出现在下一轮请求的固定位置上,且CacheBreakpoint只打在head末尾与
// 上一轮末尾——这三点共同保证Anthropic prompt cache前缀能跨轮命中。
func TestRun_DirectorContextPrefixStableAcrossTurns(t *testing.T) {
	initAgentTestDB(t)
	const sessionID = 101
	if err := models.DB.Create(&models.GameSession{ID: sessionID}).Error; err != nil {
		t.Fatalf("create session: %v", err)
	}
	prov := &directorHistoryFakeProvider{
		reasoningBlocks: []llm.ReasoningBlock{{Type: "thinking", Text: "turn1密谈推理", Signature: "sig-turn1"}},
	}
	setDirectorFakeHandle(t, sessionID, prov, 0) // window=0:不触发trim,只验证前缀稳定性

	if _, err := run(context.Background(), newDirectorRunGctx(sessionID, 1, "我环顾四周")); err != nil {
		t.Fatalf("run() turn1: %v", err)
	}
	if _, err := run(context.Background(), newDirectorRunGctx(sessionID, 2, "我继续调查")); err != nil {
		t.Fatalf("run() turn2: %v", err)
	}
	if got := prov.callCount(); got != 2 {
		t.Fatalf("provider call count = %d, want 2(每轮1次工具调用即以ask_players结束)", got)
	}

	turn1Msgs := prov.msgsAt(0)
	turn2Msgs := prov.msgsAt(1)

	// ①核心断言:turn2第1次调用收到的msgs,前 len(turn1Msgs)+1 条应与
	// "turn1Msgs + turn1产出的assistant消息"逐字段相同(CacheBreakpoint是位置相关的
	// 标记,不属于"内容"本身,单独在下面④里断言,这里比较前先清零两侧再比较)。
	turn1Result := prov.resultFor(1)
	wantAssistant := llm.ChatMessage{
		Role:            "assistant",
		Content:         turn1Result.Content,
		ToolCalls:       turn1Result.ToolCalls,
		ReasoningBlocks: turn1Result.ReasoningBlocks,
		Reasoning:       turn1Result.Reasoning,
	}
	wantPrefix := append(append([]llm.ChatMessage(nil), turn1Msgs...), wantAssistant)
	if len(turn2Msgs) < len(wantPrefix) {
		t.Fatalf("turn2Msgs长度%d应不小于期望前缀长度%d", len(turn2Msgs), len(wantPrefix))
	}
	for i, want := range wantPrefix {
		got := turn2Msgs[i]
		got.CacheBreakpoint = false
		want.CacheBreakpoint = false
		if !reflect.DeepEqual(got, want) {
			t.Errorf("turn2Msgs[%d]与期望前缀不一致:\ngot  %+v\nwant %+v", i, got, want)
		}
	}

	// ②reasoning在第2轮仍然原样存在(上面的DeepEqual已经隐含覆盖了这一点,这里再
	// 显式断言一次,防止将来误改比较逻辑导致这条关键属性被悄悄漏检)。
	assistantInTurn2 := turn2Msgs[len(turn1Msgs)]
	if len(assistantInTurn2.ReasoningBlocks) == 0 || assistantInTurn2.ReasoningBlocks[0].Text != "turn1密谈推理" {
		t.Errorf("turn2收到的历史里,turn1的reasoning应原样保留,got %+v", assistantInTurn2.ReasoningBlocks)
	}

	// ④CacheBreakpoint只打在head末尾(system+手册+scenario的scenario消息)与上一轮末尾
	// (turn1归档的最后一条消息,即ask_players对应的tool结果消息)。head长度固定为3
	// (见buildKPHead:system+手册+scenario);turn1归档的历史长度为4
	// (buildKPTurnOpening的2条opening消息 + assistant + tool结果)。
	const headLen = 3
	const turn1HistoryLen = 4
	for i, m := range turn2Msgs {
		want := i == headLen-1 || i == headLen+turn1HistoryLen-1
		if m.CacheBreakpoint != want {
			t.Errorf("turn2Msgs[%d].CacheBreakpoint=%v, want %v", i, m.CacheBreakpoint, want)
		}
	}
}

func assertDirectorSummaryPrefix(t *testing.T, prov *sequentialFakeProvider, idx int, want []llm.ChatMessage) {
	t.Helper()
	if prov.recordedKeys[idx] != prov.recordedKeys[idx-1] || strings.HasSuffix(prov.recordedKeys[idx], ":summary") {
		t.Errorf("总结与主持的缓存键不一致: %v", prov.recordedKeys)
	}
	if len(prov.recordedTools[idx]) == 0 || !reflect.DeepEqual(prov.recordedTools[idx], prov.recordedTools[idx-1]) {
		t.Error("总结必须沿用主持时的工具声明和顺序")
	}
	msgs := prov.recordedMessages[idx]
	if len(msgs) != len(want)+1 || !msgsEqualIgnoringBreakpoint(msgs[:len(want)], want) {
		t.Fatalf("总结必须原样复用截至切点的消息，只在末尾追加指令: got %d 条, want %d 条", len(msgs), len(want)+1)
	}
	for i, m := range msgs {
		if m.CacheBreakpoint != (i == 2 || i == len(want)-1) {
			t.Errorf("总结消息 %d 的缓存断点错误", i)
		}
	}
	if last := msgs[len(want)]; last.Role != "user" || last.Content != directorSummaryPrompt {
		t.Error("总结指令应单独放在末尾")
	}
}

// TestRun_DirectorSummarizesOldBeatsWhenOverThreshold 验证③:超过Window阈值时，下一个周期开始前
// 较早的单元被LLM总结成一个<story_so_far>单元放在最前面，而不是被确定性剥离或整轮丢弃。
// 保留下来的单元原样不变，周期里发给模型的第1次调用以head+总结+保留单元为前缀。
func TestRun_DirectorSummarizesOldBeatsWhenOverThreshold(t *testing.T) {
	initAgentTestDB(t)
	const sessionID = 102
	if err := models.DB.Create(&models.GameSession{ID: sessionID}).Error; err != nil {
		t.Fatalf("create session: %v", err)
	}
	responses := &directorHistoryFakeProvider{
		usage:           llm.Usage{PromptTokens: 100},
		reasoningBlocks: []llm.ReasoningBlock{{Type: "thinking", Text: "推理", Signature: "sig"}},
	}
	second := responses.resultFor(2)
	second.Usage.PromptTokens = 900
	prov := &sequentialFakeProvider{toolResponses: []llm.ToolChatResult{
		responses.resultFor(1), second, {Content: "<summary>前两个周期发生了很多事</summary>"},
		{Content: `{"records":[]}`}, responses.resultFor(3),
	}}
	setDirectorFakeHandle(t, sessionID, prov, 1000)

	for round := 1; round <= 2; round++ {
		if _, err := Run(context.Background(), newDirectorRunGctx(sessionID, round, fmt.Sprintf("第%d轮输入", round))); err != nil {
			t.Fatalf("run() turn%d: %v", round, err)
		}
	}
	before := loadTranscript(t, sessionID, "director").Turns
	if _, err := Run(context.Background(), newDirectorRunGctx(sessionID, 3, "第三轮输入")); err != nil {
		t.Fatalf("run() turn3: %v", err)
	}

	turns := loadTranscript(t, sessionID, "director").Turns
	if len(prov.recordedMessages) != 5 {
		t.Fatalf("应有三次主持调用、一次总结和一次日记提取，实际缓存键: %v", prov.recordedKeys)
	}
	const headLen = 3
	prefix := append([]llm.ChatMessage(nil), prov.recordedMessages[1]...)
	prefix = append(prefix, flattenTranscriptTurns(before[1:])[2:]...)
	for i := range prefix {
		if strings.HasPrefix(prefix[i].Content, kpHintOpen) {
			_, prefix[i].Content, _ = strings.Cut(prefix[i].Content, kpHintClose)
		}
		if prefix[i].Role == "assistant" {
			prefix[i].Content, prefix[i].Reasoning, prefix[i].ReasoningBlocks = "", "", nil
		}
	}
	assertDirectorSummaryPrefix(t, prov, 2, prefix)
	assertDiaryPrefix(t, prov, 2)
	if turns[0].Kind != "summary" || !strings.Contains(turns[0].Messages[0].Content, "前两个周期发生了很多事") {
		t.Fatalf("历史最前面应是总结单元, got %+v", turns[0])
	}
	if !strings.HasPrefix(turns[0].Messages[0].Content, hintSummaryPrefix) {
		t.Errorf("总结应以<story_so_far>包裹: %q", turns[0].Messages[0].Content)
	}
	if countKind(turns, "summary") != 1 {
		t.Errorf("总结单元应只有1个: %+v", turns)
	}
	last := turns[len(turns)-1]
	if last.Round != 3 || last.Compacted {
		t.Errorf("最近一个周期的单元应原样保留, got %+v", last)
	}
	for _, turn := range turns[1:] {
		if turn.Compacted {
			t.Errorf("总结之后保留的单元不应被改写, got %+v", turn)
		}
		for _, m := range turn.Messages {
			if strings.Contains(m.Content, "<trimmed_tool_calls") {
				t.Errorf("不应再生成剥离标记, got %q", m.Content)
			}
		}
	}

	sent := prov.recordedMessages[4]
	if !reflect.DeepEqual(sent[:headLen], prefix[:headLen]) {
		t.Error("总结后的首次主持调用必须保持 head 不变")
	}
	if len(sent) <= headLen || !strings.HasPrefix(sent[headLen].Content, "<story_so_far") {
		t.Fatalf("head之后应紧跟总结: %+v", sent[:min(len(sent), headLen+1)])
	}
}

// TestRun_DirectorHardFailureLeavesTranscriptUnchanged 验证⑤:round<=1的硬失败
// (第1轮ChatWithTools直接报错,尚未取得任何进展)不应该调用Commit,已持久化的
// transcript要保持字节不变;全新会话上round<=1直接失败时,也不应该创建任何
// transcript记录。
func TestRun_DirectorHardFailureLeavesTranscriptUnchanged(t *testing.T) {
	initAgentTestDB(t)
	const sessionID = 103
	if err := models.DB.Create(&models.GameSession{ID: sessionID}).Error; err != nil {
		t.Fatalf("create session: %v", err)
	}
	prov := &directorHistoryFakeProvider{}
	setDirectorFakeHandle(t, sessionID, prov, 0)

	if _, err := run(context.Background(), newDirectorRunGctx(sessionID, 1, "第一轮输入")); err != nil {
		t.Fatalf("run() turn1: %v", err)
	}
	before := loadTranscript(t, sessionID, "director")

	prov.failFirstCall = errors.New("网关超时")
	if _, err := run(context.Background(), newDirectorRunGctx(sessionID, 2, "第二轮输入")); err == nil {
		t.Fatal("run() turn2 应因round<=1硬失败返回错误")
	}
	after := loadTranscript(t, sessionID, "director")
	if !reflect.DeepEqual(before, after) {
		t.Errorf("round<=1硬失败不应触碰transcript:\nbefore %+v\nafter  %+v", before, after)
	}

	const freshSessionID = 104
	if err := models.DB.Create(&models.GameSession{ID: freshSessionID}).Error; err != nil {
		t.Fatalf("create session: %v", err)
	}
	failProv := &directorHistoryFakeProvider{failFirstCall: errors.New("网关超时")}
	setDirectorFakeHandle(t, freshSessionID, failProv, 0)
	if _, err := run(context.Background(), newDirectorRunGctx(freshSessionID, 1, "输入")); err == nil {
		t.Fatal("run() 应因round<=1硬失败返回错误")
	}
	var count int64
	models.DB.Model(&models.AgentTranscript{}).Where("session_id = ?", freshSessionID).Count(&count)
	if count != 0 {
		t.Errorf("round<=1硬失败不应创建transcript记录,got count=%d", count)
	}
}
