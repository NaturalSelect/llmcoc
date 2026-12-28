package agent

import (
	"fmt"
	"slices"
	"strings"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
)

const (
	npcDiaryOpen       = "<npc_diary>"
	npcDiaryClose      = "</npc_diary>"
	diarySummaryPrefix = `<story_so_far diary_omitted="true" `
	hintSummaryPrefix  = `<story_so_far hint_omitted="true" `
)

func relationHistory(players []models.SessionPlayer, character, npc string) string {
	if strings.TrimSpace(character) == "" || strings.TrimSpace(npc) == "" {
		return "SYSTEM REJECT: 请指定 character_name 和 npc_name，一次只查一段关系。"
	}
	for _, p := range players {
		card := &p.CharacterCard
		if card.Name != character {
			continue
		}
		for _, r := range effectiveRelations(card.SocialRelations.Data, p.SessionRelations.Data) {
			if r.Name != npc {
				continue
			}
			var b strings.Builder
			fmt.Fprintf(&b, `<relation_history character="%s" npc="%s" type="%s" note="%s">`, xmlAttr(character), xmlAttr(npc), xmlAttr(r.Relationship), xmlAttr(r.Note))
			b.WriteString("<shared>")
			if r.Journal != nil {
				writeRelationJournal(&b, *r.Journal)
			}
			b.WriteString("</shared>")
			if diary, ok := card.NPCDiaries.Data[npc]; ok {
				b.WriteString(npcDiaryOpen)
				writeRelationJournal(&b, diary)
				b.WriteString(npcDiaryClose)
			}
			b.WriteString("</relation_history>")
			return b.String()
		}
		return "SYSTEM REJECT: 该调查员没有这段有效关系，请用 query_character 核对全名。"
	}
	return "SYSTEM REJECT: 未找到该调查员。"
}

func writeRelationJournal(b *strings.Builder, journal models.RelationJournal) {
	if journal.Summary != "" {
		fmt.Fprintf(b, "<summary>%s</summary>", xmlEscape(journal.Summary))
	}
	for _, e := range journal.Entries {
		fmt.Fprintf(b, `<entry session_id="%d" game_time="%s">%s</entry>`, e.SessionID, xmlAttr(e.GameTime), xmlEscape(e.Text))
	}
}

func carriesDiaryContext(role, content string) bool {
	return (role == "user" && strings.HasPrefix(content, diarySummaryPrefix)) ||
		(role == "tool" && strings.HasPrefix(content, toolResultOpen+`name="`+string(ToolQueryRelationHistory)+`"`) && strings.Contains(content, npcDiaryOpen))
}

func carriesHintContext(role, content string) bool {
	return (role == "user" && (strings.HasPrefix(content, kpHintOpen) || strings.HasPrefix(content, hintSummaryPrefix))) ||
		(role == "tool" && strings.HasPrefix(content, toolResultOpen+`name="`+string(ToolHint)+`"`))
}

// NOTE: 私记或短笺可能已被总结，但剩余单元的推理仍可能引用它们。
func directorSummaryPrefix(turns []models.TranscriptTurn) string {
	for _, turn := range turns {
		for _, m := range turn.Messages {
			if carriesDiaryContext(m.Role, m.Content) {
				return diarySummaryPrefix
			}
			if carriesProgressionContext(m.Role, m.Content) {
				return progressionSummaryPrefix
			}
			if carriesHintContext(m.Role, m.Content) {
				return hintSummaryPrefix
			}
			for _, call := range m.ToolCalls {
				if call.Name == string(ToolHint) {
					return hintSummaryPrefix
				}
			}
		}
	}
	return "<story_so_far "
}

// NOTE: 旧回执会原样回显短笺，早期还没有工具名信封，只能按调用 ID 配对。
func redactKeeperHint(m *llm.ChatMessage, pending map[string]bool) bool {
	switch m.Role {
	case "assistant":
		found := false
		for i, call := range m.ToolCalls {
			if call.Name != string(ToolHint) {
				continue
			}
			if !found {
				m.ToolCalls = slices.Clone(m.ToolCalls)
				found = true
			}
			m.ToolCalls[i].Arguments = `{}`
			pending[call.ID] = true
		}
		return found
	case "tool":
		if !pending[m.ToolCallID] && !carriesHintContext(m.Role, m.Content) {
			return false
		}
		delete(pending, m.ToolCallID)
		outcome := toolOutcome{result: "主持短笺已省略。"}
		if isToolRejected(m.Content) {
			outcome.reject = "主持短笺未更新。"
		}
		m.Content = renderDirectorToolResult(llm.ToolCall{Name: string(ToolHint)}, outcome)
		return true
	case "user":
		if strings.HasPrefix(m.Content, kpHintOpen) {
			_, m.Content, _ = strings.Cut(m.Content, kpHintClose)
			return true
		}
		return strings.HasPrefix(m.Content, hintSummaryPrefix)
	}
	return false
}

// NOTE: 只在请求副本上改，保留工具配对和公开部分。
func redactKeeperContext(msgs []llm.ChatMessage) {
	readPrivate := false
	pendingHints := make(map[string]bool)
	for i := range msgs {
		m := &msgs[i]
		if redactKeeperHint(m, pendingHints) {
			readPrivate = true
		}
		if redactProgression(m) {
			readPrivate = true
		}
		if readPrivate && m.Role == "assistant" {
			m.Reasoning, m.ReasoningBlocks = "", nil
			m.Content = ""
			if len(m.ToolCalls) == 0 {
				m.Content = "本轮未调用工具。"
			}
		}
		if !carriesDiaryContext(m.Role, m.Content) {
			continue
		}
		readPrivate = true
		if m.Role == "tool" {
			before, rest, _ := strings.Cut(m.Content, npcDiaryOpen)
			_, after, _ := strings.Cut(rest, npcDiaryClose)
			m.Content = before + after
		}
	}
}
