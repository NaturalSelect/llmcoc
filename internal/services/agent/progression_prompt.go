package agent

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
)

const (
	progressionOpen  = "<kp_progression>"
	progressionClose = "</kp_progression>"
)

func progressionHandbook(c models.ScenarioContent) string {
	var b strings.Builder
	b.WriteString(progressionOpen + "\n" + kpProgressionPrompt + "\n")
	for _, s := range c.Scenes {
		fmt.Fprintf(&b, `<scene scene_id="%s" name="%s"`, xmlAttr(s.ID), xmlAttr(s.Name))
		if r := s.OnEnter; r != nil {
			fmt.Fprintf(&b, ` requires_all="%s" set_flags="%s"`, xmlAttr(strings.Join(r.RequiresAll, ",")), xmlAttr(strings.Join(r.SetFlags, ",")))
		}
		b.WriteString("/>\n")
	}
	for _, clue := range c.Clues {
		if r := clue.OnReveal; r != nil {
			fmt.Fprintf(&b, `<reveal clue_id="%s" set_flags="%s"/>`+"\n", xmlAttr(r.ID), xmlAttr(strings.Join(r.SetFlags, ",")))
		}
	}
	b.WriteString(progressionClose + "\n")
	return b.String()
}

func renderProgressionState(p *models.SessionProgression) string {
	var b strings.Builder
	b.WriteString(progressionOpen + "本局已达成（空表示尚无）：")
	if p != nil {
		for _, key := range slices.Sorted(maps.Keys(p.Flags)) {
			fmt.Fprintf(&b, `<flag id="%s"/>`, xmlAttr(key))
		}
		for _, key := range slices.Sorted(maps.Keys(p.Revealed)) {
			fmt.Fprintf(&b, `<revealed clue_id="%s"/>`, xmlAttr(key))
		}
		for _, key := range slices.Sorted(maps.Keys(p.Visited)) {
			fmt.Fprintf(&b, `<visited scene_id="%s">%s</visited>`, xmlAttr(key), xmlEscape(p.Visited[key]))
		}
	}
	b.WriteString(progressionClose + "\n")
	return b.String()
}

func renderProgressionEffect(e *models.ProgressionEffect) string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("\n%s首次触发<set_flags>%s</set_flags><kp_note>%s</kp_note>%s", progressionOpen, xmlEscape(strings.Join(e.SetFlags, ",")), xmlEscape(e.KPNote), progressionClose)
}

func progressionReject(action ToolCallType, err error) []ToolResult {
	return []ToolResult{{Action: action, Result: "SYSTEM REJECT: 未登记。" + progressionOpen + xmlEscape(err.Error()) + progressionClose}}
}

var clueIDAttribute = regexp.MustCompile(` clue_id="[^"]*"`)

const progressionSummaryPrefix = `<story_so_far progression_omitted="true" `

func carriesProgressionContext(role, content string) bool {
	switch role {
	case "user":
		return strings.HasPrefix(content, progressionSummaryPrefix) ||
			strings.HasPrefix(content, "<system-reminder>\n"+progressionOpen) ||
			strings.HasPrefix(content, "<keeper_handbook>") && strings.Contains(content, progressionOpen)
	case "tool":
		return (strings.HasPrefix(content, toolResultOpen+`name="update_location"`) ||
			strings.HasPrefix(content, toolResultOpen+`name="reveal_clue"`)) && strings.Contains(content, progressionOpen)
	}
	return false
}

func redactProgression(m *llm.ChatMessage) bool {
	if m.Role == "assistant" {
		for i, call := range m.ToolCalls {
			if call.Name != string(ToolUpdateLocation) && call.Name != string(ToolRevealClue) {
				continue
			}
			var args map[string]json.RawMessage
			if json.Unmarshal([]byte(call.Arguments), &args) != nil {
				continue
			}
			before := len(args)
			for key := range args {
				switch strings.ToLower(key) {
				case "scene_id", "clue_id", "override_reason":
					delete(args, key)
				}
			}
			if len(args) != before {
				public, _ := json.Marshal(args)
				m.ToolCalls = slices.Clone(m.ToolCalls)
				m.ToolCalls[i].Arguments = string(public)
			}
		}
		return false
	}
	if m.Role == "tool" && strings.HasPrefix(m.Content, toolResultOpen+`name="query_clues"`) && strings.Contains(m.Content, ` clue_id="`) {
		m.Content = clueIDAttribute.ReplaceAllString(m.Content, "")
	}
	if !carriesProgressionContext(m.Role, m.Content) {
		return false
	}
	before, rest, found := strings.Cut(m.Content, progressionOpen)
	if found {
		_, after, _ := strings.Cut(rest, progressionClose)
		m.Content = before + after
	}
	return true
}
