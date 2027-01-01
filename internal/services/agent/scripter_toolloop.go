// scripter_toolloop.go — 原生 tool calling 共享驱动器。
//
// 把 Scripter 内所有多轮工具循环（reward_agent/story architect/
// oneshot architect repair）以及单次工具输出（qa_humanize/logic_review/compile）
// 共同的协议机制抽成一个驱动器：发起请求、把助手消息（含 ToolCalls）写入历史、
// 未知工具名拒绝、"独占一轮"工具的混批拒绝、为每个 tool_call_id 生成对应的
// tool 消息、连续空 tool_calls 快速失败、轮数耗尽报错。业务判定（参数解码、
// 字段校验、前置状态如"respond前必须先ask_lawyer"）由各调用方通过 dispatch
// 闭包提供，终止工具成功后的结构化结果由调用方通过闭包捕获的变量取回。
//
// runToolLoop 核心已扩展支持按轮次变化的可调用工具集（firstRoundTools）和自定义分组
// 互斥策略（batchPolicy），供 Lawyer（lawyer.go）复用；runScripterToolLoop 是
// 面向 Scripter 现有调用点的兼容包装，参数与行为保持逐字不变。
package agent

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
)

// scripterTool 是 Scripter 侧一个原生工具的定义；solo=true 表示该工具必须独占一轮
// （不能与其他工具调用出现在同一轮响应中）。
type scripterTool struct {
	def  llm.ToolDefinition
	solo bool
}

// toolOutcome 是 dispatch 闭包处理一次工具调用后的结果。
//
//   - reject 非空：本次调用被拒绝，reject 的内容作为对应 tool 消息回传，
//     驱动器继续下一轮，不认为循环已终止（即使 done=true 也会被忽略）。
//   - reject 为空且 done=true：终止工具已成功执行并被调用方闭包捕获，
//     驱动器在本轮所有 tool_call 都得到响应后返回成功。
//   - reject 为空且 done=false：普通非终止工具调用（如 ask_lawyer/confirm_anchor）
//     成功执行，result 作为对应 tool 消息回传，循环继续。
//
// cached 只是渲染提示：result 是对此前同参数只读调用的复用，没有重新执行。
type toolOutcome struct {
	result string
	reject string
	done   bool
	cached bool
}

// scripterToolDispatch 处理一次工具调用；call.Name 保证已在 tools 列表中。
type scripterToolDispatch func(ctx context.Context, call llm.ToolCall) toolOutcome

// toolBatchPolicy 校验一轮工具调用是否违反独占/分组约束；返回非空字符串表示整批
// 拒绝，内容作为本轮每个 tool_call_id 的统一回执；返回空字符串表示本轮合法，继续
// 正常分发。
type toolBatchPolicy func(calls []llm.ToolCall) string

// toolBatchDispatch 批量处理一轮全部合法工具调用（已剔除未知工具名），下标与入参
// calls 一一对应；用于需要保留批内并发（如同轮多个独立查询）的调用方。返回切片
// 长度必须等于入参长度，否则驱动器会为缺失位置补一条统一拒绝回执。
type toolBatchDispatch func(ctx context.Context, calls []llm.ToolCall) []toolOutcome

func maxConsecutiveEmptyRounds() int {
	if n, err := strconv.Atoi(models.GetSiteSetting("max_consecutive_empty_rounds", "")); err == nil && n > 0 {
		return n
	}
	return models.DefaultMaxConsecutiveEmptyRounds
}

// toolLoopOptions 是 runToolLoop 的完整参数集合。runScripterToolLoop 是它面向
// Scripter 现有调用点的兼容包装，只暴露下面几个必填字段；后四个可选字段零值时
// 沿用与迁移前 Scripter 逐字一致的行为，供 Lawyer 等其他 agent 定制。
type toolLoopOptions struct {
	room      *scripterRoom
	handle    agentHandle
	stage     string
	msgs      []llm.ChatMessage
	tools     []scripterTool
	maxRounds int
	dispatch  scripterToolDispatch

	// conv 非 nil 时，以其累积的消息链（conv.msgs/conv.logged）为起点续跑本次循环，
	// 忽略 msgs 字段；循环期间的全部追加——含错误提前返回等任意退出路径——都会通过
	// defer 写回 conv，供调用方在下一次修复轮次继续复用同一条对话。
	conv *scripterConversation

	// NOTE: 只让主持和陪玩在同一房间的多个周期之间保留续接状态。
	conversationRoomID uint

	// firstRoundTools 非空时，仅第1轮只接受这个列表里的工具调用（其余按未知工具拒绝），
	// 第2轮起恢复接受 tools 全集。为空则每轮都接受 tools。
	// NOTE: 发给模型的工具定义每轮恒为 tools，tools 变化会使 Anthropic 的 system/messages 前缀缓存整体失效。
	firstRoundTools []scripterTool
	// batchPolicy 为 nil 时使用默认策略：由 tools 中 solo=true 的工具构成
	// soloNames，调用 soloMixed/soloNamesIn 判定"独占工具与任意其他调用混批"。
	batchPolicy toolBatchPolicy
	// cacheKeyOverride 非空时替代 handle.cacheKey(sessionID) 作为 prompt cache key。
	cacheKeyOverride string
	// afterRound 非 nil 时，在每轮工具分发完成后（跳过空 tool_calls 轮与整批拒绝轮）
	// 调用一次，供调用方在闭包中记录逐轮统计。
	afterRound func()

	// batchDispatch 非 nil 时，本轮全部合法工具调用整批交给它处理（保留调用方自定义
	// 的批内并发），驱动器按原始 tool_call 顺序把结果散回；为 nil 时使用现有的
	// dispatch 串行分支，逐字不变。
	batchDispatch toolBatchDispatch
	// beforeRound 非 nil 时，在每轮 ctx.Err() 检查之后、ChatWithTools 调用之前触发，
	// round 从 1 开始计数。
	beforeRound func(round int)
	// NOTE: 公开叙事沿用同一请求前缀；已发布的纯文本要继续主持而非按空轮拒绝。
	callRound func(round int, provider llm.Provider, cacheKey string, msgs []llm.ChatMessage, tools []llm.ToolDefinition) (llm.ToolChatResult, string, error)
	// onToolCalls 非 nil 时，在拿到本轮非空 tool_calls（assistant 消息已写入 msgs）、
	// batchPolicy 判定之前触发，供调用方发出"计划执行哪些工具"一类的进度提示。
	onToolCalls func(calls []llm.ToolCall)

	// afterCall 非 nil 时，在每轮 ChatWithTools 成功返回、assistant 消息追加进 msgs
	// 之后立即调用一次，入参为本轮 usage 与追加后的 msgs，返回值替换 msgs（用于按
	// token 阈值整体 trim 掉调用方能定位到的历史片段，如 Director 的跨回合原生消息
	// 链）；为 nil 时 msgs 不变。该钩子对应 fantasy Agent 里 PrepareStep 读取
	// Steps[len-1].Usage 的位置，是阶段2迁移前的等价实现。
	afterCall func(usage llm.Usage, msgs []llm.ChatMessage) []llm.ChatMessage

	// afterDispatch 非 nil 时，在本轮全部 tool 结果追加进 msgs 之后调用一次；整批被拒绝的轮
	// 也会调用（rejected=true）。终止工具所在的轮同样会调用，先于循环返回。
	// 返回值替换 msgs（返回 nil 视为不变）；err 非 nil 时循环立即以该 err 结束，msgs 仍保持完整。
	afterDispatch func(round int, calls []llm.ToolCall, msgs []llm.ChatMessage, rejected bool) ([]llm.ChatMessage, error)

	// onPlainText 非 nil 时，若本轮模型未返回任何 tool_calls，不再计入 emptyRounds
	// 失败探测，改由它判定这段纯文本是否构成"自然完成"：done=true 时驱动器立即
	// 成功返回（调用方已在闭包中捕获结果）；done=false 时 retryMsg 作为下一轮 user
	// 提示继续循环（retryMsg 为空则用默认的"必须输出至少一个工具调用"提示）。
	// 为 nil 时保留原行为：空 tool_calls 计入 emptyRounds，达到阈值判定端点异常。
	onPlainText func(content string) (done bool, retryMsg string)

	// renderResult 非 nil 时，每条 tool 消息的内容由它生成（含整批拒绝、未知工具、缺失结果）；
	// 为 nil 时内容逐字等于 outcome.reject 或 outcome.result。
	renderResult func(call llm.ToolCall, o toolOutcome) string
}

// runScripterToolLoop 驱动一次原生工具调用的多轮循环。
//
// room 允许为 nil：nil 时 recordScripterLLMExchange 不会经由 room.generationLog/
// room.progressFn 记录，只落到 ctx 携带的生成日志（与迁移前 chatAndParseJSON 对
// compile/qa_humanize/logic_review 恒传 nil room 的行为一致）。
//
// 本函数是 runToolLoop 的兼容包装，参数与行为保持逐字不变；按轮次变化的工具集、
// 非二元的分组互斥策略等能力见 runToolLoop 与 toolLoopOptions。
func runScripterToolLoop(
	ctx context.Context,
	room *scripterRoom,
	handle agentHandle,
	stage string,
	msgs []llm.ChatMessage,
	tools []scripterTool,
	maxRounds int,
	dispatch scripterToolDispatch,
) error {
	_, err := runToolLoop(ctx, toolLoopOptions{
		room:      room,
		handle:    handle,
		stage:     stage,
		msgs:      msgs,
		tools:     tools,
		maxRounds: maxRounds,
		dispatch:  dispatch,
	})
	return err
}

// buildToolState 把工具定义列表展开为 ChatWithTools 需要的 []ToolDefinition，
// 以及供本轮校验使用的"合法工具名"和"独占工具名"集合。
func buildToolState(tools []scripterTool) (defs []llm.ToolDefinition, validNames, soloNames map[string]bool) {
	defs = make([]llm.ToolDefinition, len(tools))
	validNames = make(map[string]bool, len(tools))
	soloNames = make(map[string]bool)
	for i, t := range tools {
		defs[i] = t.def
		validNames[t.def.Name] = true
		if t.solo {
			soloNames[t.def.Name] = true
		}
	}
	return defs, validNames, soloNames
}

// defaultBatchPolicy 用 soloNames 构造默认的独占互斥策略：某个 solo 工具与本轮
// 任意其他调用（含另一个 solo 工具）同时出现即整批拒绝。
func defaultBatchPolicy(soloNames map[string]bool) toolBatchPolicy {
	return func(calls []llm.ToolCall) string {
		if !soloMixed(calls, soloNames) {
			return ""
		}
		names := soloNamesIn(calls, soloNames)
		return fmt.Sprintf(
			"SYSTEM REJECT: %s 必须单独一轮调用，不能与其他工具调用混在同一轮响应中。若还需调用其他工具，本轮先不要包含%s；确认无需再调用其他工具后，下一轮再单独调用%s。",
			strings.Join(names, "/"), strings.Join(names, "/"), strings.Join(names, "/"))
	}
}

// runToolLoop 驱动一次原生工具调用的多轮循环，是 Scripter（经 runScripterToolLoop
// 兼容包装）与 Lawyer 等 agent 共用的核心实现。返回值额外带回循环终止时刻完整的
// msgs（含本次循环追加的全部 assistant/tool 消息），供 Director 等需要把原生消息链
// 归档到自己历史里的调用方使用；只关心成功与否的调用方可以直接丢弃第一个返回值。
func runToolLoop(ctx context.Context, opts toolLoopOptions) ([]llm.ChatMessage, error) {
	handle := opts.handle
	stage := opts.stage
	msgs := opts.msgs
	if handle.provider == nil {
		return msgs, fmt.Errorf("%s provider unavailable", stage)
	}
	sessionID := scripterSessionID(ctx, opts.room)

	loggedCount := 0 // msgs 中已经写入生成日志的前缀长度，避免每轮把完整历史重复写入（O(N²)）
	if opts.conv != nil {
		msgs = opts.conv.msgs
		loggedCount = opts.conv.logged
		// NOTE: 无论本函数从哪条路径返回（成功/出错/ctx取消/轮数耗尽），都要把本轮
		// 积累的消息链写回 conv，供调用方下一次修复轮次继续复用同一条对话。
		defer func() {
			opts.conv.msgs = msgs
			opts.conv.logged = loggedCount
		}()
	}

	provider := handle.provider
	if llm.ResponsesContinuationEnabled(provider) {
		var local llm.Conversation
		conversation := &local
		if opts.conv != nil {
			conversation = &opts.conv.continuation
		} else if opts.conversationRoomID != 0 {
			conversation = roomConversation(opts.conversationRoomID, handle.roleName())
		}
		var err error
		provider, err = conversation.Bind(provider)
		if err != nil {
			return msgs, err
		}
	}

	toolDefs, defValidNames, defSoloNames := buildToolState(opts.tools)
	firstValidNames, firstSoloNames := defValidNames, defSoloNames
	if len(opts.firstRoundTools) > 0 {
		_, firstValidNames, firstSoloNames = buildToolState(opts.firstRoundTools)
	}

	cacheKey := opts.cacheKeyOverride
	if cacheKey == "" {
		cacheKey = handle.cacheKey(sessionID)
	}

	// NOTE: afterDispatch 可能整体替换 msgs（追加提醒或裁剪前缀）。已记录日志的前缀长度需要同步：
	// 追加时原值仍然正确；变短时按末尾"尚未记录"的消息数量回推，避免下一轮切片越界。
	applyAfterDispatch := func(round int, calls []llm.ToolCall, rejected bool) error {
		if opts.afterDispatch == nil {
			return nil
		}
		unlogged := len(msgs) - loggedCount
		next, err := opts.afterDispatch(round, calls, msgs, rejected)
		if next != nil {
			if len(next) < len(msgs) {
				loggedCount = max(0, len(next)-unlogged)
			}
			msgs = next
		}
		return err
	}

	emptyRounds, emptyRoundLimit := 0, 0
	// NOTE: maxRounds<=0 表示不限轮数，由调用方的 afterDispatch / ctx 负责终止。
	for round := 1; opts.maxRounds <= 0 || round <= opts.maxRounds; round++ {
		if ctx.Err() != nil {
			return msgs, ctx.Err()
		}
		if opts.beforeRound != nil {
			opts.beforeRound(round)
		}
		validNames, soloNames := defValidNames, defSoloNames
		if round == 1 && len(opts.firstRoundTools) > 0 {
			validNames, soloNames = firstValidNames, firstSoloNames
		}
		policy := opts.batchPolicy
		if policy == nil {
			policy = defaultBatchPolicy(soloNames)
		}

		roundStage := fmt.Sprintf("%s_round_%d", stage, round)
		logStagePrompt(roundStage, sessionID, msgs)

		var result llm.ToolChatResult
		var resume string
		var err error
		if opts.callRound != nil {
			result, resume, err = opts.callRound(round, provider, cacheKey, msgs, toolDefs)
		} else {
			result, err = provider.ChatWithTools(ctx, cacheKey, msgs, toolDefs)
		}
		if err != nil {
			return msgs, err
		}
		// NOTE: 只把本轮相对上次记录新增的消息（首轮为全部初始消息）写入生成日志，
		// 而不是每轮重新写入 msgs 的完整历史；否则 N 轮下来日志构建总量是 O(N²)。
		newMessages := append([]llm.ChatMessage(nil), msgs[loggedCount:]...)
		recordScripterLLMExchange(ctx, opts.room, roundStage, newMessages, renderToolChatResultForLog(result))
		alog.Debug("tool loop round", "stage", stage, "session", sessionID, "round", round, "tool_calls", len(result.ToolCalls), "content_len", len([]rune(result.Content)))
		// NOTE: ReasoningBlocks/Reasoning 原样透传，不做裁剪：Anthropic 扩展思考要求多轮工具调用时
		// 把上一轮的 thinking/redacted_thinking block（含签名/加密数据）原样带回去，否则会被 API
		// 拒绝或不被视为同一段推理的延续；OpenAI 兼容推理模型（如 deepseek-reasoner）同理需要把
		// 上一轮明文 reasoning_content 带回去维持多轮推理质量；其余情况透传是空操作。
		msgs = append(msgs, llm.ChatMessage{Role: "assistant", Content: result.Content, ToolCalls: result.ToolCalls, ReasoningBlocks: result.ReasoningBlocks, Reasoning: result.Reasoning})
		if opts.afterCall != nil {
			msgs = opts.afterCall(result.Usage, msgs)
		}
		// assistant 回复已经通过 recordScripterLLMExchange 的 response 参数记录，
		// 标记到此为止都已写入日志，下一轮的 newMessages 从这里开始算起；重新用
		// len(msgs)取值（而不是在旧长度上做加法）天然兼容afterCall整体trim掉
		// 前缀的情况，不需要额外计算下标偏移量。
		loggedCount = len(msgs)

		if len(result.ToolCalls) == 0 {
			if resume != "" {
				emptyRounds = 0
				msgs = append(msgs, llm.ChatMessage{Role: "user", Content: resume})
				if err := applyAfterDispatch(round, nil, false); err != nil {
					return msgs, err
				}
				continue
			}
			if opts.onPlainText != nil {
				done, retryMsg := opts.onPlainText(result.Content)
				if done {
					return msgs, nil
				}
				if retryMsg == "" {
					retryMsg = "SYSTEM REJECT: 必须输出至少一个工具调用。"
				}
				msgs = append(msgs, llm.ChatMessage{Role: "user", Content: retryMsg})
				continue
			}
			// NOTE: 每段连续空轮只在首轮读一次配置，正常工具调用不查库。
			if emptyRounds == 0 {
				emptyRoundLimit = maxConsecutiveEmptyRounds()
			}
			emptyRounds++
			if emptyRounds >= emptyRoundLimit {
				modelName := "?"
				if handle.config != nil && strings.TrimSpace(handle.config.ModelName) != "" {
					modelName = handle.config.ModelName
				}
				return msgs, fmt.Errorf("%s 连续 %d 轮未返回任何工具调用，端点可能不支持或未正确配置 function calling（agent=%s model=%s）",
					stage, emptyRounds, handle.roleName(), modelName)
			}
			msgs = append(msgs, llm.ChatMessage{Role: "user", Content: "SYSTEM REJECT: 必须输出至少一个工具调用。"})
			continue
		}
		emptyRounds = 0

		if opts.onToolCalls != nil {
			opts.onToolCalls(result.ToolCalls)
		}

		// 独占一轮的工具（或自定义分组策略判定违规的调用）与其他调用混批：
		// 整批拒绝，每个 tool_call_id 都要有回执。
		if rejectMsg := policy(result.ToolCalls); rejectMsg != "" {
			for _, call := range result.ToolCalls {
				msgs = append(msgs, llm.ChatMessage{Role: "tool", ToolCallID: call.ID, Content: toolMessageContent(opts, call, toolOutcome{reject: rejectMsg})})
			}
			if err := applyAfterDispatch(round, result.ToolCalls, true); err != nil {
				return msgs, err
			}
			continue
		}

		done := false
		if opts.batchDispatch != nil {
			// 按索引分流：未知工具名直接产出 reject outcome（文案与串行分支逐字相同），
			// 合法调用收集为子切片整批交给 batchDispatch，再按原索引把结果散回。
			outcomes := make([]toolOutcome, len(result.ToolCalls))
			var validIdx []int
			var validCalls []llm.ToolCall
			for i, call := range result.ToolCalls {
				if !validNames[call.Name] {
					outcomes[i] = toolOutcome{reject: fmt.Sprintf("SYSTEM REJECT: 未知工具 %q，此阶段不允许调用。", call.Name)}
					continue
				}
				validIdx = append(validIdx, i)
				validCalls = append(validCalls, call)
			}
			if len(validCalls) > 0 {
				batchOutcomes := opts.batchDispatch(ctx, validCalls)
				for j, idx := range validIdx {
					if j < len(batchOutcomes) {
						outcomes[idx] = batchOutcomes[j]
					} else {
						outcomes[idx] = toolOutcome{reject: "SYSTEM REJECT: 工具执行未返回结果，请重试。"}
					}
				}
			}
			for i, call := range result.ToolCalls {
				outcome := outcomes[i]
				msgs = append(msgs, llm.ChatMessage{Role: "tool", ToolCallID: call.ID, Content: toolMessageContent(opts, call, outcome)})
				if outcome.reject == "" && outcome.done {
					done = true
				}
			}
		} else {
			for _, call := range result.ToolCalls {
				if !validNames[call.Name] {
					unknown := toolOutcome{reject: fmt.Sprintf("SYSTEM REJECT: 未知工具 %q，此阶段不允许调用。", call.Name)}
					msgs = append(msgs, llm.ChatMessage{Role: "tool", ToolCallID: call.ID, Content: toolMessageContent(opts, call, unknown)})
					continue
				}
				outcome := opts.dispatch(ctx, call)
				msgs = append(msgs, llm.ChatMessage{Role: "tool", ToolCallID: call.ID, Content: toolMessageContent(opts, call, outcome)})
				if outcome.reject == "" && outcome.done {
					done = true
				}
			}
		}
		if opts.afterRound != nil {
			opts.afterRound()
		}
		if err := applyAfterDispatch(round, result.ToolCalls, false); err != nil {
			return msgs, err
		}
		if done {
			return msgs, nil
		}
	}
	return msgs, fmt.Errorf("%s 未在%d轮内完成", stage, opts.maxRounds)
}

// toolMessageContent 生成一条 tool 消息的内容：有 renderResult 钩子时交给它，否则取 reject 或 result 原文。
func toolMessageContent(opts toolLoopOptions, call llm.ToolCall, o toolOutcome) string {
	if opts.renderResult != nil {
		return opts.renderResult(call, o)
	}
	if o.reject != "" {
		return o.reject
	}
	return o.result
}

// soloMixed 判断本轮响应中是否有 solo 工具与其他调用（含另一个 solo 工具）混批。
func soloMixed(calls []llm.ToolCall, soloNames map[string]bool) bool {
	hasSolo := false
	for _, c := range calls {
		if soloNames[c.Name] {
			hasSolo = true
			break
		}
	}
	return hasSolo && len(calls) != 1
}

// soloNamesIn 返回本轮响应中出现的 solo 工具名（去重，保持首次出现顺序），用于拒绝提示文案。
func soloNamesIn(calls []llm.ToolCall, soloNames map[string]bool) []string {
	seen := make(map[string]bool)
	var names []string
	for _, c := range calls {
		if soloNames[c.Name] && !seen[c.Name] {
			seen[c.Name] = true
			names = append(names, c.Name)
		}
	}
	return names
}

// jsonSchemaObject 是最简 JSON Schema 构造辅助：避免每个工具定义手写转义字符串。
func jsonSchemaObject(schema string) []byte {
	return []byte(schema)
}

// ---------------------------------------------------------------------------
// 共享工具名与参数 schema
// ---------------------------------------------------------------------------

const (
	toolNameAskLawyer         = "ask_lawyer"
	toolNameRespond           = "respond"
	toolNameConfirmAnchor     = "confirm_anchor"
	toolNameSubmitExtraction  = "submit_extraction"
	toolNameReportIssues      = "report_issues"
	toolNameGenerateNPCName   = "generate_npc_name"
	toolNameGetWritingExample = "get_writing_example"
)

// askLawyerTool 是各 scripter / reward / character 工具循环共用的 ask_lawyer 工具定义。
func askLawyerTool(description string) scripterTool {
	return scripterTool{
		solo: false,
		def: llm.ToolDefinition{
			Name:        toolNameAskLawyer,
			Description: description,
			Parameters: jsonSchemaObject(`{
				"type": "object",
				"properties": {
					"question": {"type": "string", "description": "向COC7规则书专家提出的具体问题"}
				},
				"required": ["question"]
			}`),
		},
	}
}

// confirmAnchorTool 是 story architect / 上传锚点提取共用的 confirm_anchor 工具定义：
// 模型先用 ask_lawyer 核验规则书元素，再用它登记元素全称。
func confirmAnchorTool(description string) scripterTool {
	return scripterTool{
		solo: false,
		def: llm.ToolDefinition{
			Name:        toolNameConfirmAnchor,
			Description: description,
			Parameters: jsonSchemaObject(`{
				"type": "object",
				"properties": {
					"anchor": {"type": "string", "description": "COC7规则书中该神话元素的正式全称，必须来自ask_lawyer的裁定"}
				},
				"required": ["anchor"]
			}`),
		},
	}
}

// askLawyerArgs 是 ask_lawyer 工具调用参数。
type askLawyerArgs struct {
	Question string `json:"question"`
}

// confirmAnchorArgs 是 confirm_anchor 工具调用参数。
type confirmAnchorArgs struct {
	Anchor string `json:"anchor"`
}

// generateNPCNameTool 是 story architect / oneshot architect repair 共用的
// generate_npc_name 工具定义：从确定性姓名池中随机抽取姓名，避免 AI 自行编造。
// 具体的参数解析与执行逻辑见 scripter_names.go 的 dispatchGenerateNPCName。
func generateNPCNameTool() scripterTool {
	return scripterTool{
		solo: false,
		def: llm.ToolDefinition{
			Name: toolNameGenerateNPCName,
			Description: `从预置姓名池中随机生成符合指定文化背景与性别的NPC姓名，避免自行编造。可一次生成多个候选（count，默认1，最多5）供挑选。
调用示例：{"culture":"western","gender":"male"}`,
			Parameters: jsonSchemaObject(`{
				"type": "object",
				"properties": {
					"culture": {
						"type": "string",
						"enum": ["western", "chinese", "japanese"],
						"description": "姓名的文化背景：western=英美/欧洲，chinese=中文，japanese=日本"
					},
					"gender": {
						"type": "string",
						"enum": ["male", "female"],
						"description": "性别"
					},
					"count": {
						"type": "integer",
						"description": "一次生成几个候选姓名，默认1，最多5"
					}
				},
				"required": ["culture", "gender"]
			}`),
		},
	}
}

// getWritingExampleTool 是 story architect 专用的 get_writing_example 工具定义：
// 获取一份人类写的职业模组成稿作为写作参考（文风/组织方式/信息密度），不作为
// 剧情素材来源。执行逻辑见 scripter_story.go 的 executeGetWritingExample。
func getWritingExampleTool() scripterTool {
	return scripterTool{
		solo: false,
		def: llm.ToolDefinition{
			Name: toolNameGetWritingExample,
			Description: `获取一份职业出版模组的完整成稿作为写作参考，学习它如何用章节和地点标题组织阅读顺序，如何把环境、人物、发现、检定、遭遇与去向写在同一地点段落中，以及如何安排守密人信息、时间线、可选方案和角色/怪物数据。
不要照抄其中具体的人名、地名、机构名、情节或神话设定——你要写的是一份完全不同的剧本。参考成稿中的规则数值、骰值和数据表是出版模组的正常组成部分，可以学习它们如何服务于运行，但必须按本篇已核验的COC7事实重新编写，不能照抄；你的正文也不要写JSON字段、内部设计术语或机械化要素表。必须在正式动笔前调用一次，无需参数。`,
			Parameters: jsonSchemaObject(`{
				"type": "object",
				"properties": {}
			}`),
		},
	}
}
