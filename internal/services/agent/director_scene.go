package agent

import (
	"errors"
	"fmt"
	"strings"

	"github.com/llmcoc/server/internal/services/llm"
)

func beginSceneTool() scripterTool {
	return scripterTool{def: llm.ToolDefinition{
		Name:        string(ToolBeginScene),
		Description: kpScenePrompt,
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
	result := "仅下一次回复：先写 <scene>全桌可见的中文正文</scene>，再调工具。正文不含其他标签、指令、推理或秘密。像当面讲给玩家听，日常一百来字就好，重要场面可以慢慢演。按玩家的声明演，条件落空就演他给的备选做法。若只是提议，就让对方接话，别替玩家动手。只声明等到某时，最晚演到那一刻。只写调查员能察觉的事，NPC 没说出口的话不写，斜体也一样。别把周围再介绍一遍。到玩家能接话就停，同一回复里调用 ask_players，不要接着开下一幕。非战斗、非追逐且无须补充时，只点名，question 填空串，不用 relay。"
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
		if len(f.images.pending) > 0 {
			result, err := f.callWithStoryImages(provider, key, msgs, tools)
			return result, "", err
		}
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
	f.gctx.sceneInBeat = true
	f.gctx.sceneHandoff = true
	f.published++
	f.idleRounds = 0
	f.guard.markMessagesProduced()
	return result, "正文已发给玩家，不要重讲或另开一幕。若无待结算事项，直接用 ask_players 交棒；已达结局则用 end_game。非战斗、非追逐且现在就交棒时，可单独点名，question 填空串，不用 relay。", nil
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
