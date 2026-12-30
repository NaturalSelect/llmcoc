// NOTE: portrait.go 负责调查员立绘：Chore（未启用时回落普通 Director）先把外貌和当前穿戴写成画面描述，再由 Painter 出竖版全身图。
// 立绘不属于任何房间，固定按全年龄渲染，只使用 chore（或回落的 director）和 painter_hq，不回落 painter，也不路由到 NSFW 角色。
package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
)

// NOTE: 立绘没有会话，用固定占位当 prompt cache 前缀。
const portraitCacheSession = "nosession"

const portraitPromptHead = `调查员角色立绘：竖幅，单人全身，平视，面向观者或微微侧身，肩颈放松，自然站立。人物居中，从头顶到双脚完整入画，手持物不裁切，四周只留少许余白。
柔和的侧光照亮脸庞，在发梢和肩线留一圈薄薄的亮边。素色背景带轻盈的明暗渐变，衬出人物轮廓，脚下投影柔淡。
`

const portraitSysPrompt = animeStylePrompt + `
- 以脸和眼神为视觉中心，用眉眼和嘴角表现自然神态。服装细节清晰但不抢过面部，手持物不遮挡五官。
- 严格保留描述中的脸型、发型发色、体型和服装层次。配饰和手持物的颜色、位置与穿戴方式逐件对应，不增减道具。
- 全身立绘只画一个视角，不画场景、设定图拼版、边框、气泡、文字、签名或水印。
{{NSFW_IMAGE_POLICY}}
`

// GeneratePortrait 为人物卡生成立绘，返回图片 data URL。
// 三个角色句柄先全部加载完再调用 LLM，Painter 不可用时不会白白消耗 Chore 的调用。
func GeneratePortrait(ctx context.Context, card *models.CharacterCard) (string, error) {
	if card == nil {
		return "", fmt.Errorf("character card is nil")
	}
	chore, err := loadChoreAgent()
	if err != nil {
		return "", err
	}
	painter, err := loadSingleAgent(models.AgentRolePainterHQ)
	if err != nil {
		return "", err
	}
	var translator agentHandle
	if painter.config != nil && painter.config.DiffusionMode {
		translator, err = loadSingleAgent(models.AgentRoleDiffusionTranslator)
		if err != nil {
			return "", fmt.Errorf("扩散模型模式需要启用 %s agent 翻译提示词: %w", models.AgentRoleDiffusionTranslator, err)
		}
	}
	return generatePortraitWith(ctx, chore, painter, translator, card)
}

func generatePortraitWith(ctx context.Context, chore, painter, translator agentHandle, card *models.CharacterCard) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := painter.provider.(llm.ImageGenerator); !ok {
		return "", fmt.Errorf("当前 %s provider 不支持图片生成", models.AgentRolePainterHQ)
	}
	desc, err := writeImagePromptCharacterVisualDescription(ctx, chore, "", portraitCacheSession, []models.CharacterCard{*card}, false)
	if err != nil {
		return "", fmt.Errorf("生成立绘描述失败: %w", err)
	}
	desc = strings.TrimSpace(desc)
	if desc == "" {
		return "", fmt.Errorf("生成立绘描述失败: 描述为空")
	}
	return paintImage(ctx, painter, translator, portraitCacheSession, portraitPromptHead+desc, portraitSysPrompt, llm.ImageAspectPortrait, false)
}
