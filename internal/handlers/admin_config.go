// NOTE: Package handlers implements the HTTP request handlers for the application's REST API.
package handlers

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/llmcoc/server/internal/logging"
	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/agent"
	"github.com/llmcoc/server/internal/services/llm"
	"gorm.io/gorm"
)

var adminConfigLog = logging.For("admin_config")

// ── view type ─────────────────────────────────────────────────────────────────

type providerView struct {
	ID        uint   `json:"id"`
	Name      string `json:"name"`
	Provider  string `json:"provider"`
	BaseURL   string `json:"base_url"`
	APIKeySet bool   `json:"api_key_set"`
	IsActive  bool   `json:"is_active"`
}

func toProviderView(p models.LLMProviderConfig) providerView {
	return providerView{
		ID:        p.ID,
		Name:      p.Name,
		Provider:  p.Provider,
		BaseURL:   p.BaseURL,
		APIKeySet: p.APIKey != "",
		IsActive:  p.IsActive,
	}
}

// ── LLM Provider handlers ─────────────────────────────────────────────────────

// NOTE: AdminListProviders handles GET /admin/config/providers.
// Returns a list of configured LLM providers, hiding sensitive API keys.
func AdminListProviders(c *gin.Context) {
	var providers []models.LLMProviderConfig
	models.DB.Order("id ASC").Find(&providers)
	views := make([]providerView, len(providers))
	for i, p := range providers {
		views[i] = toProviderView(p)
	}
	c.JSON(http.StatusOK, views)
}

func AdminCreateProvider(c *gin.Context) {
	var req struct {
		Name     string `json:"name" binding:"required,max=100"`
		Provider string `json:"provider" binding:"required,oneof=openai custom anthropic openai-responses"`
		BaseURL  string `json:"base_url"`
		APIKey   string `json:"api_key"`
		IsActive *bool  `json:"is_active"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	adminConfigLog.Info("create provider", "name", req.Name, "provider", req.Provider)
	isActive := true
	if req.IsActive != nil {
		isActive = *req.IsActive
	}

	p := models.LLMProviderConfig{
		Name:     req.Name,
		Provider: req.Provider,
		BaseURL:  req.BaseURL,
		APIKey:   req.APIKey,
		IsActive: isActive,
	}
	if err := models.DB.Create(&p).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "创建失败:" + err.Error()})
		return
	}
	adminConfigLog.Info("create provider ok", "id", p.ID, "name", p.Name)
	c.JSON(http.StatusCreated, toProviderView(p))
}

func AdminUpdateProvider(c *gin.Context) {
	id, _ := strconv.ParseUint(c.Param("id"), 10, 64)
	adminConfigLog.Info("update provider", "id", id)
	var p models.LLMProviderConfig
	if err := models.DB.First(&p, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "提供商不存在"})
		return
	}

	var req struct {
		Name     string `json:"name"`
		Provider string `json:"provider" binding:"omitempty,oneof=openai custom anthropic openai-responses"`
		BaseURL  string `json:"base_url"`
		APIKey   string `json:"api_key"`
		IsActive *bool  `json:"is_active"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	updates := map[string]interface{}{
		"base_url": req.BaseURL,
	}
	if req.Name != "" {
		updates["name"] = req.Name
	}
	if req.Provider != "" {
		updates["provider"] = req.Provider
	}
	// Only update API key if a real value (not masked placeholder) is provided
	if req.APIKey != "" && req.APIKey != "*****" {
		updates["api_key"] = req.APIKey
	}
	if req.IsActive != nil {
		updates["is_active"] = *req.IsActive
	}

	if err := models.DB.Model(&p).Updates(updates).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "更新失败"})
		return
	}
	agent.ClearAllCachedAgents()
	models.DB.First(&p, id)
	adminConfigLog.Info("update provider ok", "id", p.ID, "name", p.Name)
	c.JSON(http.StatusOK, toProviderView(p))
}

func AdminDeleteProvider(c *gin.Context) {
	id, _ := strconv.ParseUint(c.Param("id"), 10, 64)
	adminConfigLog.Info("delete provider", "id", id)

	var count int64
	models.DB.Model(&models.AgentConfig{}).Where("provider_config_id = ?", id).Count(&count)
	if count > 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "该提供商正在被 Agent 使用,请先解除绑定"})
		return
	}
	if err := models.DB.Delete(&models.LLMProviderConfig{}, id).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "删除失败"})
		return
	}
	adminConfigLog.Info("delete provider ok", "id", id)
	c.JSON(http.StatusOK, gin.H{"message": "删除成功"})
}

// ── Agent Config handlers ──────────────────────────────────────────────────────

func AdminListAgents(c *gin.Context) {
	var agents []models.AgentConfig
	models.DB.Preload("ProviderConfig").Order("id ASC").Find(&agents)
	// Mask API key in embedded ProviderConfig
	for i := range agents {
		if agents[i].ProviderConfig != nil {
			agents[i].ProviderConfig.APIKey = ""
		}
	}
	c.JSON(http.StatusOK, agents)
}

func AdminUpdateAgent(c *gin.Context) {
	role := c.Param("role")
	adminConfigLog.Info("update agent", "role", role)
	validRoles := map[string]bool{
		"director": true, "director_nsfw": true, "lawyer": true,
		"scripter": true, "architect": true, "compiler": true, "lore_researcher": true, "encounter_designer": true, "qa_guard": true,
		"parser": true, "painter": true, "painter_nsfw": true, "painter_hq": true, "diffusion_translator": true, "embedding": true, "systemone": true,
		// NOTE: companion 是 AI 陪玩，被点名时扮演 AI 卡池里的调查员。
		"companion": true,
		// NOTE: chore 承接人物卡生成、取名、立绘描述等杂活，未启用时回落到普通 Director。
		"chore": true,
	}
	if !validRoles[role] {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的 Agent 角色"})
		return
	}

	// Use a raw map so that provider_config_id can be ""/null/number from JS.
	var raw map[string]any
	if err := c.ShouldBindJSON(&raw); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// Coerce provider_config_id: JS sends "" when unset, numeric string when select is string-typed.
	var providerConfigID *uint
	if v, ok := raw["provider_config_id"]; ok && v != nil {
		switch n := v.(type) {
		case float64:
			if n != 0 {
				id := uint(n)
				providerConfigID = &id
			}
		case string:
			// empty string → nil; numeric string → parse as uint
			if n != "" {
				if parsed, err := strconv.ParseUint(n, 10, 64); err == nil && parsed != 0 {
					uid := uint(parsed)
					providerConfigID = &uid
				}
			}
		}
	}

	responsesFast, validFast := agentSettingBool(raw, "responses_fast")
	responsesContinuation, validContinuation := agentSettingBool(raw, "responses_continuation")
	if !validFast || !validContinuation {
		c.JSON(http.StatusBadRequest, gin.H{"error": "快速模式和 WebSocket 续接必须使用布尔值"})
		return
	}
	supportsPDFInput, validPDFInput := agentSettingBool(raw, "supports_pdf_input")
	if !validPDFInput {
		c.JSON(http.StatusBadRequest, gin.H{"error": "PDF 输入必须使用布尔值"})
		return
	}
	supportsImageInput, validImageInput := agentSettingBool(raw, "supports_image_input")
	if !validImageInput || (supportsImageInput && role != "director" && role != "director_nsfw") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "图片输入必须使用布尔值，且只能为主持开启"})
		return
	}
	if responsesFast || responsesContinuation {
		var provider models.LLMProviderConfig
		if providerConfigID != nil {
			err := models.DB.First(&provider, *providerConfigID).Error
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "读取提供商失败"})
				return
			}
		}
		if message := responsesSettingsError(provider.Provider, models.AgentRole(role), responsesContinuation); message != "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": message})
			return
		}
	}

	modelName, _ := raw["model_name"].(string)
	maxTokens := int(toFloat(raw["max_tokens"]))
	// NOTE: 不同模型的上下文窗口差异很大,0 表示不开启阈值 trim(director)或回落默认值(companion)。
	contextWindow := int(toFloat(raw["context_window"]))
	temperature := float32(toFloat(raw["temperature"]))
	thinkingLevel, _ := raw["thinking_level"].(string)
	// NOTE: Anthropic 固定预算思考要求 budget_tokens >= 1024 且小于 max_tokens；上游返回的 400
	// 会被 provider 当作可重试错误反复重试，所以在入口处拦截。0 表示使用自适应思考。
	thinkingBudgetTokens := int(toFloat(raw["thinking_budget_tokens"]))
	if thinkingBudgetTokens != 0 && (thinkingBudgetTokens < 1024 || thinkingBudgetTokens >= maxTokens) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "思考预算必须为 0（自适应思考），或不小于 1024 且小于 MaxTokens"})
		return
	}
	var isActive *bool
	if v, ok := raw["is_active"]; ok {
		if b, ok := v.(bool); ok {
			isActive = &b
		}
	}
	// NOTE: 解析 disable_temperature 开关,用于不支持 temperature 参数的模型
	disableTemperature := false
	if v, ok := raw["disable_temperature"]; ok {
		if b, ok := v.(bool); ok {
			disableTemperature = b
		}
	}
	// NOTE: 解析 image_via_chat 开关,用于只能通过 /chat/completions 调用的画图模型(仅 painter 使用)
	imageViaChat := false
	if v, ok := raw["image_via_chat"]; ok {
		if b, ok := v.(bool); ok {
			imageViaChat = b
		}
	}
	// NOTE: 解析 diffusion_mode 开关,开启后 painter 先翻译成标签式提示词再调用 /images/generations;
	// 与 image_via_chat 互斥,因为 Chat 接口出图不会携带扩散模型的尺寸与负面提示词参数。
	diffusionMode := false
	if v, ok := raw["diffusion_mode"]; ok {
		if b, ok := v.(bool); ok {
			diffusionMode = b
		}
	}
	if diffusionMode && imageViaChat {
		c.JSON(http.StatusBadRequest, gin.H{"error": "扩散模型模式与「画图走 Chat 接口」不能同时开启"})
		return
	}
	// NOTE: 解析 with_jailbreak 开关,用于在该 Agent 系统提示词外包裹越狱提示词
	withJailbreak := false
	if v, ok := raw["with_jailbreak"]; ok {
		if b, ok := v.(bool); ok {
			withJailbreak = b
		}
	}

	updates := map[string]interface{}{
		"provider_config_id":     providerConfigID,
		"model_name":             modelName,
		"max_tokens":             maxTokens,
		"context_window":         contextWindow,
		"temperature":            temperature,
		"disable_temperature":    disableTemperature,
		"responses_fast":         responsesFast,
		"responses_continuation": responsesContinuation,
		"supports_pdf_input":     supportsPDFInput,
		"supports_image_input":   supportsImageInput,
		"image_via_chat":         imageViaChat,
		"diffusion_mode":         diffusionMode,
		"with_jailbreak":         withJailbreak,
		"thinking_level":         thinkingLevel,
		"thinking_budget_tokens": thinkingBudgetTokens,
	}
	if isActive != nil {
		updates["is_active"] = *isActive
	}

	var agentCfg models.AgentConfig
	result := models.DB.Where("role = ?", role).First(&agentCfg)
	switch {
	case errors.Is(result.Error, gorm.ErrRecordNotFound):
		active := true
		if isActive != nil {
			active = *isActive
		}
		agentCfg = models.AgentConfig{
			Role:                  models.AgentRole(role),
			ProviderConfigID:      providerConfigID,
			ModelName:             modelName,
			MaxTokens:             maxTokens,
			ContextWindow:         contextWindow,
			Temperature:           temperature,
			DisableTemperature:    disableTemperature,
			ResponsesFast:         responsesFast,
			ResponsesContinuation: responsesContinuation,
			SupportsPDFInput:      supportsPDFInput,
			SupportsImageInput:    supportsImageInput,
			ImageViaChat:          imageViaChat,
			DiffusionMode:         diffusionMode,
			WithJailbreak:         withJailbreak,
			ThinkingLevel:         thinkingLevel,
			ThinkingBudgetTokens:  thinkingBudgetTokens,
			IsActive:              active,
		}
		result = models.DB.Create(&agentCfg)
	case result.Error == nil:
		result = models.DB.Model(&agentCfg).Updates(updates)
	}
	if result.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "保存 Agent 配置失败"})
		return
	}
	agent.ClearAllCachedAgents()
	if err := models.DB.Preload("ProviderConfig").First(&agentCfg, agentCfg.ID).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取已保存的 Agent 配置失败"})
		return
	}
	if agentCfg.ProviderConfig != nil {
		agentCfg.ProviderConfig.APIKey = ""
	}
	adminConfigLog.Info("update agent ok", "role", role, "provider_config_id", providerConfigID, "model", modelName)
	c.JSON(http.StatusOK, agentCfg)
}

func agentSettingBool(raw map[string]any, key string) (bool, bool) {
	value, exists := raw[key]
	if !exists {
		return false, true
	}
	flag, ok := value.(bool)
	return flag, ok
}

func responsesSettingsError(provider string, role models.AgentRole, continuation bool) string {
	if provider != "openai-responses" {
		return "快速模式和 WebSocket 续接要求绑定 OpenAI Responses 提供商"
	}
	switch role {
	case models.AgentRolePainter, models.AgentRolePainterNSFW, models.AgentRolePainterHQ, models.AgentRoleEmbedding, models.AgentRoleSystemOne:
		return "快速模式和 WebSocket 续接仅适用于文本 Agent"
	}
	if continuation {
		switch role {
		case models.AgentRoleDirector, models.AgentRoleDirectorNSFW, models.AgentRoleCompanion, models.AgentRoleLawyer,
			models.AgentRoleChore, models.AgentRoleArchitect, models.AgentRoleCompiler, models.AgentRoleQAGuard:
		default:
			return "WebSocket 续接仅适用于支持多轮工具调用的 Agent"
		}
	}
	return ""
}

// toFloat safely coerces a JSON-decoded any value to float64.
func toFloat(v any) float64 {
	if n, ok := v.(float64); ok {
		return n
	}
	return 0
}

// NOTE: ProviderFactory 抽象 llm.Provider 构造，方便 ping 测试注入替身。
type ProviderFactory interface {
	NewProvider(cfg *models.LLMProviderConfig, modelName string, maxTokens int, temperature float32, disableTemperature bool, reasoningEffort string, thinkingBudgetTokens int, imageViaChat bool) llm.Provider
}

// NOTE: defaultProviderFactory 是生产环境使用的 Provider 工厂。
type defaultProviderFactory struct{}

func (defaultProviderFactory) NewProvider(cfg *models.LLMProviderConfig, modelName string, maxTokens int, temperature float32, disableTemperature bool, reasoningEffort string, thinkingBudgetTokens int, imageViaChat bool) llm.Provider {
	return llm.NewProviderFromConfig(cfg, modelName, maxTokens, temperature, disableTemperature, reasoningEffort, thinkingBudgetTokens, imageViaChat)
}

// NOTE: DefaultProviderFactory 是生产 handler 使用的单例工厂。
var DefaultProviderFactory ProviderFactory = defaultProviderFactory{}

// NOTE: AdminPingProvider 根据请求模式测试 Provider 文本或图片模型连通性。
// NOTE: POST /admin/config/providers/:id/ping
// NOTE: Body: {"model_name":"gpt-4o-mini","mode":"chat|image","role":"painter"}。
func AdminPingProvider(c *gin.Context) {
	adminPingProviderWithFactory(c, DefaultProviderFactory)
}

type pingProviderRequest struct {
	ModelName             string `json:"model_name"`
	Mode                  string `json:"mode"`
	Role                  string `json:"role"`
	ImageViaChat          bool   `json:"image_via_chat"`
	DiffusionMode         bool   `json:"diffusion_mode"`
	ResponsesFast         bool   `json:"responses_fast"`
	ResponsesContinuation bool   `json:"responses_continuation"`
}

func adminPingProviderWithFactory(c *gin.Context, factory ProviderFactory) {
	if factory == nil {
		factory = DefaultProviderFactory
	}
	id, _ := strconv.ParseUint(c.Param("id"), 10, 64)
	adminConfigLog.Info("ping provider", "id", id)
	var p models.LLMProviderConfig
	if err := models.DB.First(&p, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "提供商不存在"})
		return
	}

	var req pingProviderRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	req.ModelName = strings.TrimSpace(req.ModelName)
	req.Mode = strings.ToLower(strings.TrimSpace(req.Mode))
	req.Role = strings.ToLower(strings.TrimSpace(req.Role))
	withResponsesSettings := req.ResponsesFast || req.ResponsesContinuation
	if withResponsesSettings {
		if req.Mode != "" && req.Mode != "chat" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "快速模式和 WebSocket 续接仅适用于文本 Agent"})
			return
		}
		if message := responsesSettingsError(p.Provider, models.AgentRole(req.Role), req.ResponsesContinuation); message != "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": message})
			return
		}
	}
	if req.Mode == "image" || req.Role == string(models.AgentRolePainter) || req.Role == string(models.AgentRolePainterNSFW) || req.Role == string(models.AgentRolePainterHQ) {
		adminPingImageProvider(c, factory, &p, req.ModelName, req.ImageViaChat, req.DiffusionMode)
		return
	}
	if req.Mode == "embedding" || req.Role == string(models.AgentRoleEmbedding) {
		adminPingEmbeddingProvider(c, factory, &p, req.ModelName)
		return
	}
	if req.Mode == "systemone" || req.Role == string(models.AgentRoleSystemOne) {
		adminPingSystemOne(c, &p, req.ModelName)
		return
	}
	if req.ModelName == "" {
		req.ModelName = "gpt-5.4-nano"
	}

	provider := factory.NewProvider(&p, req.ModelName, 16, 0.1, false, "", 0, false)
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()

	start := time.Now()
	messages := []llm.ChatMessage{{Role: "user", Content: "Reply with: pong"}}
	var err error
	if withResponsesSettings {
		provider = llm.WithResponsesSettings(provider, llm.ResponsesSettings{
			ProviderID: p.ID, Fast: req.ResponsesFast, Continuation: req.ResponsesContinuation,
		})
		var conversation llm.Conversation
		provider, err = conversation.Bind(provider)
		if err == nil {
			_, err = provider.ChatWithTools(ctx, "admin:ping", messages, nil)
		}
	} else {
		_, err = provider.Chat(ctx, "admin:ping", messages)
	}
	latencyMs := time.Since(start).Milliseconds()

	if err != nil {
		adminConfigLog.Error("ping provider failed", "id", id, "err", err)
		c.JSON(http.StatusBadGateway, gin.H{"ok": false, "mode": "chat", "error": err.Error()})
		return
	}
	adminConfigLog.Info("ping provider ok", "id", id, "latency_ms", latencyMs)
	c.JSON(http.StatusOK, gin.H{"ok": true, "mode": "chat", "latency_ms": latencyMs})
}

func adminPingEmbeddingProvider(c *gin.Context, factory ProviderFactory, p *models.LLMProviderConfig, modelName string) {
	if modelName == "" {
		c.JSON(http.StatusBadRequest, gin.H{"ok": false, "mode": "embedding", "error": "请先填写模型名称"})
		return
	}

	provider := factory.NewProvider(p, modelName, 0, 0, false, "none", 0, false)
	embedder, ok := provider.(llm.Embedder)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"ok": false, "mode": "embedding", "error": "当前 Provider 不支持嵌入接口，无法测试嵌入模型（仅 OpenAI 兼容类型支持）"})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()

	start := time.Now()
	vectors, err := embedder.Embed(ctx, []string{"ping"})
	latencyMs := time.Since(start).Milliseconds()
	if err != nil {
		adminConfigLog.Error("ping provider embedding failed", "id", p.ID, "err", err)
		c.JSON(http.StatusBadGateway, gin.H{"ok": false, "mode": "embedding", "error": "嵌入测试失败: " + err.Error()})
		return
	}
	if len(vectors) != 1 || len(vectors[0]) == 0 {
		adminConfigLog.Warn("ping provider embedding empty vector", "id", p.ID)
		c.JSON(http.StatusBadGateway, gin.H{"ok": false, "mode": "embedding", "error": "嵌入测试未返回向量"})
		return
	}
	adminConfigLog.Info("ping provider embedding ok", "id", p.ID, "latency_ms", latencyMs, "dimensions", len(vectors[0]))
	c.JSON(http.StatusOK, gin.H{"ok": true, "mode": "embedding", "latency_ms": latencyMs, "dimensions": len(vectors[0])})
}

// NOTE: System One 不是 OpenAI 兼容协议，不走 ProviderFactory；Provider 只取 BaseURL 和 APIKey。
func adminPingSystemOne(c *gin.Context, p *models.LLMProviderConfig, modelName string) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()

	start := time.Now()
	err := agent.PingSystemOne(ctx, p, modelName)
	latencyMs := time.Since(start).Milliseconds()
	if err != nil {
		adminConfigLog.Error("ping provider systemone failed", "id", p.ID, "err", err)
		c.JSON(http.StatusBadGateway, gin.H{"ok": false, "mode": "systemone", "error": "System One 测试失败: " + err.Error()})
		return
	}
	adminConfigLog.Info("ping provider systemone ok", "id", p.ID, "latency_ms", latencyMs)
	c.JSON(http.StatusOK, gin.H{"ok": true, "mode": "systemone", "latency_ms": latencyMs})
}

func adminPingImageProvider(c *gin.Context, factory ProviderFactory, p *models.LLMProviderConfig, modelName string, imageViaChat, diffusionMode bool) {
	if modelName == "" {
		c.JSON(http.StatusBadRequest, gin.H{"ok": false, "mode": "image", "error": "请先填写模型名称"})
		return
	}

	provider := factory.NewProvider(p, modelName, 0, 0, false, "none", 0, imageViaChat)
	generator, ok := provider.(llm.ImageGenerator)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"ok": false, "mode": "image", "error": "当前 Provider 不支持图片生成接口，无法测试 Painter 图片模型"})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()

	start := time.Now()
	base64Data, _, err := generator.GenerateImage(ctx, "A simple black and white test icon", llm.ImageOptions{Diffusion: diffusionMode})
	latencyMs := time.Since(start).Milliseconds()
	if err != nil {
		adminConfigLog.Error("ping provider image failed", "id", p.ID, "err", err)
		c.JSON(http.StatusBadGateway, gin.H{"ok": false, "mode": "image", "error": "图片生成测试失败: " + err.Error()})
		return
	}
	if strings.TrimSpace(base64Data) == "" {
		adminConfigLog.Warn("ping provider image empty data", "id", p.ID)
		c.JSON(http.StatusBadGateway, gin.H{"ok": false, "mode": "image", "error": "图片生成测试未返回图片数据"})
		return
	}
	adminConfigLog.Info("ping provider image ok", "id", p.ID, "latency_ms", latencyMs)
	c.JSON(http.StatusOK, gin.H{"ok": true, "mode": "image", "latency_ms": latencyMs})
}
