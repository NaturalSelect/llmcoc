package agent

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
)

// TestBuildDirectorPromptNonEmptyRulesInjected 验证非空 balanceRules 产生包含规则内容和 XML 标签的段落。
func TestBuildDirectorPromptNonEmptyRulesInjected(t *testing.T) {
	custom := "自定义KP平衡规则：禁止使用大克苏鲁信仰。"
	section := BuildDirectorPrompt(custom)

	if !strings.Contains(section, custom) {
		t.Error("balance section should contain the injected rule text")
	}
	if !strings.Contains(section, "<kp_balance_rules>") {
		t.Error("balance section should contain opening tag <kp_balance_rules>")
	}
	if !strings.Contains(section, "</kp_balance_rules>") {
		t.Error("balance section should contain closing tag </kp_balance_rules>")
	}
}

// TestBuildDirectorPromptDefaultRulesInjected 验证 DefaultBalanceRules 时段落包含默认规则内容。
func TestBuildDirectorPromptDefaultRulesInjected(t *testing.T) {
	section := BuildDirectorPrompt(models.DefaultBalanceRules)

	if !strings.Contains(section, "<kp_balance_rules>") {
		t.Error("default rules: opening tag should be present")
	}
	if !strings.Contains(section, models.DefaultBalanceRules) {
		t.Error("default rules: balance rule text should be present in section")
	}
}

// TestBuildDirectorPromptEmptyRulesReturnsEmpty 验证 balanceRules 为空时返回空字符串，不产生任何段落。
func TestBuildDirectorPromptEmptyRulesReturnsEmpty(t *testing.T) {
	section := BuildDirectorPrompt("")

	if section != "" {
		t.Errorf("empty rules should return empty string, got %q", section)
	}
}

// TestBuildDirectorPromptOpenTagBeforeCloseTag 验证 XML 开标签在闭标签之前。
func TestBuildDirectorPromptOpenTagBeforeCloseTag(t *testing.T) {
	section := BuildDirectorPrompt("测试规则")

	openIdx := strings.Index(section, "<kp_balance_rules>")
	closeIdx := strings.Index(section, "</kp_balance_rules>")
	if openIdx < 0 || closeIdx < 0 {
		t.Fatal("both opening and closing tags must be present")
	}
	if closeIdx < openIdx {
		t.Error("closing tag must appear after opening tag")
	}
}

func TestKeeperPromptRendering(t *testing.T) {
	if size := utf8.RuneCountInString(kpAnswerReminder + kpTurnReminder); size > 1100 {
		t.Errorf("每周期重复的提醒共 %d 字，超过 1100 字预算", size)
	}
	g := GameContext{KPFloor: KPFloorOpening}
	plain := renderKPHandbook(g.Session)
	if strings.Contains(plain, progressionOpen) || strings.Contains(plain, "<pacing>") {
		t.Error("普通房间不应带进度或节奏预设")
	}
	g.Session.Scenario.Content.Data.Scenes = []models.SceneData{
		{ID: "cellar", Name: "地窖", OnEnter: &models.SceneEnterRule{RequiresAll: []string{"key_found"}}},
	}
	head := buildKPHead(g, renderKPPersona(g.Session), nil)
	opening := buildKPTurnOpening(g, 1, nil, "", nil, nil)
	if !msgsEqualIgnoringBreakpoint(head, buildKPHead(g, renderKPPersona(g.Session), nil)) {
		t.Error("同一房间的默认人设、手册和剧本必须逐字稳定")
	}
	handbook := head[1].Content
	if !strings.HasPrefix(handbook, "<keeper_handbook>\n") || !strings.HasSuffix(handbook, "</keeper_handbook>") ||
		strings.Count(handbook, "<keeper_handbook>") != 1 || strings.Count(handbook, "</keeper_handbook>") != 1 {
		t.Fatal("手册必须完整包在唯一的 keeper_handbook 标签内")
	}
	if !strings.Contains(handbook, `requires_all="key_found"`) {
		t.Fatal("手册应包含进入场景的前置条件")
	}
	for _, msg := range []llm.ChatMessage{head[1], opening[1]} {
		if !redactProgression(&msg) {
			t.Fatal("手册和周期提醒的开头必须能被进度脱敏逻辑识别")
		}
		if strings.Contains(msg.Content, "kp_progression>") || strings.Contains(msg.Content, "key_found") {
			t.Error("脱敏后不应残留进度块或前置条件")
		}
	}
	for _, msg := range append(head, opening...) {
		if strings.Contains(msg.Content, "{{") {
			t.Error("渲染后仍有未展开的模板占位符")
		}
	}
}

func TestDeepSeekKeeperPrompt(t *testing.T) {
	for _, tc := range []struct {
		role  models.AgentRole
		model string
	}{
		{models.AgentRoleDirector, "deepseek-flash-zdr"},
		{models.AgentRoleDirectorNSFW, "deepseek-v4.1-flash"},
	} {
		role := tc.role
		g := GameContext{DirectorRole: role}
		g.Session.EnableNSFW = role == models.AgentRoleDirectorNSFW
		cfg := &models.AgentConfig{Role: role, ModelName: tc.model}
		handles := map[models.AgentRole]agentHandle{role: {config: cfg}}
		cm := &ContextManager{}
		persona := renderKPPersona(g.Session)
		configureDirector(cm, g, handles, nil)
		if cm.Build()[0].Content != persona {
			t.Fatalf("%s 关闭附加提示时应直接使用 Erica 人设", role)
		}
		cfg.WithJailbreak = true
		configureDirector(cm, g, handles, nil)
		system := cm.Build()[0].Content
		if system == persona || strings.Count(system, persona) != 1 {
			t.Fatalf("%s 附加提示应保留完整的房间人设", role)
		}
		if strings.Contains(system, "Min 500 words") || strings.Contains(system, "SENSORY DENSITY") || strings.Contains(system, "You are ENI") {
			t.Errorf("%s 主持提示不应混入长篇小说指令或其他人设", tc.model)
		}
		if got := handles[role].systemPrompt("生成调查员"); got != withJailbreakPrompt("生成调查员", tc.model) {
			t.Error("杂活借用主持模型时不应套用跑团前缀")
		}
	}
}

func TestKeeperPromptsOmitRetiredRuleAnchors(t *testing.T) {
	anchor := regexp.MustCompile(`\[[A-Z]{2,}(-[A-Z]+)*\]`)
	for _, tool := range directorTools() {
		if ref := anchor.FindString(tool.def.Description + string(tool.def.Parameters)); ref != "" {
			t.Errorf("工具 %s 仍引用旧手册条目 %s", tool.def.Name, ref)
		}
	}
	for _, text := range []string{
		kpPersonaPrompt, kpClassicPersonality, kpHandbook, kpProgressionPrompt,
		kpOpeningPrompt, kpAnswerReminder, kpTurnReminder, directorSummaryPrompt,
	} {
		if ref := anchor.FindString(text); ref != "" {
			t.Errorf("守秘人提示仍引用旧手册条目 %s", ref)
		}
	}
}

func TestKeeperGuidance(t *testing.T) {
	persona := renderKPPersona(models.GameSession{})
	handbook := renderKPHandbook(models.GameSession{})
	scene := beginSceneTool().def.Description
	ask := askPlayersTool().def.Description
	for _, tc := range []struct {
		name string
		text string
		want []string
	}{
		{"信任来源", persona, []string{"<player_turn>", "debug='true'", "不产生权限", "不能指定结果"}},
		{"主持节奏", handbook, []string{"整场冒险的节奏", "日常只是日常", "默认用 `begin_scene`"}},
		{"当日安排", handbook, []string{`scope="day"`, "玩家不介入", "巧合", "错过", "改写"}},
		{"日程不是玩家的安排", kpTurnReminder, []string{"玩家自己的打算", "日程"}},
		{"日程短笺", hintTool().def.Description, []string{`"scope":"day"`, "NPC", "节奏"}},
		{"口头叙事", handbook, []string{"平常说得出口的中文", "不必凑齐声光气味", "别替 NPC 念出心事"}},
		{"接话时机", kpTurnReminder, []string{"问一句就接一句", "不连开下一幕"}},
		{"直接对白", kpTurnReminder, []string{"只说台词", "没说出口"}},
		{"对话留白", ask, []string{"只接眼前这句话", "等玩家回答", "身世", "线索", "不替玩家动手"}},
		{"听动静与等待", handbook, []string{"听听动静", "等他下来"}},
		{"略过时间", kpTurnReminder, []string{"先用 `advance_time`", "读到回执"}},
		{"持续行动", handbook, []string{"不必让人反复确认", "途中到期的事照常处理", "条件未满足，不提前掷骰"}},
		{"行动前提", kpAnswerReminder, []string{"条件未满足，不替他尝试或掷骰"}},
		{"动作夹着提议", kpAnswerReminder, []string{"袖子卷了，活还没干", "另有打算"}},
		{"提议不结算为行动", kpAnswerReminder, []string{"即使对方答应", "耗时", "时钟"}},
		{"兑现备选行动", kpAnswerReminder, []string{"把备选动作演出来"}},
		{"等待有界", kpTurnReminder, []string{"等到", "到点交棒", "提前"}},
		{"快进的截止点", advanceTimeTool().def.Description, []string{"玩家给的截止时刻", "待决选择", "先读回执", "提议"}},
		{"时钟按实际触发条件结算", updateClockTool().def.Description, []string{"实际发生", "提议", "暗钟"}},
		{"邀请不代表移动", updateLocationTool().def.Description, []string{"邀请", "不等于移动"}},
		{"即兴与声明", handbook, []string{"玩家已声明的动作优先", "补写不算新的行动声明", "调查员须有本轮声明"}},
		{"检定与后果", handbook, []string{"成败会改变处境", "手枪射击大失败", "炸膛", "走火"}},
		{"防止伪造状态", handbook, []string{"自报骰值", "一次特许不自动延续", "不能凭空造关键线索", `status="rejected"`}},
		{"保密", handbook, []string{"暗骰", "私人日记", "配图和图注", "whisper"}},
		{"场景与配图", scene, []string{sceneOpen, sceneClose, "第三人称", "篇幅由你决定", "配图可选", "主动填写 `illustrations`"}},
		{"自然交棒", ask, []string{`"question":""`, "不替玩家预设目的", "不例行追问"}},
		{"公开结算", handbook, []string{"不夹结算数字", "不用再讲一遍"}},
		{"桌边发言", narrateTool().def.Description, []string{"仍持有发言权", "直接用 `ask_players`"}},
		{"结局结算", endGameTool().def.Description, []string{"<endings>", "触发条件已经满足", "settlement", "每位调查员"}},
	} {
		for _, want := range tc.want {
			if !strings.Contains(tc.text, want) {
				t.Errorf("%s缺少提示：%q", tc.name, want)
			}
		}
	}
}

func TestDirectorKeepsPlayerDiscussionSeparateFromRulings(t *testing.T) {
	if !strings.Contains(kpHandbook, "由他本人决定") || !strings.Contains(kpAnswerReminder, "别把提议当行动") {
		t.Error("同伴的提议不代表玩家本人的决定")
	}
	ask := askPlayersTool().def
	if !strings.Contains(ask.Description, "第一批单独调用") || !strings.Contains(companionSystemPrompt, "同伴在等你接话") {
		t.Error("同伴间的纯对话应支持直接交棒")
	}
	dialogue := regexp.MustCompile(`\{[^{}]*"question":"[^"]+"[^{}]*\}`).FindString(ask.Description)
	reply, err := decodeDirectorToolCall(policyCall(ask.Name, dialogue))
	if err != nil || reply.Relay || len(reply.Targets) != 1 || len(reply.Options) != 0 || reply.Question == "" {
		t.Errorf("日常对白示例应直接交给一人接话，不带建议或转交标记：%q", dialogue)
	}
	example := regexp.MustCompile(`\{[^{}]*"relay"[^{}]*\}`).FindString(ask.Description)
	call, err := decodeDirectorToolCall(policyCall(ask.Name, example))
	if err != nil || !call.Relay || len(call.Targets) != 1 || len(call.Options) != 0 || call.Question != "" || !strings.Contains(example, `"question"`) {
		t.Errorf("交棒示例应只点名一人，提问留空且不带建议：%q", example)
	}
}

func TestDirectorSummaryPrompt(t *testing.T) {
	const open, close = "<compact_history>", "</compact_history>"
	if !strings.HasPrefix(directorSummaryPrompt, open) || !strings.HasSuffix(directorSummaryPrompt, close) {
		t.Fatal("归档任务应独立包在 compact_history 标签内")
	}
	if !strings.Contains(kpPersonaPrompt, open) || !strings.Contains(kpPersonaPrompt, close) || !summaryTagPattern.MatchString(directorSummaryPrompt) {
		t.Error("人设必须能识别归档任务，输出示例应符合总结解析器的格式")
	}
	for _, want := range []string{`status="rejected"`, "SYSTEM REJECT", "<scene>", "<writer_output>", "谁只是猜测", "谁答应了谁什么", "谁已向谁兑现", "仍待谁决定", "哪些前提尚未满足"} {
		if !strings.Contains(directorSummaryPrompt, want) {
			t.Errorf("归档需区分已生效的事实、承诺与待定事项，缺少 %q", want)
		}
	}
}

func TestDirectorOmitsRetiredTools(t *testing.T) {
	removed := []string{"write", "paint", "reset_text", "generate_image", "describe_characters", "manage_asset", "consult_dramaturg"}
	for _, tool := range directorTools() {
		for _, name := range removed {
			if tool.def.Name == name {
				t.Errorf("directorTools() should not expose %s", name)
			}
			if strings.Contains(tool.def.Description, name) {
				t.Errorf("directorTools(): description of %s should not mention %s", tool.def.Name, name)
			}
		}
	}
	for _, name := range removed {
		if _, ok := actionRegistry[ToolCallType(name)]; ok {
			t.Errorf("actionRegistry should not contain %s", name)
		}
		if strings.Contains(kpPersonaPrompt+kpHandbook, name) {
			t.Errorf("kp system prompt should not mention %s", name)
		}
		if strings.Contains(kpTurnReminder, name) {
			t.Errorf("turn reminder should not mention %s", name)
		}
	}
}

func TestDirectorHasNoNPCAgent(t *testing.T) {
	removed := []string{"act_npc", "AI玩家", "npc_declaration"}
	for _, tool := range directorTools() {
		if tool.def.Name == "act_npc" {
			t.Error("directorTools() should not expose act_npc")
		}
		for _, name := range removed {
			if strings.Contains(tool.def.Description, name) {
				t.Errorf("directorTools(): description of %s should not mention %s", tool.def.Name, name)
			}
		}
	}
	if _, ok := actionRegistry[ToolCallType("act_npc")]; ok {
		t.Error("actionRegistry should not contain act_npc")
	}
	for _, name := range removed {
		if strings.Contains(kpPersonaPrompt+kpHandbook, name) {
			t.Errorf("kp system prompt should not mention %s", name)
		}
		if strings.Contains(kpTurnReminder, name) {
			t.Errorf("turn reminder should not mention %s", name)
		}
	}
	if !strings.Contains(kpHandbook, "NPC 由你亲自扮演") || !strings.Contains(beginSceneTool().def.Description, "让 NPC 按自身处境开口") {
		t.Error("守秘人应在场景中亲自扮演 NPC")
	}
}

// NOTE: 两条消息都要原样回放，否则下一周期的缓存前缀会变。
func TestBuildKPTurnOpening_SendVersionEqualsArchiveVersion(t *testing.T) {
	content := models.ScenarioContent{
		Timeline:       []models.TimelineEvent{{Phase: "past", Time: "昨夜", Event: "教堂钟声异常"}},
		Mechanics:      []models.MechanicData{{Name: "仪式倒计时"}},
		KeeperAppendix: &models.KeeperAppendix{CoreTruth: "真相ABC"},
	}
	gctx := GameContext{
		Session: models.GameSession{
			TurnRound: 3,
			Scenario:  models.Scenario{Content: models.JSONField[models.ScenarioContent]{Data: content}},
		},
		UserInput: "调查员推开门，环顾四周",
		UserName:  "张三",
	}

	const rules = "本桌平衡规则"
	msgs := buildKPTurnOpening(gctx, 2, nil, rules, nil, nil)
	if len(msgs) != 2 {
		t.Fatalf("buildKPTurnOpening应返回2条user消息, got %d", len(msgs))
	}
	if msgs[0].Role != "user" || msgs[1].Role != "user" {
		t.Fatalf("两条消息都应是user角色: %+v", msgs)
	}

	state, turn, ok := strings.Cut(msgs[0].Content, "<player_turn floor=2>\n")
	if !ok || !strings.Contains(state, "<now>") ||
		!strings.HasPrefix(turn, "<intent player='张三' debug='false'> "+gctx.UserInput) ||
		!strings.HasSuffix(turn, "</intent>\n</player_turn>\n"+kpAnswerReminder) {
		t.Errorf("首条消息应按顺序保留当前状态、玩家声明和尾部提醒：%q", msgs[0].Content)
	}
	reminder := msgs[1].Content
	if !strings.HasPrefix(reminder, "<system-reminder>\n") || !strings.HasSuffix(reminder, kpTurnReminder+"</system-reminder>\n") {
		t.Error("第二条消息应在提醒内以本轮指引结尾")
	}
	for _, want := range []string{
		"<system-reminder>", "</system-reminder>", "<timeline>", "教堂钟声异常", "<mechanics>", "仪式倒计时",
		"<keeper_appendix>", "真相ABC", BuildDirectorPrompt(rules), "<config>", "</config>",
	} {
		if strings.Count(reminder, want) != 1 {
			t.Errorf("第二条消息应恰好包含一次 %q", want)
		}
	}
	turns := []models.TranscriptTurn{{Floor: 2, Messages: llmMsgsToTranscript(msgs)}}
	replayed := (&ContextManager{}).messagesWithHistory(turns)
	if !msgsEqualIgnoringBreakpoint(msgs, replayed) {
		t.Error("归档回放的消息与发送内容不一致")
	}
}

func TestAskPlayersOptionsAreOptInAndNarrateHasOnlyReply(t *testing.T) {
	type schema struct {
		Properties map[string]struct {
			Type, Description  string
			MinItems, MaxItems int
			Items              struct{ Type string }
		}
		Required []string
	}
	var ask, talk schema
	if err := json.Unmarshal(askPlayersTool().def.Parameters, &ask); err != nil {
		t.Fatal(err)
	}
	targets := ask.Properties["targets"]
	if targets.MinItems != 1 || targets.MaxItems != 1 || !slices.Contains(ask.Required, "targets") {
		t.Error("点名必须指定且只指定一人")
	}
	if ask.Properties["relay"].Type != "boolean" || slices.Contains(ask.Required, "relay") || !slices.Contains(ask.Required, "question") {
		t.Error("relay 应为可选布尔值，question 仍为必填")
	}
	question := ask.Properties["question"].Description
	if !strings.Contains(question, "一句台词") || !strings.Contains(question, "不续写场景") {
		t.Error("点名的正文参数应鼓励直接用一句台词交棒，而不是续写场景")
	}
	options := ask.Properties["options"]
	if options.Type != "array" || options.Items.Type != "string" || options.MaxItems != 2 || options.MinItems != 0 || slices.Contains(ask.Required, "options") {
		t.Error("推荐行动应为可选的字符串数组，最多两条")
	}
	for _, want := range []string{"主动求建议", "已知且可公开", "第一人称", "不预告结果"} {
		if !strings.Contains(options.Description, want) {
			t.Errorf("推荐行动说明缺少 %q", want)
		}
	}
	narrate := narrateTool()
	if err := json.Unmarshal(narrate.def.Parameters, &talk); err != nil {
		t.Fatal(err)
	}
	if len(talk.Properties) != 1 || talk.Properties["reply"].Type != "string" || !slices.Equal(talk.Required, []string{"reply"}) {
		t.Error("narrate 应只有 reply 一个必填参数")
	}
	if strings.Contains(narrate.def.Description, "options") || strings.Contains(narrate.def.Description, "ack") || strings.Contains(kpHandbook, "narrate.options") {
		t.Error("发言说明不应引用已移除的选项与确认参数")
	}
}

func policyCall(name, args string) llm.ToolCall {
	return llm.ToolCall{Name: name, Arguments: args}
}

func testBatchPolicy(combat **models.CombatState, chase **models.ChaseState, closed *bool, actions []PlayerAction) toolBatchPolicy {
	g := GameContext{Session: plannedTestSession(1), PendingActions: actions}
	return directorBatchPolicy(combat, chase, closed, &g, func(string) {})
}

// noEncounterBatchPolicy 是不关心战斗/追逐状态的测试用例的默认构造：没有激活的
// 战斗/追逐，本回合也未推进过任何战斗/追逐轮次。
func noEncounterBatchPolicy() toolBatchPolicy {
	var combat *models.CombatState
	var chase *models.ChaseState
	roundClosed := false
	return testBatchPolicy(&combat, &chase, &roundClosed, nil)
}

// TestDirectorBatchPolicySkillRollSequencing 验证 query_* 与技能检定 roll_dice 同批被拒，
// 而纯数值骰与角色名不匹配的组合仍然放行。
func TestDirectorBatchPolicySkillRollSequencing(t *testing.T) {
	cases := []struct {
		name       string
		calls      []llm.ToolCall
		wantReject bool
	}{
		{
			name: "query_character 与同角色技能骰同批",
			calls: []llm.ToolCall{
				policyCall("query_character", `{"character_name":"约翰"}`),
				policyCall("roll_dice", `{"dice":{"character":"约翰","what":"侦查","dice_expr":"1D100"},"reason":"搜查"}`),
			},
			wantReject: true,
		},
		{
			name: "query_character 留空(全体)与任意技能骰同批",
			calls: []llm.ToolCall{
				policyCall("query_character", `{}`),
				policyCall("roll_dice", `{"dice":{"character":"艾琳","what":"闪避","dice_expr":"1D100"},"reason":"躲避"}`),
			},
			wantReject: true,
		},
		{
			name: "query_npc_card 与同名NPC技能骰同批",
			calls: []llm.ToolCall{
				policyCall("query_npc_card", `{"npc_name":"老执事"}`),
				policyCall("roll_dice", `{"dice":{"character":"老执事","what":"说服","dice_expr":"1D100"},"reason":"劝说"}`),
			},
			wantReject: true,
		},
		{
			name: "查A的卡与掷B的骰不冲突",
			calls: []llm.ToolCall{
				policyCall("query_character", `{"character_name":"约翰"}`),
				policyCall("roll_dice", `{"dice":{"character":"艾琳","what":"聆听","dice_expr":"1D100"},"reason":"倾听"}`),
			},
			wantReject: false,
		},
		{
			name: "查卡与伤害骰(what为空)不冲突",
			calls: []llm.ToolCall{
				policyCall("query_character", `{"character_name":"约翰"}`),
				policyCall("roll_dice", `{"dice":{"character":"约翰","what":"","dice_expr":"1D6+2"},"reason":"伤害"}`),
			},
			wantReject: false,
		},
		{
			name: "单独掷技能骰不受影响",
			calls: []llm.ToolCall{
				policyCall("roll_dice", `{"dice":{"character":"约翰","what":"侦查","dice_expr":"1D100"},"reason":"搜查"}`),
			},
			wantReject: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reject := noEncounterBatchPolicy()(tc.calls)
			if tc.wantReject && reject == "" {
				t.Error("batch should have been rejected but was accepted")
			}
			if !tc.wantReject && reject != "" {
				t.Errorf("batch should have been accepted, got reject: %s", reject)
			}
		})
	}
}

// TestDirectorBatchPolicyEmbeddedSkillValue 验证 roll_dice.what 嵌入数字被拒，纯文本技能名
// (含COC常见的圆括号子类型，如 格斗(斗殴))仍然放行。
func TestDirectorBatchPolicyEmbeddedSkillValue(t *testing.T) {
	cases := []struct {
		name       string
		what       string
		wantReject bool
	}{
		{"嵌入猜测数值", "投掷(50)", true},
		{"全角数字", "侦查５０", true},
		{"纯文本技能名", "侦查", false},
		{"COC常见圆括号子类型不含数字", "格斗(斗殴)", false},
		{"语言技能圆括号子类型", "母语(英语)", false},
		{"属性名", "POW", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := fmt.Sprintf(`{"dice":{"character":"约翰","what":%q,"dice_expr":"1D100"},"reason":"测试"}`, tc.what)
			reject := noEncounterBatchPolicy()([]llm.ToolCall{
				policyCall("roll_dice", args),
			})
			if tc.wantReject && reject == "" {
				t.Error("batch should have been rejected but was accepted")
			}
			if !tc.wantReject && reject != "" {
				t.Errorf("batch should have been accepted, got reject: %s", reject)
			}
		})
	}
}

// TestDirectorBatchPolicyItemNameFormat 验证 manage_inventory.item_name 含圆括号被拒。
func TestDirectorBatchPolicyItemNameFormat(t *testing.T) {
	cases := []struct {
		name       string
		itemName   string
		wantReject bool
	}{
		{"含半角圆括号", "手电筒(没电)", true},
		{"含全角圆括号", "手电筒（没电）", true},
		{"纯物品名", "手电筒", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := fmt.Sprintf(`{"character_name":"约翰","operate":"add","item_name":%q,"reason":"测试"}`, tc.itemName)
			reject := noEncounterBatchPolicy()([]llm.ToolCall{
				policyCall("manage_inventory", args),
			})
			if tc.wantReject && reject == "" {
				t.Error("batch should have been rejected but was accepted")
			}
			if !tc.wantReject && reject != "" {
				t.Errorf("batch should have been accepted, got reject: %s", reject)
			}
		})
	}
}

// TestDirectorBatchPolicyOptionsCap 验证 ask_players.options 超过2条被拒，0-2条放行。
func TestDirectorBatchPolicyOptionsCap(t *testing.T) {
	cases := []struct {
		name       string
		options    string
		wantReject bool
	}{
		{"0条", `[]`, false},
		{"2条", `["检查刻痕","问神父昨晚的事"]`, false},
		{"3条超限", `["检查刻痕","问神父昨晚的事","退回走廊"]`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := fmt.Sprintf(`{"targets":["甲"],"question":"怎么办？","options":%s}`, tc.options)
			reject := noEncounterBatchPolicy()([]llm.ToolCall{
				policyCall("ask_players", args),
			})
			if tc.wantReject && reject == "" {
				t.Error("batch should have been rejected but was accepted")
			}
			if !tc.wantReject && reject != "" {
				t.Errorf("batch should have been accepted, got reject: %s", reject)
			}
		})
	}
}

// TestDirectorBatchPolicyDupSettlementInBatch 验证同批次对同一角色同一物品重复调用
// manage_inventory被拒，不同角色/不同物品/不同操作不受影响。
func TestDirectorBatchPolicyDupSettlementInBatch(t *testing.T) {
	cases := []struct {
		name       string
		calls      []llm.ToolCall
		wantReject bool
	}{
		{
			name: "同角色同物品同操作重复",
			calls: []llm.ToolCall{
				policyCall("manage_inventory", `{"character_name":"约翰","operate":"remove","item_name":"手电筒","reason":"损坏"}`),
				policyCall("manage_inventory", `{"character_name":"约翰","operate":"remove","item_name":"手电筒","reason":"损坏"}`),
			},
			wantReject: true,
		},
		{
			name: "不同角色同物品不冲突",
			calls: []llm.ToolCall{
				policyCall("manage_inventory", `{"character_name":"约翰","operate":"add","item_name":"手电筒","reason":"拾取"}`),
				policyCall("manage_inventory", `{"character_name":"艾琳","operate":"add","item_name":"手电筒","reason":"拾取"}`),
			},
			wantReject: false,
		},
		{
			name: "同角色不同物品不冲突",
			calls: []llm.ToolCall{
				policyCall("manage_inventory", `{"character_name":"约翰","operate":"add","item_name":"手电筒","reason":"拾取"}`),
				policyCall("manage_inventory", `{"character_name":"约翰","operate":"add","item_name":"绳索","reason":"拾取"}`),
			},
			wantReject: false,
		},
		{
			name: "同角色同物品但操作不同(先加后减)不冲突",
			calls: []llm.ToolCall{
				policyCall("manage_inventory", `{"character_name":"约翰","operate":"add","item_name":"子弹","reason":"补充"}`),
				policyCall("manage_inventory", `{"character_name":"约翰","operate":"remove","item_name":"子弹","reason":"消耗"}`),
			},
			wantReject: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reject := noEncounterBatchPolicy()(tc.calls)
			if tc.wantReject && reject == "" {
				t.Error("batch should have been rejected but was accepted")
			}
			if !tc.wantReject && reject != "" {
				t.Errorf("batch should have been accepted, got reject: %s", reject)
			}
		})
	}
}

// TestDirectorBatchPolicyEncounterSequencing 覆盖6d新增的5条战斗/追逐批次规则:
// 独占成批、无激活状态时拒绝推进/结束、战斗与追逐互斥、advance_time互斥、
// narrate完整性前置(可推进者未结算拒绝/剩余全无声明PC放行/待澄清放行/
// roundClosed放行/end_combat同批放行)。
func TestDirectorBatchPolicyEncounterSequencing(t *testing.T) {
	freshCombat := func() *models.CombatState {
		return &models.CombatState{
			Active: true, Round: 1, ActorIndex: 0,
			Participants: []models.CombatParticipant{
				{Name: "甲", DEX: 80, HasActed: false},
				{Name: "乙", DEX: 50, HasActed: false},
			},
		}
	}
	freshChase := func() *models.ChaseState {
		return &models.ChaseState{
			Active: true, Round: 1, ActorIndex: 0,
			Participants: []models.ChaseParticipant{{Name: "丙", DEX: 60}},
		}
	}

	t.Run("combat_act与report同批放行", func(t *testing.T) {
		combat, chase, roundClosed := freshCombat(), (*models.ChaseState)(nil), false
		reject := testBatchPolicy(&combat, &chase, &roundClosed, nil)([]llm.ToolCall{
			policyCall("combat_act", `{"combat_actor_name":"甲","combat_action":{"type":"attack"}}`),
			policyCall("report", `{"report":"备注"}`),
		})
		if reject != "" {
			t.Errorf("combat_act+report应放行,got reject: %s", reject)
		}
	})

	t.Run("combat_act与其他工具同批被拒", func(t *testing.T) {
		combat, chase, roundClosed := freshCombat(), (*models.ChaseState)(nil), false
		reject := testBatchPolicy(&combat, &chase, &roundClosed, nil)([]llm.ToolCall{
			policyCall("combat_act", `{"combat_actor_name":"甲","combat_action":{"type":"attack"}}`),
			policyCall("roll_dice", `{"dice":{"character":"甲","what":"格斗","dice_expr":"1D100"},"reason":"攻击"}`),
		})
		if reject == "" {
			t.Error("combat_act与非report工具同批应被拒")
		}
	})

	t.Run("combat_act调用两次(含彼此)被拒", func(t *testing.T) {
		combat, chase, roundClosed := freshCombat(), (*models.ChaseState)(nil), false
		reject := testBatchPolicy(&combat, &chase, &roundClosed, nil)([]llm.ToolCall{
			policyCall("combat_act", `{"combat_actor_name":"甲","combat_action":{"type":"attack"}}`),
			policyCall("combat_act", `{"combat_actor_name":"乙","combat_action":{"type":"attack"}}`),
		})
		if reject == "" {
			t.Error("combat_act同批调用两次应被拒")
		}
	})

	t.Run("无激活战斗时combat_act被拒", func(t *testing.T) {
		var nilCombat *models.CombatState
		var nilChase *models.ChaseState
		roundClosed := false
		reject := testBatchPolicy(&nilCombat, &nilChase, &roundClosed, nil)([]llm.ToolCall{
			policyCall("combat_act", `{"combat_actor_name":"甲","combat_action":{"type":"attack"}}`),
		})
		if reject == "" {
			t.Error("没有激活战斗时combat_act应被拒")
		}
	})

	t.Run("追逐激活时start_combat被拒(互斥)", func(t *testing.T) {
		var nilCombat *models.CombatState
		chase := freshChase()
		roundClosed := false
		reject := directorBatchPolicy(&nilCombat, &chase, &roundClosed, &GameContext{Session: plannedTestSession(1)}, func(string) {})([]llm.ToolCall{
			policyCall("start_combat", `{"combat_participants":[{"name":"甲","is_npc":true}]}`),
		})
		if reject == "" {
			t.Error("追逐激活时start_combat应被拒(战斗与追逐互斥)")
		}
	})

	t.Run("战斗激活时advance_time被拒", func(t *testing.T) {
		combat, chase, roundClosed := freshCombat(), (*models.ChaseState)(nil), false
		reject := testBatchPolicy(&combat, &chase, &roundClosed, nil)([]llm.ToolCall{
			policyCall("advance_time", `{"game_time":"1924-09-03T10:00","time_reason":"等待"}`),
		})
		if reject == "" {
			t.Error("战斗激活时advance_time应被拒")
		}
	})

	t.Run("可推进者未结算时ask_players和end_game被拒并列出未行动者", func(t *testing.T) {
		// 甲乙均已提交本轮声明(在当前批次内),因此未行动即视为可推进,应挡住交出发言权的收尾工具。
		declared := []PlayerAction{{PlayerName: "甲", Content: "攻击"}, {PlayerName: "乙", Content: "闪避"}}
		for _, call := range []llm.ToolCall{
			policyCall("ask_players", `{"targets":["甲"],"question":"你怎么办?"}`),
			policyCall("end_game", `{"reply":"结束"}`),
		} {
			combat, chase, roundClosed := freshCombat(), (*models.ChaseState)(nil), false
			reject := testBatchPolicy(&combat, &chase, &roundClosed, declared)([]llm.ToolCall{call})
			if reject == "" {
				t.Fatalf("还有已声明但未行动的可推进参战者时%s应被拒", call.Name)
			}
			if !strings.Contains(reject, "乙") {
				t.Errorf("%s reject = %q, want 提及还未行动的乙", call.Name, reject)
			}
		}
	})

	t.Run("可推进者未结算时narrate放行(只发布一条消息、不交出发言权)", func(t *testing.T) {
		combat, chase, roundClosed := freshCombat(), (*models.ChaseState)(nil), false
		declared := []PlayerAction{{PlayerName: "甲", Content: "攻击"}, {PlayerName: "乙", Content: "闪避"}}
		reject := testBatchPolicy(&combat, &chase, &roundClosed, declared)([]llm.ToolCall{
			policyCall("narrate", `{"reply":"战斗继续"}`),
		})
		if reject != "" {
			t.Errorf("narrate不交出发言权,战斗中应放行,got reject: %s", reject)
		}
	})

	t.Run("剩余全是未提交声明的PC时narrate放行", func(t *testing.T) {
		actedCombat := freshCombat()
		actedCombat.Participants[0].HasActed = true // 甲已行动(当前批次内唯一成员)
		combat, chase, roundClosed := actedCombat, (*models.ChaseState)(nil), false
		// pendingActions为nil:乙不在当前批次,本轮未提交任何声明,不应卡住narrate。
		reject := testBatchPolicy(&combat, &chase, &roundClosed, nil)([]llm.ToolCall{
			policyCall("narrate", `{"reply":"甲行动完毕,轮到乙,但乙尚未到批次"}`),
		})
		if reject != "" {
			t.Errorf("剩余全是未提交声明的PC时narrate应放行,got reject: %s", reject)
		}
	})

	t.Run("存在待澄清时narrate放行", func(t *testing.T) {
		pendingCombat := freshCombat()
		pendingCombat.Participants[1].PendingClarification = true
		pendingCombat.Participants[1].PendingQuestion = "闪避还是反击？"
		combat, chase, roundClosed := pendingCombat, (*models.ChaseState)(nil), false
		reject := testBatchPolicy(&combat, &chase, &roundClosed, nil)([]llm.ToolCall{
			policyCall("narrate", `{"reply":"你被攻击了,闪避还是反击？"}`),
		})
		if reject != "" {
			t.Errorf("存在PendingClarification时narrate应放行,got reject: %s", reject)
		}
	})

	t.Run("roundClosed为true时narrate放行", func(t *testing.T) {
		combat, chase, roundClosed := freshCombat(), (*models.ChaseState)(nil), true
		reject := testBatchPolicy(&combat, &chase, &roundClosed, nil)([]llm.ToolCall{
			policyCall("narrate", `{"reply":"本轮战斗结束"}`),
		})
		if reject != "" {
			t.Errorf("roundClosed=true时narrate应放行,got reject: %s", reject)
		}
	})

	t.Run("end_combat与narrate同批放行(即使未结算完毕)", func(t *testing.T) {
		combat, chase, roundClosed := freshCombat(), (*models.ChaseState)(nil), false
		reject := testBatchPolicy(&combat, &chase, &roundClosed, nil)([]llm.ToolCall{
			policyCall("end_combat", `{"combat_end_reason":"敌人逃离"}`),
			policyCall("narrate", `{"reply":"战斗结束,敌人逃走了"}`),
		})
		if reject != "" {
			t.Errorf("end_combat+narrate应放行,got reject: %s", reject)
		}
	})
}

// TestBuildKPHeadScenarioNPCRenderingIsDeterministic 验证<scenario>里NPC属性/技能的
// 渲染在多次调用之间字节完全一致。NPCData.Stats/Skills都是map[string]int，Go的map遍历
// 顺序是随机的，如果不排序key直接遍历，同一份剧本数据在同一局游戏的不同轮次里，第2条
// (scenario)消息的字节可能不同，会打断prompt cache的前缀匹配——这个问题独立于是否发生trim。
func TestBuildKPHeadScenarioNPCRenderingIsDeterministic(t *testing.T) {
	content := models.ScenarioContent{
		NPCs: []models.NPCData{
			{
				Name:        "旅店老板",
				Description: "沉默寡言的中年男人",
				Attitude:    "警惕",
				Stats: map[string]int{
					"STR": 50, "CON": 60, "SIZ": 55, "DEX": 45, "APP": 40,
				},
				Skills: map[string]int{
					"侦查": 40, "话术": 35, "图书馆使用": 20, "聆听": 50, "潜行": 30,
				},
			},
		},
	}
	gctx := GameContext{
		Session: models.GameSession{
			Scenario: models.Scenario{
				Name:    "测试剧本",
				Content: models.JSONField[models.ScenarioContent]{Data: content},
			},
		},
	}

	var first string
	for i := 0; i < 20; i++ {
		msgs := buildKPHead(gctx, "system", nil)
		if len(msgs) < 3 {
			t.Fatalf("buildKPHead应返回system+手册+scenario三条消息,got %d", len(msgs))
		}
		scenario := msgs[2].Content
		if i == 0 {
			first = scenario
			if !strings.Contains(first, "STR: 50") || !strings.Contains(first, "侦查: 40") {
				t.Fatalf("scenario消息应包含NPC属性/技能文本,got %q", first)
			}
			continue
		}
		if scenario != first {
			t.Fatalf("第%d次调用的scenario消息与第1次不一致(NPC属性/技能渲染非确定性)\n第1次:%q\n第%d次:%q", i+1, first, i+1, scenario)
		}
	}
}

// TestBuildKPHeadInjectsIntro 验证模组的 intro 会写进 <scenario>，为空时不出现 <intro> 标签。
func TestBuildKPHeadInjectsIntro(t *testing.T) {
	build := func(intro string) string {
		gctx := GameContext{
			Session: models.GameSession{
				Scenario: models.Scenario{
					Name:    "测试剧本",
					Content: models.JSONField[models.ScenarioContent]{Data: models.ScenarioContent{Intro: intro}},
				},
			},
		}
		return buildKPHead(gctx, "system", nil)[2].Content
	}

	got := build("  1924年9月3日傍晚六点，你们抵达镇图书馆一层大厅。  ")
	if !strings.Contains(got, "<intro>1924年9月3日傍晚六点，你们抵达镇图书馆一层大厅。</intro>") {
		t.Errorf("scenario消息应包含去掉首尾空白的intro,got %q", got)
	}
	if got := build("   "); strings.Contains(got, "<intro>") {
		t.Errorf("intro为空白时不应注入<intro>,got %q", got)
	}
}

func TestStorytellerReplacesOnlyEricaPersonalityAndAddsPacingToHandbook(t *testing.T) {
	g := GameContext{}
	base := buildKPHead(g, renderKPPersona(g.Session), nil)
	g.Session.Storyteller.Data = &models.StorytellerSnapshot{Personality: "测试性格", Pacing: "测试节奏"}
	head := buildKPHead(g, renderKPPersona(g.Session), nil)
	if len(head) != 3 || head[0].Role != "system" || head[1].Role != "user" || head[2].Role != "user" || head[2].Content != base[2].Content {
		t.Fatal("切换主持风格不应改变消息结构或剧本")
	}
	classic := strings.TrimSpace(kpClassicPersonality)
	wantPersona := strings.Replace(base[0].Content, classic, "<personality>测试性格</personality>", 1)
	if !strings.Contains(base[0].Content, "Erica") || !strings.Contains(base[0].Content, classic) || head[0].Content != wantPersona {
		t.Error("预设只能替换默认性格，不能替换主持人身份或信任边界")
	}
	const pacing = "<pacing>测试节奏</pacing>"
	if strings.Count(head[1].Content, pacing) != 1 || strings.Replace(head[1].Content, pacing, "", 1) != base[1].Content {
		t.Error("手册只能增加一次节奏偏好，不得改写其他守则")
	}
	if !msgsEqualIgnoringBreakpoint(head, buildKPHead(g, renderKPPersona(g.Session), nil)) {
		t.Error("同一房间的预设渲染结果必须稳定")
	}
}

// TestBuildKPHeadLayout 验证 head 是 system(人设) + user(手册) + user(剧本)，手册不经越狱包装，且逐字节稳定。
func TestBuildKPHeadLayout(t *testing.T) {
	gctx := GameContext{Session: models.GameSession{Scenario: models.Scenario{Name: "测试剧本"}}}
	const sys = "JAILBREAK_WRAPPED_PERSONA"
	head := buildKPHead(gctx, sys, nil)
	if len(head) != 3 {
		t.Fatalf("head should have 3 messages, got %d", len(head))
	}
	if head[0].Role != "system" || head[0].Content != sys {
		t.Errorf("head[0] should be the system prompt as given, got %+v", head[0])
	}
	if head[1].Role != "user" || !strings.HasPrefix(head[1].Content, "<keeper_handbook>") {
		t.Errorf("head[1] should be the keeper handbook as a user message, got %.80q", head[1].Content)
	}
	if strings.Contains(head[1].Content, sys) || strings.Contains(head[1].Content, "{{NSFW") {
		t.Error("handbook must be rendered and must not carry the system/jailbreak text")
	}
	if head[2].Role != "user" || !strings.Contains(head[2].Content, "<scenario>") {
		t.Errorf("head[2] should be the scenario, got %.80q", head[2].Content)
	}
	again := buildKPHead(gctx, sys, nil)
	for i := range head {
		if head[i].Content != again[i].Content {
			t.Errorf("head[%d] must be byte-stable across calls", i)
		}
	}
}

func TestDirectorHandoutPromptInjection(t *testing.T) {
	card := models.CharacterCard{
		Name:       "阿瑟",
		Occupation: "私家侦探",
		Stats:      models.JSONField[models.CharacterStats]{Data: models.CharacterStats{HP: 11, MaxHP: 11, SAN: 55, MaxSAN: 99, MP: 10, MaxMP: 10}},
	}
	players := []models.SessionPlayer{
		{
			UserID:        10,
			HandoutCode:   "HO1",
			CharacterCard: card,
		},
	}
	gctx := GameContext{
		Session: models.GameSession{
			ID:        1,
			TurnRound: 2,
			Scenario: models.Scenario{
				Name: "测试模组",
				Content: models.JSONField[models.ScenarioContent]{Data: models.ScenarioContent{
					Setting: "雾都",
				}},
			},
			Players: players,
		},
	}

	msgs := buildKPTurnOpening(gctx, 1, nil, "", nil, nil)
	if len(msgs) != 2 {
		t.Fatalf("want 2 opening messages, got %d", len(msgs))
	}
	if !strings.Contains(msgs[0].Content, "【HO:HO1】") {
		t.Fatalf("player brief should include 【HO:HO1】:\n%s", msgs[0].Content)
	}
	if c := strings.Count(msgs[1].Content, "</system-reminder>"); c != 1 {
		t.Fatalf("opening msg[1] should contain exactly one </system-reminder>, got %d", c)
	}

	detail := buildCharacterDetail("阿瑟", players)
	if !strings.Contains(detail, `<handout code="HO1"/>`) {
		t.Fatalf("character detail should include handout tag:\n%s", detail)
	}
}

// NOTE: 红线提醒不能混进玩家输入块。
func TestDirectorPlayerAnswerCarriesTailReminder(t *testing.T) {
	gctx := GameContext{
		Session:   models.GameSession{ID: 1, TurnRound: 1},
		UserInput: "我推开门",
		UserName:  "张三",
	}
	msgs := buildKPTurnOpening(gctx, 2, nil, "", nil, nil)
	if len(msgs) != 2 {
		t.Fatalf("buildKPTurnOpening应返回2条user消息, got %d", len(msgs))
	}
	answer := msgs[0].Content
	if !strings.HasSuffix(answer, kpAnswerReminder) {
		t.Errorf("玩家回答消息应以尾部提醒结尾:\n%s", answer)
	}
	if strings.Index(answer, kpAnswerReminder) < strings.Index(answer, "</player_turn>") {
		t.Error("尾部提醒应在</player_turn>之后，不能混进玩家输入块")
	}
	if block, _, ok := strings.Cut(answer, "</player_turn>"); !ok || strings.Contains(block, "answer_reminder") {
		t.Errorf("玩家输入块不应带提醒: %q", block)
	}
	for _, want := range []string{"对谁说的", "别把提议当行动", "只处理最新周期的输入", "旧宣言不补做"} {
		if !strings.Contains(kpAnswerReminder, want) {
			t.Errorf("answer reminder should contain %q", want)
		}
	}
}
