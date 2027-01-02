package agent

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
)

func sceneRound(prose string, calls ...llm.ToolCall) llm.ToolChatResult {
	return llm.ToolChatResult{Content: sceneOpen + prose + sceneClose, ToolCalls: calls}
}

type sceneProvider struct {
	sequentialFakeProvider
	streams   int
	streamErr []error
}

func (p *sceneProvider) ChatStreamTools(ctx context.Context, key string, msgs []llm.ChatMessage, tools []llm.ToolDefinition, emit func(string)) (llm.ToolChatResult, error) {
	result, err := p.ChatWithTools(ctx, key, msgs, tools)
	for _, r := range result.Content {
		emit(string(r))
	}
	if p.streams < len(p.streamErr) {
		err = p.streamErr[p.streams]
	}
	p.streams++
	return result, err
}

func sceneAsk() llm.ToolCall {
	return fakeToolCall("ask", "ask_players", `{"targets":["甲"],"question":"你怎么回答？"}`)
}

func TestDirectorSceneKeepsActiveDirectorPrefixAndHandsOff(t *testing.T) {
	const sid = 440
	newRouteSession(t, sid, true)
	ordinary, p := &sequentialFakeProvider{}, &sceneProvider{}
	setRouteHandles(t, sid, ordinary, p, false)
	useFakeClassifier(t, nsfwRouteNSFW)
	handles, err := getCachedAgents(sid)
	if err != nil {
		t.Fatal(err)
	}
	handles[models.AgentRolePainter] = newPainterTestHandle(models.AgentRolePainter, &recordingImageProvider{}, true, false)
	open := fakeToolCall("open", "begin_scene", `{"nsfw":true,"illustrations":[{"prompt":"私有画稿","nsfw":true},{"prompt":" 钟楼 ","aspect":"Landscape","nsfw":false}]}`)
	hint := fakeToolCall("note", "hint", `{"hint":"私有短笺"}`)
	p.toolResponses = []llm.ToolChatResult{
		{Content: "私有思路", ToolCalls: []llm.ToolCall{open, hint}, Reasoning: "私有推理"},
		{Content: " \n<scene>钟楼响了。</scene>私有尾巴", Reasoning: "私有推理", ToolCalls: []llm.ToolCall{sceneAsk()}},
		{Content: "<scene>未批准</scene>", ToolCalls: []llm.ToolCall{sceneAsk()}},
	}
	var published []RoundOutputs
	g := routeFloorGctx(sid, true, &published)
	var tokens strings.Builder
	g.SceneToken = func(s string) { tokens.WriteString(s) }
	out, err := run(t.Context(), g)
	if err != nil || out.Ask == nil || out.Messages != 2 || p.streams != 1 || len(p.recordedKeys) != 2 || len(ordinary.recordedKeys) != 0 {
		t.Fatalf("未在同一主持周期中交出发言权：%+v %v keys=%v", out, err, p.recordedKeys)
	}
	defs, names, _ := buildToolState(directorTools())
	if names["write"] || names["paint"] || !names["begin_scene"] || !reflect.DeepEqual(p.recordedTools[0], defs) || !reflect.DeepEqual(p.recordedTools[1], defs) || p.recordedKeys[1] != p.recordedKeys[0] || !strings.HasSuffix(p.recordedKeys[1], ":director_nsfw") {
		t.Fatal("流式正文必须沿用当前 Director 的全部工具和缓存键")
	}
	first, second := p.recordedMessages[0], p.recordedMessages[1]
	if len(second) != len(first)+3 || !reflect.DeepEqual(first, second[:len(first)]) || second[len(first)].Reasoning != "私有推理" {
		t.Fatal("开启正文只应在原始请求后追加工具调用与回执")
	}
	receipt := second[len(first)+1].Content
	if xml.Unmarshal([]byte(receipt), new(struct{})) != nil || !strings.Contains(receipt, "第2张：illust://1") || strings.Contains(receipt, "私有画稿") {
		t.Fatalf("配图分配回执错误：%s", receipt)
	}
	for _, cue := range []string{"一百来字", "只写调查员能察觉的事", "没说出口", "提议", "别替玩家动手", "备选做法", "最晚演到", "同一回复里调用 ask_players"} {
		if !strings.Contains(receipt, cue) {
			t.Errorf("紧接正文前的回执缺少提示：%s", cue)
		}
	}
	if tokens.String() != "钟楼响了。" || len(published) != 2 || published[0].Items[0].Kind != OutputScene || published[1].Items[0].Kind != OutputAsk {
		t.Fatalf("正文与点名发布顺序错误：%q，发布 %d 次", tokens.String(), len(published))
	}
	scene := published[0].Items[0]
	if !scene.NSFW || scene.CallID != "" || scene.Text != "钟楼响了。\n\n![配图](illust://1)" || !reflect.DeepEqual(scene.Illustrations, []ImagePromptRequest{{Prompt: "钟楼", Aspect: "landscape"}}) {
		t.Fatalf("正文未按实际可用画师分配配图：%+v", scene)
	}
	data := loadTranscript(t, sid, "director")
	msgs := flattenTranscriptTurns(data.Turns)
	want := sceneOpen + scene.Text + sceneClose
	if !data.DirectScenes || len(data.Turns) != 1 || completeTailEnd(msgs, 0) != len(msgs) || msgs[len(msgs)-2].Content != want || msgs[len(msgs)-1].ToolCallID != "ask" {
		t.Fatal("公开正文必须和完整点名调用一起写进原始历史")
	}
	for _, view := range [][]llm.ChatMessage{(directorArchive{prefix: msgs}).forSettlement().prefix, directorSummaryFormat.messages(&ContextManager{}, data.Turns)} {
		encoded, _ := json.Marshal(view)
		if strings.Contains(string(encoded), "私有") || strings.Count(string(encoded), "钟楼响了。") != 1 || view[len(msgs)-2].Content != want {
			t.Fatal("结算或总结请求泄露了主持信息或丢失了公开正文")
		}
	}
	if msgs[len(msgs)-2].Reasoning == "" || msgs[len(msgs)-5].ToolCalls[0] != open || msgs[len(msgs)-5].ToolCalls[1] != hint {
		t.Fatal("归档改写了原始历史")
	}
	seedWriterRow(t, sid, models.MessageStatusDone, "", scene.Text)
	if _, err := run(t.Context(), g); err != nil || len(p.recordedMessages) != 3 || p.streams != 1 || tokens.String() != "钟楼响了。" || len(published) != 3 || countNotices(p.recordedMessages[2]) != 0 {
		t.Fatalf("普通回复重复投递或意外开启了正文流：%v", err)
	}
}

func TestSceneArchiveAuthorizationAcrossLoopReminder(t *testing.T) {
	open := fakeToolCall("open", "begin_scene", `{"nsfw":false,"illustrations":[{"prompt":"私有画稿","nsfw":false}]}`)
	opener := ckAssistant(open)
	opener.Reasoning = "私有画稿构思"
	ok := ckTool(open.ID, renderDirectorToolResult(open, toolOutcome{result: "已开启"}))
	rejected := ckTool(open.ID, renderDirectorToolResult(open, toolOutcome{reject: "未开启"}))
	guard := newLoopGuard()
	var warned []llm.ChatMessage
	for round := 1; round <= loopGuardWarnAt; round++ {
		var err error
		warned, err = guard.afterDispatch(round, opener.ToolCalls, []llm.ChatMessage{opener, ok}, false)
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(warned) != 3 || warned[2].Role != "user" {
		t.Fatal("重复开启正文应触发防循环提醒")
	}
	warning := warned[2]
	for _, tc := range []struct {
		name   string
		prefix []llm.ChatMessage
		public bool
	}{
		{"防循环提醒", warned, true},
		{"跨周期", []llm.ChatMessage{opener, ok, warning, {Role: "user", Content: "<kp_floor>继续主持</kp_floor>"}}, false},
		{"其他提醒", []llm.ChatMessage{opener, ok, {Role: "user", Content: warning.Content + "新行动"}}, false},
		{"被拒绝", []llm.ChatMessage{opener, rejected, warning}, false},
		{"已经讲过", []llm.ChatMessage{opener, ok, {Role: "assistant", Content: "<scene>前一幕</scene>"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prose := llm.ChatMessage{Role: "assistant", Content: "<scene>雨停了。</scene>", Reasoning: "私有推理", ReasoningBlocks: []llm.ReasoningBlock{{Text: "私有思路"}}}
			msgs := append(tc.prefix, prose)
			turns := []models.TranscriptTurn{{Messages: llmMsgsToTranscript(msgs)}}
			for _, view := range [][]llm.ChatMessage{(directorArchive{prefix: msgs}).forSettlement().prefix, directorSummaryFormat.messages(&ContextManager{}, turns)} {
				assertValidToolSequence(t, llmMsgsToTranscript(view))
				if got := view[len(msgs)-1].Content; (got == prose.Content) != tc.public {
					t.Errorf("正文授权错误：%q", got)
				}
				if encoded, err := json.Marshal(view); err != nil || strings.Contains(string(encoded), "私有") {
					t.Error("归档泄露了私有推理或配图提示")
				}
			}
			if !reflect.DeepEqual(llmMsgsToTranscript(msgs), turns[0].Messages) {
				t.Fatal("归档改写了主持历史")
			}
		})
	}
}

func TestSceneStreamRejectsPrivateTags(t *testing.T) {
	for _, tc := range []struct{ raw, stream, body string }{
		{"<scene>公开</scene>私密<scene>其他</scene>", "公开", "公开"},
		{"前言<scene>正文</scene>", "", ""},
		{"<scene>公开<tool_result>私密</tool_result></scene>", "公开", ""},
		{"<scene>未写完", "未写完", ""},
		{"<scene><kp_hint>私密</kp_hint></scene>", "", ""},
	} {
		for i := 0; i <= len(tc.raw); i++ {
			var b strings.Builder
			gate := sceneStream{emit: func(s string) { b.WriteString(s) }}
			gate.feed(tc.raw[:i])
			gate.feed(tc.raw[i:])
			if b.String() != tc.stream || sceneBody(tc.raw) != tc.body {
				t.Fatalf("%q 在 %d 分段后流出 %q，最终正文 %q", tc.raw, i, b.String(), sceneBody(tc.raw))
			}
		}
	}
}

func TestSceneInterruptedOrInvalidResponse(t *testing.T) {
	for _, tc := range []struct {
		name     string
		first    string
		err      error
		stop     bool
		want     StopReason
		attempts int
	}{
		{"断流", "<scene>半截", io.ErrUnexpectedEOF, false, StopNone, 2},
		{"标签嵌套", "<scene>公开<kp_hint>私密</kp_hint></scene>", nil, false, StopNone, 2},
		{"只有图片", "<scene>![图](illust://99)</scene>", nil, false, StopNone, 2},
		{"无正文", "没有标签", nil, false, StopError, 3},
		{"请求失败", "<scene>半截", errors.New("服务不可用"), false, StopError, 1},
		{"房主打断", "<scene>已取消</scene>", nil, true, StopHostStop, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const sid = 441
			newFloorSession(t, sid)
			p := &sceneProvider{streamErr: []error{tc.err}}
			p.toolResponses = []llm.ToolChatResult{
				toolRound(fakeToolCall("o", "begin_scene", `{"nsfw":false}`)),
				{Content: tc.first, ToolCalls: []llm.ToolCall{fakeToolCall("invalid", "narrate", `{"reply":"不该发布"}`)}},
			}
			if tc.want == StopNone {
				p.toolResponses = append(p.toolResponses, sceneRound("有效正文", sceneAsk()))
			}
			setFloorHandles(t, sid, p)
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			var published []RoundOutputs
			g := floorGctx(sid, &published)
			var shown string
			resets := 0
			g.SceneToken = func(s string) {
				shown += s
				if tc.stop {
					cancel(ErrHostStop)
				}
			}
			g.SceneReset = func() { shown = ""; resets++ }
			out, err := run(ctx, g)
			if out.Stop != tc.want || (err != nil) != (tc.want == StopError) || p.streams != tc.attempts || resets != tc.attempts-1 {
				t.Fatalf("stop=%q err=%v streams=%d resets=%d", out.Stop, err, p.streams, resets)
			}
			if tc.want == StopNone {
				if len(published) != 2 || shown != "有效正文" || published[0].Items[0].Text != shown || out.Ask == nil {
					t.Fatal("重试后应只发布最终正文与点名")
				}
			} else if len(published) != 0 || out.Ask != nil || out.Messages != 0 {
				t.Fatal("失败时不能发布正文、配图或执行附带工具")
			}
			history, _ := json.Marshal(loadTranscript(t, sid, "director"))
			if strings.Contains(string(history), "不该发布") {
				t.Fatal("失败轮的调用进入了历史")
			}
		})
	}
}

func TestSceneHandoff(t *testing.T) {
	const sid = 446
	const prose = "她把椅子挪开一点，给你留了个位置。"
	open := toolRound(fakeToolCall("open", "begin_scene", `{"nsfw":false}`))
	handoff := fakeToolCall("pass", "ask_players", `{"targets":["甲"],"question":""}`)
	for _, tc := range []struct {
		name   string
		rounds []llm.ToolChatResult
	}{
		{"正文同轮直接交棒", []llm.ToolChatResult{open, sceneRound(prose, handoff)}},
		{"只有正文时下一批仍可交棒", []llm.ToolChatResult{open, sceneRound(prose), toolRound(handoff)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			newFloorSession(t, sid)
			p := &sceneProvider{}
			p.toolResponses = tc.rounds
			setFloorHandles(t, sid, p)
			var published []RoundOutputs
			out, err := run(t.Context(), floorGctx(sid, &published))
			if err != nil || out.Stop != StopNone || out.DirectorSteps != len(tc.rounds) || out.Ask == nil || out.Ask.Question != "" || !reflect.DeepEqual(out.Ask.Names, []string{"甲"}) {
				t.Fatalf("正文之后应直接交给甲，不额外请求模型：%+v %v", out, err)
			}
			if len(published) != 2 || published[0].Items[0].Text != prose || len(published[1].Items) != 1 {
				t.Fatalf("只应发布一次正文和一条点名记录：%+v", published)
			}
			if ask := published[1].Items[0]; ask.Kind != OutputAsk || ask.Text != "" || len(ask.Options) != 0 || ask.CallID != handoff.ID {
				t.Fatalf("交棒不应添加气泡或推荐行动：%+v", ask)
			}
			msgs := flattenTranscriptTurns(loadTranscript(t, sid, "director").Turns)
			if last := msgs[len(msgs)-1]; last.ToolCallID != handoff.ID || isToolRejected(last.Content) || completeTailEnd(msgs, 0) != len(msgs) {
				t.Fatalf("交棒必须保留完整回执：%+v", last)
			}
		})
	}
}

func TestSceneCannotReopenWithinBeat(t *testing.T) {
	const sid = 448
	open := toolRound(fakeToolCall("open", "begin_scene", `{"nsfw":false}`))
	reopen := fakeToolCall("reopen", "begin_scene", `{"nsfw":false}`)
	for _, tc := range []struct {
		name   string
		rounds []llm.ToolChatResult
	}{
		{"正文同轮又开场", []llm.ToolChatResult{sceneRound("门开了。", reopen)}},
		{"只有正文后又开场", []llm.ToolChatResult{sceneRound("门开了。"), toolRound(reopen)}},
		{"查卡后又开场", []llm.ToolChatResult{sceneRound("门开了。", fakeToolCall("card", "query_character", `{}`)), toolRound(reopen)}},
		{"连续重试开场", []llm.ToolChatResult{sceneRound("门开了。", fakeToolCall("again", "begin_scene", `{"nsfw":false}`)), toolRound(reopen)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			newFloorSession(t, sid)
			p := &sceneProvider{}
			p.toolResponses = append([]llm.ToolChatResult{open}, tc.rounds...)
			p.toolResponses = append(p.toolResponses, toolRound(sceneAsk()), open, sceneRound("下一回合。", sceneAsk()))
			setFloorHandles(t, sid, p)
			var published []RoundOutputs
			g := floorGctx(sid, &published)
			out, err := run(t.Context(), g)
			if err != nil || out.Ask == nil || p.streams != 1 || len(published) != 2 || published[0].Items[0].Text != "门开了。" || published[1].Items[0].Kind != OutputAsk {
				t.Fatalf("应只发一次正文再正常交棒：流次数=%d，发布次数=%d，错误=%v", p.streams, len(published), err)
			}
			last := p.recordedMessages[len(p.recordedMessages)-1]
			receipt := last[len(last)-1]
			if receipt.ToolCallID != reopen.ID || !isToolRejected(receipt.Content) || !strings.Contains(receipt.Content, "ask_players") {
				t.Fatalf("再次开场应被拒绝并提示交棒：%s", receipt.Content)
			}
			out, err = run(t.Context(), g)
			if err != nil || out.Ask == nil || p.streams != 2 || len(published) != 4 || published[2].Items[0].Text != "下一回合。" {
				t.Fatalf("新周期仍应能开启正文：%+v %v", out, err)
			}
		})
	}
}

func TestSceneWhisperDoesNotCloseBeat(t *testing.T) {
	const sid = 449
	newFloorSession(t, sid)
	p := &sceneProvider{}
	p.toolResponses = []llm.ToolChatResult{
		toolRound(fakeToolCall("open", "begin_scene", `{"nsfw":false}`)),
		sceneRound("门开了。", fakeToolCall("private", "whisper", `{"character_name":"甲","content":"你认得他。"}`)),
		toolRound(fakeToolCall("note", "hint", `{"hint":"不应写入"}`), fakeToolCall("reopen", "begin_scene", `{"nsfw":false}`)),
		toolRound(sceneAsk()),
	}
	setFloorHandles(t, sid, p)
	var published []RoundOutputs
	out, err := run(t.Context(), floorGctx(sid, &published))
	if err != nil || out.Ask == nil || p.streams != 1 || len(published) != 3 || len(published[1].Items[0].VisibleTo) == 0 {
		t.Fatalf("密讯不能让主持再开一幕：流次数=%d，发布次数=%d，错误=%v", p.streams, len(published), err)
	}
	if snapshot := published[1].Snapshot; snapshot.sceneInBeat || snapshot.sceneHandoff {
		t.Error("配图快照不应携带正文或交棒状态")
	}
	last := p.recordedMessages[len(p.recordedMessages)-1]
	for _, receipt := range last[len(last)-2:] {
		if !isToolRejected(receipt.Content) {
			t.Errorf("重复开场和同批短笺都应拒绝：%s", receipt.ToolCallID)
		}
	}
}

func TestSceneHandoffCannotSkipToolResults(t *testing.T) {
	const sid = 447
	handoff := fakeToolCall("pass", "ask_players", `{"targets":["甲"],"question":""}`)
	hint := fakeToolCall("hint", "hint", `{"hint":"记得还书"}`)
	for _, tc := range []struct {
		name  string
		calls []llm.ToolCall
	}{
		{"缺少问题字段", []llm.ToolCall{fakeToolCall("missing", "ask_players", `{"targets":["甲"]}`)}},
		{"问题为 null", []llm.ToolCall{fakeToolCall("null", "ask_players", `{"targets":["甲"],"question":null}`)}},
		{"只有空格", []llm.ToolCall{fakeToolCall("blank", "ask_players", `{"targets":["甲"],"question":" "}`)}},
		{"夹带工具", []llm.ToolCall{hint, handoff}},
		{"已经执行其他工具", []llm.ToolCall{hint}},
		{"夹带选项", []llm.ToolCall{fakeToolCall("opts", "ask_players", `{"targets":["甲"],"question":"","options":["我进去"]}`)}},
		{"场景不能当同伴接话", []llm.ToolCall{fakeToolCall("relay", "ask_players", `{"targets":["甲"],"question":"","relay":true}`)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			newFloorSession(t, sid)
			p := &sequentialFakeProvider{toolResponses: []llm.ToolChatResult{
				toolRound(fakeToolCall("open", "begin_scene", `{"nsfw":false}`)),
				sceneRound("门开了。", tc.calls...), toolRound(handoff), toolRound(sceneAsk()),
			}}
			setFloorHandles(t, sid, p)
			var published []RoundOutputs
			out, err := run(t.Context(), floorGctx(sid, &published))
			if err != nil || out.DirectorSteps != 4 || out.Ask == nil || out.Ask.Question == "" || len(published) != 2 {
				t.Fatalf("正文后只有第一批能单独无声交棒，拒绝后须正常点名：%+v %v", out, err)
			}
		})
	}
}

func TestSceneCheckpointBeforeContinuation(t *testing.T) {
	for _, reject := range []bool{false, true} {
		const sid = 442
		newFloorSession(t, sid)
		p := &sequentialFakeProvider{}
		scene := sceneRound("热茶冒着白气。")
		if reject {
			scene.ToolCalls = []llm.ToolCall{sceneAsk(), fakeToolCall("query", "query_clues", `{}`)}
		}
		p.toolResponses = []llm.ToolChatResult{toolRound(fakeToolCall("o", "begin_scene", `{"nsfw":false}`)), scene, toolRound(sceneAsk())}
		setFloorHandles(t, sid, p)
		var published []RoundOutputs
		out, err := run(t.Context(), floorGctx(sid, &published))
		if err != nil || out.Ask == nil || len(published) != 2 || published[0].Items[0].Text != "热茶冒着白气。" || out.DirectorSteps != 3 {
			t.Fatalf("正文与后续点名未独立发布：%+v %v", out, err)
		}
		data := loadTranscript(t, sid, "director")
		if len(data.Turns) != 2 {
			t.Fatalf("正文和后续点名应各有一个检查点：%d", len(data.Turns))
		}
		first := flattenTranscriptTurns(data.Turns[:1])
		last := first[len(first)-1]
		if completeTailEnd(first, 0) != len(first) || (reject && !isToolRejected(last.Content)) || (!reject && (last.Role != "user" || !strings.Contains(last.Content, "不要重讲"))) {
			t.Fatalf("正文后缺少完整回执或续跑提醒：%+v", last)
		}
	}
}

func TestSceneIllustrationExampleAllocatesOnlyAvailableSlots(t *testing.T) {
	tool := beginSceneTool().def
	_, example, ok := strings.Cut(tool.Description, "配图示例：")
	if !ok {
		t.Fatal("场景工具缺少配图示例")
	}
	call, err := decodeDirectorToolCall(fakeToolCall("scene", tool.Name, example))
	if err != nil {
		t.Fatal(err)
	}
	g := &GameContext{}
	actx := ActionContext{GCtx: g}
	receipt := beginSceneAction{}.Execute(call, actx)[0].Result
	if g.pendingScene == nil || len(g.pendingScene.Illustrations) != 0 || strings.Contains(receipt, "illust://") {
		t.Fatal("没有画师时应保留正文，不得分配图片地址")
	}
	actx.Handles = map[models.AgentRole]agentHandle{
		models.AgentRolePainter: newPainterTestHandle(models.AgentRolePainter, &recordingImageProvider{}, true, false),
	}
	receipt = beginSceneAction{}.Execute(call, actx)[0].Result
	images := g.pendingScene.Illustrations
	if len(images) != 1 || images[0].Prompt == "" || images[0].Aspect != "landscape" || images[0].NSFW || !strings.Contains(receipt, "illust://1") {
		t.Fatalf("示例应能申请一张全年龄横图：%s", receipt)
	}
}

func TestSceneAuthorizationAndPainterSelection(t *testing.T) {
	open := fakeToolCall("o", "begin_scene", `{"nsfw":false}`)
	policy := noEncounterBatchPolicy()
	for _, name := range []string{"begin_scene", "roll_dice", "query_clues", "update_location", "end_game", "narrate", "ask_players", "whisper", "unknown"} {
		if policy([]llm.ToolCall{open, fakeToolCall("b", name, `{}`)}) == "" {
			t.Errorf("开启正文不应与 %s 同批", name)
		}
	}
	g := &GameContext{}
	handles := map[models.AgentRole]agentHandle{
		models.AgentRolePainter:     newPainterTestHandle(models.AgentRolePainter, &recordingImageProvider{}, true, false),
		models.AgentRolePainterNSFW: newPainterTestHandle(models.AgentRolePainterNSFW, &recordingImageProvider{}, true, false),
	}
	actx := ActionContext{GCtx: g, Handles: handles}
	call := ToolCall{Illustrations: []ImagePromptRequest{{Prompt: "一", NSFW: true}, {Prompt: " "}, {Prompt: "二", Aspect: "错误"}}}
	beginSceneAction{}.Execute(call, actx)
	if !reflect.DeepEqual(g.pendingScene.Illustrations, []ImagePromptRequest{{Prompt: "二", Aspect: "square"}}) {
		t.Fatal("房间禁用时不得把分级请求转交普通画师")
	}
	g.Session.EnableNSFW = true
	beginSceneAction{}.Execute(call, actx)
	if got := g.pendingScene.Illustrations; len(got) != 2 || !got[0].NSFW || got[1].NSFW {
		t.Fatal("分级应逐图生效")
	}
	handles[models.AgentRolePainterNSFW].config.IsActive = false
	handles[models.AgentRolePainter] = newPainterTestHandle(models.AgentRolePainter, &sequentialFakeProvider{}, true, false)
	beginSceneAction{}.Execute(call, actx)
	if len(g.pendingScene.Illustrations) != 0 {
		t.Fatal("停用或不支持图片的画师不能占用插图位置")
	}
}
