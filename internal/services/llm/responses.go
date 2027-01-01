package llm

import (
	"context"
	"fmt"
	"os"
	"sync"

	"charm.land/fantasy"
	fantasyopenai "charm.land/fantasy/providers/openai"
)

// ResponsesSettings 是单个 Agent 的 Responses 配置；其他协议不使用这些设置。
type ResponsesSettings struct {
	ProviderID         uint
	Fast, Continuation bool
}

// WithResponsesSettings 返回使用指定设置的基础 Provider，不创建或共享续接连接。
func WithResponsesSettings(base Provider, settings ResponsesSettings) Provider {
	p := openAIResponsesProvider(base)
	if p == nil {
		return base
	}
	return p.withResponses(settings, nil)
}

// ResponsesContinuationEnabled 报告该 Provider 是否可由 Conversation 绑定为 WebSocket。
func ResponsesContinuationEnabled(base Provider) bool {
	p := openAIResponsesProvider(base)
	return p != nil && p.responsesSettings.Continuation
}

func openAIResponsesProvider(base Provider) *fantasyOpenAIProvider {
	p, ok := base.(*fantasyOpenAIProvider)
	if !ok || p == nil || p.fantasyProvider == nil || !p.isResponses {
		return nil
	}
	return p
}

func (p *fantasyOpenAIProvider) withResponses(settings ResponsesSettings, socketLM fantasy.LanguageModel) *fantasyOpenAIProvider {
	// NOTE: 只替换对话选项，保留 HTTP JSON 模型以及图片、嵌入、流式工具能力。
	wrapped := *p
	chat := *p.fantasyProvider
	chat.responsesSettings = settings
	chat.responsesSocketLM = socketLM
	wrapped.fantasyProvider = &chat
	return &wrapped
}

// Conversation 为一条对话独占 Responses WebSocket 池。零值可用，首次 Bind 后不得复制。
// NOTE: 调用方仍须传完整历史；Fantasy 只在确认上一条完整回复与历史匹配时发送增量。
type Conversation struct {
	mu       sync.Mutex
	binding  responsesBinding
	socketLM fantasy.LanguageModel
}

type responsesBinding struct {
	providerID uint
	baseURL    string
	apiKey     string
	model      string
}

// Bind 保留基础 Provider 的当前选项，仅为启用续接的普通对话绑定 WebSocket。
func (c *Conversation) Bind(base Provider) (Provider, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	p := openAIResponsesProvider(base)
	if p == nil || !p.responsesSettings.Continuation {
		c.binding = responsesBinding{}
		c.socketLM = nil
		return base, nil
	}

	apiKey := p.apiKey
	if apiKey == "" {
		// NOTE: 与 OpenAI SDK 的默认取值一致；环境中的凭据变更也不能复用旧连接。
		apiKey = os.Getenv("OPENAI_API_KEY")
	}
	binding := responsesBinding{
		providerID: p.responsesSettings.ProviderID,
		baseURL:    p.baseURL,
		apiKey:     apiKey,
		model:      p.model,
	}
	if c.socketLM == nil || c.binding != binding {
		// NOTE: 池属于这一个 Fantasy Provider（不是模型名），旧连接由 Fantasy 自动回收。
		// WS 帧不走 HTTP SDK 的 JSON 覆盖；推理强度和服务档位经 ResponsesProviderOptions 传入。
		lm, err := newResponsesLanguageModel(apiKey, p.baseURL, p.model, fantasyopenai.WithResponsesWebSocket())
		if err != nil {
			return nil, fmt.Errorf("bind Responses WebSocket: %w", err)
		}
		c.binding, c.socketLM = binding, lm
	}
	return p.withResponses(p.responsesSettings, c.socketLM), nil
}

func newResponsesLanguageModel(apiKey, baseURL, model string, extra ...fantasyopenai.Option) (fantasy.LanguageModel, error) {
	// NOTE: 覆盖 Fantasy 按模型名选择协议的默认规则，不能回落到 Chat Completions。
	opts := []fantasyopenai.Option{
		fantasyopenai.WithAPIKey(apiKey),
		fantasyopenai.WithBaseURL(baseURL),
		fantasyopenai.WithHTTPClient(llmHTTPClient),
		fantasyopenai.WithUseResponsesAPI(),
		fantasyopenai.WithResponsesAPIFunc(func(string) bool { return true }),
	}
	provider, err := fantasyopenai.New(append(opts, extra...)...)
	if err != nil {
		return nil, err
	}
	return provider.LanguageModel(context.Background(), model)
}
