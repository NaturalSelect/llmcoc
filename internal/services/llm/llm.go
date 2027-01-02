// NOTE: Provides integration with Large Language Models (LLMs).
package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/llmcoc/server/internal/models"
)

// ErrEmptyLLMResponse 表示模型在耗尽内部重试后仍未返回任何文本或工具调用。
var ErrEmptyLLMResponse = errors.New("LLM returned empty response")

type singleToolAttemptKey struct{}

// NOTE: 附件请求由调用方决定能否改用纯文本重试，不能在内部重发或丢失已开始输出的标记。
func WithSingleToolAttempt(ctx context.Context) context.Context {
	return context.WithValue(ctx, singleToolAttemptKey{}, true)
}

var ErrPartialToolResponse = errors.New("模型输出中断")

// ChatMessage represents a single message in a conversation
type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	// NOTE: 附件只随本次会话请求发送，不写入转录或日志。
	Files []FileInput `json:"-"`
	// ToolCalls 在 Role=="assistant" 时携带模型请求的原生工具调用（function calling）。
	ToolCalls []ToolCall `json:"tool_calls,omitempty"`
	// ToolCallID 在 Role=="tool" 时标识该消息是对哪一次工具调用的响应结果。
	ToolCallID string `json:"tool_call_id,omitempty"`
	// ReasoningBlocks 携带 Anthropic 扩展思考的原始 thinking/redacted_thinking block，
	// 必须在下一轮请求里原样回传（含签名/加密数据）才能通过 Anthropic 的多轮校验；
	// 其余 provider 不产出也不消费此字段。
	ReasoningBlocks []ReasoningBlock `json:"reasoning_blocks,omitempty"`
	// Reasoning 携带 OpenAI 兼容接口（如 deepseek-reasoner 等推理模型）返回的明文
	// reasoning_content，需要在下一轮请求里原样回传到同一 assistant 消息，否则多轮
	// 推理质量会下降；纯文本无需签名，仅 OpenAI 兼容 provider 产出/消费。
	Reasoning string `json:"reasoning,omitempty"`
	// CacheBreakpoint 标记这条消息是 Anthropic prompt cache 断点的候选位置(仅 Anthropic
	// provider 消费)。调用方(如 agent 包的 ContextManager)在消息序列里稳定不变的位置
	// (system 尾部、已提交历史轮的末尾)显式打上标记，取代按"末尾几条消息"猜测断点位置的
	// 启发式——只要标记的那条消息内容跨调用保持字节不变，就能持续命中缓存。不持久化。
	CacheBreakpoint bool `json:"-"`
}

type FileInput struct {
	MediaType string
	Filename  string
	Data      []byte
}

// ReasoningBlock 是 Anthropic 扩展思考返回的单个 content block，用于原样回放给 API。
// Type 为 "thinking" 时 Text+Signature 有效；为 "redacted_thinking" 时 Data 有效。
type ReasoningBlock struct {
	Type      string `json:"type"`
	Text      string `json:"text,omitempty"`
	Signature string `json:"signature,omitempty"`
	Data      string `json:"data,omitempty"`
}

// ToolDefinition 描述一个可被模型原生调用的函数工具（function calling schema）。
type ToolDefinition struct {
	Name        string
	Description string
	Parameters  json.RawMessage // JSON Schema；nil 表示无参数
}

// ToolCall 是模型在一次响应中请求的一次原生工具调用。
type ToolCall struct {
	ID        string
	Name      string
	Arguments string // 原始 JSON 文本，由调用方按工具自身的参数结构反序列化
}

// ToolChatResult 是一次原生工具调用对话的返回。Content 为模型的文本部分（可能为空）；
// ToolCalls 为模型请求调用的工具列表（可能为空，表示模型选择直接文本回复而非调用工具）。
// ReasoningBlocks/Reasoning 见 ChatMessage 同名字段。
type ToolChatResult struct {
	Content         string
	ToolCalls       []ToolCall
	ReasoningBlocks []ReasoningBlock
	Reasoning       string
	Usage           Usage
}

// Usage 记录一次 LLM 调用消耗的 token 数,供调用方判断是否需要整体 trim 历史。
// 约定:PromptTokens 表示完整的 prompt token 数,即使其中一部分命中了 prompt cache
// 也要计入(与 Anthropic/OpenAI 各自的"总输入 token"口径对齐,详见各 provider 里的
// usageFromXxx)；CacheReadTokens/CacheCreationTokens 只是 PromptTokens 的子集,
// 用于审计缓存命中率,不需要在 ContextTokens 里再叠加。网关未返回 usage 时,
// 各字段保持零值,调用方需要回退到按字符数估算。
type Usage struct {
	PromptTokens        int64
	OutputTokens        int64
	CacheReadTokens     int64
	CacheCreationTokens int64
}

// ContextTokens 返回本次调用实际占用的上下文窗口大小(prompt+output)。
func (u Usage) ContextTokens() int64 {
	return u.PromptTokens + u.OutputTokens
}

// usageSinkKey 是挂在 context 上的 usage 回调的私有 key 类型，避免和其他包的 context 值冲突。
type usageSinkKey struct{}

// WithUsageSink 把一个 usage 回调函数挂进 ctx；chat()/ChatStream 在一次调用实际完成
// (拿到网关返回的 usage)时，如果 ctx 带了 sink 就调用一次。用于 Chat/ChatStream 这类不
// 直接把 Usage 暴露在返回值里的方法，
// 把 usage 顺带送回给调用方做统计；ChatWithTools 已经把 Usage 放在 ToolChatResult 里
// 直接返回，调用方不需要也不应该再挂 sink，否则同一次调用会被统计两次。
func WithUsageSink(ctx context.Context, sink func(Usage)) context.Context {
	return context.WithValue(ctx, usageSinkKey{}, sink)
}

func usageSinkFromContext(ctx context.Context) func(Usage) {
	sink, _ := ctx.Value(usageSinkKey{}).(func(Usage))
	return sink
}

// Provider defines the interface for interacting with various LLM backends.
// cacheKey 用于 prompt cache 隔离,需区分 agent 角色和 NPC 实例,避免跨 agent 缓存污染。
type Provider interface {
	// Chat sends a conversation and returns the full response.
	Chat(ctx context.Context, cacheKey string, messages []ChatMessage) (string, error)
	// ChatStream 流式返回文本。historyTools 只为让 messages 里的 tool_calls / tool 结果合法而声明；
	// 非空时本次调用固定 tool_choice=none，流里只有文本。
	ChatStream(ctx context.Context, cacheKey string, messages []ChatMessage, historyTools []ToolDefinition) (<-chan string, <-chan error, error)
	JsonChat(ctx context.Context, cacheKey string, messages []ChatMessage) (string, error)
	// ChatWithTools 发起一次支持原生 tool calling 的对话；tools 非空时作为 function calling
	// 候选传给模型，模型可选择直接回复文本，或请求调用其中若干工具（通过 ToolChatResult.ToolCalls 返回）。
	ChatWithTools(ctx context.Context, cacheKey string, messages []ChatMessage, tools []ToolDefinition) (ToolChatResult, error)
}

// ImageAspect 是 Director 可选择的语义化画面方向,由 Provider 负责翻译成具体模型的像素尺寸。
type ImageAspect string

const (
	ImageAspectSquare    ImageAspect = "square"    // 方图,默认
	ImageAspectLandscape ImageAspect = "landscape" // 横图
	ImageAspectPortrait  ImageAspect = "portrait"  // 竖图
)

// ImageOptions 承载图片生成的可选参数;零值等价于当前默认行为(方图)。
type ImageOptions struct {
	Aspect ImageAspect
	// NOTE: Diffusion 为 true 时按扩散模型(如经 new-api 接入的 NovelAI)的约定出图：使用其合法分辨率、不发 quality，并透传 NegativePrompt。
	Diffusion      bool
	NegativePrompt string
}

type ImageGenerator interface {
	GenerateImage(ctx context.Context, prompt string, opts ImageOptions) (base64Data string, mimeType string, err error)
}

// NOTE: Embedder 是可选能力，只有 OpenAI 兼容 provider 实现；Anthropic 类型断言失败即视为不支持。
// 返回的向量已 L2 归一化，顺序与 texts 一一对应。
type Embedder interface {
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}

// NOTE: ToolStreamer 是可选能力：tool_choice=auto 的流式对话，文本增量实时回调 onText，
// 返回聚合结果（含 ToolCalls、推理、Usage）。和 ChatStream 一样，只有在尚未收到任何事件就失败时才整体重试；
// 流开始后出错，把已聚合的部分结果连同 err 一起返回。
type ToolStreamer interface {
	ChatStreamTools(ctx context.Context, cacheKey string, messages []ChatMessage, tools []ToolDefinition, onText func(string)) (ToolChatResult, error)
}

// NewProviderFromConfig creates a provider from a DB-stored LLMProviderConfig.
func NewProviderFromConfig(cfg *models.LLMProviderConfig, modelName string, maxTokens int, temperature float32, disableTemperature bool, reasoningEffort string, thinkingBudgetTokens int, imageViaChat bool) Provider {
	return newProviderByType(cfg.Provider, cfg.APIKey, cfg.BaseURL, modelName, maxTokens, temperature, disableTemperature, reasoningEffort, thinkingBudgetTokens, imageViaChat)
}

// newProviderByType 按 LLMProviderConfig.Provider 字段分发到具体实现。
// "anthropic" 走 Anthropic，"openai-responses" 走 OpenAI Responses API(/responses)；
// 其余未识别的类型(包括历史遗留的 "custom"/空字符串)一律回落 OpenAI 兼容实现(/chat/completions)，
// 保持与既有行为一致。imageViaChat 只对 OpenAI 兼容与 Responses 实现生效(Anthropic 目前不支持画图)。
// 三种类型都由 fantasy.LanguageModel 驱动(见 fantasy_provider.go)，OpenAI 兼容与 Responses 两类
// 在此之上追加画图和嵌入能力(见 fantasy_media.go)，与聊天走哪个接口无关。
func newProviderByType(providerType, apiKey, baseURL, model string, maxTokens int, temperature float32, disableTemperature bool, reasoningEffort string, thinkingBudgetTokens int, imageViaChat bool) Provider {
	kind := kindOpenAICompat
	switch strings.ToLower(strings.TrimSpace(providerType)) {
	case "anthropic":
		kind = kindAnthropic
	case "openai-responses":
		kind = kindResponses
	}
	p, err := newFantasyProvider(kind, apiKey, baseURL, model, maxTokens, temperature, disableTemperature, reasoningEffort, thinkingBudgetTokens)
	if err != nil {
		// NOTE: anthropic.New/openaicompat.New 在不使用 vertex/bedrock 时不会失败，这里只是
		// 防御性兜底；真出现时后续调用会带着这个 error 一路失败，日志用于定位配置问题。
		log.Error("construct llm provider failed", "provider_type", providerType, "model", model, "err", err)
	}
	if kind == kindAnthropic {
		return p
	}
	return &fantasyOpenAIProvider{fantasyProvider: p, apiKey: apiKey, baseURL: baseURL, imageViaChat: imageViaChat}
}

// LoadProviderFromDB loads an LLM provider for the given agent role from the database.
// Returns an error if the role has no active config or no active linked provider.
func LoadProviderFromDB(role models.AgentRole) (Provider, error) {
	var cfg models.AgentConfig
	err := models.DB.Preload("ProviderConfig").
		Where("role = ? AND is_active = ?", role, true).
		First(&cfg).Error
	if err != nil {
		return nil, fmt.Errorf("agent %q 未配置,请在管理面板中配置 LLM provider", role)
	}
	if cfg.ProviderConfigID == nil || cfg.ProviderConfig == nil || !cfg.ProviderConfig.IsActive {
		return nil, fmt.Errorf("agent %q 未绑定可用的 LLM provider", role)
	}
	return NewAgentProvider(cfg), nil
}

// NewAgentProvider 使用已预加载的非空 ProviderConfig 构造单个 Agent 的基础 Provider。
func NewAgentProvider(cfg models.AgentConfig) Provider {
	maxTokens := cfg.MaxTokens
	if maxTokens == 0 {
		maxTokens = 1024
	}
	base := NewProviderFromConfig(cfg.ProviderConfig, cfg.ModelName, maxTokens, cfg.Temperature, cfg.DisableTemperature, cfg.ThinkingLevel, cfg.ThinkingBudgetTokens, cfg.ImageViaChat)
	return WithResponsesSettings(base, ResponsesSettings{
		ProviderID:   cfg.ProviderConfig.ID,
		Fast:         cfg.ResponsesFast,
		Continuation: cfg.ResponsesContinuation,
	})
}

// StripCodeFence removes markdown code fences from an LLM response.
func StripCodeFence(s string) string {
	findFirst := strings.Index(s, "```")
	if findFirst != -1 {
		s = s[findFirst:]
		if strings.HasPrefix(s, "```json") {
			s = strings.TrimPrefix(s, "```json")
			s = strings.TrimSuffix(s, "```")
			return strings.TrimSpace(s)
		}
		if strings.HasPrefix(s, "```") {
			s = strings.TrimPrefix(s, "```")
			s = strings.TrimSuffix(s, "```")
			return strings.TrimSpace(s)
		}
	}
	return s
}

func JsonArryProtect(s string) string {
	if !strings.HasPrefix(s, "[") {
		s = "[" + s
	}
	if !strings.HasSuffix(s, "]") {
		s = s + "]"
	}
	return s
}
