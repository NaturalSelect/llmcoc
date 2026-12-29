// NOTE: director_summary.go 实现 Director 历史唯一的压缩手段：把较早的发布单元连同已有总结，用 Director
// 自己的 provider 总结成一个 Kind="summary" 的 turn 放在最前面。历史单元本身从不被确定性地剥离或丢弃，
// 因为单元里有已经生效的结算。切点只落在"拍"的边界上（两条 kp/ask 消息之间），当前周期的单元永远不被总结。
// 总结流程本身（compactHistory / MaybeCompact / CompactInFloor）与角色无关：切点、渲染和包裹标签由
// summaryFormat 决定，AI 陪玩换了一套（companion_summary.go）。
package agent

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
)

const summaryMaxAttempts = 3

// ErrContextFull 表示 floor 进行中，总结之后上下文仍然超过窗口阈值（当前周期本身过长，或总结失败），
// 本次发言需要先结束，下一个周期开始时再总结后续跑。
var ErrContextFull = errors.New("director context is full")

var directorSummaryPrompt = "<compact_history>\n" + kpSummaryPrompt + "</compact_history>"

var summaryTagPattern = regexp.MustCompile(`(?s)<summary>(.*?)</summary>`)

type summarizeFunc func(ctx context.Context, msgs []llm.ChatMessage) (string, error)

// summaryFormat 决定 compactHistory 怎么切分、渲染和包裹一份总结。
type summaryFormat struct {
	// boundary 报告在 turns[:b] 与 turns[b:] 之间切开是否合法（1<=b<=len(turns)）。
	boundary func(turns []models.TranscriptTurn, b int) bool
	messages func(c *ContextManager, turns []models.TranscriptTurn) []llm.ChatMessage
	// wrap 把 LLM 返回的总结正文包成历史里那条 user 消息的内容。
	wrap func(turns []models.TranscriptTurn, text string) string
}

var directorSummaryFormat = &summaryFormat{
	boundary: beatBoundaryAt,
	messages: func(c *ContextManager, turns []models.TranscriptTurn) []llm.ChatMessage {
		msgs := c.messagesWithHistory(turns, llm.ChatMessage{Role: "user", Content: directorSummaryPrompt})
		redactKeeperContext(msgs)
		return msgs
	},
	wrap: func(turns []models.TranscriptTurn, text string) string {
		first, last := summaryFloorRange(turns)
		return fmt.Sprintf("%sfloors=\"%d-%d\">\n%s\n</story_so_far>", directorSummaryPrefix(turns), first, last, text)
	},
}

// summaryFormat 返回本管理器用的总结格式，没有指定时是 Director 的。
func (c *ContextManager) summaryFormat() *summaryFormat {
	if c.opts.Summary != nil {
		return c.opts.Summary
	}
	return directorSummaryFormat
}

func newSummarizer(h agentHandle, cacheKey string, tools []scripterTool) summarizeFunc {
	return func(ctx context.Context, msgs []llm.ChatMessage) (string, error) {
		if h.provider == nil {
			return "", fmt.Errorf("%s provider unavailable", h.roleName())
		}
		defs, _, _ := buildToolState(tools)
		var lastErr error
		for attempt := 1; attempt <= summaryMaxAttempts; attempt++ {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			out, err := requestReadOnlyText(ctx, h.provider, cacheKey, msgs, defs)
			if err != nil {
				lastErr = err
				continue
			}
			m := summaryTagPattern.FindStringSubmatch(out)
			if m == nil || strings.TrimSpace(m[1]) == "" {
				lastErr = errors.New("summary missing <summary> block")
				continue
			}
			return strings.TrimSpace(m[1]), nil
		}
		return "", lastErr
	}
}

func requestReadOnlyText(ctx context.Context, provider llm.Provider, cacheKey string, msgs []llm.ChatMessage, tools []llm.ToolDefinition) (string, error) {
	if len(tools) == 0 {
		return provider.Chat(ctx, cacheKey, msgs)
	}
	// NOTE: 改动工具声明或 tool_choice 会破坏前缀缓存。归档只读，绝不分发返回的工具调用。
	result, err := provider.ChatWithTools(ctx, cacheKey, msgs, tools)
	if err != nil {
		return "", err
	}
	if len(result.ToolCalls) > 0 {
		return "", errors.New("unexpected tool call during read-only request")
	}
	return result.Content, nil
}

// turnHasToolCalls 报告单元里是否有带工具调用的 assistant 消息；没有的是老会话播种的纯文本历史。
func turnHasToolCalls(t models.TranscriptTurn) bool {
	for _, m := range t.Messages {
		if m.Role == "assistant" && len(m.ToolCalls) > 0 {
			return true
		}
	}
	return false
}

// beatBoundaryAt 报告在 turns[:b] 与 turns[b:] 之间切开是否落在"拍"的边界上（1<=b<=len(turns)）。
// 一拍是两条 kp/ask 消息之间的所有单元，总结只能整拍整拍地处理，否则同一拍的正文和发言会被拆开。
func beatBoundaryAt(turns []models.TranscriptTurn, b int) bool {
	if b < 1 || b > len(turns) {
		return false
	}
	prev := turns[b-1]
	if b == len(turns) || prev.Kind == "summary" || !turnHasToolCalls(prev) || turns[b].Floor != prev.Floor {
		return true
	}
	return turnClosesBeat(prev)
}

// turnClosesBeat 报告单元里是否有未被拒绝的 narrate/ask_players/end_game，即这个单元收尾了一拍。
func turnClosesBeat(t models.TranscriptTurn) bool {
	results := make(map[string]string)
	for _, m := range t.Messages {
		if m.Role == "tool" {
			results[m.ToolCallID] = m.Content
		}
	}
	for _, m := range t.Messages {
		for _, tc := range m.ToolCalls {
			switch ToolCallType(tc.Name) {
			case ToolNarrate, ToolLegacyResponse, ToolAskPlayers, ToolEndGame:
				if !isToolRejected(results[tc.ID]) {
					return true
				}
			}
		}
	}
	return false
}

// compactHistory 把 c.data.Turns[:b] 总结成一个 summary 单元，b 是 (0,limit] 内的拍边界：
// 优先取"保留的部分 + fixedTokens 不超过窗口一半"的最小 b（低水位，与 trimTranscriptTurns 一致），
// 没有满足的就取最大的边界。tokensPerRune 把保留部分的字符数折算成 token，fixedTokens 是 head 和
// 未落库尾巴的估算量。没有可切的边界、或可总结的部分只有一个旧总结时什么都不做。
func (c *ContextManager) compactHistory(ctx context.Context, summarize summarizeFunc, limit int, tokensPerRune float64, fixedTokens int64) (bool, error) {
	if summarize == nil || c.opts.Window <= 0 {
		return false, nil
	}
	limit = min(limit, len(c.data.Turns))
	lowWater := float64(c.opts.Window) / 2
	format := c.summaryFormat()

	cut := 0
	for b := 1; b <= limit; b++ {
		if !format.boundary(c.data.Turns, b) {
			continue
		}
		cut = b
		var keptRunes int64
		for _, t := range c.data.Turns[b:] {
			keptRunes += transcriptTurnRunes(t)
		}
		if float64(fixedTokens)+float64(keptRunes)*tokensPerRune <= lowWater {
			break
		}
	}
	if cut == 0 || (cut == 1 && c.data.Turns[0].Kind == "summary") {
		return false, nil
	}

	msgs := format.messages(c, c.data.Turns[:cut])
	text, err := summarize(ctx, msgs)
	if err != nil {
		return false, err
	}
	summary := models.TranscriptTurn{
		Seq:  c.data.Turns[0].Seq,
		Kind: "summary",
		Messages: []models.TranscriptMsg{{
			Role:    "user",
			Content: format.wrap(c.data.Turns[:cut], text),
		}},
		Compacted: true,
	}
	if a := c.opts.Archive; a != nil {
		// NOTE: 总结成功才提取一次。复用同一切点的前缀，替换末尾指令，草稿和总结同一行提交。
		a.extractDiaries(ctx, msgs[:len(msgs)-1])
		summary.NPCDiaryDrafts = a.drafts
	}
	rest := append([]models.TranscriptTurn(nil), c.data.Turns[cut:]...)
	c.data.Turns = append([]models.TranscriptTurn{summary}, rest...)
	c.stat.CompactedTurns += cut
	c.save()
	return true, nil
}

// MaybeCompact 在新周期的 Build 之前调用：估算用量超过阈值时，把较早的拍总结掉，直到估算降到窗口的一半。
// Window<=0 时永不触发。总结失败只记日志并保持原样。返回是否替换了历史。
func (c *ContextManager) MaybeCompact(ctx context.Context, summarize summarizeFunc) bool {
	window := c.opts.Window
	if window <= 0 || summarize == nil {
		return false
	}
	used := c.estimatedHistoryTokens()
	if !contextOverThreshold(window, used) {
		return false
	}
	headRunes := chatMessagesRuneCount(c.head)
	tokensPerRune := 1.0
	if total := c.historyRunes() + headRunes; total > 0 {
		tokensPerRune = float64(used) / float64(total)
	}
	changed, err := c.compactHistory(ctx, summarize, len(c.data.Turns), tokensPerRune, int64(float64(headRunes)*tokensPerRune))
	if err != nil {
		alog.Error("context summary failed", "session", c.sessionID, "agent_key", c.agentKey, "err", err)
		return false
	}
	if changed {
		c.resetLastContextTokens(tokensPerRune, headRunes)
	}
	return changed
}

// CompactInFloor 在周期进行中上下文已满时调用：只总结本周期之前的拍，本周期的单元和未落库的尾巴原样保留，
// 返回按新历史重建的 msgs。usage 是刚完成的那次调用的用量，用来估算 token 密度。
// 没有可总结的、总结失败、或重建后估算值仍然超过阈值时 stillFull 为 true，调用方应结束本周期。
func (c *ContextManager) CompactInFloor(ctx context.Context, summarize summarizeFunc, msgs []llm.ChatMessage, usage llm.Usage) (out []llm.ChatMessage, stillFull bool) {
	window := c.opts.Window
	if window <= 0 || summarize == nil {
		return msgs, true
	}
	totalRunes := chatMessagesRuneCount(msgs)
	tokensPerRune := 1.0
	if totalRunes > 0 {
		tokensPerRune = float64(contextEstimatedUsedTokens(usage, msgs)) / float64(totalRunes)
	}
	var fixedRunes int64
	fixedRunes += chatMessagesRuneCount(msgs[:c.headLen])
	fixedRunes += chatMessagesRuneCount(msgs[c.turnStart:])

	changed, err := c.compactHistory(ctx, summarize, c.currentFloorStart(), tokensPerRune, int64(float64(fixedRunes)*tokensPerRune))
	if err != nil {
		alog.Error("context in-floor summary failed", "session", c.sessionID, "agent_key", c.agentKey, "err", err)
		return msgs, true
	}
	if !changed {
		return msgs, true
	}
	// NOTE: 总结只替换前缀，本周期已落库的单元仍在 Turns 末尾，所以 historyTurns 就是 Turns 的长度。
	c.historyTurns = len(c.data.Turns)
	out = c.rebuild(msgs)
	c.resetLastContextTokens(tokensPerRune, 0)
	return out, contextOverThreshold(window, int64(float64(chatMessagesRuneCount(out))*tokensPerRune))
}

// resetLastContextTokens 用总结后的估算值覆盖最近一条 Stats 的 LastContextTokens，否则下一个周期开始时
// estimatedHistoryTokens 会读到总结前的旧值而重复触发总结。
func (c *ContextManager) resetLastContextTokens(tokensPerRune float64, headRunes int64) {
	n := len(c.data.Stats)
	if n == 0 {
		return
	}
	est := int64(float64(c.historyRunes()+headRunes) * tokensPerRune)
	c.data.Stats[n-1].LastContextTokens = est
	c.save()
}

func summaryFloorRange(turns []models.TranscriptTurn) (first, last int) {
	first = -1
	for _, t := range turns {
		if t.Kind == "summary" {
			continue
		}
		if first < 0 || t.Floor < first {
			first = t.Floor
		}
		if t.Floor > last {
			last = t.Floor
		}
	}
	if first < 0 {
		first = 0
	}
	return first, last
}

// historyRunes 统计已提交历史的总字符数。
func (c *ContextManager) historyRunes() int64 {
	var n int64
	for _, t := range c.data.Turns {
		n += transcriptTurnRunes(t)
	}
	return n
}

// estimatedHistoryTokens 估算下一次调用的上下文用量：优先取最近一条 Stats 的 prompt+output，
// 取不到（网关无 usage 或还没有记录）时退回历史加 head 的字符数。
func (c *ContextManager) estimatedHistoryTokens() int64 {
	if n := len(c.data.Stats); n > 0 {
		if s := c.data.Stats[n-1]; s.LastContextTokens > 0 {
			return s.LastContextTokens
		}
	}
	return c.historyRunes() + chatMessagesRuneCount(c.head)
}
