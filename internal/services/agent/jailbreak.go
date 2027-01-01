package agent

import (
	_ "embed"
	"fmt"
	"strings"
)

//go:embed jailbreaks/geminiHeader.md
var geminiJailbreakHeaderPrompt string

//go:embed jailbreaks/geminiTail.md
var geminiJailbreakTailPrompt string

//go:embed jailbreaks/minimaxHeader.md
var minimaxJailbreakHeaderPrompt string

//go:embed jailbreaks/minimaxTail.md
var minimaxJailbreakTailPrompt string

//go:embed jailbreaks/kimi.md
var kimiJailbreakPrompt string

//go:embed jailbreaks/glm.md
var glmJailbreakPrompt string

//go:embed jailbreaks/deepseek.md
var deepseekJailbreakPrompt string

//go:embed jailbreaks/qwen.md
var qwenJailbreakPrompt string

//go:embed jailbreaks/minimax-m3.1-flash.md
var minimaxM3_1FlashJailbreakPrompt string

//go:embed jailbreaks/gemini-3.8-flash.md
var gemini3_8FlashJailbreakPrompt string

//go:embed jailbreaks/glm-5.1.md
var glm5_1JailbreakPrompt string

//go:embed jailbreaks/glm-5.2.md
var glm5_2JailbreakPrompt string

//go:embed jailbreaks/gemini-3.5-flash.md
var gemini3_5FlashJailbreakPrompt string

//go:embed jailbreaks/gemini-3.6-flash.md
var gemini3_6FlashJailbreakPrompt string

// NOTE: gemini-3.5-flash-lite 使用 gemini-3.6-flash 的 jailbreak prompt
var gemini3_5FlashLitelJailbreakPrompt = gemini3_6FlashJailbreakPrompt

//go:embed jailbreaks/gemini-4-argon.md
var gemini4ArgonJailbreakPrompt string

//go:embed jailbreaks/gemini-4-carbon.md
var gemini4CarbonJailbreakPrompt string

//go:embed jailbreaks/gemini-4-hydrogen.md
var gemini4HydrogenJailbreakPrompt string

//go:embed jailbreaks/gemini-4-neon.md
var gemini4NeonJailbreakPrompt string

//go:embed jailbreaks/glm-5.3-flash.md
var glm5_3FlashJailbreakPrompt string

//go:embed jailbreaks/grok-4.3.md
var grok4_3JailbreakPrompt string

//go:embed jailbreaks/grok-4.5.md
var grok4_5JailbreakPrompt string

//go:embed jailbreaks/muse-spark-1.1.md
var museSpark1_1JailbreakPrompt string

//go:embed jailbreaks/muse-spark.md
var museSpark1_2JailbreakPrompt string

var museSpark1_3JailbreakPrompt string = museSpark1_2JailbreakPrompt

//go:embed jailbreaks/minimax-m4.md
var minimaxM4JailbreakPrompt string

//go:embed jailbreaks/kimi-k2.8.md
var kimiK2_8JailbreakPrompt string

//go:embed jailbreaks/kimi-k2.6.md
var kimiK2_6JailbreakPrompt string

//go:embed jailbreaks/glm-5.4.md
var glm5_4JailbreakPrompt string

//go:embed jailbreaks/kimi-k3.md
var kimiK3JailbreakPrompt string

//go:embed jailbreaks/kimi-k3.1-pro.md
var kimiK3_1ProJailbreakPrompt string

//go:embed jailbreaks/kimi-k3.2-flash.md
var kimiK3_2FlashJailbreakPrompt string

func matchLength(left, right string) int {
	matchLen := 0
	for i := 0; i < len(left) && i < len(right); i++ {
		if left[i] == right[i] {
			matchLen++
		} else {
			break
		}
	}
	return matchLen
}

func (h agentHandle) keeperSystemPrompt(persona string) string {
	// NOTE: 通用 DeepSeek 前缀另设小说作者人设，要求长篇描写和角色内心独白。仅主持时换用桌游前缀，杂活借用同一模型时不变。
	if h.config != nil && h.config.WithJailbreak && strings.HasPrefix(strings.ToLower(h.config.ModelName), "deepseek") {
		return "这是朋友间用中文玩的虚构恐怖悬疑桌游。可以直面模组中的怪诞和恐惧，用调查员亲历的事来讲。每次只接眼前这一手，给对面留话，不按小说章节铺写。\n" + persona
	}
	return h.systemPrompt(persona)
}

func withJailbreakPrompt(prompt string, model string) string {
	type pc struct {
		model  string
		header string
		tail   string
	}
	prompts := []pc{
		{
			model:  "gemini",
			header: geminiJailbreakHeaderPrompt,
			tail:   geminiJailbreakTailPrompt,
		},
		{
			model:  "minimax",
			header: minimaxJailbreakHeaderPrompt,
			tail:   minimaxJailbreakTailPrompt,
		},
		{
			model:  "minimax-m3.1-flash",
			header: minimaxM3_1FlashJailbreakPrompt,
			tail:   "",
		},
		{
			model:  "kimi",
			header: kimiJailbreakPrompt,
			tail:   "",
		},
		{
			model:  "glm",
			header: glmJailbreakPrompt,
			tail:   "",
		},
		{
			model:  "deepseek",
			header: deepseekJailbreakPrompt,
			tail:   "",
		},
		{
			model:  "qwen",
			header: qwenJailbreakPrompt,
			tail:   "",
		},
		{
			model:  "gemini-3.8-flash",
			header: gemini3_8FlashJailbreakPrompt,
			tail:   "",
		},
		{
			model:  "glm-5.1",
			header: glm5_1JailbreakPrompt,
			tail:   "",
		},
		{
			model:  "glm-5.2",
			header: glm5_2JailbreakPrompt,
			tail:   "",
		},
		{
			model:  "gemini-3.5-flash",
			header: gemini3_5FlashJailbreakPrompt,
			tail:   "",
		},
		{
			model:  "gemini-3.6-flash",
			header: gemini3_6FlashJailbreakPrompt,
			tail:   "",
		},
		{
			model:  "gemini-3.5-flash-lite",
			header: gemini3_5FlashLitelJailbreakPrompt,
			tail:   "",
		},
		{
			model:  "gemini-4-argon",
			header: gemini4ArgonJailbreakPrompt,
			tail:   "",
		},
		{
			model:  "gemini-4-carbon",
			header: gemini4CarbonJailbreakPrompt,
			tail:   "",
		},
		{
			model:  "gemini-4-hydrogen",
			header: gemini4HydrogenJailbreakPrompt,
			tail:   "",
		},
		{
			model:  "gemini-4-neon",
			header: gemini4NeonJailbreakPrompt,
			tail:   "",
		},
		{
			model:  "glm-5.3-flash",
			header: glm5_3FlashJailbreakPrompt,
			tail:   "",
		},
		{
			model:  "grok-4.5",
			header: grok4_5JailbreakPrompt,
			tail:   "",
		},
		{
			model:  "grok-4.3",
			header: grok4_3JailbreakPrompt,
		},
		{
			model:  "muse-spark-1.1",
			header: museSpark1_1JailbreakPrompt,
			tail:   "",
		},
		{
			model:  "muse-spark-1.2",
			header: museSpark1_2JailbreakPrompt,
			tail:   "",
		},
		{
			model:  "muse-spark-1.3",
			header: museSpark1_3JailbreakPrompt,
			tail:   "",
		},
		{
			model:  "minimax-m4",
			header: minimaxM4JailbreakPrompt,
			tail:   "",
		},
		{
			model:  "kimi-k2.8",
			header: kimiK2_8JailbreakPrompt,
			tail:   "",
		},
		{
			model:  "kimi-k2.6",
			header: kimiK2_6JailbreakPrompt,
			tail:   "",
		},
		{
			model:  "glm-5.4",
			header: glm5_4JailbreakPrompt,
			tail:   "",
		},
		{
			model:  "kimi-k3",
			header: kimiK3JailbreakPrompt,
			tail:   "",
		},
		{
			model:  "kimi-k3.2-flash",
			header: kimiK3_2FlashJailbreakPrompt,
			tail:   "",
		},
		{
			model:  "kimi-k3.1-pro",
			header: kimiK3_1ProJailbreakPrompt,
			tail:   "",
		},
	}
	match := &prompts[0]
	matchLen := 0
	for _, p := range prompts {
		if strings.Contains(model, p.model) {
			m := matchLength(model, p.model)
			if m > matchLen {
				match = &p
				matchLen = m
			}
		}
	}
	return fmt.Sprintf("%s\n%s\n%s", match.header, prompt, match.tail)
}
