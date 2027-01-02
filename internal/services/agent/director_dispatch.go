package agent

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
)

// NOTE: 本文件是 Director 原生 tool calling 的批次校验(batchPolicy)与批量执行
// (batchDispatch)桥接，取代旧 orchestrator.go run() 里手写的 hasResponse/
// hasNonCompatible/emptyResponse 系列检查，以及 executeParallelBatch
// 的并发调度。

// directorBatchPolicy 构造 Director 原生工具循环的整批校验策略。
// combat/chase/roundClosed 是 run() 持有的战斗/追逐状态与"本轮是否已推进过一个
// 战斗/追逐回合"标记，用于战斗/追逐轮次的批次校验(见下方 ENCOUNTER SEQUENCING)。
func directorBatchPolicy(combat **models.CombatState, chase **models.ChaseState, roundClosed *bool, gctx *GameContext, emitProgress func(string)) toolBatchPolicy {
	hasProgression := gctx.Session.Scenario.Content.Data.HasProgression()
	pendingActions := gctx.PendingActions
	// NOTE: 只允许直接接上玩家的发言，不能用无声点名略过已执行工具的后果。
	batch := 0
	return func(calls []llm.ToolCall) string {
		batch++
		hasResponse, relay, sceneHandoff := false, false, false
		changesProgression, publishesProse := false, false
		hasNonCompatible := false
		respStr := ""
		narrateCalls, askCalls := 0, 0
		scenes, hints := 0, 0
		for _, call := range calls {
			action := ToolCallType(call.Name)
			switch action {
			case ToolNarrate:
				narrateCalls++
			case ToolAskPlayers:
				askCalls++
			case ToolUpdateLocation, ToolRevealClue:
				changesProgression = true
			case ToolHint:
				hints++
			case ToolBeginScene:
				scenes++
				publishesProse = true
			case ToolWhisper:
				publishesProse = true
			}
			if action == ToolNarrate || action == ToolEndGame || action == ToolAskPlayers {
				hasResponse = true
				if tc, err := decodeDirectorToolCall(call); err == nil {
					if action == ToolAskPlayers && tc.Relay {
						relay = true
					} else if action == ToolAskPlayers && gctx.sceneHandoff && strings.TrimSpace(tc.Question) == "" {
						sceneHandoff = true
					} else if tc.Reply != "" {
						respStr = tc.Reply
					} else if tc.Question != "" {
						respStr = tc.Question
					} else {
						respStr = tc.EndSummary
					}
				}
			}
			if !narrateCompatibleActions[action] {
				hasNonCompatible = true
			}
		}
		if hasProgression && changesProgression && (hasResponse || publishesProse) {
			emitProgress(progressThinking)
			return "SYSTEM REJECT: 本模组有自动进度规则，整批未执行。请先用 reveal_clue 或 update_location 登记，读到回执后再调用 begin_scene、narrate、whisper、ask_players 或 end_game。"
		}
		if scenes > 0 && gctx.sceneInBeat {
			return "SYSTEM REJECT: 这一拍的正文已发，不能连续开启场景。整批未执行。完成必要结算后用 ask_players 简短接话并点名，question 不可为空；已达结局则用 end_game。"
		}
		if scenes > 0 && (scenes != 1 || len(calls) != 1+hints) {
			return "SYSTEM REJECT: begin_scene 单独调用，只可搭配 hint。先完成结算，下一轮亲自写正文后再点名或结团。"
		}
		if hasResponse && hasNonCompatible {
			emitProgress(progressThinking)
			return "SYSTEM REJECT: your entire batch was rejected. narrate/ask_players/end_game must not share a batch with check_rule/roll_dice/query_clues/query_character/query_relation_history/query_npc_card/grep_story/read_story/generate_npc_name — their results have to be read in an earlier round first. Split into two rounds: call the result-producing tools now, then call narrate/ask_players/end_game after reading the results. State-update tools may stay in the same batch as narrate."
		}
		if relay && (batch != 1 || len(calls) != 1) {
			return "SYSTEM REJECT: relay 只能在本周期第一批单独使用。请用普通 ask_players 交代情况并点名。"
		}
		if sceneHandoff && len(calls) != 1 {
			return "SYSTEM REJECT: 正文后无声交棒须单独调用 ask_players。若还有别的事，处理完再用普通点名。"
		}
		if hasResponse && !relay && !sceneHandoff && respStr == "" {
			emitProgress(progressThinking)
			return "SYSTEM REJECT: empty reply"
		}
		if narrateCalls > 1 || askCalls > 1 {
			emitProgress(progressThinking)
			return "SYSTEM REJECT: 同一轮最多只能有一个 narrate 和一个 ask_players。每个 narrate 都会立即成为一条独立的玩家可见消息：把要说的话合并成一条，或者分成相邻的两轮发出。"
		}

		// SKILL-ROLL SEQUENCING：查询结果要到下一轮才存在，同批的技能检定只能靠
		// 猜测填技能值。按角色名匹配，避免误伤"查A的卡 + 掷B的骰"这类合法组合；
		// what 为空的伤害/资源类纯数值骰不需要技能值，不参与判定。
		queriedAll := false
		queried := map[string]bool{}
		for _, call := range calls {
			tc, err := decodeDirectorToolCall(call)
			if err != nil {
				continue
			}
			var name string
			switch ToolCallType(call.Name) {
			case ToolQueryCharacter:
				name = strings.TrimSpace(tc.CharacterName)
			case ToolQueryNPCCard:
				name = strings.TrimSpace(tc.NPCName)
			default:
				continue
			}
			if name == "" {
				queriedAll = true
			} else {
				queried[name] = true
			}
		}
		if queriedAll || len(queried) > 0 {
			for _, call := range calls {
				if ToolCallType(call.Name) != ToolRollDice {
					continue
				}
				tc, err := decodeDirectorToolCall(call)
				if err != nil || tc.Dice == nil || strings.TrimSpace(tc.Dice.What) == "" {
					continue
				}
				if queriedAll || queried[strings.TrimSpace(tc.Dice.Character)] {
					emitProgress(progressThinking)
					return "SYSTEM REJECT: query_character/query_npc_card 与技能检定 roll_dice 不能同批——提交时查询结果还不存在，骰子里的技能值只能是猜测。请本轮只发查询，读到真实技能值后再在下一轮掷骰。"
				}
			}
		}

		// NAME SEQUENCING：姓名要先读到才能写进 create_npc 的 char_card.name，同批只能靠编造。
		hasGenerateName := false
		hasCreateNPC := false
		for _, call := range calls {
			switch ToolCallType(call.Name) {
			case ToolGenerateNPCName:
				hasGenerateName = true
			case ToolCreateNPC:
				hasCreateNPC = true
			}
		}
		if hasGenerateName && hasCreateNPC {
			emitProgress(progressThinking)
			return "SYSTEM REJECT: generate_npc_name 与 create_npc 不能同批——提交时姓名还没返回，char_card.name 只能是编造。请本轮只发 generate_npc_name，读到姓名后再在下一轮 create_npc。"
		}

		// ENCOUNTER SEQUENCING：战斗/追逐轮次的批次校验。
		combatActive := combat != nil && *combat != nil && (*combat).Active
		chaseActive := chase != nil && *chase != nil && (*chase).Active

		// RULE 1: start_combat/combat_act/start_chase/chase_act 必须单独成批(可搭配
		// report)，不能与彼此、与自身多次调用、或其他任何工具同批——后端强制的行动
		// 顺序需要先被模型读到，才能决定下一步调用谁。
		soloEncounterActions := map[ToolCallType]bool{
			ToolStartCombat: true,
			ToolCombatAct:   true,
			ToolStartChase:  true,
			ToolChaseAct:    true,
		}
		soloCount := 0
		hasOtherThanReport := false
		var soloAction string
		for _, call := range calls {
			action := ToolCallType(call.Name)
			if soloEncounterActions[action] {
				soloCount++
				soloAction = string(action)
			} else if action != ToolReport {
				hasOtherThanReport = true
			}
		}
		if soloCount > 1 || (soloCount == 1 && hasOtherThanReport) {
			emitProgress(progressThinking)
			return fmt.Sprintf("SYSTEM REJECT: %s 必须单独成批调用(可以搭配report)，不能与其他工具或自身的多次调用混在同一批。请拆成多轮，每次只发一个战斗/追逐推进工具，读到结果后再决定下一步。", soloAction)
		}

		// RULE 2: 没有激活战斗/追逐时，拒绝对应的推进/结束工具。
		for _, call := range calls {
			switch ToolCallType(call.Name) {
			case ToolCombatAct, ToolEndCombat:
				if !combatActive {
					emitProgress(progressThinking)
					return "SYSTEM REJECT: 当前没有进行中的战斗，不能调用combat_act/end_combat。请先调用start_combat。"
				}
			case ToolChaseAct, ToolEndChase:
				if !chaseActive {
					emitProgress(progressThinking)
					return "SYSTEM REJECT: 当前没有进行中的追逐，不能调用chase_act/end_chase。请先调用start_chase。"
				}
			}
		}

		// RULE 3: 战斗与追逐互斥，同一时刻只能有一种进行中。
		for _, call := range calls {
			action := ToolCallType(call.Name)
			if action == ToolStartCombat && chaseActive {
				emitProgress(progressThinking)
				return "SYSTEM REJECT: 追逐正在进行中，战斗与追逐互斥，不能调用start_combat。请先end_chase。"
			}
			if action == ToolStartChase && combatActive {
				emitProgress(progressThinking)
				return "SYSTEM REJECT: 战斗正在进行中，战斗与追逐互斥，不能调用start_chase。请先end_combat。"
			}
		}

		// RULE 4: advance_time 与战斗/追逐互斥——战斗/追逐轮以秒计，不逐轮推进时间，
		// 整场冲突收束后按总耗时一次推进。
		if combatActive || chaseActive {
			for _, call := range calls {
				if ToolCallType(call.Name) == ToolAdvanceTime {
					emitProgress(progressThinking)
					return "SYSTEM REJECT: 战斗/追逐进行中不能调用advance_time——战斗/追逐轮以秒计，不要逐轮推进时间；整场冲突结束后，按总耗时一次推进到结束时的绝对时间。"
				}
			}
		}

		// RULE 5: ask_players/end_game 完整性前置——战斗/追逐激活且本批未把它结束时，
		// 若本回合还有"可推进"的未行动者(NPC，或已提交声明的PC)、且没有任何参战者
		// 处于待澄清暂停，则整批拒绝并列出还差谁未结算；不在当前批次里的PC(还没
		// 提交声明)不计入未行动者——按批次收集后，它们本来就不该在这次run里被推
		// 进，不能因为它们未行动就卡住收尾。有待澄清暂停时放行(模型需要紧接着用
		// ask_players去问)。narrate 不受限：它只发布一条消息、不交出发言权，
		// 战斗中每结算一个参与者就可以发一条战况。
		hasHandover := false
		for _, call := range calls {
			if a := ToolCallType(call.Name); a == ToolAskPlayers || a == ToolEndGame {
				hasHandover = true
			}
		}
		if hasHandover {
			hasEndCombat, hasEndChase := false, false
			for _, call := range calls {
				switch ToolCallType(call.Name) {
				case ToolEndCombat:
					hasEndCombat = true
				case ToolEndChase:
					hasEndChase = true
				}
			}
			if combatActive && !hasEndCombat && !*roundClosed {
				hasPending := false
				var unresolved []string
				for _, p := range (*combat).Participants {
					if p.PendingClarification {
						hasPending = true
					}
					if !p.HasActed && (p.IsNPC || hasDeclaration(pendingActions, p.UserID, p.Name)) {
						unresolved = append(unresolved, p.Name)
					}
				}
				if !hasPending && len(unresolved) > 0 {
					emitProgress(progressThinking)
					return fmt.Sprintf("SYSTEM REJECT: 本战斗轮还有参战者未行动(%s)，不能调用ask_players/end_game收尾。请继续对这些参战者调用combat_act(顺序只是建议，NPC可直接裁定，调查员需已有本轮声明)；全员行动完后端会自动进入下一轮再允许收尾。", strings.Join(unresolved, "、"))
				}
			}
			if chaseActive && !hasEndChase && !*roundClosed {
				hasPending := false
				var unresolved []string
				for _, p := range (*chase).Participants {
					if p.PendingClarification {
						hasPending = true
					}
					if !p.HasActed && (p.IsNPC || hasDeclaration(pendingActions, p.UserID, p.Name)) {
						unresolved = append(unresolved, p.Name)
					}
				}
				if !hasPending && len(unresolved) > 0 {
					emitProgress(progressThinking)
					return fmt.Sprintf("SYSTEM REJECT: 本追逐轮还有参与者未行动(%s)，不能调用ask_players/end_game收尾。请继续对这些参与者调用chase_act(顺序只是建议，NPC可直接裁定，调查员需已有本轮声明)；全员行动完后端会自动进入下一轮再允许收尾。", strings.Join(unresolved, "、"))
				}
			}
		}

		// EMBEDDED-SKILL-VALUE：roll_dice.what 只是纯文本标签，不能编码猜测的技能值。
		// 只检测数字——COC技能名本身常见圆括号(格斗(斗殴)/母语(英语)等)，不能用圆括号判定。
		for _, call := range calls {
			if ToolCallType(call.Name) != ToolRollDice {
				continue
			}
			tc, err := decodeDirectorToolCall(call)
			if err != nil || tc.Dice == nil {
				continue
			}
			if strings.ContainsAny(tc.Dice.What, "0123456789０１２３４５６７８９") {
				emitProgress(progressThinking)
				return fmt.Sprintf("SYSTEM REJECT: roll_dice.what=%q 疑似嵌入了猜测的技能值(例如\"投掷(50)\")。what只是纯文本技能名标签，技能值必须来自query_character/query_npc_card的真实结果，不得写进what。", tc.Dice.What)
			}
		}

		// ITEM-NAME-FORMAT：item_name 是物品基础名，状态/数量等附加信息应放入 item_desc/item_count。
		for _, call := range calls {
			if ToolCallType(call.Name) != ToolManageInventory {
				continue
			}
			tc, err := decodeDirectorToolCall(call)
			if err != nil {
				continue
			}
			if strings.ContainsAny(tc.ItemName, "()（）") {
				emitProgress(progressThinking)
				return fmt.Sprintf("SYSTEM REJECT: manage_inventory.item_name=%q 不能包含圆括号。item_name只写物品基础名，状态描述放item_desc，数量放item_count。", tc.ItemName)
			}
		}

		// OPTIONS-CAP：ask_players.options 最多 2 条，宁可给 0 条也不要泄露。
		for _, call := range calls {
			if ToolCallType(call.Name) != ToolAskPlayers {
				continue
			}
			tc, err := decodeDirectorToolCall(call)
			if err != nil {
				continue
			}
			if len(tc.Options) > 2 {
				emitProgress(progressThinking)
				return fmt.Sprintf("SYSTEM REJECT: ask_players.options 有 %d 条，超过上限2条。宁可给0条也不要泄露，删减到最多2条最合适的行动入口。", len(tc.Options))
			}
		}

		// DUP-SETTLEMENT-IN-BATCH：同一批次内对同一角色的同一物品重复调用 manage_inventory，
		// 通常是同一个叙事事件被记了两次结算。跨轮的重复结算由提示词的DUP CHECK覆盖，这里只管同批。
		type invSettlement struct{ character, operate, item string }
		seenInventoryOps := map[invSettlement]bool{}
		for _, call := range calls {
			if ToolCallType(call.Name) != ToolManageInventory {
				continue
			}
			tc, err := decodeDirectorToolCall(call)
			if err != nil {
				continue
			}
			key := invSettlement{
				character: strings.TrimSpace(tc.CharacterName),
				operate:   strings.TrimSpace(tc.Operate),
				item:      strings.TrimSpace(tc.ItemName),
			}
			if seenInventoryOps[key] {
				emitProgress(progressThinking)
				return fmt.Sprintf("SYSTEM REJECT: 本批次对角色%q的物品%q重复调用了manage_inventory(重复结算)。确认这不是同一个事件被记了两次；如需一次性增减多个，合并成单次调用。", key.character, key.item)
			}
			seenInventoryOps[key] = true
		}

		if relay {
			return ""
		}
		return checkDayPlanBatch(&gctx.Session, calls)
	}
}

// NOTE: 只认已保存的日程。首份日程和开场查卡可以同批，但不能让写入失败的短笺放行正文或结算。
func checkDayPlanBatch(session *models.GameSession, calls []llm.ToolCall) string {
	needsPlan := currentDayPlan(session) == nil
	for _, call := range calls {
		action := ToolCallType(call.Name)
		if action == ToolAdvanceTime {
			today := gameDate(session.GameTime)
			if len(calls) == 1 && today == "" {
				return ""
			}
			tc, err := decodeDirectorToolCall(call)
			if len(calls) > 1 && err == nil && gameDate(tc.GameTime) != today {
				return "SYSTEM REJECT: 首次设定时间或跨日请单独调用 advance_time，读回执后再安排当天。整批未执行。"
			}
		}
		isQuery := noSideEffectActions[action] && action != ToolRollDice
		if needsPlan && !isQuery && action != ToolHint && action != ToolReport {
			return "SYSTEM REJECT: 整批未执行。" + dayPlanReminder
		}
	}
	return ""
}

// directorDispatchState 汇总 run() 里跨轮次共享、由 Director 工具执行读写的可变
// 状态；每轮 ActionContext 都指向同一份状态(HasEnd 除外，它是每轮独立重置的局部
// 状态，见 directorBatchDispatch)。combat/chase 是双重指针：外层指针本身不变(整个
// run() 期间地址稳定)，内层指针在 start_combat/start_chase/end_combat/end_chase
// 执行时被替换，使同一份 ActionContext 能跨轮观察到状态从 nil 到非 nil 或反之的
// 变化。roundClosed 由 combat_act/chase_act 在推进到下一轮时置位，是一次 run() 内
// "最多推进一个战斗/追逐回合"的门闩，同时供 directorBatchPolicy 判断本回合是否
// 已经结算完毕。
type directorDispatchState struct {
	sid          uint
	gctx         *GameContext
	handles      map[models.AgentRole]agentHandle
	archive      *directorArchive
	tempNPCs     *[]models.SessionNPC
	combat       **models.CombatState
	chase        **models.ChaseState
	roundClosed  *bool
	outbox       *[]Output
	events       *[]models.GameEvent
	kpStreak     *int
	ask          **AskResult
	emitProgress func(string)
}

// joinToolResults 把一次 Action.Execute 的 []ToolResult 折成原生协议里一个 tool_call
// 唯一对应的 tool 消息内容。旧协议里多个 ToolResult 会被聚合进同一条组合消息按
// Action 类型分流(如 query_character/query_npc_card 单独放进 XML 块)；原生协议下
// 每个 tool_call 都有自己独立的 tool 消息，不再需要那层聚合/分流包装，直接把结果
// 文本原样返回即可。没有返回值的工具(narrate/hint/end_game等)必须给出非空
// 占位内容，避免产出空 tool 消息。
func joinToolResults(results []ToolResult) string {
	if len(results) == 0 {
		return "已执行。"
	}
	parts := make([]string, len(results))
	for i, r := range results {
		parts[i] = r.Result
	}
	return strings.Join(parts, "\n")
}

// directorBatchDispatch 构造 Director 原生工具循环的批量分发闭包：解码每个原生
// tool_call 到共享 ToolCall 结构体、执行 actionRegistry 对应的 Action.Execute，
// 并把结果写回 st 持有的可变状态。
//
// 并发策略与旧 executeParallelBatch 一致：check_rule 各自并发；其余工具按原始顺序依次
// 执行。
// SSE 进度文案的粒度与旧代码一致：批内出现 >1 个 check_rule 时，
// 发一条合并提示；否则按调用顺序逐条发。
func directorBatchDispatch(st directorDispatchState) toolBatchDispatch {
	return func(ctx context.Context, calls []llm.ToolCall) []toolOutcome {
		hasEnd := false

		actx := ActionContext{
			Ctx:         ctx,
			GCtx:        st.gctx,
			Sid:         st.sid,
			Handles:     st.handles,
			archive:     st.archive,
			TempNPCs:    st.tempNPCs,
			HasEnd:      &hasEnd,
			Combat:      st.combat,
			Chase:       st.chase,
			RoundClosed: st.roundClosed,
			Outbox:      st.outbox,
			KPStreak:    st.kpStreak,
			Ask:         st.ask,
		}

		decoded := make([]ToolCall, len(calls))
		decodeErr := make([]error, len(calls))
		for i, call := range calls {
			tc, err := decodeDirectorToolCall(call)
			decoded[i] = tc
			decodeErr[i] = err
		}

		// 统计 check_rule 数量，只用于决定 SSE 进度文案的粒度
		// (合并一条 vs 逐条)，不影响下面实际的并发/顺序执行分组。
		nCheckRule := 0
		for i, tc := range decoded {
			if decodeErr[i] != nil {
				continue
			}
			if tc.Action == ToolCheckRule {
				nCheckRule++
			}
		}
		if st.emitProgress != nil {
			if nCheckRule > 1 {
				st.emitProgress(progressExecutingCalls(calls))
			} else {
				for i, call := range calls {
					if decodeErr[i] != nil {
						continue
					}
					st.emitProgress(progressExecutingCall(call))
				}
			}
		}

		type slotResult struct {
			idx     int
			results []ToolResult
		}
		resultSlots := make([][]ToolResult, len(calls))
		// NOTE: ran 记录哪些调用真正执行过；ctx 在批内被取消时，没跑到的调用必须回报"未执行"，
		// 否则 transcript 会留下"已执行"的假记录，KP 之后会以为那些结算已经生效。
		ran := make([]bool, len(calls))
		ch := make(chan slotResult, len(calls))
		var wg sync.WaitGroup
		asyncIdx := map[int]bool{}

		for i, tc := range decoded {
			if decodeErr[i] != nil || tc.Action != ToolCheckRule {
				continue
			}
			asyncIdx[i] = true
			wg.Add(1)
			go func(idx int, c ToolCall) {
				defer wg.Done()
				if handler, ok := actionRegistry[c.Action]; ok {
					ch <- slotResult{idx: idx, results: handler.Execute(c, actx)}
				}
				ran[idx] = true
			}(i, tc)
		}

		// 顺序执行剩余调用。
		for i, tc := range decoded {
			if decodeErr[i] != nil || asyncIdx[i] {
				continue
			}
			if ctx.Err() != nil {
				break
			}
			if handler, ok := actionRegistry[tc.Action]; ok {
				resultSlots[i] = handler.Execute(tc, actx)
			}
			ran[i] = true
		}

		wg.Wait()
		close(ch)
		for r := range ch {
			resultSlots[r.idx] = r.results
		}

		keeperStateChanged := false
		outcomes := make([]toolOutcome, len(calls))
		for i := range calls {
			if decodeErr[i] != nil {
				outcomes[i] = toolOutcome{reject: fmt.Sprintf("SYSTEM REJECT: 参数解析失败: %v", decodeErr[i])}
				continue
			}
			if !ran[i] {
				outcomes[i] = toolOutcome{reject: "SYSTEM REJECT: 本周期已被中断，该调用没有执行。"}
				continue
			}
			outcomes[i] = toolOutcome{result: joinToolResults(resultSlots[i]), done: hasEnd}
			// NOTE: 事件只在调度主 goroutine 里按调用下标汇总，顺序即调用顺序，没执行的调用不产生事件。
			for _, r := range resultSlots[i] {
				keeperStateChanged = keeperStateChanged || r.keeperStateChanged
				if st.events != nil {
					*st.events = append(*st.events, r.Events...)
				}
			}
		}
		if keeperStateChanged && st.gctx.OnKeeperStateChange != nil {
			st.gctx.OnKeeperStateChange()
		}
		return outcomes
	}
}
