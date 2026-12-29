package agent

import (
	"errors"
	"fmt"
	"strings"

	"github.com/llmcoc/server/internal/services/llm"
)

func beginSceneTool() scripterTool {
	return scripterTool{def: llm.ToolDefinition{
		Name: string(ToolBeginScene),
		Description: `常规RP优先用本工具，由你亲自讲一段全桌可见的正文，不必等到大事发生或有图可画。重要发现、已读到的长信、异常逐步显形、关系转折、复杂交锋或安静的相处，都可以放慢展开。让玩家有足够的材料看出前后差别，不替他们解释谜底。桌边问答不用铺场。先完成结算并读回执，再单独调用，只可搭配hint。不要写提纲或转交任务。
【正文】调用成功后，下一次回复先用<scene>和</scene>包住正文，再正常调用工具。正文会实时公开，不能撤回。用第三人称分段展开。开场从眼前的人与事写起。玩家已声明的动作优先，可顺着场面和检定结果补写调查员的举动与反应，写清现场如何随之变化、旁人如何回应。让人看见成功的巧处、失败的阻碍或大失败带来的意外。别把失手写成主动改了主意，不替玩家编内心或回答。段落间空一行。安静的场面可以安静地结束，不补预兆，不擅自推进时间。停在下一个真实选择前。
【NPC台词】由你按[NPC]扮演，标明说话人，让对白接住调查员的举动。留给ask_players接话的末句不在正文里先说。
【与narrate对齐】不重复列出同一批事件，重叠的事实必须一致，不得改写已确认的成败、数值与因果。
【失败与数字】失败写出没有达成的具体样子。公开结算自动跟在正文后，不夹检定括注、骰点、成功等级或损失公式。信件日期、距离等场内数字照实写。首次出现的人名要同时写明他是谁、此刻在做什么。
【配图】可选，遇到能让人看清现场或记住这一刻的画面，主动填写illustrations，不等玩家索图。开场和初到重要地点可用远景，关键发现、交锋或关系转折可用近景，安静相处也值得画。普通问答、重复视角无需重画。只用回执分配的地址，未获分配就照常讲，不编地址。
每项用中文完整描绘一个不同的瞬间，交代景别、视角、人物位置与动作、环境、光线。按已查到的外貌、当前穿戴和已有场景保持连续，不写“同上”，不画文字、气泡或拼版。画面、图注、正文同受[UNKNOWN]约束：只写此刻能感知的现象，未知实体只画局部或痕迹。不泄露未赚取的解释、密讯、私人日记、短笺、暗骰和未来事件。
配图示例：{"nsfw":false,"illustrations":[{"prompt":"河岸远景，隔河平视，清晨薄雾里木渡船靠着石阶，戴竹笠的船夫在船头收缆，侧光映亮湿漉漉的跳板。","aspect":"landscape","nsfw":false}]}`,
		Parameters: jsonSchemaObject(`{
			"type":"object",
			"properties":{
				"nsfw":{"type":"boolean","description":"本段正文是否含成人内容，仅在房间已开启时有效"},
				"illustrations":{"type":"array","description":"主动选取本段要公开的画面，按出现顺序请求配图，无新画面时省略","items":{
					"type":"object","properties":{
						"prompt":{"type":"string","description":"用中文描绘这一刻全桌能看见的一格画面"},
						"aspect":{"type":"string","enum":["landscape","portrait","square"]},
						"nsfw":{"type":"boolean","description":"该画面是否含成人内容，逐张如实标记"}
					},"required":["prompt","nsfw"]
				}}
			},"required":["nsfw"]
		}`),
	}}
}

type beginSceneAction struct{}

func (beginSceneAction) Execute(call ToolCall, actx ActionContext) []ToolResult {
	roomNSFW := actx.GCtx.Session.EnableNSFW
	scene := &Output{Kind: OutputScene, NSFW: roomNSFW && call.NSFW}
	var addresses strings.Builder
	for i, req := range call.Illustrations {
		if req.NSFW && !roomNSFW {
			continue
		}
		req.Prompt = strings.TrimSpace(req.Prompt)
		painter, ok := pickPainterHandle(actx.Handles, req.NSFW)
		if _, canPaint := painter.provider.(llm.ImageGenerator); !ok || !canPaint || req.Prompt == "" {
			continue
		}
		req.Aspect = normalizeImageAspect(req.Aspect)
		scene.Illustrations = append(scene.Illustrations, req)
		fmt.Fprintf(&addresses, " 原请求第%d张：%s。", i+1, IllustrationPlaceholder(len(scene.Illustrations)))
	}
	actx.GCtx.pendingScene = scene
	result := "仅下一次回复：以 <scene> 开头，直接写全桌可见的中文正文，以 </scene> 结束。用第三人称分段写足过程。玩家已声明的动作优先，可按场面和检定结果补写动作与反应，停在下一次选择前。里面不写其他标签、指令、推理、秘密或工具。随后直接调用正常工具，需要玩家回应就用 ask_players，不复述正文。"
	if !scene.NSFW {
		result += "本段保持全年龄。"
	}
	if len(scene.Illustrations) == 0 {
		result += "本段不插图。"
	} else {
		result += "配图只用以下地址，各一次，紧跟相应段落单独写 ![一句公开图注](地址)，不要引用外部图片。"
		result += addresses.String()
	}
	return []ToolResult{{Action: ToolBeginScene, Result: result}}
}

const sceneOpen, sceneClose = "<scene>", "</scene>"

// NOTE: 只有开场回执之后、正文标签以内的文本可流出。遇到任何下一标签立刻停止，不能等它收齐才拦截。
type sceneStream struct {
	header        string
	open, stopped bool
	emit          func(string)
}

func (s *sceneStream) feed(delta string) {
	if s.stopped || s.emit == nil {
		return
	}
	if !s.open {
		s.header = strings.TrimLeft(s.header+delta, " \n\r\t")
		if len(s.header) < len(sceneOpen) {
			return
		}
		var ok bool
		delta, ok = strings.CutPrefix(s.header, sceneOpen)
		if !ok {
			s.stopped = true
			return
		}
		s.open = true
	}
	text, _, stop := strings.Cut(delta, "<")
	s.stopped = stop
	if text != "" {
		s.emit(text)
	}
}

func sceneBody(content string) string {
	body, ok := strings.CutPrefix(strings.TrimLeft(content, " \n\r\t"), sceneOpen)
	if !ok {
		return ""
	}
	body, _, closed := strings.Cut(body, sceneClose)
	if !closed || strings.Contains(body, "<") {
		return ""
	}
	return strings.TrimSpace(body)
}

func (f *floorRun) callRound(round int, provider llm.Provider, key string, msgs []llm.ChatMessage, tools []llm.ToolDefinition) (llm.ToolChatResult, string, error) {
	scene := f.gctx.pendingScene
	if scene == nil {
		result, err := provider.ChatWithTools(f.ctx, key, msgs, tools)
		return result, "", err
	}
	f.gctx.pendingScene = nil
	f.progress(progressWriting)
	result, err := f.readScene(provider, key, msgs, tools)
	if err != nil {
		return llm.ToolChatResult{}, "", err
	}
	slots := make([]string, len(scene.Illustrations))
	for i := range slots {
		slots[i] = IllustrationPlaceholder(i + 1)
	}
	scene.Text = normalizeIllustrationRefs(result.Content, slots)
	result.Content = sceneOpen + scene.Text + sceneClose
	// NOTE: 上轮已批准的正文独立于本轮工具批次。先落库再处理点名、结算或拒绝，避免重复发布。
	if publish := f.gctx.Publish; publish != nil {
		if err := publish(RoundOutputs{Floor: f.floor, Round: round, Items: []Output{*scene}, Snapshot: snapshotGameContext(*f.gctx)}); err != nil {
			return llm.ToolChatResult{}, "", fmt.Errorf("publish scene: %w", err)
		}
	}
	f.scenePublished = true
	f.published++
	f.idleRounds = 0
	f.guard.markMessagesProduced()
	return result, "正文已发给玩家。请继续使用工具主持，不要重讲。轮到玩家时用 ask_players。", nil
}

func (f *floorRun) readScene(provider llm.Provider, key string, msgs []llm.ChatMessage, tools []llm.ToolDefinition) (llm.ToolChatResult, error) {
	var result llm.ToolChatResult
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if err := f.ctx.Err(); err != nil {
			return llm.ToolChatResult{}, err
		}
		if attempt > 0 && f.gctx.SceneReset != nil {
			f.gctx.SceneReset()
		}
		if stream, ok := provider.(llm.ToolStreamer); ok {
			gate := sceneStream{emit: f.gctx.SceneToken}
			result, err = stream.ChatStreamTools(f.ctx, key, msgs, tools, gate.feed)
		} else {
			result, err = provider.ChatWithTools(f.ctx, key, msgs, tools)
		}
		if err != nil {
			if llm.IsUnexpectedEOF(err) {
				continue
			}
			return llm.ToolChatResult{}, err
		}
		if err := f.ctx.Err(); err != nil {
			return llm.ToolChatResult{}, err
		}
		result.Content = sceneBody(result.Content)
		if strings.TrimSpace(sceneImagePattern.ReplaceAllString(result.Content, "")) != "" {
			return result, nil
		}
		err = errors.New("Director 未返回完整的公开正文")
	}
	return llm.ToolChatResult{}, err
}
