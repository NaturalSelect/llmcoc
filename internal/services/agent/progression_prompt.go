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
	b.WriteString(progressionOpen + `
<rule>[PROGRESSION] 本模组有自动进度规则，优先于一般批次说明和文字提示。标记全队共享，只能由工具设为已达成。
• 用 query_clues 核对线索。正式获得公开线索后用 reveal_clue 登记，有 clue_id 必须原样带上。不得根据笔记、推测或未公开的情报解锁。
• 开场落在模组场景也要在 begin_scene 或 narrate 之前登记并确认成功。每名调查员移动用 update_location，用 scene_id 标识模组场景，new_location 只填调查员已知的公开地标，原名含秘密时必须另取公开名；临时地点才省略 ID。首访须满足 requires_all 全部标记，重访只更新个人位置。
• 登记或移动必须先读回执，不能和 begin_scene、narrate、whisper、ask_players、end_game 同批。拒绝时不得描述成功。只有已经确认其他办法成功（如破门检定成功），才用 override_reason 说明依据重试；只豁免该场景，不补标记。
• 按首次揭示或首访回执里的 kp_note 主持。不要把内部标记、条件、提醒或变通理由原文交给玩家或写进配图。</rule>
`)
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
