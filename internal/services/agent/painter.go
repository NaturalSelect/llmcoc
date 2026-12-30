package agent

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
)

// pickPainterHandle 选择本次配图使用的 Painter:nsfw 请求只路由到 painter_nsfw,
// 它未配置或未启用时返回 false,不回落默认 Painter,避免成人向画面被送进受限的图片模型。
func pickPainterHandle(handles map[models.AgentRole]agentHandle, nsfw bool) (agentHandle, bool) {
	h, ok := handles[painterRoleFor(nsfw)]
	return h, ok && h.isEnabled()
}

func painterRoleFor(nsfw bool) models.AgentRole {
	if nsfw {
		return models.AgentRolePainterNSFW
	}
	return models.AgentRolePainter
}

// normalizeImageAspect 校验/归一化 LLM 传入的 aspect 参数;非法或未识别值一律
// 回落方图,因为这是 LLM 不可信输入进入系统的边界,不能把乱填值透传给 Provider。
func normalizeImageAspect(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(llm.ImageAspectLandscape):
		return string(llm.ImageAspectLandscape)
	case string(llm.ImageAspectPortrait):
		return string(llm.ImageAspectPortrait)
	default:
		return string(llm.ImageAspectSquare)
	}
}

const animeStylePrompt = `画风：精致的日系全彩动漫插画，保留二维手绘质感，不做照片写实或三维渲染。线条纤细干净，线色随物体本色变化，受光处轻细，轮廓交叠处略深。
光色：色彩鲜明通透。用形状清晰的色块分出明暗，在色块内以柔和渐变表现体积，暗面带少量环境反光。用褶皱和接缝表现布料厚薄，用细小锐利的高光表现亮面金属。
人物入镜时保留原有年龄感与面部特征，肤色自然，面颊透出细微暖色。发束层次分明，发梢轻细，亮带顺着发丝弧度断续展开。眼睛清晰可见时，虹膜有深浅层次和映出光源的小高光，眼睑与嘴角传达细微表情。`

const imageSysPrompt = animeStylePrompt + `
- 画面：一个瞬间、一个视角，画满整幅。不要拼版、分屏或边框，不要对话气泡、旁白框、拟声词、可读文字、签名或水印。
- 构图：遵循指定的景别、视角和站位。近景用浅景深，焦点清晰，远处的光斑和色块柔和虚化。远景用色彩与明暗的层次拉开距离，交代空间的地标和关键细节保持清楚。
- 氛围：光线服从现场的时间、天气和光源。夜景保留暗调，借微弱反光勾出可见的轮廓，不把阴暗场景照成白昼。
- 一致性：严格保留描述中的人物数量、长相、衣着配色、随身物件和场景布局。每个人的表情、动作和物件都对应本人。只画镜头所见，不补画外的人物、怪物或线索。
{{NSFW_IMAGE_POLICY}}
`

// NOTE: 根据排队请求生成图片data URL;handler负责把结果持久化到助手消息。
func RunPainter(ctx context.Context, gctx GameContext, request ImagePromptRequest) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	prompt := strings.TrimSpace(request.Prompt)
	if prompt == "" {
		return "", fmt.Errorf("image prompt is empty")
	}
	start := time.Now()
	handles, err := getCachedAgents(gctx.Session.ID)
	if err != nil {
		debugf("Painter", "session=%d load agents error elapsed=%.0fms err=%v", gctx.Session.ID, float64(time.Since(start).Microseconds())/1000, err)
		return "", err
	}
	handle, ok := pickPainterHandle(handles, request.NSFW)
	if !ok {
		debugf("Painter", "session=%d unavailable: painter disabled nsfw=%v elapsed=%.0fms", gctx.Session.ID, request.NSFW, float64(time.Since(start).Microseconds())/1000)
		return "", fmt.Errorf("%s agent 未配置或未启用", painterRoleFor(request.NSFW))
	}
	aspect := normalizeImageAspect(request.Aspect)
	// NOTE: request.NSFW 由调用方按房间开关过滤,这里只按请求渲染分级,不能再并房间开关,否则房间开启时普通配图也会被画成 NSFW。
	debugf("Painter", "session=%d start prompt_len=%d aspect=%s nsfw=%v prompt=%q", gctx.Session.ID, len([]rune(prompt)), aspect, request.NSFW, prompt)
	ctx = context.WithValue(ctx, "session", fmt.Sprint(gctx.Session.ID))
	dataURL, err := paintImage(ctx, handle, handles[models.AgentRoleDiffusionTranslator],
		fmt.Sprintf("%v", gctx.Session.ID), prompt, imageSysPrompt, llm.ImageAspect(aspect), request.NSFW)
	if err != nil {
		debugf("Painter", "session=%d error elapsed=%.0fms err=%v", gctx.Session.ID, float64(time.Since(start).Microseconds())/1000, err)
		return "", err
	}
	debugf("Painter", "session=%d success elapsed=%.0fms data_url_len=%d", gctx.Session.ID, float64(time.Since(start).Microseconds())/1000, len(dataURL))
	return dataURL, nil
}

// paintImage 用给定的 Painter(扩散模式下再加 translator)出图并返回 data URL。
// sysPrompt 是非扩散模式下追加在画面描述后的画风要求,扩散模式下由 translator 的提示词负责画风。
func paintImage(ctx context.Context, painter, translator agentHandle, cacheSession, prompt, sysPrompt string, aspect llm.ImageAspect, nsfw bool) (string, error) {
	generator, ok := painter.provider.(llm.ImageGenerator)
	if !ok {
		role := painterRoleFor(nsfw)
		if painter.config != nil {
			role = painter.config.Role
		}
		return "", fmt.Errorf("当前 %s provider 不支持图片生成", role)
	}
	opts := llm.ImageOptions{Aspect: aspect}
	if painter.config != nil && painter.config.DiffusionMode {
		if !translator.isEnabled() {
			return "", fmt.Errorf("扩散模型模式需要启用 %s agent 翻译提示词", models.AgentRoleDiffusionTranslator)
		}
		tagPrompt, err := translateToDiffusionPrompt(ctx, translator, cacheSession, prompt, nsfw)
		if err != nil {
			return "", err
		}
		prompt = tagPrompt
		opts.Diffusion = true
		opts.NegativePrompt = diffusionNegativePromptFor(nsfw)
		debugf("Painter", "session=%s diffusion prompt=%q negative=%q", cacheSession, prompt, opts.NegativePrompt)
	} else {
		prompt = fmt.Sprintf("%v\n%v", prompt, renderNSFW(sysPrompt, nsfw))
	}
	base64Data, mimeType, err := generator.GenerateImage(ctx, prompt, opts)
	if err != nil {
		return "", err
	}
	dataURL, ok := buildImageDataURL(base64Data, mimeType)
	if !ok {
		return "", fmt.Errorf("empty image data")
	}
	return dataURL, nil
}

const imagePromptCharacterVisualSystemPrompt = `请为立绘整理角色外貌素材。

只输出中文外貌描写，把角色卡里能看到的外貌细节写全，不要遗漏，一段话或几条要点即可。
只能使用提供的角色卡数据，不要编造服饰、装备、秘密、伤势、能力、性格、物品属性、神话名称、规则、背景设定、头衔、隐藏铭文或括号里的元数据。
先写体型轮廓和最容易认出此人的脸部特征、发型发色，再按从头到脚的顺序写穿戴和手持物。把已知的颜色、材质、左右位置和穿戴方式紧跟对应物件写，缺失的细节留空。装备栏以外的物品一律不提。

只输出纯外貌描写，不要附带其他属性。
{{NSFW_APPEARANCE_POLICY}}
`

func writeImagePromptCharacterVisualDescription(ctx context.Context, h agentHandle, scenePrompt string, sessionID string, cards []models.CharacterCard, nsfw bool) (string, error) {
	if !h.isEnabled() {
		return "", fmt.Errorf("chore agent unavailable")
	}
	msgs := []llm.ChatMessage{
		{Role: "system", Content: h.systemPrompt(renderNSFW(imagePromptCharacterVisualSystemPrompt, nsfw))},
		{Role: "user", Content: buildImagePromptCharacterVisualUserPrompt(scenePrompt, cards)},
	}
	resp, err := h.provider.Chat(ctx, sessionID+":painter", msgs)
	if err != nil {
		return "", err
	}
	resp = strings.TrimSpace(resp)
	if resp == "" {
		return "", fmt.Errorf("empty character visual description")
	}
	debugf("writeImagePromptCharacterVisualDescription", "session=%d got character visual description %v", ctx.Value("session_id"), resp)
	return resp, nil
}

func buildImagePromptCharacterVisualUserPrompt(scenePrompt string, cards []models.CharacterCard) string {
	var sb strings.Builder
	sb.WriteString("任务：把下列玩家角色卡数据整理成完整的中文外貌描写，供配图使用，角色卡里可见的外貌细节不要遗漏。这段文字会被直接写进后续的绘图提示词。外貌以 Appearance 为主要来源；装备栏是角色当前穿戴或手持的物品，可以写进外貌描写。省略物品属性、神话/背景设定名称、规则、头衔、隐藏铭文、括号里的元数据，以及一切不明确可见、穿戴或手持的内容。\n\n")
	if scene := compactPromptText(scenePrompt); scene != "" {
		sb.WriteString("画面描述（仅用于挑选相关的外貌特征）：")
		sb.WriteString(scene)
		sb.WriteString("\n\n")
	}
	for i, card := range cards {
		if i > 0 {
			sb.WriteString("\n")
		}
		sb.WriteString("角色卡：\n")
		sb.WriteString("姓名：")
		sb.WriteString(compactPromptText(card.Name))
		sb.WriteString("\n外貌：")
		appearance := compactPromptText(card.Appearance)
		if appearance == "" {
			appearance = "（未提供）"
		}
		sb.WriteString(appearance)
		sb.WriteString("\n装备栏：\n")
		wroteItem := false
		for _, it := range models.EquippedItems(card.Inventory.Data) {
			item := compactPromptText(it.Label())
			if item == "" {
				continue
			}
			wroteItem = true
			sb.WriteString("- ")
			sb.WriteString(item)
			sb.WriteString("\n")
		}
		if !wroteItem {
			sb.WriteString("- （无）\n")
		}
	}
	return sb.String()
}

func compactPromptText(text string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(text)), " ")
}

func buildImageDataURL(base64Data string, mimeType string) (string, bool) {
	base64Data = strings.Join(strings.Fields(base64Data), "")
	if base64Data == "" {
		return "", false
	}
	mimeType = strings.TrimSpace(mimeType)
	if !strings.HasPrefix(mimeType, "image/") {
		mimeType = "image/png"
	}
	return "data:" + mimeType + ";base64," + base64Data, true
}
