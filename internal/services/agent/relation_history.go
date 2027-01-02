package agent

import (
	"fmt"
	"slices"
	"strings"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
)

const (
	npcDiaryOpen        = "<npc_diary>"
	npcDiaryClose       = "</npc_diary>"
	diarySummaryPrefix  = `<story_so_far diary_omitted="true" `
	hintSummaryPrefix   = `<story_so_far hint_omitted="true" `
	sourceSummaryPrefix = `<story_so_far source_omitted="true" `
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

func sourceLookup(name string) bool {
	switch ToolCallType(name) {
	case ToolGrepStory, ToolReadStory, ToolListStoryFiles, ToolReadStoryImage:
		return true
	}
	return false
}

// NOTE: 私记、短笺或原文可能已被总结，但剩余单元的推理仍可能引用它们。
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
			if m.Role == "user" && strings.HasPrefix(m.Content, sourceSummaryPrefix) {
				return sourceSummaryPrefix
			}
			for _, call := range m.ToolCalls {
				if sourceLookup(call.Name) {
					return sourceSummaryPrefix
				}
				if call.Name == string(ToolHint) {
					return hintSummaryPrefix
				}
			}
		}
	}
	return "<story_so_far "
}

// NOTE: 旧回执会原样回显短笺，早期还没有工具名信封，只能按调用 ID 配对。
func redactKeeperReference(m *llm.ChatMessage, pending map[string]string) bool {
	switch m.Role {
	case "assistant":
		found := false
		for i, call := range m.ToolCalls {
			if call.Name != string(ToolHint) && !sourceLookup(call.Name) {
				continue
			}
			if !found {
				m.ToolCalls = slices.Clone(m.ToolCalls)
				found = true
			}
			m.ToolCalls[i].Arguments = `{}`
			pending[call.ID] = call.Name
		}
		return found
	case "tool":
		name := pending[m.ToolCallID]
		delete(pending, m.ToolCallID)
		if name == "" {
			if envelope, ok := strings.CutPrefix(m.Content, toolResultOpen+`name="`); ok {
				name, _, _ = strings.Cut(envelope, `"`)
			}
		}
		if sourceLookup(name) {
			outcome := toolOutcome{result: "私有模组资料已省略。"}
			if isToolRejected(m.Content) {
				outcome.reject = "未取得模组资料。"
			}
			m.Content = renderDirectorToolResult(llm.ToolCall{Name: name}, outcome)
			return true
		}
		if name != string(ToolHint) {
			return false
		}
		outcome := toolOutcome{result: "主持短笺已省略。"}
		if isToolRejected(m.Content) {
			outcome.reject = "主持短笺未更新。"
		}
		m.Content = renderDirectorToolResult(llm.ToolCall{Name: string(ToolHint)}, outcome)
		return true
	case "user":
		if strings.HasPrefix(m.Content, sourceGuidePrefix) {
			m.Content = "<scenario>原文模组资料已省略。</scenario>"
			return true
		}
		if strings.HasPrefix(m.Content, kpHintOpen) {
			_, m.Content, _ = strings.Cut(m.Content, kpHintClose)
			return true
		}
		return strings.HasPrefix(m.Content, hintSummaryPrefix) || strings.HasPrefix(m.Content, sourceSummaryPrefix)
	}
	return false
}

// NOTE: 只在请求副本上改，保留工具配对和公开部分。
func redactKeeperContext(msgs []llm.ChatMessage) {
	readPrivate := false
	pending := make(map[string]string)
	var sceneBatch []llm.ToolCall
	publicScene := false
	for i := range msgs {
		m := &msgs[i]
		// NOTE: 防循环提醒夹在回执和正文之间，不算新周期。只认本批次的原样提醒。
		if publicScene && m.Role == "user" && m.Content == loopReminder(sceneBatch) {
			continue
		}
		m.Files = nil
		if redactKeeperReference(m, pending) {
			readPrivate = true
		}
		if redactProgression(m) {
			readPrivate = true
		}
		if m.Role == "assistant" {
			sceneBatch = nil
			for j, call := range m.ToolCalls {
				if call.Name == string(ToolBeginScene) {
					sceneBatch = m.ToolCalls
					m.ToolCalls = slices.Clone(m.ToolCalls)
					m.ToolCalls[j].Arguments = `{}`
				}
			}
		}
		if m.Role == "assistant" && (readPrivate || sceneBatch != nil || strings.Contains(m.Content, sceneOpen)) {
			m.Reasoning, m.ReasoningBlocks = "", nil
			if body := sceneBody(m.Content); !publicScene || body == "" {
				m.Content = ""
				if len(m.ToolCalls) == 0 {
					m.Content = "本轮未调用工具。"
				}
			} else {
				m.Content = sceneOpen + body + sceneClose
			}
		}
		// NOTE: 只有成功开启后的下一轮正文才公开，不能仅凭标签放行私有文本。
		if m.Role != "tool" {
			publicScene = false
		} else if sceneBatch != nil && strings.HasPrefix(m.Content, `<tool_result name="begin_scene" status="ok">`) {
			publicScene = true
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
