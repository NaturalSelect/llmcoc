// NOTE: OpenAI 兼容与 Responses 两类 provider 的画图(GenerateImage)和嵌入(Embed)，用 fantasy 的
// ImageModel/EmbeddingModel 实现；Anthropic 不支持这两项，对应分支返回裸的 *fantasyProvider。
// 聊天能力见 fantasy_provider.go，走 /chat/completions 的画图见 openai_image_chat.go。
package llm

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"charm.land/fantasy"
	fantasyopenai "charm.land/fantasy/providers/openai"
	"github.com/charmbracelet/openai-go/option"
)

// imageModelFamily 归类图片模型支持的参数范围(quality/size 的合法取值因模型而异)。
type imageModelFamily int

const (
	imageModelOther imageModelFamily = iota
	imageModelGptImage
	imageModelDallE3
)

func classifyImageModel(model string) imageModelFamily {
	m := strings.ToLower(model)
	switch {
	case strings.Contains(m, "gpt-image"):
		return imageModelGptImage
	case strings.Contains(m, "dall-e-3"), strings.Contains(m, "dall-e3"):
		return imageModelDallE3
	default:
		return imageModelOther
	}
}

// imageQualityForModel 按模型名选择最高画质参数;不传 quality 时接口会用默认档位
// (dall-e-3 默认 standard、gpt-image-1 默认 auto)，画质会低于预期。
// dall-e-2 不支持 quality 参数,返回空字符串表示不发送。
func imageQualityForModel(model string) string {
	switch classifyImageModel(model) {
	case imageModelGptImage:
		return "high"
	case imageModelDallE3:
		return "hd"
	default:
		return ""
	}
}

// imageSizeForModel 把 Director 选择的语义化画面方向翻译成具体模型的合法尺寸值。
// 未知模型或未知/空 aspect 一律回落方图 1024x1024——非法尺寸会被 GenerateImage 的
// 30 次重试循环放大成长时间失败,宁可忽略方向也不要发出会被拒绝的尺寸。
func imageSizeForModel(model string, aspect ImageAspect) string {
	family := classifyImageModel(model)
	switch aspect {
	case ImageAspectLandscape:
		switch family {
		case imageModelGptImage:
			return "1536x1024"
		case imageModelDallE3:
			return "1792x1024"
		}
	case ImageAspectPortrait:
		switch family {
		case imageModelGptImage:
			return "1024x1536"
		case imageModelDallE3:
			return "1024x1792"
		}
	}
	return "1024x1024"
}

// NOTE: 扩散模型(NovelAI)分辨率边长须为 64 的倍数且总像素不超过 1024x1024，否则 new-api 直接拒绝并被重试循环放大。
func imageSizeForDiffusion(aspect ImageAspect) string {
	switch aspect {
	case ImageAspectLandscape:
		return "1216x832"
	case ImageAspectPortrait:
		return "832x1216"
	}
	return "1024x1024"
}

// buildImageRequest 把 ImageOptions 翻成 fantasy 的 ImageCall，以及 fantasy 没有逐次选项的请求体字段。
// 后者是客户端级的改写，只对用它建出来的这个 ImageModel 生效。
func buildImageRequest(model, prompt string, opts ImageOptions) (fantasy.ImageCall, []option.RequestOption) {
	n := int64(1)
	call := fantasy.ImageCall{Prompt: prompt, N: &n}
	// NOTE: fantasy 只对 dall-e 写 response_format；其余模型和网关(如 NovelAI 渠道)不带它可能返回 URL，而 fantasy 不会下载 URL。
	sdk := []option.RequestOption{option.WithJSONSet("response_format", "b64_json")}
	if !opts.Diffusion {
		call.Size = imageSizeForModel(model, opts.Aspect)
		if quality := imageQualityForModel(model); quality != "" {
			call.ProviderOptions = fantasyopenai.NewImageProviderOptions(&fantasyopenai.ImageProviderOptions{Quality: &quality})
		}
		return call, sdk
	}
	call.Size = imageSizeForDiffusion(opts.Aspect)
	if opts.NegativePrompt != "" {
		// NOTE: negative_prompt 不是 OpenAI 标准字段，new-api 的 NovelAI 渠道从请求体顶层读取它。
		sdk = append(sdk, option.WithJSONSet("negative_prompt", opts.NegativePrompt))
	}
	return call, sdk
}

func (p *fantasyOpenAIProvider) newMediaProvider(extra ...fantasyopenai.Option) (fantasy.Provider, error) {
	opts := []fantasyopenai.Option{fantasyopenai.WithAPIKey(p.apiKey)}
	if p.baseURL != "" {
		opts = append(opts, fantasyopenai.WithBaseURL(p.baseURL))
	}
	return fantasyopenai.New(append(opts, extra...)...)
}

func (p *fantasyOpenAIProvider) imageModel(model string, sdk []option.RequestOption) (fantasy.ImageModel, error) {
	// NOTE: 不请求中间预览图，所以生成期间连接上可能读不到任何字节，不能用带 2 分钟空闲超时的 llmHTTPClient，
	// 用 SDK 默认的 HTTP 客户端，整体耗时只受调用方的 ctx 限制。
	provider, err := p.newMediaProvider(fantasyopenai.WithHTTPClient(imageHTTPClient), fantasyopenai.WithSDKOptions(sdk...))
	if err != nil {
		return nil, err
	}
	return provider.(fantasy.ImageModelProvider).ImageModel(context.Background(), model)
}

func (p *fantasyOpenAIProvider) embeddingModel(model string) (fantasy.EmbeddingModel, error) {
	provider, err := p.newMediaProvider(fantasyopenai.WithHTTPClient(llmHTTPClient))
	if err != nil {
		return nil, err
	}
	return provider.(fantasy.EmbeddingModelProvider).EmbeddingModel(context.Background(), model)
}

func (p *fantasyOpenAIProvider) generateImage(ctx context.Context, prompt string, opts ImageOptions) (string, string, error) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return "", "", errors.New("image prompt is empty")
	}
	model := strings.TrimSpace(p.model)
	if model == "" {
		return "", "", errors.New("image model is empty")
	}

	if p.imageViaChat {
		return p.generateImageViaChat(ctx, model, prompt)
	}

	call, sdk := buildImageRequest(model, prompt, opts)
	im, err := p.imageModel(model, sdk)
	if err != nil {
		return "", "", fmt.Errorf("LLM image error: %w", err)
	}
	stream, err := im.Stream(ctx, call)
	if err != nil {
		return "", "", fmt.Errorf("LLM image error: %w", err)
	}
	for part := range stream {
		switch part.Type {
		case fantasy.ImageStreamPartTypeImage:
			return base64.StdEncoding.EncodeToString(part.Image.Data), part.Image.MediaType, nil
		case fantasy.ImageStreamPartTypeError:
			return "", "", fmt.Errorf("LLM image error: %w", part.Error)
		}
	}
	return "", "", errors.New("LLM image stream ended without a completed image")
}

func (p *fantasyOpenAIProvider) GenerateImage(ctx context.Context, prompt string, opts ImageOptions) (string, string, error) {
	for i := 0; i < 30; i++ {
		start := time.Now()
		data, mime, err := p.generateImage(ctx, prompt, opts)
		recordLatency("painter", p.model, "image", time.Since(start), err)
		if err != nil {
			log.Error("generate image failed", "attempt", i+1, "err", err)
			continue
		}
		if data == "" {
			continue
		}
		return data, mime, nil
	}
	return "", "", errors.New("LLM failed to generate image after 30 attempts")
}

// Embed 调用 /embeddings 并返回 L2 归一化后的向量。不做重试：调用方有标签匹配兜底，失败即退回。
func (p *fantasyOpenAIProvider) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, errors.New("embedding input is empty")
	}
	for _, t := range texts {
		if strings.TrimSpace(t) == "" {
			return nil, errors.New("embedding input contains an empty text")
		}
	}
	model := strings.TrimSpace(p.model)
	if model == "" {
		return nil, errors.New("embedding model is empty")
	}

	start := time.Now()
	vectors, err := p.embed(ctx, model, texts)
	recordLatency("embedding", model, "embed", time.Since(start), err)
	return vectors, err
}

func (p *fantasyOpenAIProvider) embed(ctx context.Context, model string, texts []string) ([][]float32, error) {
	em, err := p.embeddingModel(model)
	if err != nil {
		return nil, fmt.Errorf("LLM embedding error: %w", err)
	}
	resp, err := em.Embed(ctx, fantasy.EmbeddingCall{Inputs: fantasy.TextEmbeddingInputs(texts...)})
	if err != nil {
		return nil, fmt.Errorf("LLM embedding error: %w", err)
	}

	vectors := make([][]float32, len(resp.Embeddings))
	for i, raw := range resp.Embeddings {
		v, err := normalizeEmbedding(raw)
		if err != nil {
			return nil, err
		}
		vectors[i] = v
	}
	return vectors, nil
}

// normalizeEmbedding 做 L2 归一化；零向量视为失败。空向量和非有限值 fantasy 已经拒绝。
func normalizeEmbedding(raw []float32) ([]float32, error) {
	var sum float64
	for _, x := range raw {
		sum += float64(x) * float64(x)
	}
	if sum == 0 {
		return nil, errors.New("LLM embedding is a zero vector")
	}
	norm := math.Sqrt(sum)
	out := make([]float32, len(raw))
	for i, x := range raw {
		out[i] = float32(float64(x) / norm)
	}
	return out, nil
}
