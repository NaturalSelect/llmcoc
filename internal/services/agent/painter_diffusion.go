package agent

import (
	"context"
	"errors"

	"github.com/llmcoc/server/internal/services/llm"
)

const diffusionPromptSystemPrompt = `你是扩散画图模型(NovelAI 风格，基于 Danbooru 标签训练)的提示词翻译。
把用户给出的场景或角色立绘翻译成英文标签式提示词。用户描述决定画什么，以下画风只决定怎么画，不要把画风说明中的人物或材质添进画面。
只输出一行用英文逗号分隔的标签，不要输出任何其他内容：不要 JSON，不要标题，不要解释，不要代码块。

` + animeStylePrompt + `

规则：
- 使用 Danbooru 风格的英文标签，单词之间用空格而不是下划线(例如写 "long hair"，不写 "long_hair")。
- 按人数、主体与动作、镜头构图、环境、光色、画风的顺序写。画面描述里的视觉细节一个都不要丢，标签数量不限，不要为了凑数添人、道具或剧情。
- 人数按实际画面写(如 1girl、1boy、2girls)。空镜写 "no humans"，以景物为主体。多人时把同一人的外貌、服饰、表情、视线、姿势和手持物放在一起，把颜色和对应物件写进同一标签，如 "blue coat, red scarf"。
- 按描述选择相符的景别和角度，如特写用 "close-up"，仰视用 "from below"。单人全身立绘保留 "solo, full body, standing, simple background"，不添加场景或特写。
- 环境写清地点、前后景物件、时间和天气。光色拆成光源、方向、明暗效果和主色调，如“夕阳从身后勾亮轮廓”写成 "sunset, backlighting, rim light"。
- 画风用 "anime coloring, clean lineart, soft shading" 表现全彩动漫上色、干净线条和柔和阴影。发丝和眼睛可见时分别用 "shiny hair" 表现发丝光泽、"detailed eyes, eye reflection" 表现虹膜层次和眼中高光。
- 近景用 "depth of field, blurry background" 表现浅景深，交代环境的远景保持清晰。柔和侧光用 "soft lighting, sidelighting"，不要改变原有时间、天气和明暗。
- 只画一个视角，不添加拼版、"speech bubble"、"text"、"sound effects"、"english text" 这类标签。
- 保持人物一致性：按描述写出发色、发型、瞳色和服饰，对相同特征使用固定的标签措辞。
- 不要添加 masterpiece、best quality 这类质量标签，图片服务已经自动添加。
- 不要使用权重语法、括号或完整句子。神话实体和规则术语不要直接写名字，改为描述画面上能看到的样子。
- 不要重复标签，也不要把互相矛盾的标签放在一起。
- 除表示空镜的 "no humans" 外，不要输出 "no xxx" 之类的否定写法，负面标签由系统添加。
{{NSFW_IMAGE_POLICY}}
`

// NOTE: 扩散模型的负面提示词固定不变，不让 LLM 生成：通用的画质/水印类负面标签不随画面变化。
const diffusionBaseNegativePrompt = "lowres, bad anatomy, bad hands, extra digits, fewer digits, cropped, jpeg artifacts, signature, watermark, username, text, blurry subject, speech bubble, english text, panel border, multiple views, split screen, collage, monochrome, screentone, crosshatching, thick outlines, realistic, photorealistic, 3d"

// NOTE: 非 NSFW 的配图强制追加到负面提示词，扩散模型对自然语言分级约束不敏感，必须落到标签层面。
const allAgesNegativeTags = "nsfw, nude, sexually suggestive"

// diffusionNegativePromptFor 返回本次出图使用的负面提示词；非 NSFW 的配图在固定负面标签前追加分级标签。
func diffusionNegativePromptFor(nsfw bool) string {
	if nsfw {
		return diffusionBaseNegativePrompt
	}
	return allAgesNegativeTags + ", " + diffusionBaseNegativePrompt
}

// translateToDiffusionPrompt 用 diffusion_translator 把 Director 的自然语言画面描述翻译成扩散模型的标签式正面提示词；nsfw 按本次配图请求渲染分级政策。
func translateToDiffusionPrompt(ctx context.Context, translator agentHandle, sessionID string, scenePrompt string, nsfw bool) (string, error) {
	msgs := []llm.ChatMessage{
		{Role: "system", Content: translator.systemPrompt(renderNSFW(diffusionPromptSystemPrompt, nsfw))},
		{Role: "user", Content: scenePrompt},
	}
	resp, err := translator.provider.Chat(ctx, translator.cacheKey(sessionID), msgs)
	if err != nil {
		return "", err
	}
	prompt := compactPromptText(resp)
	if prompt == "" {
		return "", errors.New("diffusion prompt is empty")
	}
	return prompt, nil
}
