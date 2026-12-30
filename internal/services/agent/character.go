package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
)

// GenerateCharacterReq is the input for AI character generation.
type GenerateCharacterReq struct {
	Name       string
	Occupation string
	Background string
	Era        string
	Gender     string
	Age        int
	Stats      models.CharacterStats
}

// GeneratedCharacter is the output from AI character generation.
type GeneratedCharacter struct {
	Backstory  string                 `json:"backstory"`
	Appearance string                 `json:"appearance"`
	Traits     string                 `json:"traits"`
	Stats      *models.CharacterStats `json:"stats"`
}

// characterAskLawyer 是外貌/角色生成流程共用的 ask_lawyer 工具执行逻辑：委托给
// runLawyer 做规则书自主检索，返回格式化后的裁定文本，供 respond 前确认属性数值含义。
func characterAskLawyer(ctx context.Context, lawyerHandle agentHandle, question string) string {
	question = strings.TrimSpace(question)
	if question == "" {
		return `<ask_lawyer_result error="question字段为空"/>`
	}
	alog.Debug("character ask_lawyer", "question", truncateRunes(question, 300))
	results := runLawyer(ctx, lawyerHandle, question)
	if len(results) == 0 {
		return fmt.Sprintf(`<ask_lawyer_result question=%q status="no_result">规则书中未找到相关内容；可换用更具体的问题重新提问。</ask_lawyer_result>`, question)
	}
	return fmt.Sprintf(`<ask_lawyer_result question=%q status="found">%s</ask_lawyer_result>`, question, formatLawyerResults(results))
}

func appearanceRule(limit int) string {
	return fmt.Sprintf("外貌描述不超过%d字，只写与属性和年龄相符的身体特征（发色、发型、瞳色、肤色、身高、体型等）和气质，不包括服饰。", limit)
}

func traitsRule(limit int) string {
	return fmt.Sprintf("性格特征不超过%d字。用第三人称的完整陈述句描述调查员平时如何说话、待人或应对压力，以句号结尾。不要罗列标签或形容词。", limit)
}

func validateGeneratedTraits(traits string, limits models.CharacterTextLimits) error {
	if err := limits.ValidateTraits(traits); err != nil {
		return err
	}
	if strings.Trim(traits, "。.") == "" || (!strings.HasSuffix(traits, "。") && !strings.HasSuffix(traits, ".")) {
		return fmt.Errorf("性格特征请用以句号结尾的完整陈述句，不要罗列标签")
	}
	return nil
}

// NOTE: 先查规则书，再按属性数值的含义描述外貌。
const appearanceAgentSystemPrompt = `<role>COC7外貌描写专家</role>
<task>根据调查员的姓名、职业、性别、年龄和STR/CON/SIZ/DEX/APP属性数值，撰写一段外貌描述。通过ask_lawyer工具向规则书专家查询这些属性数值及年龄对应的体格、气色、身手、外貌等级含义，然后通过respond工具返回最终外貌描述。</task>
<design_rules>
- respond前必须至少调用一次ask_lawyer，确认属性数值的规则书含义，不得凭印象直接respond。
- %s
- 发色、瞳色、肤色等细节要多样化：结合姓名、民族/地域背景和时代设定，从黑、棕、金、红棕、灰白等发色与黑、棕、蓝、绿、灰、琥珀等瞳色中选取合理组合，不要习惯性地反复使用同一种默认搭配(如黑发黑瞳)。
</design_rules>`

// appearanceRespondTool 是 RegenerateAppearance 的 respond 工具定义（solo，终止本轮循环）。
func appearanceRespondTool(rule string) scripterTool {
	return scripterTool{
		solo: true,
		def: llm.ToolDefinition{
			Name:        toolNameRespond,
			Description: "返回最终外貌描述并结束；必须在至少一次ask_lawyer之后调用；必须单独一轮调用。",
			Parameters: jsonSchemaObject(fmt.Sprintf(`{
				"type": "object",
				"properties": {
					"appearance": {"type": "string", "description": %q}
				},
				"required": ["appearance"]
			}`, rule)),
		},
	}
}

// RegenerateAppearance uses the Chore agent (falls back to Director) to produce a fresh appearance description
// for an existing character. It queries the rulebook via the Lawyer agent (ask_lawyer tool)
// so the description is grounded in the actual attribute-value meanings, not guesswork.
// guidance 为玩家提供的可选外貌指导（如发色、疤痕、穿搭风格等），会拼入 prompt 供 LLM 参考。
func RegenerateAppearance(ctx context.Context, card *models.CharacterCard, guidance string) (string, error) {
	handle, err := loadChoreAgent()
	if err != nil {
		return "", err
	}
	lawyerHandle, err := loadSingleAgent(models.AgentRoleLawyer)
	if err != nil {
		return "", err
	}
	return regenerateAppearanceWith(ctx, handle, lawyerHandle, card, guidance)
}

func regenerateAppearanceWith(ctx context.Context, handle, lawyerHandle agentHandle, card *models.CharacterCard, guidance string) (string, error) {
	name := card.Name
	if name == "" {
		name = "(未指定)"
	}
	occupation := card.Occupation
	if occupation == "" {
		occupation = "调查员"
	}
	gender := card.Gender
	if gender == "" {
		gender = "(未指定)"
	}
	age := "(未指定)"
	if card.Age > 0 {
		age = fmt.Sprintf("%d", card.Age)
	}

	guidanceLine := ""
	if guidance = strings.TrimSpace(guidance); guidance != "" {
		guidanceLine = fmt.Sprintf("\n玩家补充要求(需尽量满足，但仍需与规则书查询到的属性含义相符):%s\n", guidance)
	}

	prompt := fmt.Sprintf(`请为克苏鲁神话TRPG(COC第七版)调查员重新生成外貌描述。

调查员信息:
- 姓名:%s
- 职业:%s
- 性别:%s
- 年龄:%s
- 属性:STR=%d CON=%d SIZ=%d DEX=%d APP=%d
%s
请先通过ask_lawyer查询规则书中这些属性数值及年龄对应的体格、气色、身手、外貌等级含义，再据此撰写外貌描述，与之前不同。`,
		name, occupation, gender, age,
		card.Stats.Data.STR, card.Stats.Data.CON, card.Stats.Data.SIZ,
		card.Stats.Data.DEX, card.Stats.Data.APP,
		guidanceLine,
	)

	limits := models.LoadCharacterTextLimits()
	rule := appearanceRule(limits.Appearance)
	msgs := []llm.ChatMessage{
		{Role: "system", Content: handle.systemPrompt(fmt.Sprintf(appearanceAgentSystemPrompt, rule))},
		{Role: "user", Content: prompt},
	}

	tools := []scripterTool{
		askLawyerTool("向COC7规则书专家提出一个具体规则书问题；查询STR/CON/SIZ/DEX/APP等属性数值或年龄对外貌、体格的影响；可多次调用"),
		appearanceRespondTool(rule),
	}

	askedLawyer := false
	var appearance string
	dispatch := func(ctx context.Context, call llm.ToolCall) toolOutcome {
		switch call.Name {
		case toolNameAskLawyer:
			var args askLawyerArgs
			if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil {
				return toolOutcome{reject: "SYSTEM REJECT: ask_lawyer参数不是合法JSON，请重新调用。"}
			}
			askedLawyer = true
			return toolOutcome{result: characterAskLawyer(ctx, lawyerHandle, args.Question)}
		case toolNameRespond:
			if !askedLawyer {
				return toolOutcome{reject: "SYSTEM REJECT: respond前必须至少调用一次ask_lawyer。"}
			}
			var args struct {
				Appearance string `json:"appearance"`
			}
			if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil {
				return toolOutcome{reject: "SYSTEM REJECT: respond参数不是合法JSON，请重新调用。"}
			}
			args.Appearance = strings.TrimSpace(args.Appearance)
			if args.Appearance == "" {
				return toolOutcome{reject: "SYSTEM REJECT: respond的appearance字段不能为空。"}
			}
			if err := limits.ValidateAppearance(args.Appearance); err != nil {
				return toolOutcome{reject: "SYSTEM REJECT: " + err.Error() + "，请精简后重新提交。"}
			}
			appearance = args.Appearance
			return toolOutcome{result: "已收到，外貌描述已提交。", done: true}
		default:
			return toolOutcome{reject: fmt.Sprintf("SYSTEM REJECT: 只允许ask_lawyer/respond，不允许%s。", call.Name)}
		}
	}

	const maxRounds = 8
	if err := runScripterToolLoop(ctx, nil, handle, "regenerate_appearance", msgs, tools, maxRounds, dispatch); err != nil {
		return "", err
	}
	if appearance == "" {
		return "", fmt.Errorf("LLM returned empty appearance")
	}
	return appearance, nil
}

// RegenerateBackstory uses the Chore agent (falls back to Director) to produce a fresh backstory
// for an existing character. guidance为可选的玩家补充要求。
func RegenerateBackstory(ctx context.Context, card *models.CharacterCard, guidance string) (string, error) {
	handle, err := loadChoreAgent()
	if err != nil {
		return "", err
	}

	name := card.Name
	if name == "" {
		name = "(未指定)"
	}
	occupation := card.Occupation
	if occupation == "" {
		occupation = "调查员"
	}
	gender := card.Gender
	if gender == "" {
		gender = "(未指定)"
	}

	guidanceLine := ""
	if guidance = strings.TrimSpace(guidance); guidance != "" {
		guidanceLine = fmt.Sprintf("\n玩家补充要求(需尽量满足):%s\n", guidance)
	}

	prompt := fmt.Sprintf(`请为克苏鲁神话TRPG(COC第七版)调查员重新生成个人经历,以JSON格式返回,不要有任何额外文字。

调查员信息:
- 姓名:%s
- 职业:%s
- 性别:%s
%s
要求:个人经历200字以内,记录成长经历等人生轨迹,与之前的内容不同。

请返回如下JSON格式:
{"backstory": "个人经历"}`,
		name, occupation, gender, guidanceLine,
	)

	msgs := []llm.ChatMessage{
		{Role: "system", Content: handle.systemPrompt("你是一名克苏鲁神话TRPG专家,只输出JSON,不输出任何其他内容。")},
		{Role: "user", Content: prompt},
	}

	resp, err := handle.provider.JsonChat(ctx, handle.cacheKey("nosession"), msgs)
	if err != nil {
		return "", err
	}

	var out struct {
		Backstory string `json:"backstory"`
	}
	if err := json.Unmarshal([]byte(resp), &out); err != nil {
		return "", fmt.Errorf("parse LLM response failed: %w (raw: %s)", err, resp)
	}
	if out.Backstory == "" {
		return "", fmt.Errorf("LLM returned empty backstory (raw: %s)", resp)
	}
	return out.Backstory, nil
}

// RegenerateTraits uses the Chore agent (falls back to Director) to produce fresh personality traits
// for an existing character. guidance为可选的玩家补充要求。
func RegenerateTraits(ctx context.Context, card *models.CharacterCard, guidance string) (string, error) {
	handle, err := loadChoreAgent()
	if err != nil {
		return "", err
	}
	return regenerateTraitsWith(ctx, handle, card, guidance)
}

func regenerateTraitsWith(ctx context.Context, handle agentHandle, card *models.CharacterCard, guidance string) (string, error) {
	name := card.Name
	if name == "" {
		name = "(未指定)"
	}
	occupation := card.Occupation
	if occupation == "" {
		occupation = "调查员"
	}
	gender := card.Gender
	if gender == "" {
		gender = "(未指定)"
	}
	backstory := card.Backstory
	if backstory == "" {
		backstory = "(无)"
	}

	guidanceLine := ""
	if guidance = strings.TrimSpace(guidance); guidance != "" {
		guidanceLine = fmt.Sprintf("\n玩家补充要求(需尽量满足):%s\n", guidance)
	}

	limits := models.LoadCharacterTextLimits()
	prompt := fmt.Sprintf(`请为克苏鲁神话TRPG(COC第七版)调查员重新生成性格特征,以JSON格式返回,不要有任何额外文字。

调查员信息:
- 姓名:%s
- 职业:%s
- 性别:%s
- 背景故事:%s
%s
要求：%s结合背景故事，写出与之前不同的特征。

请返回如下JSON格式：
{"traits": "她很守时。"}`,
		name, occupation, gender, backstory, guidanceLine, traitsRule(limits.Traits),
	)

	msgs := []llm.ChatMessage{
		{Role: "system", Content: handle.systemPrompt("你是一名克苏鲁神话TRPG专家,只输出JSON,不输出任何其他内容。")},
		{Role: "user", Content: prompt},
	}

	resp, err := handle.provider.JsonChat(ctx, handle.cacheKey("nosession"), msgs)
	if err != nil {
		return "", err
	}

	var out struct {
		Traits string `json:"traits"`
	}
	if err := json.Unmarshal([]byte(resp), &out); err != nil {
		return "", fmt.Errorf("parse LLM response failed: %w (raw: %s)", err, resp)
	}
	out.Traits = strings.TrimSpace(out.Traits)
	if err := validateGeneratedTraits(out.Traits, limits); err != nil {
		return "", err
	}
	return out.Traits, nil
}

// AdjustSkillsReq is the input for AI skill adjustment.
type AdjustSkillsReq struct {
	Name       string
	Occupation string
	Background string
	Era        string
	Stats      models.CharacterStats
	BaseSkills map[string]int
}

// generateCharacterSystemPrompt 是 GenerateCharacter 的系统提示：要求先查规则书再 respond。
const generateCharacterSystemPrompt = `<role>COC7调查员生成专家</role>
<task>根据调查员的姓名、时代背景、年龄、职业、性别、角色构思和骰子已生成的基础属性，生成完整的调查员信息（背景故事、外貌描述、性格特征），并可按用户消息给出的规则重新分配属性点。通过ask_lawyer工具向规则书专家查询属性数值对应的体格、气色、身手、外貌等级含义，然后通过respond工具返回最终结果。</task>
<design_rules>
- respond前必须至少调用一次ask_lawyer，确认属性数值的规则书含义，不得凭印象直接respond。
- %s
- %s
- 发色、瞳色、肤色等细节要多样化：结合姓名、民族/地域背景和时代设定，从黑、棕、金、红棕、灰白等发色与黑、棕、蓝、绿、灰、琥珀等瞳色中选取合理组合，不要习惯性地反复使用同一种默认搭配(如黑发黑瞳)。
- 属性重分配必须遵守用户消息中给出的分组总和与数值范围约束。
</design_rules>`

// generateCharacterRespondTool 是 GenerateCharacter 的 respond 工具定义（solo，终止本轮循环）。
func generateCharacterRespondTool(appearance, traits string) scripterTool {
	return scripterTool{
		solo: true,
		def: llm.ToolDefinition{
			Name:        toolNameRespond,
			Description: "返回调查员的背景故事、外貌、性格特征与最终属性并结束；必须在至少一次ask_lawyer之后调用；必须单独一轮调用。",
			Parameters: jsonSchemaObject(fmt.Sprintf(`{
				"type": "object",
				"properties": {
					"backstory": {"type": "string", "description": "200字以内的个人经历（成长背景、人生轨迹等）"},
					"appearance": {"type": "string", "description": %q},
					"traits": {"type": "string", "description": %q},
					"stats": {
						"type": "object",
						"properties": {
							"STR": {"type": "integer"}, "CON": {"type": "integer"}, "SIZ": {"type": "integer"}, "DEX": {"type": "integer"},
							"APP": {"type": "integer"}, "INT": {"type": "integer"}, "POW": {"type": "integer"}, "EDU": {"type": "integer"}
						},
						"required": ["STR", "CON", "SIZ", "DEX", "APP", "INT", "POW", "EDU"]
					}
				},
				"required": ["backstory", "appearance", "traits", "stats"]
			}`, appearance, traits)),
		},
	}
}

// GenerateCharacter uses the Chore agent (falls back to Director) to fill in character backstory, appearance,
// traits, and optionally redistributes base stats. It queries the rulebook via the
// Lawyer agent (ask_lawyer tool) so the appearance is grounded in the actual
// attribute-value meanings, not guesswork.
func GenerateCharacter(ctx context.Context, req GenerateCharacterReq) (*GeneratedCharacter, error) {
	handle, err := loadChoreAgent()
	if err != nil {
		return nil, err
	}
	lawyerHandle, err := loadSingleAgent(models.AgentRoleLawyer)
	if err != nil {
		return nil, err
	}
	return generateCharacterWith(ctx, handle, lawyerHandle, req)
}

func generateCharacterWith(ctx context.Context, handle, lawyerHandle agentHandle, req GenerateCharacterReq) (*GeneratedCharacter, error) {
	era := req.Era
	if era == "" {
		era = "1920年代"
	}
	occupation := req.Occupation
	if occupation == "" {
		occupation = "调查员"
	}
	name := req.Name
	if name == "" {
		name = "(未指定)"
	}
	gender := req.Gender
	if gender == "" {
		gender = "(未指定)"
	}
	age := "(未指定)"
	if req.Age > 0 {
		age = fmt.Sprintf("%d", req.Age)
	}

	prompt := fmt.Sprintf(`请为克苏鲁神话TRPG(COC第七版)生成一名调查员的详细信息。

要求:
- 调查员姓名:%s
- 时代背景:%s
- 年龄:%s
- 职业:%s
- 性别:%s
- 角色构思:%s
- 骰子已生成的基础属性:STR=%d CON=%d SIZ=%d DEX=%d APP=%d INT=%d POW=%d EDU=%d

【属性重分配规则】
你可以在不改变以下两组属性总和的前提下,将属性点在组内重新分配,以更符合职业和背景:
  - 第一组(可自由互换):STR、CON、DEX、APP、POW — 当前总和=%d
  - 第二组(可自由互换):SIZ、INT、EDU — 当前总和=%d
  - 约束:每个属性均为5的倍数；STR/CON/DEX/APP/POW 范围 15-90；SIZ/INT/EDU 范围 40-90
  - 若无需调整,原样返回即可

请先通过ask_lawyer查询规则书中STR/CON/SIZ/DEX/APP等属性数值对应的体格、气色、身手、外貌等级含义，再据此撰写外貌描述，与体型、气质相符。`,
		name, era, age, occupation, gender, req.Background,
		req.Stats.STR, req.Stats.CON, req.Stats.SIZ,
		req.Stats.DEX, req.Stats.APP, req.Stats.INT,
		req.Stats.POW, req.Stats.EDU,
		req.Stats.STR+req.Stats.CON+req.Stats.DEX+req.Stats.APP+req.Stats.POW,
		req.Stats.SIZ+req.Stats.INT+req.Stats.EDU,
	)

	limits := models.LoadCharacterTextLimits()
	appearance, traits := appearanceRule(limits.Appearance), traitsRule(limits.Traits)
	msgs := []llm.ChatMessage{
		{Role: "system", Content: handle.systemPrompt(fmt.Sprintf(generateCharacterSystemPrompt, appearance, traits))},
		{Role: "user", Content: prompt},
	}

	tools := []scripterTool{
		askLawyerTool("向COC7规则书专家提出一个具体规则书问题；查询属性数值对应的体格、气色、身手、外貌等级含义；可多次调用"),
		generateCharacterRespondTool(appearance, traits),
	}

	askedLawyer := false
	var out GeneratedCharacter
	dispatch := func(ctx context.Context, call llm.ToolCall) toolOutcome {
		switch call.Name {
		case toolNameAskLawyer:
			var args askLawyerArgs
			if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil {
				return toolOutcome{reject: "SYSTEM REJECT: ask_lawyer参数不是合法JSON，请重新调用。"}
			}
			askedLawyer = true
			return toolOutcome{result: characterAskLawyer(ctx, lawyerHandle, args.Question)}
		case toolNameRespond:
			if !askedLawyer {
				return toolOutcome{reject: "SYSTEM REJECT: respond前必须至少调用一次ask_lawyer。"}
			}
			var args GeneratedCharacter
			if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil {
				return toolOutcome{reject: fmt.Sprintf("SYSTEM REJECT: respond参数不是合法JSON：%v，请重新调用。", err)}
			}
			args.Appearance = strings.TrimSpace(args.Appearance)
			args.Traits = strings.TrimSpace(args.Traits)
			if strings.TrimSpace(args.Backstory) == "" || args.Appearance == "" || args.Traits == "" || args.Stats == nil {
				return toolOutcome{reject: "SYSTEM REJECT: respond的backstory/appearance/traits/stats字段不能为空。"}
			}
			if err := limits.ValidateAppearance(args.Appearance); err != nil {
				return toolOutcome{reject: "SYSTEM REJECT: " + err.Error() + "，请精简后重新提交。"}
			}
			if err := validateGeneratedTraits(args.Traits, limits); err != nil {
				return toolOutcome{reject: "SYSTEM REJECT: " + err.Error()}
			}
			out = args
			return toolOutcome{result: "已收到，调查员信息已提交。", done: true}
		default:
			return toolOutcome{reject: fmt.Sprintf("SYSTEM REJECT: 只允许ask_lawyer/respond，不允许%s。", call.Name)}
		}
	}

	const maxRounds = 10
	if err := runScripterToolLoop(ctx, nil, handle, "generate_character", msgs, tools, maxRounds, dispatch); err != nil {
		return nil, err
	}
	return &out, nil
}

// AdjustSkills uses the Chore agent (falls back to Director) to redistribute skill points to fit the
// character's occupation and background.
func AdjustSkills(ctx context.Context, req AdjustSkillsReq) (map[string]int, error) {
	handle, err := loadChoreAgent()
	if err != nil {
		return nil, err
	}

	era := req.Era
	if era == "" {
		era = "现代"
	}
	occupation := req.Occupation
	if occupation == "" {
		occupation = "调查员"
	}

	var sb strings.Builder
	for k, v := range req.BaseSkills {
		sb.WriteString(fmt.Sprintf("  %s: %d\n", k, v))
	}

	occPoints := req.Stats.EDU * 4
	intPoints := req.Stats.INT * 2

	prompt := fmt.Sprintf(`你是COC第七版规则专家。请根据调查员的职业和背景,合理分配技能加成点,输出调整后的完整技能列表(JSON对象)。

【调查员信息】
- 姓名:%s
- 时代:%s
- 职业:%s
- 背景提示:%s
- 属性:STR=%d CON=%d SIZ=%d DEX=%d APP=%d INT=%d POW=%d EDU=%d

【当前技能基础值】
%s

【技能分配规则】

1. 职业技能点(共 %d 点 = EDU×4):分配给与职业强相关的技能(例如医生必须高医学、急救、心理学等)
2. 兴趣技能点(共 %d 点 = INT×2):分配给调查员个人兴趣或背景相关技能
3. 每项技能最终值(基础值 + 加成点)上限 90
4. 加成点只能加在现有技能列表中的技能上,不得新增技能名称
5. 把所有职业技能点和兴趣技能点完整分配出去,不要剩余

请直接输出完整技能JSON对象(包含所有技能,包括未改动的),格式示例:

{"医学":75,"急救":60,"心理学":50,...}

只输出JSON,不要任何其他文字。`,
		req.Name, era, occupation, req.Background,
		req.Stats.STR, req.Stats.CON, req.Stats.SIZ,
		req.Stats.DEX, req.Stats.APP, req.Stats.INT,
		req.Stats.POW, req.Stats.EDU,
		sb.String(),
		occPoints, intPoints,
	)

	debugf("skills", "prompt: %v", prompt)

	msgs := []llm.ChatMessage{
		{Role: "system", Content: handle.systemPrompt("你是COC第七版规则专家。请根据调查员的职业和背景,合理分配技能加成点,输出调整后的完整技能列表(JSON对象)")},
		{Role: "user", Content: prompt},
	}

	resp, err := handle.provider.JsonChat(ctx, handle.cacheKey("nosession"), msgs)
	if err != nil {
		return nil, err
	}
	debugf("skills", "raw resp %v", resp)

	var raw map[string]int
	if err := json.Unmarshal([]byte(resp), &raw); err != nil {
		for i := 0; i < 30; i++ {
			resp, err = RepairJSON(ctx, resp, err, `{"A":1,"B":2,"C":3}`)
			if err == nil {
				err = json.Unmarshal([]byte(resp), &raw)
				if err == nil {
					break
				}
			}
			alog.Warn("adjust skills JSON parse retry", "attempt", i+1, "err", err)
		}
		if err != nil {
			return nil, fmt.Errorf("AdjustSkills parse failed: %w (raw: %s)", err, resp)
		}
	}
	alog.Info("adjust skills done", "skills", len(raw))
	return raw, nil
}
