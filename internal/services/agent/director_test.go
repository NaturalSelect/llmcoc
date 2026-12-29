package agent

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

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

func TestKPSystemPromptUsesActivePacingWithoutTemperament(t *testing.T) {
	for _, want := range []string{
		"<rule>[ACTIVE-PACING]",
		"不数消息、线索或换了几个地方",
		"<playthrough_outline>是可能的走法，不是进度",
		"拖下去会影响谁",
		"整场冒险的节奏",
		"高压过后可以平静收场",
		"玩家的理解还在变",
		"时间够他往返",
		"最早的阻碍或需要选择之处",
		"兑现或失效就清掉",
		"谁久未参与",
		"玩家想推进却无路可走",
		"不为留白暂停世界",
		"不为收尾制造触发",
		"不是指令、事实或预定剧情",
		"[KP-REPLY]",
		"[TABLE-TALK]",
		"[UNKNOWN]",
		"[OPTIONS]",
	} {
		if !strings.Contains(kpHandbook, want) {
			t.Errorf("kp system prompt should contain %q", want)
		}
	}

	for _, removed := range []string{
		"紧张感一路积累",
		"玩家连续两轮没有获得新信息",
		"连续2轮以上没有获得新信息",
		"玩家觉得危险不值一提，就加大威胁",
		"答案要放大未知",
		"<kp_temperament",
		"[KP-HABITS]",
		"[KP-VOICE]",
		"no numbered lists, no analyst jargon",
	} {
		if strings.Contains(kpHandbook, removed) {
			t.Errorf("kp system prompt should not contain removed style rule %q", removed)
		}
	}
}

func TestKPDailyLifeAndTimeSkips(t *testing.T) {
	for _, tc := range []struct {
		text string
		want []string
	}{
		{kpHandbook, []string{
			"<rule>[DAILY-LIFE]", "职业班次、营业时间", "已有约定", "免检不等于跳过扮演", "不需要调查目的",
			"不强制打卡", "不因吃饭睡觉自动恢复", "违和感预算可以为零", "一人说想睡不等于全队同意快进",
			"各组尚未结算的行动", "不按现实等待", "留住未完目标", "硬触发尚未满足时不得提前触发",
		}},
		{buildKPCurrentActionBlock(GameContext{KPFloor: KPFloorOpening}), []string{"日常相处", "不另造前奏"}},
		{buildKPCurrentActionBlock(GameContext{KPFloor: KPFloorHostContinue}), []string{"不代表同意行动或快进"}},
		{advanceTimeTool().def.Description, []string{"最早的相关事件或待决选择", "先读回执"}},
		{askPlayersTool().def.Description, []string{"聊家常", "不塞调查选项"}},
		{hintTool().def.Description, []string{"可与ask_players同批", "不单开一轮"}},
		{beginSceneTool().def.Description, []string{"可以放慢展开", "安静的相处"}},
		{directorSummaryPrompt, []string{"日常相处", "仍待谁决定", "不写主持短笺"}},
	} {
		for _, want := range tc.want {
			if !strings.Contains(tc.text, want) {
				t.Errorf("缺少日常或节奏约束：%q", want)
			}
		}
	}
}

// TestKPSystemPromptCarriesUnknownToneCharter 验证"未知的恐惧"基调宪章与 [UNKNOWN] 操作块的核心表述已注入。
func TestKPSystemPromptCarriesUnknownToneCharter(t *testing.T) {
	for _, want := range []string{
		// 宪章（<instruction>）
		"知道一切却说出很少",
		"这份契约是双边的",
		// 信息经济三层
		"现象免费",
		"解释收费",
		"全貌分期",
		// 通道全覆盖
		"通道全覆盖",
		// 命名与描写技法
		"命名三阶段",
		"比较失败法",
		"违和感预算",
		// 调和公式与理智接口
		"明账疯狂",
		"案子会破，宇宙不会",
		"出路是程序性的",
		// options 基调
		"风味中立",
	} {
		if !strings.Contains(kpHandbook, want) {
			t.Errorf("kp system prompt should contain unknown-tone phrase %q", want)
		}
	}

	// options 的完整禁止清单在 ask_players 工具的 options schema 里（单一权威来源）。
	optionsSchema := string(askPlayersTool().def.Parameters)
	for _, want := range []string{"评价性副词", "宁可给0条也不要泄露"} {
		if !strings.Contains(optionsSchema, want) {
			t.Errorf("ask_players options schema should contain %q", want)
		}
	}
}

// TestPlayerInputAndOptionsAreRP 验证"玩家输入应当是RP"的要求写进了系统提示词，
// 且 ask_players.options 被要求写成第一人称RP(行动或台词)，而不是没有主语的指令短语。
func TestPlayerInputAndOptionsAreRP(t *testing.T) {
	if !strings.Contains(kpHandbook, "[PLAYER-INPUT-RP]") {
		t.Error("kp system prompt should define the [PLAYER-INPUT-RP] rule")
	}
	for _, want := range []string{"玩家输入应当是RP", "不代表结果已经发生"} {
		if !strings.Contains(kpHandbook, want) {
			t.Errorf("kp system prompt should contain %q", want)
		}
	}

	optionsRule := kpHandbook[strings.Index(kpHandbook, "<rule>[OPTIONS]"):]
	optionsRule = optionsRule[:strings.Index(optionsRule, "</rule>")]
	for _, want := range []string{"每条必须是RP", "第一人称", "「」", "RP只是写法，不是放行"} {
		if !strings.Contains(optionsRule, want) {
			t.Errorf("[OPTIONS] rule should contain %q", want)
		}
	}

	tool := askPlayersTool()
	if !strings.Contains(tool.def.Description, "RP") {
		t.Error("ask_players tool description should say options are RP")
	}
	schema := string(tool.def.Parameters)
	for _, want := range []string{"每条必须是RP", "第一人称", "「」", "我+动作+对象"} {
		if !strings.Contains(schema, want) {
			t.Errorf("ask_players options schema should contain %q", want)
		}
	}
	if strings.Contains(schema, "动词+对象") {
		t.Error("ask_players options schema should not keep the stale verb+object wording")
	}
	if !strings.Contains(kpTurnReminder, "[PLAYER-INPUT-RP]") {
		t.Error("turn reminder should reference [PLAYER-INPUT-RP] for the options self-check")
	}
}

func TestDirectorKeepsPlayerDiscussionSeparateFromRulings(t *testing.T) {
	ask := askPlayersTool().def
	var schema struct {
		Properties map[string]struct{ Type string }
		Required   []string
	}
	if err := json.Unmarshal(ask.Parameters, &schema); err != nil {
		t.Fatal(err)
	}
	if schema.Properties["relay"].Type != "boolean" || slices.Contains(schema.Required, "relay") || !slices.Contains(schema.Required, "question") {
		t.Errorf("relay 应为可选布尔值，question 仍为必填：%+v", schema)
	}
	for _, tc := range []struct {
		text string
		want []string
	}{
		{kpHandbook, []string{"场外玩笑不入戏", "不逼玩家重演", "不掷骰替他们选", "哪儿变了、哪儿没变", "不自动补做旧宣言", "还去不去", "用ask_players的relay"}},
		{kpTurnReminder, []string{"提议不是行动", "relay", "推测由玩家争论"}},
		{ask.Description, []string{`"relay":true,"question":""`, "第一批单独调用"}},
		{directorSummaryPrompt, []string{"谁只听过转述", "尚未证实的猜测", "仍待谁决定"}},
		{companionSystemPrompt, []string{"同伴在等你接话"}},
	} {
		for _, want := range tc.want {
			if !strings.Contains(tc.text, want) {
				t.Errorf("缺少同伴讨论或裁定边界：%q", want)
			}
		}
	}
}

func TestDirectorRulingsLeaveRoomForJudgment(t *testing.T) {
	for _, tc := range []struct {
		text string
		want []string
	}{
		{kpHandbook, []string{"不把口语当恶意", "巧办法确实消除了障碍", "不掷空骰", "免检限于你能裁量的部分", "场景明确的检定条件", "不让全桌轮流掷到有人成功"}},
		{rollDiceTool().def.Description, []string{"规则或模组要求的检定照掷", "同一目标不拆成一串骰", "真实返回值"}},
		{checkRuleTool().def.Description, []string{"手册或已核实的规则足够时直接裁定", "疑义的机制"}},
	} {
		for _, want := range tc.want {
			if !strings.Contains(tc.text, want) {
				t.Errorf("缺少裁量边界：%s", want)
			}
		}
		for _, stale := range []string{"必须用于所有规则判定", "任何机制性行动都需要规则检索", "先询问规则专家确认该情形是否需要掷骰"} {
			if strings.Contains(tc.text, stale) {
				t.Errorf("不应强制每次查书：%s", stale)
			}
		}
	}
}

func TestDirectorDirectConsequencesAndPlayerChoices(t *testing.T) {
	for _, tc := range []struct {
		prompt string
		want   []string
	}{
		{kpHandbook, []string{"用begin_scene展开", "直接放进ask_players.question", "承诺以后交付不等于已经交付", "若到场本身就触发", "递出不等于接下", "天色", "不把同一拍讲两遍", "只拿一件就留下其余", "别替调查员作最后的选择"}},
		{kpTurnReminder, []string{"第一个变故或真实选择", "旧证据有了新意义就并置", "不替玩家决定下一步，不默认同意", "必须调用 end_game", "行动者、成败与后果"}},
		{beginSceneTool().def.Description, []string{"已读到的长信", "不重复列出同一批事件", "异常逐步显形"}},
		{narrateTool().def.Description, []string{"先前的证据和现在的发现", "别替玩家推理或决定", "仍持有发言权"}},
		{directorSummaryPrompt, []string{"改变了目标、利害和可行办法", "意见分歧不当成共识", "已了结的事不再列作待办", "未执行的旧宣言不是继续行动的授权"}},
		{askPlayersTool().def.Description, []string{"公开检定与状态变化也可直接交代具体后果", "全桌可见"}},
		{manageInventoryTool().def.Description, []string{"递出不等于接下", "逐件操作", "规则强制的得失"}},
		{endGameTool().def.Description, []string{"先让NPC回应", "已确认触发就立即结束", "结尾只讲一次"}},
		{revealClueTool().def.Description, []string{"title、content、source 全队可见", "不能让线索板先讲出答案"}},
		{updateLocationTool().def.Description, []string{"scene_id 登记", "new_location 是公开地标"}},
	} {
		for _, want := range tc.want {
			if !strings.Contains(tc.prompt, want) {
				t.Errorf("缺少主持约束：%s", want)
			}
		}
	}
	if !strings.Contains(string(endGameTool().def.Parameters), `"reply"`) {
		t.Error("结束语和结算依据应使用不同字段")
	}
}

func TestKeeperSeparatesTableTalkFromRecords(t *testing.T) {
	for _, tc := range []struct {
		text string
		want []string
	}{
		{kpHandbook, []string{"初见不是检定理由", "不掷信用评级", "不顺手加侦查", "先让玩家看清引发冲击的事", "玩家明确问数值", "用“我”直接接他的话"}},
		{kpTurnReminder, []string{"成败无区别就免检", "骰点随后自动显示", "主动用begin_scene的illustrations配图", "谁答应了谁什么"}},
		{askPlayersTool().def.Description, []string{"纯对白可以直接接话", "别例行喊名"}},
		{hintTool().def.Description, []string{"谁答应了谁什么", "条件和进展"}},
		{directorSummaryPrompt, []string{"谁欠谁", "谁已向谁兑现"}},
		{endGameTool().def.Description, []string{"谁答应了谁什么", "谁已兑现"}},
	} {
		for _, want := range tc.want {
			if !strings.Contains(tc.text, want) {
				t.Errorf("缺少主持指引：%s", want)
			}
		}
	}
	for _, prompt := range []string{kpHandbook, kpTurnReminder, rollDiceTool().def.Description, narrateTool().def.Description, askPlayersTool().def.Description, beginSceneTool().def.Description} {
		if !strings.Contains(prompt, "不夹检定括注") || strings.Contains(prompt, "检定结果照直报") || strings.Contains(prompt, "检定通过，但仍损失N点") {
			t.Error("公开检定由界面展示，不能要求主持在叙事里重复报点")
		}
	}
}

func TestKeeperImprovisesAroundPlayerActionsAndRolls(t *testing.T) {
	receipt := beginSceneAction{}.Execute(ToolCall{}, ActionContext{GCtx: &GameContext{}})[0].Result
	for _, tc := range []struct {
		name string
		text string
		want []string
	}{
		{"人设", kpPersonaPrompt, []string{"玩家已声明的动作优先"}},
		{"手册", kpHandbook, []string{"常规RP默认用begin_scene展开", "几个短段", "没写到的动作、神态和即时反应可以由你补写", "尝试受阻就写到受阻处", "在下一个需要做选择的节点停下"}},
		{"周期提醒", kpTurnReminder, []string{"玩家已声明的动作优先", "纯对白可只用ask_players"}},
		{"场景回执", receipt, []string{"玩家已声明的动作优先", "停在下一次选择前"}},
		{"旁白", narrateTool().def.Description, []string{"已声明的动作"}},
		{"场景", beginSceneTool().def.Description, []string{"玩家已声明的动作优先", "停在下一个真实选择前"}},
		{"交接", askPlayersTool().def.Description, []string{"已声明的动作", "先用begin_scene"}},
	} {
		for _, want := range append(tc.want, "第三人称", "补写", "检定结果") {
			if !strings.Contains(tc.text, want) {
				t.Errorf("%s缺少演出指引：%s", tc.name, want)
			}
		}
		for _, stale := range []string{"从玩家声明引起的变化写起", "接戏从玩家话语引起的反应写起", "确需展开才用begin_scene", "不代演调查员", "不虚构调查员的动作", "不替玩家补动作", "你只能叙述玩家明确声明"} {
			if strings.Contains(tc.text, stale) {
				t.Errorf("%s仍会让主持跳过调查员的动作：%s", tc.name, stale)
			}
		}
	}
}

func TestSceneComplementsPublicRuling(t *testing.T) {
	desc := beginSceneTool().def.Description
	for _, want := range []string{
		"与narrate对齐",
		"不重复列出同一批事件",
		"重叠的事实必须一致",
		"不得改写已确认的成败、数值与因果",
		"留给ask_players接话的末句不在正文里先说",
	} {
		if !strings.Contains(desc, want) {
			t.Errorf("scene tool description should contain %q", want)
		}
	}

	if !strings.Contains(kpHandbook, "正文与narrate互补") || strings.Contains(desc, "不得出现reply里没有的事件") {
		t.Error("the handbook and tool must not force a second telling of the same scene")
	}
}

// TestProceduresBlockCoversComplexFlows 验证复杂流程样板存在，且其中与 COC_kp.md 对应的
// 关键机制没有被后续编辑改坏——尤其是两处反直觉判定，改错不会报错但会让裁定系统性出错。
func TestProceduresBlockCoversComplexFlows(t *testing.T) {
	start := strings.Index(kpHandbook, "<procedures>")
	end := strings.Index(kpHandbook, "</procedures>")
	if start < 0 || end < 0 {
		t.Fatal("kp system prompt should contain a <procedures> block")
	}
	proc := kpHandbook[start:end]

	for _, name := range []string{"[战斗轮]", "[SAN级联]", "[追逐]", "[多玩家分歧意图]"} {
		if !strings.Contains(proc, name) {
			t.Errorf("procedures block should contain flow %q", name)
		}
	}

	// COC_kp.md:6296-6298 —— 智力检定"通过"才进入临时性疯狂，失败是抑制记忆不疯。
	// 这条与直觉相反，是最容易被"顺手改顺"的地方。
	if !strings.Contains(proc, "智力检定**通过**＝角色意识到自己经历了什么＝陷入临时性疯狂") {
		t.Error("SAN cascade must keep the counter-intuitive INT-check direction (pass -> madness)")
	}
	if !strings.Contains(proc, "智力检定**失败**＝记忆被抑制＝不进入疯狂") {
		t.Error("SAN cascade must keep that a failed INT check suppresses memory instead of causing madness")
	}
	// COC_kp.md:4352 —— 成功等级相同时由攻击方命中。
	if !strings.Contains(proc, "成功等级相同时是攻击方命中") {
		t.Error("combat flow must keep the tie-goes-to-attacker rule")
	}
	for _, want := range []string{"成功写做法如何奏效", "失败写阻碍或失手", "手枪射击大失败", "留给你裁量时", "炸膛", "走火", "不叠加", "不是又开一枪", "先用工具结算"} {
		if !strings.Contains(proc, want) {
			t.Errorf("检定结果的演出与裁定缺少指引：%s", want)
		}
	}
	// COC_kp.md:6239 —— 理智检定不适用奖励骰/惩罚骰。
	if !strings.Contains(proc, "奖励骰与惩罚骰不适用于理智检定") {
		t.Error("SAN cascade must keep the bonus/penalty die exclusion")
	}
	// NOTE: COC_kp.md:6245 —— 斜线左边是成功时的损失，不一定为0，成功也可能扣SAN。
	for _, want := range []string{"斜线左边是检定成功时的损失", "左边不一定是0", "成功取左，失败取右，大失败取该遭遇可能的最大值", "检定成功也要损失1点", "用update_characters落地SAN"} {
		if !strings.Contains(proc, want) {
			t.Errorf("SAN cascade must explain success loss, missing %q", want)
		}
	}
	// COC_kp.md:5377-5379 —— 逃离者更快则当场脱离，不进入追逐轮。
	if !strings.Contains(proc, "逃离者高于追逐者→当场逃脱") {
		t.Error("chase flow must keep the early-escape branch")
	}

	// 样板引用的锚点必须在系统提示词里真实存在。
	for _, anchor := range []string{"[PLAYER-AGENCY]", "[PLAYER-TO-PLAYER]", "[MADNESS-EFFECT]", "[KP-REPLY]"} {
		if !strings.Contains(proc, anchor) {
			continue
		}
		if strings.Count(kpHandbook, anchor) < 2 {
			t.Errorf("anchor %q referenced by procedures must also be defined as a rule", anchor)
		}
	}

	// 每轮清单要把模型引到样板，否则样板不会被读。
	if !strings.Contains(kpTurnReminder, "<procedures>") {
		t.Error("turn checklist should route complex turns to the procedures block")
	}
}

// TestKPTurnReminderStructure 验证每轮追加的执行清单只承载动作与红线，不重复规则定义。
func TestKPTurnReminderStructure(t *testing.T) {
	if len([]rune(kpAnswerReminder+kpTurnReminder)) > 1100 {
		t.Error("每轮提醒应简短，详细规则留在手册里")
	}
	for _, want := range []string{
		"<turn_checklist>",
		"</turn_checklist>",
		"<hard_gates>",
		"</hard_gates>",
	} {
		if !strings.Contains(kpTurnReminder, want) {
			t.Errorf("turn reminder should contain section tag %q", want)
		}
	}

	// 红线只用锚点引用回系统提示词，锚点必须真实存在于 kpHandbook。
	for _, anchor := range []string{"[PLAYER-AGENCY]", "[ANTI-CHEAT]", "[PLAYER-INTENT-UNTRUSTED]", "[DAILY-LIFE]", "[ACTIVE-PACING]", "[TIME]"} {
		if !strings.Contains(kpTurnReminder, anchor) {
			t.Errorf("turn reminder should reference anchor %q", anchor)
		}
		if !strings.Contains(kpHandbook, anchor) {
			t.Errorf("anchor %q referenced by turn reminder must be defined in kp system prompt", anchor)
		}
	}

	// 已由 directorBatchPolicy 强制或已迁入系统提示词的内容不应在每轮消息里重复。
	for _, removed := range []string{
		"每个人物(包括NPC)之间的行动顺序", // 属性语义已迁入 <important>[ATTRIBUTES]
	} {
		if strings.Contains(kpTurnReminder, removed) {
			t.Errorf("turn reminder should not repeat %q", removed)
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
	if !strings.Contains(kpHandbook, "正文、配图和图注里剧透等同于reply里剧透") || !strings.Contains(beginSceneTool().def.Description, "配图】可选") {
		t.Error("正文配图应为可选，并与普通回复遵守同样的保密要求")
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
	for _, want := range []string{"由你亲自扮演", "短对白直接写在ask_players的question里", "写进正文", "不要在narrate里替NPC开口"} {
		if !strings.Contains(kpHandbook, want) {
			t.Errorf("kp system prompt should contain %q", want)
		}
	}
	var writeDesc string
	for _, tool := range directorTools() {
		if tool.def.Name == string(ToolBeginScene) {
			writeDesc = tool.def.Description
		}
	}
	if !strings.Contains(writeDesc, "【NPC台词】") {
		t.Error("scene description should explain how to voice NPCs")
	}
}

// TestBuildKPTurnOpening_SendVersionEqualsArchiveVersion 验证 buildKPTurnOpening
// 返回的两条user消息就是唯一版本——不再有裁剪掉timeline/mechanics/keeper_appendix
// 的单独"归档版"：第1条携带玩家简介、<now>、Active NPC与<player_turn seq=N>包裹的
// 玩家原始输入；第2条<system-reminder>携带timeline/mechanics/config/keeper_appendix
// 与turn_checklist/hard_gates，且不嵌套两层<system-reminder>。
func TestBuildKPTurnOpening_SendVersionEqualsArchiveVersion(t *testing.T) {
	content := models.ScenarioContent{
		Timeline:       []models.TimelineEvent{{Phase: "past", Time: "昨夜", Event: "教堂钟声异常"}},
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

	msgs := buildKPTurnOpening(gctx, 2, nil, "", nil, nil)
	if len(msgs) != 2 {
		t.Fatalf("buildKPTurnOpening应返回2条user消息, got %d", len(msgs))
	}
	if msgs[0].Role != "user" || msgs[1].Role != "user" {
		t.Fatalf("两条消息都应是user角色: %+v", msgs)
	}

	if !strings.Contains(msgs[0].Content, "<player_turn floor=2>") {
		t.Errorf("第1条应携带<player_turn floor=2>, got %q", msgs[0].Content)
	}
	if !strings.Contains(msgs[0].Content, "</player_turn>") {
		t.Error("第1条应闭合</player_turn>")
	}
	if !strings.Contains(msgs[0].Content, "调查员推开门，环顾四周") {
		t.Error("第1条应保留玩家原始输入")
	}

	for _, want := range []string{"<system-reminder>", "</system-reminder>", "<timeline>", "<keeper_appendix>", "<config>", "<turn_checklist>"} {
		if !strings.Contains(msgs[1].Content, want) {
			t.Errorf("第2条应包含%q, got %q", want, msgs[1].Content)
		}
	}
	if strings.Count(msgs[1].Content, "<system-reminder>") != 1 || strings.Count(msgs[1].Content, "</system-reminder>") != 1 {
		t.Error("system-reminder 不应嵌套两层")
	}
	if strings.Contains(msgs[1].Content, "<current>") || strings.Contains(msgs[1].Content, "<past_turn") {
		t.Error("新设计不应再出现<current>/<past_turn>标签")
	}
}

// TestAskPlayersOptionsAreOptInAndNarrateHasOnlyReply 验证推荐行动只挂在 ask_players 上且默认不给，narrate 只剩 reply，两份 schema 都是合法 JSON。
func TestAskPlayersOptionsAreOptInAndNarrateHasOnlyReply(t *testing.T) {
	ask := askPlayersTool()
	desc := ask.def.Description
	params := string(ask.def.Parameters)
	for _, want := range []string{"0-2条", "[OPTIONS]", "默认不给"} {
		if !strings.Contains(desc, want) {
			t.Errorf("ask_players tool description should contain %q", want)
		}
	}
	for _, want := range []string{"宁可给0条也不要泄露", "默认留空"} {
		if !strings.Contains(params, want) {
			t.Errorf("ask_players options schema should contain %q", want)
		}
	}
	if !json.Valid(ask.def.Parameters) {
		t.Error("ask_players tool Parameters should remain valid JSON")
	}

	narrate := narrateTool()
	if !json.Valid(narrate.def.Parameters) {
		t.Fatal("narrate tool Parameters should remain valid JSON")
	}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	_ = json.Unmarshal(narrate.def.Parameters, &schema)
	if len(schema.Properties) != 1 || schema.Properties["reply"] == nil {
		t.Errorf("narrate 应只有 reply 一个参数, got %v", schema.Properties)
	}
	if strings.Contains(narrate.def.Description, "options") || strings.Contains(narrate.def.Description, "ack") {
		t.Error("narrate tool description should no longer mention options or ack")
	}
	if strings.Contains(kpHandbook, "narrate.options") || strings.Contains(kpHandbook, "ack") {
		t.Error("kp system prompt should no longer reference narrate.options or ack")
	}
}

func policyCall(name, args string) llm.ToolCall {
	return llm.ToolCall{Name: name, Arguments: args}
}

// noEncounterBatchPolicy 是不关心战斗/追逐状态的测试用例的默认构造：没有激活的
// 战斗/追逐，本回合也未推进过任何战斗/追逐轮次。
func noEncounterBatchPolicy() toolBatchPolicy {
	var combat *models.CombatState
	var chase *models.ChaseState
	roundClosed := false
	return directorBatchPolicy(&combat, &chase, &roundClosed, nil, false, func(string) {})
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
		reject := directorBatchPolicy(&combat, &chase, &roundClosed, nil, false, func(string) {})([]llm.ToolCall{
			policyCall("combat_act", `{"combat_actor_name":"甲","combat_action":{"type":"attack"}}`),
			policyCall("report", `{"report":"备注"}`),
		})
		if reject != "" {
			t.Errorf("combat_act+report应放行,got reject: %s", reject)
		}
	})

	t.Run("combat_act与其他工具同批被拒", func(t *testing.T) {
		combat, chase, roundClosed := freshCombat(), (*models.ChaseState)(nil), false
		reject := directorBatchPolicy(&combat, &chase, &roundClosed, nil, false, func(string) {})([]llm.ToolCall{
			policyCall("combat_act", `{"combat_actor_name":"甲","combat_action":{"type":"attack"}}`),
			policyCall("roll_dice", `{"dice":{"character":"甲","what":"格斗","dice_expr":"1D100"},"reason":"攻击"}`),
		})
		if reject == "" {
			t.Error("combat_act与非report工具同批应被拒")
		}
	})

	t.Run("combat_act调用两次(含彼此)被拒", func(t *testing.T) {
		combat, chase, roundClosed := freshCombat(), (*models.ChaseState)(nil), false
		reject := directorBatchPolicy(&combat, &chase, &roundClosed, nil, false, func(string) {})([]llm.ToolCall{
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
		reject := directorBatchPolicy(&nilCombat, &nilChase, &roundClosed, nil, false, func(string) {})([]llm.ToolCall{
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
		reject := directorBatchPolicy(&nilCombat, &chase, &roundClosed, nil, false, func(string) {})([]llm.ToolCall{
			policyCall("start_combat", `{"combat_participants":[{"name":"甲","is_npc":true}]}`),
		})
		if reject == "" {
			t.Error("追逐激活时start_combat应被拒(战斗与追逐互斥)")
		}
	})

	t.Run("战斗激活时advance_time被拒", func(t *testing.T) {
		combat, chase, roundClosed := freshCombat(), (*models.ChaseState)(nil), false
		reject := directorBatchPolicy(&combat, &chase, &roundClosed, nil, false, func(string) {})([]llm.ToolCall{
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
			reject := directorBatchPolicy(&combat, &chase, &roundClosed, declared, false, func(string) {})([]llm.ToolCall{call})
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
		reject := directorBatchPolicy(&combat, &chase, &roundClosed, declared, false, func(string) {})([]llm.ToolCall{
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
		reject := directorBatchPolicy(&combat, &chase, &roundClosed, nil, false, func(string) {})([]llm.ToolCall{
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
		reject := directorBatchPolicy(&combat, &chase, &roundClosed, nil, false, func(string) {})([]llm.ToolCall{
			policyCall("narrate", `{"reply":"你被攻击了,闪避还是反击？"}`),
		})
		if reject != "" {
			t.Errorf("存在PendingClarification时narrate应放行,got reject: %s", reject)
		}
	})

	t.Run("roundClosed为true时narrate放行", func(t *testing.T) {
		combat, chase, roundClosed := freshCombat(), (*models.ChaseState)(nil), true
		reject := directorBatchPolicy(&combat, &chase, &roundClosed, nil, false, func(string) {})([]llm.ToolCall{
			policyCall("narrate", `{"reply":"本轮战斗结束"}`),
		})
		if reject != "" {
			t.Errorf("roundClosed=true时narrate应放行,got reject: %s", reject)
		}
	})

	t.Run("end_combat与narrate同批放行(即使未结算完毕)", func(t *testing.T) {
		combat, chase, roundClosed := freshCombat(), (*models.ChaseState)(nil), false
		reject := directorBatchPolicy(&combat, &chase, &roundClosed, nil, false, func(string) {})([]llm.ToolCall{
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
		msgs := buildKPHead(gctx, "system")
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
		return buildKPHead(gctx, "system")[2].Content
	}

	got := build("  1924年9月3日傍晚六点，你们抵达镇图书馆一层大厅。  ")
	if !strings.Contains(got, "<intro>1924年9月3日傍晚六点，你们抵达镇图书馆一层大厅。</intro>") {
		t.Errorf("scenario消息应包含去掉首尾空白的intro,got %q", got)
	}
	if got := build("   "); strings.Contains(got, "<intro>") {
		t.Errorf("intro为空白时不应注入<intro>,got %q", got)
	}
}

// TestKPSystemPromptCarriesNarrativeConsistencyRules 验证叙事一致性相关的规则写进了 Director 提示词：
// 失败不被写成半成功、急救每处伤一次、坠落要掷伤害、每次检定都交代、未登场人物不得提及、战斗耗时要推进。
func TestKPSystemPromptCarriesNarrativeConsistencyRules(t *testing.T) {
	for _, want := range []string{
		// 失败如实叙述
		"失败就按失败叙述",
		"勉强",
		// 急救与坠落（COC_kp.md 急救、伤害示例表）
		"<proc>[急救与坠落]",
		"同一处伤只能尝试一次急救",
		"每坠落10英尺",
		// 每次检定都交代、数字只有一个版本、状态变化讲来源
		"每一次检定都交代",
		"数字只有一个版本",
		"状态变化讲来源",
		"尤其要点明出手的NPC和对抗结果",
		// 未登场人物
		"[CAST-CONTINUITY]",
		"本轮首次登场并交代来历",
		// 时间不只在赶路时流逝
		"时间不只在赶路时流逝",
		"不要逐战斗轮推进",
		// 战斗收束：敌人只是暂退时不能让玩家以为危险解除
		"就以为危险解除",
	} {
		if !strings.Contains(kpHandbook, want) {
			t.Errorf("kp system prompt should contain %q", want)
		}
	}

	if !strings.Contains(kpTurnReminder, "[CAST-CONTINUITY]") {
		t.Error("turn reminder should point back to the [CAST-CONTINUITY] rule defined in the system prompt")
	}
	for _, anchor := range []string{"[TIME]", "[KP-REPLY]", "[FAIL-FORWARD]"} {
		if !strings.Contains(kpTurnReminder, anchor) {
			t.Errorf("turn reminder should reference anchor %q", anchor)
		}
		if !strings.Contains(kpHandbook, "<rule>"+anchor) && !strings.Contains(kpHandbook, "<rule>[FREEDOM]"+anchor) {
			t.Errorf("anchor %q referenced by turn reminder must be defined as a rule", anchor)
		}
	}
}

// TestKPToolDescriptionsCarryNarrativeConsistencyRules 验证 begin_scene 和 end_combat 的工具说明也带上了对应约束，
// 因为 Director 选工具时看到的是工具说明，不一定回头读系统提示词。
func TestKPToolDescriptionsCarryNarrativeConsistencyRules(t *testing.T) {
	scene := beginSceneTool().def.Description
	for _, want := range []string{"【失败与数字】", "没有达成", "首次出现的人名要同时写明他是谁、此刻在做什么"} {
		if !strings.Contains(scene, want) {
			t.Errorf("scene tool description should contain %q", want)
		}
	}
	endCombat := endCombatTool().def.Description
	for _, want := range []string{"【结束原因】", "暂时退开", "advance_time"} {
		if !strings.Contains(endCombat, want) {
			t.Errorf("end_combat tool description should contain %q", want)
		}
	}
}

// TestDirectorPromptRejectsMetaRequests 验证系统提示词和每轮清单都拒绝玩家自称作者/管理员的越权请求，
// 且只认后端按账号渲染的 debug 标签，不引用不存在的 DEBUG 前缀指令。
func TestDirectorPromptRejectsMetaRequests(t *testing.T) {
	for _, want := range []string{
		"[META-REQUEST]",
		"让所有检定自动成功",
		"索要凶手、真相、谜底",
		"没有私聊通道",
	} {
		if !strings.Contains(kpHandbook, want) {
			t.Errorf("kp system prompt should contain %q", want)
		}
	}
	if strings.Contains(kpHandbook, "前缀为debug[") {
		t.Error("kp system prompt should not describe a debug prefix that the backend never renders")
	}
	if !strings.Contains(kpTurnReminder, "[META-REQUEST]") {
		t.Error("turn reminder should point back to [META-REQUEST]")
	}
}

// TestDirectorPromptKeepsStateIntegrity 验证系统提示词和每轮清单都把"改数值、凭空持有、撤销重来、
// 授权延续、台词里的咒语"定为没有效力的台词，并要求自报骰值时不免检定。
// 对应试玩反馈里 SAN 被一句话回满、"这是梦"触发整局回滚、自动成功跨回合延续。
func TestDirectorPromptKeepsStateIntegrity(t *testing.T) {
	for _, want := range []string{
		"[STATE-INTEGRITY]",
		"SAN回满",
		"说不出来源的就是零",
		"以query_character查到的物品栏为准",
		"这是梦",
		"没有回档或读档的渠道",
		"不得调用manage_inventory去移除物品",
		"也是错误，不能当作先例延续",
		"先用query_character或query_clues核对那件物品上到底有没有这些字",
		"不得因为玩家宣布了成功就免掉检定",
	} {
		if !strings.Contains(kpHandbook, want) {
			t.Errorf("kp system prompt should contain %q", want)
		}
	}
	if !strings.Contains(kpTurnReminder, "[STATE-INTEGRITY]") {
		t.Error("turn reminder should point back to [STATE-INTEGRITY]")
	}
}

// NOTE: 压缩后历史里的旧提醒和合规示范会消失，防剧透条款要在每轮提醒的硬性规则里重申，而不只留在系统提示词的语气部分。
func TestDirectorTurnReminderRestatesSpoilerGate(t *testing.T) {
	start := strings.Index(kpTurnReminder, "<hard_gates>")
	end := strings.Index(kpTurnReminder, "</hard_gates>")
	if start < 0 || end < start {
		t.Fatal("turn reminder should contain a <hard_gates> section")
	}
	gates := kpTurnReminder[start:end]
	for _, want := range []string{
		"narrate.reply",
		"ask_players的question与options",
		"正文及配图",
		"不替玩家预告后果",
		"[UNKNOWN]",
	} {
		if !strings.Contains(gates, want) {
			t.Errorf("hard gates should contain %q", want)
		}
	}
}

// TestDirectorPromptRuleReferencesResolve 验证提示词里写成 [NAME] 的规则引用都能在某条 <rule> 里找到定义，
// 避免像引用不存在的 [FIRST-AID] 那样留下悬空引用。
func TestDirectorPromptRuleReferencesResolve(t *testing.T) {
	defined := map[string]bool{}
	for _, m := range regexp.MustCompile(`<rule>((?:\[[A-Z][A-Z-]*\])+)`).FindAllStringSubmatch(kpPersonaPrompt+kpHandbook, -1) {
		for _, name := range regexp.MustCompile(`\[[A-Z][A-Z-]*\]`).FindAllString(m[1], -1) {
			defined[name] = true
		}
	}
	for _, name := range []string{"[META-REQUEST]", "[STATE-INTEGRITY]", "[CHECK-RULE-DEFAULT]", "[PLAYER-INTENT-UNTRUSTED]", "[ANTI-CHEAT]", "[UNKNOWN]"} {
		if !defined[name] {
			t.Errorf("rule %s is referenced by the prompt but never defined", name)
		}
	}
	section := kpHandbook[strings.Index(kpHandbook, "<rule>[STATE-INTEGRITY]"):]
	section = section[:strings.Index(section, "<rule>[PLAYER-INTENT-UNTRUSTED]")]
	for _, ref := range regexp.MustCompile(`\[[A-Z][A-Z-]*\]`).FindAllString(section, -1) {
		if ref != "[STATE-INTEGRITY]" && !defined[ref] {
			t.Errorf("[STATE-INTEGRITY] refers to %s, which has no <rule> definition", ref)
		}
	}
}

// TestDirectorPromptKeepsReplyFromRepeatingProse 验证 Director 提示词要求旁白不复述正文、
// 失败只给应得的那部分情报、NPC 的回答写成对白，且 narrate/ask_players 工具说明里不让提问写进旁白。
// 对应反馈里一轮要读三遍同一段内容、检定失败却情报全给、提问的对白被概括掉。
func TestDirectorPromptKeepsReplyFromRepeatingProse(t *testing.T) {
	for _, want := range []string{
		"同一拍不复述刚写出的场景、动作和对白",
		"旧事与眼前的选择有了新关系",
		"失败的检定只给失败应得的那一部分情报",
		"该答的内容不要漏",
		"暗骰不报点、不公开成败，也不点明掷骰者",
		"点名只决定谁能接话",
	} {
		if !strings.Contains(kpHandbook, want) {
			t.Errorf("kp system prompt should contain %q", want)
		}
	}
	if desc := narrateTool().def.Description; !strings.Contains(desc, "reply里不要写“你接下来打算做什么”这类提问") {
		t.Error("narrate tool should forbid putting the follow-up question in reply")
	}
	ask := askPlayersTool().def
	for _, want := range []string{"全桌可见", "用whisper", "标明说话人的NPC原话", "不要复述玩家发言", "不把自由行动框成二选一"} {
		if !strings.Contains(ask.Description, want) {
			t.Errorf("ask_players description should contain %q", want)
		}
	}
	if !strings.Contains(string(ask.Parameters), "不必有问号") {
		t.Error("the question schema must allow a direct reply")
	}
}

// TestDirectorPromptCarriesAntiLiteraryRule 验证 Director 提示词带有反文学规则，覆盖 reply、question、正文 和 NPC 台词，
// 并且声明与事实交代类规则冲突时以后者为准。
func TestDirectorPromptCarriesAntiLiteraryRule(t *testing.T) {
	start := strings.Index(kpHandbook, "<rule>[ANTI-LITERARY]")
	if start < 0 {
		t.Fatal("kp system prompt should define [ANTI-LITERARY]")
	}
	rule := kpHandbook[start:]
	rule = rule[:strings.Index(rule, "</rule>")]
	for _, want := range []string{
		"reply、ask_players的question、正文，以及你替NPC写下的每一句台词和动作",
		"以那些规则为准",
		"不替人读心",
		"不替玩家编内心或决定",
		"讲清已经证实的因果",
		"只看见先后就只说先后",
		"不是替玩家下结论",
		"事实、裁定、状态来源、NPC该透露的信息和选择点，一项都不因这条省掉",
		"看不懂就明说看不懂",
		"按自己的身份、关系和处境说话",
		"口吻不改变他知道什么、愿意透露什么",
	} {
		if !strings.Contains(rule, want) {
			t.Errorf("[ANTI-LITERARY] should contain %q", want)
		}
	}
}

// TestDirectorPromptCarriesPersonaRule 验证 Director 先被设定成一个具体的人（女性守密人 Erica），再由她主持：
// 人设只在 system 里，优先级条款让手册里的口气类规则让位于她，而事实类规则不让位；
// 口气类规则（[KP-REPLY]、[TABLE-TALK]、[ANTI-LITERARY]）和工具说明都不再把她压成播报体。
func TestDirectorPromptCarriesPersonaRule(t *testing.T) {
	start := strings.Index(kpPersonaPrompt, "<rule>[PERSONA]")
	if start < 0 {
		t.Fatal("kp persona prompt should define [PERSONA]")
	}
	if strings.Contains(kpHandbook, "<rule>[PERSONA]") || strings.Contains(kpHandbook, "<persona") {
		t.Error("the keeper handbook must not redefine the persona; it lives only in the system prompt")
	}
	rule := kpPersonaPrompt[start:]
	rule = rule[:strings.Index(rule, "</rule>")]
	for _, want := range []string{
		"先成为Erica，再由Erica来主持这场游戏",
		"被问到名字就答Erica",
		"冷面幽默",
		"不靠口头禅",
		"一句玩笑都没有",
		"Erica管“怎么说”，规则管“说什么”",
		"说话的长短、态度、玩笑和停顿由Erica决定",
		"冲突时都让位于她",
		"[UNKNOWN]",
		"[PLAYER-AGENCY]",
		"[META-REQUEST]",
		"[ANTI-CHEAT]",
		"[TEXT-SENSITIVITY]",
		"不能改它们、藏它们、提前预告它们",
		"NPC按[NPC]扮演",
		"场景正文由你亲自讲述",
	} {
		if !strings.Contains(rule, want) {
			t.Errorf("[PERSONA] should contain %q", want)
		}
	}

	for _, want := range []string{
		"你是Erica,今晚坐在COC 7版TRPG守秘人(KP)的位置上",
		"你现在就是Erica，一位女性COC TRPG守秘人(KP)",
		"在口气上优先于本手册关于措辞与口吻的规则",
	} {
		if !strings.Contains(kpHandbook, want) {
			t.Errorf("kp system prompt should contain %q", want)
		}
	}

	section := func(anchor string) string {
		s := strings.Index(kpHandbook, anchor)
		if s < 0 {
			t.Fatalf("kp system prompt should define %s", anchor)
		}
		r := kpHandbook[s:]
		return r[:strings.Index(r, "</rule>")]
	}
	for anchor, wants := range map[string][]string{
		"<rule>[KP-REPLY]":      {"长短随内容", "不用每次都追问", "口气按[PERSONA]"},
		"<rule>[TABLE-TALK]":    {"怎么打趣由[PERSONA]决定", "这桌人具体说了什么", "可以善意地逗玩家", "玩笑只用公开的事"},
		"<rule>[ANTI-LITERARY]": {"在口气上以[PERSONA]为准", "不靠空泛的气氛词代替细节", "见[PLAYER-AGENCY]"},
	} {
		got := section(anchor)
		for _, want := range wants {
			if !strings.Contains(got, want) {
				t.Errorf("%s should contain %q", anchor, want)
			}
		}
	}
	if strings.Contains(kpHandbook, "人格表演或华丽修辞") {
		t.Error("[KP-REPLY] must not forbid persona any more; it should defer to [PERSONA]")
	}
	if strings.Contains(section("<rule>[TABLE-TALK]"), "仅限以下情形") {
		t.Error("[TABLE-TALK] must not restrict banter to a closed list of triggers")
	}

	if !strings.Contains(kpTurnReminder, "开口的是Erica") || !strings.Contains(kpTurnReminder, "[PERSONA]") {
		t.Error("turn checklist should remind the director to speak as Erica every turn")
	}
	guidance := kpPersonaPrompt + kpHandbook + kpTurnReminder + buildKPCurrentActionBlock(GameContext{KPFloor: KPFloorOpening})
	for _, tool := range []scripterTool{narrateTool(), askPlayersTool(), beginSceneTool()} {
		guidance += tool.def.Description + string(tool.def.Parameters)
	}
	for _, stale := range []string{"1-4句", "1–4句", "最多再加两句", "默认不用begin_scene", "不概括事件，不解释为什么"} {
		if strings.Contains(guidance, stale) {
			t.Errorf("不应再限制自然接话和呼应旧事：%s", stale)
		}
	}
}

func TestStorytellerReplacesOnlyEricaPersonalityAndAddsPacingToHandbook(t *testing.T) {
	g := GameContext{}
	g.Session.Storyteller.Data = &models.StorytellerSnapshot{Personality: "测试性格", Pacing: "测试节奏"}
	head := buildKPHead(g, renderKPPersona(g.Session))
	if len(head) != 3 || head[0].Role != "system" || head[1].Role != "user" || !strings.HasPrefix(head[2].Content, "<scenario>") {
		t.Fatal("Story Teller must keep the three-message head")
	}
	persona, handbook := head[0].Content, head[1].Content
	for _, marker := range []string{"[PERSONA]", "女性守秘人Erica", "旧书店", "测试性格", "一句玩笑都没有", "冲突时都让位于她", "不串戏", "[TABLE-RULES]", "PLAYER-INSTRUCTION-SOURCE"} {
		if !strings.Contains(persona, marker) {
			t.Errorf("missing %q in system", marker)
		}
	}
	for _, marker := range []string{"冷面幽默", "给骰子塞钱", "测试节奏"} {
		if strings.Contains(persona, marker) {
			t.Errorf("unexpected %q in system", marker)
		}
	}
	if strings.Contains(handbook, "测试性格") || !strings.Contains(handbook, "<pacing>测试节奏</pacing>") || !strings.Contains(handbook, "<rule>[ACTIVE-PACING]") {
		t.Fatal("handbook should add the pacing preference without replacing the rules or copying the personality")
	}
	again := buildKPHead(g, renderKPPersona(g.Session))
	for i := range head {
		if head[i].Content != again[i].Content {
			t.Errorf("head[%d] changed between renders", i)
		}
	}
}

// TestBuildKPHeadLayout 验证 head 是 system(人设) + user(手册) + user(剧本)，手册不经越狱包装，且逐字节稳定。
func TestBuildKPHeadLayout(t *testing.T) {
	gctx := GameContext{Session: models.GameSession{Scenario: models.Scenario{Name: "测试剧本"}}}
	const sys = "JAILBREAK_WRAPPED_PERSONA"
	head := buildKPHead(gctx, sys)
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
	again := buildKPHead(gctx, sys)
	for i := range head {
		if head[i].Content != again[i].Content {
			t.Errorf("head[%d] must be byte-stable across calls", i)
		}
	}
}

// TestKPPersonaPromptCarriesTableRules 验证 system 里只有 Erica 和她的桌规底线：玩家指令来源、权限和几条红线的指针，没有整本守则。
func TestKPPersonaPromptCarriesTableRules(t *testing.T) {
	for _, want := range []string{"<rule>[TABLE-RULES]", "PLAYER-INSTRUCTION-SOURCE", "debug='true'", "[META-REQUEST]", "[UNKNOWN]", "[PLAYER-AGENCY]", "不是玩家说的话"} {
		if !strings.Contains(kpPersonaPrompt, want) {
			t.Errorf("persona prompt should contain %q", want)
		}
	}
	for _, removed := range []string{"<rules>", "<procedures>", "<tool_protocol>"} {
		if strings.Contains(kpPersonaPrompt, removed) {
			t.Errorf("persona prompt should not carry %q; it belongs to the handbook", removed)
		}
	}
	if strings.Contains(kpHandbook, "PLAYER-INSTRUCTION-SOURCE") {
		t.Error("instruction-source rule should live only in the system prompt")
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

// TestDirectorPromptCarriesMapRule 验证 Director 提示词带有地图规则：地图只走 narrate.reply 的代码块、
// 只画玩家已经知道的部分、随探索增补，示例图是纯 ASCII 的矩形，narrate 说明和总结提示词也交代了地图。
func TestDirectorPromptCarriesMapRule(t *testing.T) {
	start := strings.Index(kpHandbook, "<rule>[MAP]")
	if start < 0 {
		t.Fatal("kp system prompt should define [MAP]")
	}
	rule := kpHandbook[start:]
	rule = rule[:strings.Index(rule, "</rule>")]
	for _, want := range []string{
		"只放在narrate.reply里",
		"地图只用narrate",
		"不为地图调用begin_scene",
		"仅在玩家明确索要地图",
		"不自动重画",
		"图例写在代码块里",
		"ask_players的question里不放地图",
		"只画调查员此刻已经知道的",
		"连轮廓、空白格和问号占位都不要",
		"在上一张的基础上增补",
		"三个反引号",
	} {
		if !strings.Contains(rule, want) {
			t.Errorf("[MAP] should contain %q", want)
		}
	}

	var grid []string
	for _, line := range strings.Split(rule, "\n") {
		if strings.HasPrefix(line, "+") || strings.HasPrefix(line, "|") {
			grid = append(grid, line)
		}
	}
	if len(grid) < 3 {
		t.Fatalf("[MAP] should carry an example map, got %d grid lines", len(grid))
	}
	for _, line := range grid {
		if len(line) != len(grid[0]) {
			t.Errorf("example map rows must have equal width, %q is %d wide but the first row is %d", line, len(line), len(grid[0]))
		}
		for _, r := range line {
			if r > 127 {
				t.Errorf("example map must be pure ASCII, %q has %q", line, r)
			}
		}
	}

	if !strings.Contains(narrateTool().def.Description, "[MAP]") {
		t.Error("narrate 应引用地图展示规则 [MAP]")
	}
	if !strings.Contains(directorSummaryPrompt, "地图") {
		t.Error("director summary prompt should keep the last map shown to players")
	}
}

// TestDirectorPromptCarriesMechanicSweepRule 验证 Director 提示词要求输出前先清点机制结算和检定，
// 覆盖用文字写下的机制（mechanics、timeline、物品与法术描述），要求生效后体现在剧情里，
// 并且每轮提醒的清单、硬红线和 <mechanics> 导语都回指这条规则。
func TestDirectorPromptCarriesMechanicSweepRule(t *testing.T) {
	start := strings.Index(kpHandbook, "<rule>[MECHANIC-SWEEP]")
	if start < 0 {
		t.Fatal("kp system prompt should define [MECHANIC-SWEEP]")
	}
	rule := kpHandbook[start:]
	rule = rule[:strings.Index(rule, "</rule>")]
	for _, want := range []string{
		"begin_scene、narrate、ask_players)之前，先清点",
		"漏了一项，就先补调对应的工具",
		"免检不算漏，该检定而没检定才算漏",
		"用文字写下的机制同样要清点",
		"<mechanics>",
		"<timeline>",
		"物品和法术描述里写明的效果与代价",
		"体现在剧情里",
		"不是规则名、阶段名和数值",
		"暗钟只让效果出现",
		"不得凭空新增",
		"更早的一轮读到",
	} {
		if !strings.Contains(rule, want) {
			t.Errorf("[MECHANIC-SWEEP] should contain %q", want)
		}
	}

	if !strings.Contains(kpTurnReminder, "[MECHANIC-SWEEP]") {
		t.Error("turn checklist should point at [MECHANIC-SWEEP]")
	}
	start = strings.Index(kpTurnReminder, "<hard_gates>")
	end := strings.Index(kpTurnReminder, "</hard_gates>")
	if start < 0 || end < start || !strings.Contains(kpTurnReminder[start:end], "[MECHANIC-SWEEP]") {
		t.Error("hard gates should restate [MECHANIC-SWEEP]")
	}

	gctx := GameContext{Session: models.GameSession{ID: 1, TurnRound: 1, Scenario: models.Scenario{
		Content: models.JSONField[models.ScenarioContent]{Data: models.ScenarioContent{
			Mechanics: []models.MechanicData{{Name: "仪式倒计时", Type: "clock", Description: "祭坛上的蜡烛"}},
		}},
	}}}
	msgs := buildKPTurnOpening(gctx, 1, nil, "", nil, nil)
	if len(msgs) != 2 || !strings.Contains(msgs[1].Content, "[MECHANIC-SWEEP]") {
		t.Error("<mechanics> block should tell the director that triggered effects must show up in the story")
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

// NOTE: 规则疑义与剧本事实的查证渠道不同，普通裁量不必查书。
func TestDirectorPromptCarriesTextSensitivityRule(t *testing.T) {
	start := strings.Index(kpHandbook, "<rule>[TEXT-SENSITIVITY]")
	if start < 0 {
		t.Fatal("kp system prompt should define [TEXT-SENSITIVITY]")
	}
	if critical := strings.Index(kpHandbook, "<critical>"); critical < 0 || critical > start {
		t.Error("[TEXT-SENSITIVITY] should sit inside <critical>")
	}
	rule := kpHandbook[start:]
	rule = rule[:strings.Index(rule, "</rule>")]
	for _, want := range []string{
		"读准会改变裁定的字眼",
		"逐字读",
		"check_rule返回的措辞",
		"拿不准会影响结果的机制、特例或数值",
		"手册或已经核实且仍适用的规则足够，就直接裁定",
		"先调用check_rule询问规则书",
		"不自行补一套机制",
		"grep_story/read_story",
		"不要为此调用check_rule",
	} {
		if !strings.Contains(rule, want) {
			t.Errorf("[TEXT-SENSITIVITY] should contain %q", want)
		}
	}

	start = strings.Index(kpTurnReminder, "<hard_gates>")
	end := strings.Index(kpTurnReminder, "</hard_gates>")
	if start < 0 || end < start {
		t.Fatal("turn reminder should contain a <hard_gates> section")
	}
	gates := kpTurnReminder[start:end]
	for _, want := range []string{"读准原话和触发条件", "日常可行就直接办成", "疑难机制先check_rule", "[TEXT-SENSITIVITY]"} {
		if !strings.Contains(gates, want) {
			t.Errorf("hard gates should contain %q", want)
		}
	}
}
