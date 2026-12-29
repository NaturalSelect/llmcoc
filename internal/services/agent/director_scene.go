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
		Description: `由你亲自讲一段全桌可见的正文。重要发现、已读到的长信、异常逐步显形、关系转折、复杂交锋或安静的相处，都可以放慢展开。让玩家有足够的材料看出前后差别，不替他们解释谜底。普通问答不用特意铺场。先完成结算并读回执，再单独调用，只可搭配hint。不要写提纲或转交任务。
【正文】调用成功后，下一次回复先用<scene>和</scene>包住正文，再正常调用工具。正文会实时公开，不能撤回。用第三人称，从玩家话语引起的反应写起，不复演玩家原话，不替玩家补表情、动作、内心或回答。按当前时间、位置与视角写具体的声音、光线和动作，段落间空一行。安静的场面可以安静地结束，不补预兆，不擅自推进时间。停在下一个真实选择前。
【NPC台词】由你按[NPC]扮演，标明说话人，短对白可以只用ask_players。留给ask_players接话的末句不在正文里先说。
【与narrate对齐】不重复列出同一批事件，重叠的事实必须一致，不得改写已确认的成败、数值与因果。
【失败与数字】失败写出没有达成的具体样子，数字沿用工具结果。首次出现的人名要同时写明他是谁、此刻在做什么。
【配图】可选，仅为值得看清的新画面配图。每项用中文完整描绘一个不同的瞬间，交代景别、视角、人物位置与动作、环境、光线。按已查到的外貌、当前穿戴和已有场景保持连续，不写“同上”，不画文字、气泡或拼版。画面、图注、正文同受[UNKNOWN]约束：只写此刻能感知的现象，未知实体只画局部或痕迹。不泄露未赚取的解释、密讯、私人日记、短笺、暗骰和未来事件。`,
		Parameters: jsonSchemaObject(`{
			"type":"object",
			"properties":{
				"nsfw":{"type":"boolean","description":"本段正文是否含成人内容，仅在房间已开启时有效"},
				"illustrations":{"type":"array","description":"按正文出现顺序排列，不配图就省略","items":{
					"type":"object","properties":{
						"prompt":{"type":"string","description":"仅描绘已公开的一格画面"},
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
	result := "仅下一次回复：以 <scene> 开头，直接写全桌可见的中文正文，以 </scene> 结束。里面不写其他标签、指令、推理、秘密或工具。随后直接调用正常工具，需要玩家回应就用 ask_players，不复述正文。"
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
