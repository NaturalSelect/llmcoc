package agent

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/llmcoc/server/internal/models"
)

const (
	kpHintOpen     = "<kp_hint>"
	kpHintClose    = "</kp_hint>\n"
	kpHintMaxRunes = 240
	maxThreads     = 4
	threadNameMax  = 24

	dayPlanReminder = `今天还没有日程。先用 hint 的 scope="day" 简记今天接下来的安排，可与查卡、查剧本同批。保存成功后再结算或发言。`
)

func gameDate(gameTime string) string {
	t, err := models.ParseGameTime(gameTime)
	if err != nil {
		return ""
	}
	return t.Format(time.DateOnly)
}

func currentDayPlan(session *models.GameSession) *models.KeeperDayPlan {
	notes := session.KPContinuity.Data
	if notes == nil || notes.DayPlan == nil || notes.DayPlan.Date != gameDate(session.GameTime) {
		return nil
	}
	if session.Scenario.SourceBacked && notes.DayPlan.Date == "" {
		return nil
	}
	return notes.DayPlan
}

type hintAction struct{}

func (hintAction) Execute(call ToolCall, actx ActionContext) []ToolResult {
	reject := func(reason string) []ToolResult {
		return []ToolResult{{Action: ToolHint, Result: "SYSTEM REJECT: " + reason}}
	}
	hint := strings.TrimSpace(call.Hint)
	if utf8.RuneCountInString(hint) > kpHintMaxRunes {
		return reject(fmt.Sprintf("主持短笺不能超过%d字。", kpHintMaxRunes))
	}
	session := &actx.GCtx.Session
	next := models.GameSession{KPHint: session.KPHint, KPContinuity: session.KPContinuity}
	var notes models.KeeperContinuity
	if current := session.KPContinuity.Data; current != nil {
		notes = *current
	}
	if call.Thread != "" && call.HintScope != "thread" {
		return reject("只有 scope=thread 可以指定 thread。")
	}
	column := "kp_continuity"
	switch call.HintScope {
	case "", "scene":
		column = "kp_hint"
		next.KPHint = hint
	case "day":
		if hint == "" {
			return reject("日程不能为空。局势变了就改写，平静的一天也可以只记日常。")
		}
		date := gameDate(session.GameTime)
		if session.Scenario.SourceBacked && date == "" {
			return reject("请先单独用 advance_time 设定开局时间，再记录当天的日程。")
		}
		notes.DayPlan = &models.KeeperDayPlan{Date: date, Text: hint}
	case "plan":
		notes.Plan = hint
	case "adventure":
		notes.Adventure = hint
	case "shift":
		notes.Shift = hint
	case "thread":
		name := strings.TrimSpace(call.Thread)
		if name == "" || utf8.RuneCountInString(name) > threadNameMax {
			return reject(fmt.Sprintf("请用不超过%d字的短名指定 thread。", threadNameMax))
		}
		// NOTE: 落库前不能改动房间里共享的旧短笺。
		threads := make(map[string]string)
		maps.Copy(threads, notes.Threads)
		if hint == "" {
			delete(threads, name)
		} else {
			threads[name] = hint
		}
		if len(threads) > maxThreads {
			return reject(fmt.Sprintf("最多保留%d件未了事项，先清除已了结的一项。", maxThreads))
		}
		notes.Threads = threads
	default:
		return reject("未知的短笺类别。")
	}

	if column == "kp_continuity" {
		next.KPContinuity.Data = &notes
	}
	row := models.DB.Model(&models.GameSession{}).Where("id = ?", session.ID).Select(column).Updates(&next)
	if row.Error != nil || row.RowsAffected == 0 {
		return reject("主持短笺未保存。")
	}
	session.KPHint = next.KPHint
	session.KPContinuity = next.KPContinuity
	return []ToolResult{{Action: ToolHint, Result: "主持短笺已更新。", keeperStateChanged: true}}
}

func renderKeeperHint(session models.GameSession) string {
	var sb strings.Builder
	sb.WriteString(xmlEscape(truncateRunes(session.KPHint, kpHintMaxRunes)))
	if notes := session.KPContinuity.Data; notes != nil {
		if plan := currentDayPlan(&session); plan != nil {
			fmt.Fprintf(&sb, "\n<day_plan date=\"%s\">%s</day_plan>", xmlAttr(plan.Date), xmlEscape(plan.Text))
		}
		if notes.Plan != "" {
			sb.WriteString("\n<plan>" + xmlEscape(notes.Plan) + "</plan>")
		}
		if notes.Adventure != "" {
			sb.WriteString("\n<adventure>" + xmlEscape(notes.Adventure) + "</adventure>")
		}
		if notes.Shift != "" {
			sb.WriteString("\n<shift>" + xmlEscape(notes.Shift) + "</shift>")
		}
		for _, name := range slices.Sorted(maps.Keys(notes.Threads)) {
			fmt.Fprintf(&sb, "\n<thread name=\"%s\">%s</thread>", xmlAttr(name), xmlEscape(notes.Threads[name]))
		}
	}
	if sb.Len() == 0 {
		return ""
	}
	return kpHintOpen + sb.String() + kpHintClose
}

// NOTE: 只取 reveal_clue 产生的公开事件，不把玩家钉选、台词或旧宣言当作证据。
func renderClueHistory(history []models.Message) string {
	const limit = 4
	var clues []models.GameEvent
	for i := range history {
		m := &history[i]
		if m.Role != models.MessageRoleAssistant || m.Kind != models.MessageKindEvent || m.Status != models.MessageStatusDone || m.UserID != nil {
			continue
		}
		meta := m.Meta.Data
		if meta == nil || meta.Private || meta.Hallucination || len(m.VisibleTo.Data) != 0 {
			continue
		}
		for _, event := range meta.Events {
			if event.Type != "clue" || event.Hidden || event.Name == "" || event.Detail == "" {
				continue
			}
			// NOTE: 同名以最新登记为准。除了近况，给最早的发现留一个位置。
			idx := slices.IndexFunc(clues, func(c models.GameEvent) bool { return c.Name == event.Name })
			if idx == 0 {
				clues[0] = event
				continue
			}
			if idx > 0 {
				clues = slices.Delete(clues, idx, idx+1)
			}
			if len(clues) == limit {
				clues = slices.Delete(clues, 1, 2)
			}
			clues = append(clues, event)
		}
	}
	if len(clues) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("\n<clue_history>先前公开登记的证据摘录，非本轮新发现。全文见query_clues。\n")
	for _, clue := range clues {
		sb.WriteString(`<revealed title="` + xmlAttr(truncateRunes(clue.Name, 40)) + `">` + xmlEscape(truncateRunes(clue.Detail, 120)) + "</revealed>\n")
	}
	sb.WriteString("</clue_history>\n")
	return sb.String()
}
