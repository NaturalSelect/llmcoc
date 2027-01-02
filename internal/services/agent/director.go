package agent

import (
	_ "embed"
	"fmt"
	"strings"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
)

var (
	//go:embed prompts/keeper/persona.md
	kpPersonaPrompt string
	//go:embed prompts/keeper/classic.md
	kpClassicPersonality string
	//go:embed prompts/keeper/handbook.md
	kpHandbook string
	//go:embed prompts/keeper/progression.md
	kpProgressionPrompt string
	//go:embed prompts/keeper/opening.md
	kpOpeningPrompt string
	//go:embed prompts/keeper/answer.md
	kpAnswerReminder string
	//go:embed prompts/keeper/turn.md
	kpTurnReminder string
	//go:embed prompts/keeper/summary.md
	kpSummaryPrompt string
)

func BuildDirectorPrompt(balanceRules string) string {
	if balanceRules == "" {
		return ""
	}
	return "\n<kp_balance_rules>\n" +
		balanceRules +
		"\n</kp_balance_rules>\n"
}

func renderKPPersona(session models.GameSession) string {
	// NOTE: 房间快照只作正文插入，不参与模板展开。
	persona := renderNSFW(kpPersonaPrompt, session.EnableNSFW)
	personality := strings.TrimSpace(kpClassicPersonality)
	if preset := session.Storyteller.Data; preset != nil {
		personality = "<personality>" + xmlEscape(preset.Personality) + "</personality>"
	}
	return strings.Replace(persona, "{{PERSONALITY}}", personality, 1)
}

func renderKPHandbook(session models.GameSession) string {
	handbook := renderNSFW(kpHandbook, session.EnableNSFW)
	pacing := ""
	if preset := session.Storyteller.Data; preset != nil {
		pacing = "<pacing>" + xmlEscape(preset.Pacing) + "</pacing>"
	}
	handbook = strings.Replace(handbook, "{{PACING}}", pacing, 1)
	if c := session.Scenario.Content.Data; c.HasProgression() {
		handbook += "\n" + progressionHandbook(c)
	}
	return "<keeper_handbook>\n" + handbook + "</keeper_handbook>"
}

// NOTE: 剧本是缓存断点，目录只取发布时生成的固定索引，不随本局进展或模型能力变化。
func buildKPHead(gctx GameContext, systemPrompt string, source *models.StorySource) []llm.ChatMessage {
	content := gctx.Session.Scenario.Content.Data

	var msgs []llm.ChatMessage
	msgs = append(msgs, llm.ChatMessage{
		Role:    "system",
		Content: systemPrompt,
	}, llm.ChatMessage{
		Role:    "user",
		Content: renderKPHandbook(gctx.Session),
	})

	if gctx.Session.Scenario.SourceBacked {
		return append(msgs, llm.ChatMessage{Role: "user", Content: renderSourceGuide(gctx.Session.Scenario.Name, source)})
	}

	var scenarioSB strings.Builder
	scenarioSB.WriteString("<scenario>\n")
	scenarioSB.WriteString(fmt.Sprintf("Script: %s\n", gctx.Session.Scenario.Name))
	if content.Setting != "" {
		scenarioSB.WriteString("<setting>" + content.Setting + "</setting>\n")
	}
	if strings.TrimSpace(content.Intro) != "" {
		scenarioSB.WriteString("<intro>" + strings.TrimSpace(content.Intro) + "</intro>\n")
	}
	if strings.TrimSpace(content.InvestFocus) != "" || len(content.ToneTags) > 0 {
		scenarioSB.WriteString("<tone_profile>\n")
		if strings.TrimSpace(content.InvestFocus) != "" {
			scenarioSB.WriteString("invest_focus: " + strings.TrimSpace(content.InvestFocus) + "\n")
		}
		if len(content.ToneTags) > 0 {
			scenarioSB.WriteString("tone_tags: " + strings.Join(content.ToneTags, ", ") + "\n")
		}
		scenarioSB.WriteString("</tone_profile>\n")
	}
	if len(content.Endings) > 0 {
		scenarioSB.WriteString("<endings>\n")
		for _, ending := range content.Endings {
			tag := "结局"
			if ending.IsFailure {
				tag = "失败结局"
			}
			scenarioSB.WriteString(fmt.Sprintf("  • [%s]%s：%s", tag, ending.Name, ending.Trigger))
			if strings.TrimSpace(ending.SANReward) != "" {
				scenarioSB.WriteString("（SAN：" + ending.SANReward + "）")
			}
			scenarioSB.WriteString("\n")
		}
		scenarioSB.WriteString("</endings>\n")
	}
	if content.MapDescription != "" {
		scenarioSB.WriteString("<map>\n" + content.MapDescription + "\n</map>\n")
	}
	if strings.TrimSpace(content.PlaythroughOutline) != "" {
		scenarioSB.WriteString("<playthrough_outline>\n")
		scenarioSB.WriteString(content.PlaythroughOutline + "\n")
		scenarioSB.WriteString("</playthrough_outline>\n")
	}
	if len(content.NPCs) > 0 {
		scenarioSB.WriteString("<npc_list>\n")
		for _, npc := range content.NPCs {
			desc := npc.Description
			statSB := strings.Builder{}
			for _, k := range sortedIntMapKeys(npc.Stats) {
				statSB.WriteString(fmt.Sprintf("%s: %v; ", k, npc.Stats[k]))
			}
			skillSB := strings.Builder{}
			for _, k := range sortedIntMapKeys(npc.Skills) {
				skillSB.WriteString(fmt.Sprintf("%s: %v; ", k, npc.Skills[k]))
			}
			scenarioSB.WriteString(fmt.Sprintf("<static_npc><name>%s</name><attitude>%s</attitude><description>%s</description><stats>\n%s\n</stats>", npc.Name, npc.Attitude, desc, statSB.String()))
			if skillSB.Len() > 0 {
				scenarioSB.WriteString(fmt.Sprintf("<skills>\n%s\n</skills>", skillSB.String()))
			}
			if len(npc.Spells) > 0 {
				scenarioSB.WriteString(fmt.Sprintf("<spells>%s</spells>", strings.Join(npc.Spells, "、")))
			}
			scenarioSB.WriteString("</static_npc>\n")
		}
		scenarioSB.WriteString("</npc_list>\n")
	}
	if len(content.Scenes) > 0 {
		scenarioSB.WriteString("<scene_list>\n")
		for _, scene := range content.Scenes {
			s := ""
			if len(scene.Triggers) > 0 {
				s = fmt.Sprintf(" 触发条件: %v", scene.Triggers)
			}
			scenarioSB.WriteString(fmt.Sprintf("<scene><name>%s</name><description>%s</description><triggers>%s</triggers></scene>\n", scene.Name, scene.Description, s))
		}
		scenarioSB.WriteString("</scene_list>\n")
	}
	if content.Reward != nil {
		r := content.Reward
		scenarioSB.WriteString(fmt.Sprintf("<reward>调查员达成非失败结局时，通过manage_inventory(add)给予：%s（%s） — 效果：%s。item_type=%s；item_desc会原样展示给玩家，只写外观与已确认的效果，不要带方括号形式的内部类型标记。典籍的模组内效果与幕间研读分开：不把模组的检定、时长或收益写成幕间承诺，幕间研读以人物卡规则为准。</reward>\n",
			r.Name, rewardTypeLabel(r.Type), r.MechanicsNote, rewardItemType(r.Type)))
	}
	scenarioSB.WriteString("\n</scenario>\n")
	msgs = append(msgs, llm.ChatMessage{
		Role:    "user",
		Content: scenarioSB.String(),
	})
	return msgs
}

const sourceGuidePrefix = "<scenario>\n<source_guide "

func renderSourceGuide(name string, source *models.StorySource) string {
	h := source.Header
	var sb strings.Builder
	fmt.Fprintf(&sb, sourceGuidePrefix+`name="%s" primary="%s" files="%d">`+"\n", xmlAttr(storyXMLText(name)), storyPathAttr(h.PrimaryPath), len(source.Files))
	for _, file := range source.Files {
		if file.Path != h.PrimaryPath {
			continue
		}
		fmt.Fprintf(&sb, "<contents lines=\"%d\">\n", file.LineCount)
		for _, heading := range file.Headings.Data {
			fmt.Fprintf(&sb, "%d: %s\n", heading.Line, xmlEscape(storyXMLText(heading.Title)))
		}
		sb.WriteString("</contents>\n")
	}
	fmt.Fprintf(&sb, "<excerpt>%s</excerpt>\n", xmlEscape(storyXMLText(h.Excerpt)))
	for _, rule := range h.EndingSAN.Data {
		sign := "+"
		if rule.Sign < 0 {
			sign = "-"
		}
		fmt.Fprintf(&sb, "<ending_san name=\"%s\">%s%s</ending_san>\n", xmlAttr(rule.Name), sign, xmlEscape(rule.Expression))
	}
	if r := h.Reward.Data; r != nil {
		fmt.Fprintf(&sb, "<reward>按原文条件用 manage_inventory(add) 发放 %s，item_type=%s。说明：%s。效果：%s。只公开已确认的外观与效果，幕间研读按人物卡规则结算。</reward>\n", xmlEscape(r.Name), rewardItemType(r.Type), xmlEscape(r.Description), xmlEscape(r.MechanicsNote))
	}
	sb.WriteString("</source_guide>\n</scenario>\n")
	return sb.String()
}

// NOTE: 两条消息按发给模型的原文归档。floor 是发言周期号，不是战斗轮次。
func buildKPTurnOpening(gctx GameContext, floor int, tempNPCs []models.SessionNPC, balanceRules string, combat *models.CombatState, chase *models.ChaseState) []llm.ChatMessage {
	content := gctx.Session.Scenario.Content.Data

	var stateSB strings.Builder
	// NOTE: 私人短笺共用一个前缀，归档请求会整体移除，不影响下一条的进度标记。
	stateSB.WriteString(renderKeeperHint(gctx.Session))
	stateSB.WriteString(buildPlayerBrief(gctx.Session.Players))
	stateSB.WriteString("\n\n<now> 当前时间: " + describeGameTime(gctx.Session.GameStartTime, gctx.Session.GameTime) + "</now>\n")
	// Inject active temp NPC states so KP can enforce scene consistency.
	stateSB.WriteString(buildActiveNPCBlock(tempNPCs))
	stateSB.WriteString(renderClueHistory(gctx.History))
	if clocksBlock := buildActiveClocksBlock(gctx.Session.Clocks.Data); clocksBlock != "" {
		stateSB.WriteString("\n" + clocksBlock)
	}
	// 战斗/追逐激活时注入结构化状态；不得自行记忆轮次与顺序，全部以此为准。
	if combat != nil {
		stateSB.WriteString("\n" + combatStateBrief(combat, gctx, tempNPCs) + "\n")
	}
	if chase != nil {
		stateSB.WriteString("\n" + chaseStateBrief(chase, gctx, tempNPCs) + "\n")
	}
	stateSB.WriteString(fmt.Sprintf("\n<player_turn floor=%d>\n", floor))
	stateSB.WriteString(buildKPCurrentActionBlock(gctx))
	stateSB.WriteString("</player_turn>\n")
	stateSB.WriteString(kpAnswerReminder)

	var reminderSB strings.Builder
	reminderSB.WriteString("<system-reminder>\n")
	if content.HasProgression() {
		reminderSB.WriteString(renderProgressionState(gctx.Session.Progression.Data))
	}
	if len(content.Timeline) > 0 {
		reminderSB.WriteString("<timeline>\n")
		for _, ev := range content.Timeline {
			tag := ""
			switch ev.Phase {
			case "past":
				tag = "[过去] "
			case "current":
				tag = "[当天] "
			}
			reminderSB.WriteString(fmt.Sprintf("  • %s%s：%s\n", tag, ev.Time, ev.Event))
		}
		reminderSB.WriteString("</timeline>\n")
	}
	if len(content.Mechanics) > 0 {
		reminderSB.WriteString("<mechanics>\n")
		for _, m := range content.Mechanics {
			reminderSB.WriteString(fmt.Sprintf("  • %s（%s）：%s\n", m.Name, m.Type, m.Description))
			for _, st := range m.Stages {
				line := "      - " + st.Label
				if strings.TrimSpace(st.Trigger) != "" {
					line += "｜触发：" + st.Trigger
				}
				if strings.TrimSpace(st.Effect) != "" {
					line += "｜效果：" + st.Effect
				}
				reminderSB.WriteString(line + "\n")
			}
		}
		reminderSB.WriteString("</mechanics>\n")
	}
	if ka := content.KeeperAppendix; ka != nil {
		var kaSB strings.Builder
		if strings.TrimSpace(ka.CoreTruth) != "" {
			kaSB.WriteString("【KP独有，勿向玩家直说】\n<core_truth>\n" + ka.CoreTruth + "\n</core_truth>\n")
		}
		if strings.TrimSpace(ka.AntagonistDossier) != "" {
			kaSB.WriteString("<antagonist_dossier>\n" + ka.AntagonistDossier + "\n</antagonist_dossier>\n")
		}
		if strings.TrimSpace(ka.ThemeGuidance) != "" {
			kaSB.WriteString("<theme_guidance>\n" + ka.ThemeGuidance + "\n</theme_guidance>\n")
		}
		if strings.TrimSpace(ka.HorrorTips) != "" {
			kaSB.WriteString("<horror_tips>\n" + ka.HorrorTips + "\n</horror_tips>\n")
		}
		if down, up := strings.TrimSpace(ka.DifficultyDown), strings.TrimSpace(ka.DifficultyUp); down != "" || up != "" {
			kaSB.WriteString("<difficulty_advice>\n")
			if down != "" {
				kaSB.WriteString("如果你判断当前对调查员太难、有团灭风险，可参考：" + down + "\n")
			}
			if up != "" {
				kaSB.WriteString("如果你判断当前对调查员太容易、缺乏张力，可参考：" + up + "\n")
			}
			kaSB.WriteString("</difficulty_advice>\n")
		}
		var sizeAdvice string
		switch {
		case len(gctx.Session.Players) == 1:
			sizeAdvice = strings.TrimSpace(ka.SoloAdvice)
		case len(gctx.Session.Players) > 1:
			sizeAdvice = strings.TrimSpace(ka.GroupAdvice)
		}
		if sizeAdvice != "" {
			kaSB.WriteString("<group_size_advice>\n" + sizeAdvice + "\n</group_size_advice>\n")
		}
		if kaSB.Len() > 0 {
			reminderSB.WriteString("\n<keeper_appendix>\n" + kaSB.String() + "</keeper_appendix>\n")
		}
	}
	// NOTE: 运行时注入 balance_rules；空值时跳过，不产生任何段落。
	if section := BuildDirectorPrompt(balanceRules); section != "" {
		reminderSB.WriteString(section)
	}
	if currentDayPlan(&gctx.Session) == nil {
		reminderSB.WriteString("\n" + dayPlanReminder + "若只是玩家之间直接接话，仍可第一批单独用 relay。\n")
	}
	reminderSB.WriteString("\n" + kpTurnReminder)
	reminderSB.WriteString("</system-reminder>\n")

	return []llm.ChatMessage{
		{Role: "user", Content: stateSB.String()},
		{Role: "user", Content: reminderSB.String()},
	}
}

// buildActiveNPCBlock 渲染在场临时NPC状态，供Director保持场景一致性。
func buildActiveNPCBlock(tempNPCs []models.SessionNPC) string {
	if len(tempNPCs) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("\nActive NPC:\n")
	for _, npc := range tempNPCs {
		state := npcDisplayState(npc)
		line := fmt.Sprintf("<npc> <name> %s </name> (%s)", npc.Name, state)
		if strings.TrimSpace(npc.Attitude) != "" {
			line += " <br/> 态度:" + strings.TrimSpace(npc.Attitude)
		}
		if strings.TrimSpace(npc.Goal) != "" {
			line += " <br/> 目标:" + strings.TrimSpace(npc.Goal)
		}
		if strings.TrimSpace(npc.Location) != "" {
			line += " <br/> 位置:" + strings.TrimSpace(npc.Location)
		}
		app := npc.Stats.Data["APP"]
		pow := npc.Stats.Data["POW"]
		dex := npc.Stats.Data["DEX"]
		mov := npc.Stats.Data["MOV"]
		if app > 0 || pow > 0 || dex > 0 || mov > 0 {
			line += fmt.Sprintf(" <br/> 主要属性: APP %d / POW %d / DEX %d / MOV %d", app, pow, dex, mov)
		}
		if strings.TrimSpace(npc.SessionMemory) != "" {
			line += " <br/>【有Session级特殊状态:需query_npc_card查看】"
		}
		line += "</npc>"
		sb.WriteString(line + "\n")
	}
	return sb.String()
}

// buildActiveClocksBlock 渲染本局当前活跃的危机时钟 / 模组机制追踪器，让 KP 每轮掌握精确格数与暗钟状态。
func buildActiveClocksBlock(clocks []models.SessionClock) string {
	if len(clocks) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("<active_clocks>\n")
	for _, c := range clocks {
		vis := "公开"
		if !c.Visible {
			vis = "暗钟·仅KP可见"
		}
		line := fmt.Sprintf("  • %s [%d/%d]（%s）", c.Name, c.Current, c.Max, vis)
		if strings.TrimSpace(c.Stage) != "" {
			line += " 阶段：" + strings.TrimSpace(c.Stage)
		}
		if c.Current >= c.Max {
			line += " 【已满】"
		}
		if strings.TrimSpace(c.Description) != "" {
			line += " — " + strings.TrimSpace(c.Description)
		}
		sb.WriteString(line + "\n")
	}
	sb.WriteString("</active_clocks>\n")
	return sb.String()
}

// stopReasonNote 把上一个周期被强制结束的原因转成写给 KP 的一句话；自然结束或未知原因返回空串。
func stopReasonNote(s StopReason) string {
	switch s {
	case StopHostStop:
		return "上一个发言周期被房主打断，打断前已经发布的消息玩家都看到了；请接着当前局面继续，不要重复已经说过的内容。"
	case StopLoop:
		return "上一个发言周期因为重复发出相同的工具调用而被强制终止；请换一种做法，信息足够时用 narrate 发布这一拍，需要调查员介入时用 ask_players 点名。"
	case StopStall:
		return "上一个发言周期因为长时间没有向玩家发布任何消息而被强制终止；请尽快向玩家交代进展，需要玩家决定时用 ask_players 点名。"
	case StopError:
		return "上一个发言周期因为出错而中断；已经执行完的结算仍然有效，请先核对当前状态再继续，避免重复结算。"
	}
	return ""
}

// buildKPCurrentActionBlock 渲染玩家/管理员本周期提交的原始输入(intent/debug标签)，
// 包在buildKPTurnOpening的<player_turn floor=N>标签内，发送版即归档版，不再有单独的
// "归档版"改写这段记录。
func buildKPCurrentActionBlock(gctx GameContext) string {
	var sb strings.Builder
	if gctx.KPFloor != "" {
		fmt.Fprintf(&sb, "<kp_floor reason='%s'>", gctx.KPFloor)
		switch gctx.KPFloor {
		case KPFloorOpening:
			location := ""
			if gctx.Session.Scenario.Content.Data.HasProgression() {
				location = "若开场在模组场景，先为每名在场调查员调用update_location并确认成功。"
			}
			sb.WriteString("\n" + strings.Replace(kpOpeningPrompt, "{{OPENING_LOCATION}}", location, 1))
		case KPFloorHostContinue:
			sb.WriteString("房主要求你继续推进，不再等待未回应的调查员。跳过发言不代表同意行动或快进。")
		case KPFloorResume:
			sb.WriteString("上一段因上下文过长被总结后自动续跑，没有新的玩家输入。接着上次的局面主持，已结算的不重做，中断的选择交还本人。")
		}
		if stop := stopReasonNote(gctx.LastStop); stop != "" {
			sb.WriteString("\n" + stop)
		}
		if len(gctx.SkippedNames) > 0 {
			sb.WriteString(fmt.Sprintf("\n被点名但没有回应、本段被跳过的调查员：%s。", xmlEscape(strings.Join(gctx.SkippedNames, "、"))))
		}
		sb.WriteString("\n没有新的玩家输入：推进世界/NPC/时间；不得替调查员做决定或补交行动声明；需要调查员决定时用 ask_players 点名。</kp_floor>\n")
		if len(gctx.PendingActions) == 0 {
			return sb.String()
		}
		if gctx.KPFloor == KPFloorResume {
			sb.WriteString("以下是上段留下的声明，不是重新提交。对照回执与遭遇状态，只接续尚未结算的部分，不重复执行：\n")
		} else {
			sb.WriteString("以下是被点名者在房主要求继续前已经提交的声明：\n")
		}
	} else if gctx.AskedQuestion != "" {
		sb.WriteString("<asked>" + gctx.AskedQuestion + "</asked>\n")
	}
	getTag := func(s string, isAdmin bool) string {
		if isAdmin {
			if strings.Contains(s, "DEBUG") {
				return "debug"
			}
		}
		return "intent"
	}
	if len(gctx.PendingActions) > 1 {
		sb.WriteString("\nMulti-player inputs; process each CUR line once; use advance_time if needed.\n")
		hasDbg := false
		for _, a := range gctx.PendingActions {
			tag := getTag(a.Content, a.IsAdmin)
			if tag == "debug" {
				hasDbg = true
			}
			userType := "player"
			if tag == "debug" {
				userType = "admin"
			}
			isDebug := false
			if userType == "admin" {
				isDebug = true
			}
			extra := ""
			if !isDebug {
				extra = "(请留意system-reminder标签中可能包含的自动提示)"
			}
			sb.WriteString(fmt.Sprintf("<%s %s='%s' debug='%v'> %s %s</%s>\n", tag, userType, xmlAttrSQ(a.PlayerName), isDebug, xmlEscape(a.Content), extra, tag))
		}
		if hasDbg {
			sb.WriteString("\nNOTE: USER INPUT DEBUG COMMAND FOLLOW THE COMMAND\n")
		}
	} else {
		tag := getTag(gctx.UserInput, gctx.UserInputAdmin)
		userType := "player"
		if tag == "debug" {
			userType = "admin"
		}
		isDebug := false
		if tag == "debug" {
			isDebug = true
		}
		extra := ""
		if !isDebug {
			extra = "(请留意system-reminder标签中可能包含的自动提示)"
		}
		sb.WriteString(fmt.Sprintf("<%s %s='%s' debug='%v'> %s %s</%s>\n", tag, userType, xmlAttrSQ(gctx.UserName), isDebug, xmlEscape(gctx.UserInput), extra, tag))
	}
	return sb.String()
}
