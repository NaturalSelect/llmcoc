package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/llmcoc/server/internal/handlers/mocks"
	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
	"go.uber.org/mock/gomock"
)

func adminConfigRouter() *gin.Engine {
	r := gin.New()
	adm := r.Group("/admin/config", withAuth(1, "admin", "admin"))
	adm.GET("/providers", AdminListProviders)
	adm.POST("/providers", AdminCreateProvider)
	adm.PUT("/providers/:id", AdminUpdateProvider)
	adm.DELETE("/providers/:id", AdminDeleteProvider)
	adm.GET("/agents", AdminListAgents)
	adm.PUT("/agents/:role", AdminUpdateAgent)
	adm.POST("/providers/:id/ping", func(c *gin.Context) {
		// Default handler uses real factory; tests override via adminPingProviderWithFactory.
		AdminPingProvider(c)
	})
	return r
}

// ── Provider CRUD ─────────────────────────────────────────────────────────────

func TestAdminListProviders_Empty(t *testing.T) {
	initTestDB(t)
	r := adminConfigRouter()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/admin/config/providers", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	var resp []any
	json.NewDecoder(w.Body).Decode(&resp)
	if len(resp) != 0 {
		t.Errorf("want empty, got %d", len(resp))
	}
}

func TestAdminCreateProvider_Success(t *testing.T) {
	initTestDB(t)
	r := adminConfigRouter()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("POST", "/admin/config/providers", map[string]any{
		"name":     "OpenAI",
		"provider": "openai",
		"api_key":  "sk-test",
		"base_url": "https://api.openai.com/v1",
	}))
	if w.Code != http.StatusCreated {
		t.Fatalf("want 201, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	json.NewDecoder(w.Body).Decode(&resp)
	// API key must NOT be returned.
	if _, ok := resp["api_key"]; ok {
		t.Error("api_key must not appear in response")
	}
	if resp["api_key_set"] != true {
		t.Errorf("api_key_set = %v, want true", resp["api_key_set"])
	}
}

func TestAdminCreateProvider_OpenAIResponses(t *testing.T) {
	initTestDB(t)
	r := adminConfigRouter()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("POST", "/admin/config/providers", map[string]any{
		"name":     "Responses",
		"provider": "openai-responses",
		"api_key":  "sk-test",
		"base_url": "https://api.openai.com/v1",
	}))
	if w.Code != http.StatusCreated {
		t.Fatalf("want 201, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	json.NewDecoder(w.Body).Decode(&resp)
	if resp["provider"] != "openai-responses" {
		t.Errorf("provider = %v, want openai-responses", resp["provider"])
	}
}

func TestAdminCreateProvider_InvalidBody(t *testing.T) {
	initTestDB(t)
	r := adminConfigRouter()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("POST", "/admin/config/providers", map[string]any{
		"provider": "unknown-provider", // invalid oneof
	}))
	if w.Code != http.StatusBadRequest {
		t.Errorf("want 400, got %d", w.Code)
	}
}

func TestAdminUpdateProvider_NotFound(t *testing.T) {
	initTestDB(t)
	r := adminConfigRouter()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("PUT", "/admin/config/providers/9999", map[string]any{
		"name": "New",
	}))
	if w.Code != http.StatusNotFound {
		t.Errorf("want 404, got %d", w.Code)
	}
}

func TestAdminUpdateProvider_MaskedAPIKey(t *testing.T) {
	initTestDB(t)
	pid := seedProvider(t, "OAI")
	r := adminConfigRouter()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("PUT", fmt.Sprintf("/admin/config/providers/%d", pid), map[string]any{
		"name":    "OAI Updated",
		"api_key": "*****", // masked placeholder → must not overwrite real key
	}))
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	var p models.LLMProviderConfig
	models.DB.First(&p, pid)
	if p.APIKey != "test-key" {
		t.Errorf("api_key was overwritten; want 'test-key', got %q", p.APIKey)
	}
}

func TestAdminDeleteProvider_Success(t *testing.T) {
	initTestDB(t)
	pid := seedProvider(t, "ToDelete")
	r := adminConfigRouter()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("DELETE", fmt.Sprintf("/admin/config/providers/%d", pid), nil))
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	var count int64
	models.DB.Model(&models.LLMProviderConfig{}).Count(&count)
	if count != 0 {
		t.Errorf("provider not deleted, count=%d", count)
	}
}

func TestAdminDeleteProvider_InUse(t *testing.T) {
	initTestDB(t)
	pid := seedProvider(t, "Bound")
	// Bind an agent config to the provider.
	models.DB.Create(&models.AgentConfig{
		Role:             "director",
		ProviderConfigID: &pid,
		ModelName:        "gpt-4o",
		IsActive:         true,
	})

	r := adminConfigRouter()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("DELETE", fmt.Sprintf("/admin/config/providers/%d", pid), nil))
	if w.Code != http.StatusBadRequest {
		t.Errorf("want 400 (in-use), got %d", w.Code)
	}
}

// ── Agent Config ──────────────────────────────────────────────────────────────

func TestAdminListAgents(t *testing.T) {
	initTestDB(t)
	r := adminConfigRouter()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/admin/config/agents", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
}

func TestAdminUpdateAgent_InvalidRole(t *testing.T) {
	initTestDB(t)
	r := adminConfigRouter()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("PUT", "/admin/config/agents/bogus-role", map[string]any{
		"model_name": "gpt-4o",
	}))
	if w.Code != http.StatusBadRequest {
		t.Errorf("want 400, got %d", w.Code)
	}
}

func TestAdminUpdateAgent_CreateNew(t *testing.T) {
	initTestDB(t)
	r := adminConfigRouter()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("PUT", "/admin/config/agents/director", map[string]any{
		"model_name":         "gpt-4o",
		"max_tokens":         512,
		"temperature":        0.7,
		"provider_config_id": "", // empty string from JS → treated as nil
	}))
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	var cfg models.AgentConfig
	models.DB.Where("role = ?", "director").First(&cfg)
	if cfg.ModelName != "gpt-4o" {
		t.Errorf("model_name = %q, want gpt-4o", cfg.ModelName)
	}
	if cfg.ProviderConfigID != nil {
		t.Errorf("provider_config_id should be nil when empty string is sent")
	}
}

func TestAdminUpdateAgent_UpdateExisting(t *testing.T) {
	initTestDB(t)
	pid := seedProvider(t, "GPT")
	// Pre-create agent config.
	models.DB.Create(&models.AgentConfig{
		Role:      models.AgentRoleChore,
		ModelName: "old-model",
		IsActive:  true,
	})

	r := adminConfigRouter()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("PUT", "/admin/config/agents/chore", map[string]any{
		"model_name":         "new-model",
		"provider_config_id": float64(pid),
	}))
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	var cfg models.AgentConfig
	models.DB.Where("role = ?", models.AgentRoleChore).First(&cfg)
	if cfg.ModelName != "new-model" {
		t.Errorf("model_name = %q, want new-model", cfg.ModelName)
	}
	if cfg.ProviderConfigID == nil || *cfg.ProviderConfigID != pid {
		t.Errorf("provider_config_id = %v, want %d", cfg.ProviderConfigID, pid)
	}
}

// ── Ping ──────────────────────────────────────────────────────────────────────

func TestAdminPingProvider_NotFound(t *testing.T) {
	initTestDB(t)
	r := gin.New()
	r.POST("/admin/config/providers/:id/ping", withAuth(1, "admin", "admin"), func(c *gin.Context) {
		adminPingProviderWithFactory(c, DefaultProviderFactory)
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("POST", "/admin/config/providers/9999/ping", nil))
	if w.Code != http.StatusNotFound {
		t.Errorf("want 404, got %d", w.Code)
	}
}

func TestAdminPingProvider_Success(t *testing.T) {
	initTestDB(t)
	pid := seedProvider(t, "Pingable")

	ctrl := gomock.NewController(t)
	mockProv := mocks.NewMockProvider(ctrl)
	mockProv.EXPECT().Chat(gomock.Any(), gomock.Any(), gomock.Any()).Return("pong", nil)

	mockFac := mocks.NewMockProviderFactory(ctrl)
	mockFac.EXPECT().NewProvider(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(mockProv)

	r := gin.New()
	r.POST("/admin/config/providers/:id/ping", withAuth(1, "admin", "admin"), func(c *gin.Context) {
		adminPingProviderWithFactory(c, mockFac)
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("POST", fmt.Sprintf("/admin/config/providers/%d/ping", pid), map[string]any{
		"model_name": "gpt-4o-mini",
	}))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	json.NewDecoder(w.Body).Decode(&resp)
	if resp["ok"] != true {
		t.Errorf("ok = %v, want true", resp["ok"])
	}
	if resp["mode"] != "chat" {
		t.Errorf("mode = %v, want chat", resp["mode"])
	}
}

func TestAdminPingProvider_LLMError(t *testing.T) {
	initTestDB(t)
	pid := seedProvider(t, "Broken")

	ctrl := gomock.NewController(t)
	mockProv := mocks.NewMockProvider(ctrl)
	mockProv.EXPECT().Chat(gomock.Any(), gomock.Any(), gomock.Any()).Return("", errors.New("connection refused"))

	mockFac := mocks.NewMockProviderFactory(ctrl)
	mockFac.EXPECT().NewProvider(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		Return(mockProv)

	r := gin.New()
	r.POST("/admin/config/providers/:id/ping", withAuth(1, "admin", "admin"), func(c *gin.Context) {
		adminPingProviderWithFactory(c, mockFac)
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("POST", fmt.Sprintf("/admin/config/providers/%d/ping", pid), nil))

	if w.Code != http.StatusBadGateway {
		t.Errorf("want 502, got %d", w.Code)
	}
	var resp map[string]any
	json.NewDecoder(w.Body).Decode(&resp)
	if resp["ok"] != false {
		t.Errorf("ok = %v, want false", resp["ok"])
	}
	if resp["mode"] != "chat" {
		t.Errorf("mode = %v, want chat", resp["mode"])
	}
}

func TestAdminPingProvider_UsesResponsesWebSocket(t *testing.T) {
	initTestDB(t)
	requests := make(chan map[string]any, 1)
	upgrader := websocket.Upgrader{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/responses" {
			t.Errorf("expected WebSocket upgrade at /v1/responses, got %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		var frame map[string]any
		if err := conn.ReadJSON(&frame); err != nil {
			t.Error(err)
			return
		}
		requests <- frame
		for _, event := range []string{
			`{"type":"response.output_item.added","output_index":0,"item":{"id":"msg_ping","type":"message","role":"assistant","status":"in_progress","content":[]}}`,
			`{"type":"response.output_text.delta","output_index":0,"content_index":0,"item_id":"msg_ping","delta":"pong"}`,
			`{"type":"response.completed","response":{"id":"resp_ping","status":"completed","output":[{"id":"msg_ping","type":"message","role":"assistant","content":[{"type":"output_text","text":"pong"}]}]}}`,
		} {
			if err := conn.WriteMessage(websocket.TextMessage, []byte(event)); err != nil {
				t.Error(err)
				return
			}
		}
	}))
	defer upstream.Close()
	provider := models.LLMProviderConfig{Name: "Responses ping", Provider: "openai-responses", BaseURL: upstream.URL + "/v1", APIKey: "test-key"}
	if err := models.DB.Create(&provider).Error; err != nil {
		t.Fatal(err)
	}

	r := adminConfigRouter()
	path := fmt.Sprintf("/admin/config/providers/%d/ping", provider.ID)
	body := map[string]any{"model_name": "gpt-5", "mode": "chat", "role": "director", "responses_fast": true, "responses_continuation": true}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("POST", path, body))
	if w.Code != http.StatusOK {
		t.Fatalf("expected successful Responses probe, got %d: %s", w.Code, w.Body.String())
	}
	select {
	case frame := <-requests:
		if frame["type"] != "response.create" || frame["store"] != false || frame["service_tier"] != "fast" {
			t.Fatalf("unexpected ping frame: %v", frame)
		}
	default:
		t.Fatal("ping did not use WebSocket")
	}

	body["role"] = "parser"
	w = httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("POST", path, body))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("one-shot role must reject continuation: %d %s", w.Code, w.Body.String())
	}
}

type fakeImageProvider struct {
	base64Data string
	mimeType   string
	err        error
	called     bool
	prompt     string
	opts       llm.ImageOptions
	chatCalled bool
}

func (p *fakeImageProvider) Chat(ctx context.Context, cacheKey string, messages []llm.ChatMessage) (string, error) {
	p.chatCalled = true
	return "pong", nil
}

func (p *fakeImageProvider) ChatStream(ctx context.Context, cacheKey string, messages []llm.ChatMessage, _ []llm.ToolDefinition) (<-chan string, <-chan error, error) {
	return nil, nil, nil
}

func (p *fakeImageProvider) JsonChat(ctx context.Context, cacheKey string, messages []llm.ChatMessage) (string, error) {
	return "{}", nil
}

func (p *fakeImageProvider) ChatWithTools(ctx context.Context, cacheKey string, messages []llm.ChatMessage, tools []llm.ToolDefinition) (llm.ToolChatResult, error) {
	return llm.ToolChatResult{}, nil
}

func (p *fakeImageProvider) GenerateImage(ctx context.Context, prompt string, opts llm.ImageOptions) (string, string, error) {
	p.called = true
	p.prompt = prompt
	p.opts = opts
	return p.base64Data, p.mimeType, p.err
}

func TestAdminPingProvider_ImageSuccess(t *testing.T) {
	initTestDB(t)
	pid := seedProvider(t, "Painter")

	ctrl := gomock.NewController(t)
	imageProv := &fakeImageProvider{base64Data: "ZmFrZS1pbWFnZQ==", mimeType: "image/png"}
	mockFac := mocks.NewMockProviderFactory(ctrl)
	mockFac.EXPECT().NewProvider(gomock.Any(), "dall-e-3", 0, float32(0), false, "none", 0, false).Return(imageProv)

	r := gin.New()
	r.POST("/admin/config/providers/:id/ping", withAuth(1, "admin", "admin"), func(c *gin.Context) {
		adminPingProviderWithFactory(c, mockFac)
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("POST", fmt.Sprintf("/admin/config/providers/%d/ping", pid), map[string]any{
		"model_name": "dall-e-3",
		"role":       "painter",
	}))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	if !imageProv.called {
		t.Fatal("GenerateImage was not called")
	}
	if imageProv.chatCalled {
		t.Fatal("Chat must not be called for image ping")
	}
	if imageProv.prompt != "A simple black and white test icon" || imageProv.opts != (llm.ImageOptions{}) {
		t.Fatalf("GenerateImage prompt/opts = %q/%+v", imageProv.prompt, imageProv.opts)
	}
	if strings.Contains(w.Body.String(), imageProv.base64Data) {
		t.Fatal("response must not contain generated image base64")
	}
	var resp map[string]any
	json.NewDecoder(w.Body).Decode(&resp)
	if resp["ok"] != true {
		t.Errorf("ok = %v, want true", resp["ok"])
	}
	if resp["mode"] != "image" {
		t.Errorf("mode = %v, want image", resp["mode"])
	}
	if _, ok := resp["base64"]; ok {
		t.Fatal("response must not include base64 field")
	}
}

func TestAdminPingProvider_ImageRequiresModel(t *testing.T) {
	initTestDB(t)
	pid := seedProvider(t, "Painter")

	ctrl := gomock.NewController(t)
	mockFac := mocks.NewMockProviderFactory(ctrl)

	r := gin.New()
	r.POST("/admin/config/providers/:id/ping", withAuth(1, "admin", "admin"), func(c *gin.Context) {
		adminPingProviderWithFactory(c, mockFac)
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("POST", fmt.Sprintf("/admin/config/providers/%d/ping", pid), map[string]any{
		"role": "painter",
	}))

	if w.Code != http.StatusBadRequest {
		t.Fatalf("want 400, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	json.NewDecoder(w.Body).Decode(&resp)
	if resp["ok"] != false || resp["mode"] != "image" {
		t.Fatalf("unexpected response: %#v", resp)
	}
	if !strings.Contains(fmt.Sprint(resp["error"]), "请先填写模型名称") {
		t.Fatalf("error = %v, want model hint", resp["error"])
	}
}

func TestAdminPingProvider_ImageUnsupported(t *testing.T) {
	initTestDB(t)
	pid := seedProvider(t, "TextOnly")

	ctrl := gomock.NewController(t)
	mockProv := mocks.NewMockProvider(ctrl)
	mockFac := mocks.NewMockProviderFactory(ctrl)
	mockFac.EXPECT().NewProvider(gomock.Any(), "dall-e-3", 0, float32(0), false, "none", 0, false).Return(mockProv)

	r := gin.New()
	r.POST("/admin/config/providers/:id/ping", withAuth(1, "admin", "admin"), func(c *gin.Context) {
		adminPingProviderWithFactory(c, mockFac)
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("POST", fmt.Sprintf("/admin/config/providers/%d/ping", pid), map[string]any{
		"model_name": "dall-e-3",
		"mode":       "image",
	}))

	if w.Code != http.StatusBadRequest {
		t.Fatalf("want 400, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	json.NewDecoder(w.Body).Decode(&resp)
	if resp["ok"] != false {
		t.Errorf("ok = %v, want false", resp["ok"])
	}
	if resp["mode"] != "image" {
		t.Errorf("mode = %v, want image", resp["mode"])
	}
	if !strings.Contains(fmt.Sprint(resp["error"]), "不支持图片生成接口") {
		t.Fatalf("error = %v, want unsupported image hint", resp["error"])
	}
}

// NOTE: 编译期确认测试替身满足对应接口。
var _ llm.Provider = (*mocks.MockProvider)(nil)
var _ llm.Provider = (*fakeImageProvider)(nil)
var _ llm.ImageGenerator = (*fakeImageProvider)(nil)

// TestAdminUpdateAgent_TranslatorRejected 验证已移除的 translator 角色不再被接受，
// 避免管理员再写入无人读取的配置行。
func TestAdminUpdateAgent_TranslatorRejected(t *testing.T) {
	initTestDB(t)
	r := adminConfigRouter()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("PUT", "/admin/config/agents/translator", map[string]any{
		"model_name":     "gpt-4o",
		"max_tokens":     2000,
		"temperature":    0.7,
		"thinking_level": "low",
	}))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("translator should be rejected, got %d: %s", w.Code, w.Body.String())
	}
	var count int64
	models.DB.Model(&models.AgentConfig{}).Where("role = ?", "translator").Count(&count)
	if count != 0 {
		t.Errorf("translator AgentConfig rows = %d, want 0", count)
	}
}

func TestAdminUpdateAgent_RetiredRolesRejected(t *testing.T) {
	initTestDB(t)
	r := adminConfigRouter()
	for _, role := range []string{"npc", "npc_nsfw", "dramaturg", "writer", "writer_nsfw"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, jsonReq("PUT", "/admin/config/agents/"+role, map[string]any{
			"model_name":     "gpt-4o",
			"max_tokens":     2000,
			"temperature":    0.7,
			"thinking_level": "low",
		}))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("%s should be rejected, got %d: %s", role, w.Code, w.Body.String())
		}
		var count int64
		models.DB.Model(&models.AgentConfig{}).Where("role = ?", role).Count(&count)
		if count != 0 {
			t.Errorf("%s AgentConfig rows = %d, want 0", role, count)
		}
	}
}

func TestAdminUpdateAgent_ThinkingBudgetTokens(t *testing.T) {
	tests := []struct {
		name       string
		budget     int
		wantStatus int
	}{
		{"zero means adaptive", 0, http.StatusOK},
		{"valid fixed budget", 2048, http.StatusOK},
		{"below anthropic minimum", 512, http.StatusBadRequest},
		{"not below max_tokens", 4096, http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			initTestDB(t)
			r := adminConfigRouter()
			w := httptest.NewRecorder()
			r.ServeHTTP(w, jsonReq("PUT", "/admin/config/agents/director", map[string]any{
				"model_name":             "claude-haiku-4-5",
				"max_tokens":             4096,
				"thinking_level":         "low",
				"thinking_budget_tokens": tt.budget,
			}))
			if w.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d: %s", w.Code, tt.wantStatus, w.Body.String())
			}
			if tt.wantStatus != http.StatusOK {
				return
			}
			var cfg models.AgentConfig
			if err := models.DB.Where("role = ?", "director").First(&cfg).Error; err != nil {
				t.Fatalf("director AgentConfig not found: %v", err)
			}
			if cfg.ThinkingBudgetTokens != tt.budget {
				t.Errorf("thinking_budget_tokens = %d, want %d", cfg.ThinkingBudgetTokens, tt.budget)
			}
		})
	}
}

// TestAdminUpdateAgent_DiffusionModeRoundTrip 覆盖 diffusion_mode 在创建分支与更新分支都能落库，
// 以及与 image_via_chat 同时开启时被拒绝且不落库。
func TestAdminUpdateAgent_DiffusionModeRoundTrip(t *testing.T) {
	initTestDB(t)
	r := adminConfigRouter()

	put := func(body map[string]any) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, jsonReq("PUT", "/admin/config/agents/painter", body))
		return w
	}
	storedDiffusion := func() bool {
		var cfg models.AgentConfig
		if err := models.DB.Where("role = ?", "painter").First(&cfg).Error; err != nil {
			t.Fatalf("painter AgentConfig not found: %v", err)
		}
		return cfg.DiffusionMode
	}

	if w := put(map[string]any{"model_name": "nai-diffusion-4-5-full", "diffusion_mode": true, "is_active": true}); w.Code != http.StatusOK {
		t.Fatalf("create PUT want 200, got %d: %s", w.Code, w.Body.String())
	}
	if !storedDiffusion() {
		t.Fatal("DB: DiffusionMode = false after create, want true")
	}

	if w := put(map[string]any{"model_name": "nai-diffusion-4-5-full", "diffusion_mode": false, "is_active": true}); w.Code != http.StatusOK {
		t.Fatalf("update PUT want 200, got %d: %s", w.Code, w.Body.String())
	}
	if storedDiffusion() {
		t.Fatal("DB: DiffusionMode = true after update, want false")
	}

	w := put(map[string]any{"model_name": "x", "diffusion_mode": true, "image_via_chat": true, "is_active": true})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("both switches want 400, got %d: %s", w.Code, w.Body.String())
	}
	if storedDiffusion() {
		t.Fatal("DB: rejected request must not persist diffusion_mode")
	}
}

func TestAdminUpdateAgent_ResponsesSettings(t *testing.T) {
	initTestDB(t)
	r := adminConfigRouter()
	responses := models.LLMProviderConfig{Name: "Responses", Provider: "openai-responses", APIKey: "test-key"}
	if err := models.DB.Create(&responses).Error; err != nil {
		t.Fatal(err)
	}
	other := seedProvider(t, "Chat completions")
	put := func(role string, body map[string]any, status int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, jsonReq("PUT", "/admin/config/agents/"+role, body))
		if w.Code != status {
			t.Fatalf("PUT %s: got %d, want %d: %s", role, w.Code, status, w.Body.String())
		}
		return w
	}
	assertFlags := func(role string, fast, continuation bool) {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, jsonReq("GET", "/admin/config/agents", nil))
		var configs []models.AgentConfig
		if err := json.NewDecoder(w.Body).Decode(&configs); err != nil {
			t.Fatal(err)
		}
		for _, cfg := range configs {
			if string(cfg.Role) == role {
				if cfg.ResponsesFast != fast || cfg.ResponsesContinuation != continuation {
					t.Fatalf("%s flags = (%t, %t), want (%t, %t)", role, cfg.ResponsesFast, cfg.ResponsesContinuation, fast, continuation)
				}
				return
			}
		}
		t.Fatalf("Agent %s is missing", role)
	}
	put("director", map[string]any{"provider_config_id": responses.ID, "responses_fast": true}, http.StatusOK)
	assertFlags("director", true, false)
	put("lawyer", map[string]any{"provider_config_id": responses.ID, "responses_continuation": true}, http.StatusOK)
	assertFlags("lawyer", false, true)
	put("director", map[string]any{"provider_config_id": responses.ID, "responses_fast": true, "responses_continuation": true}, http.StatusOK)
	assertFlags("director", true, true)
	assertFlags("lawyer", false, true)

	for _, invalid := range []struct {
		role string
		body map[string]any
	}{
		{"director", map[string]any{"provider_config_id": responses.ID, "responses_fast": "true"}},
		{"director", map[string]any{"provider_config_id": responses.ID, "responses_continuation": nil}},
		{"director", map[string]any{"provider_config_id": other, "responses_fast": true}},
		{"director", map[string]any{"provider_config_id": responses.ID + other + 100, "responses_continuation": true}},
		{"director", map[string]any{"responses_continuation": true}},
		{"painter", map[string]any{"provider_config_id": responses.ID, "responses_fast": true}},
		{"parser", map[string]any{"provider_config_id": responses.ID, "responses_continuation": true}},
	} {
		put(invalid.role, invalid.body, http.StatusBadRequest)
	}
	assertFlags("director", true, true)
	put("parser", map[string]any{"provider_config_id": responses.ID, "responses_fast": true}, http.StatusOK)
	assertFlags("parser", true, false)

	put("director", map[string]any{"provider_config_id": responses.ID, "responses_fast": false, "responses_continuation": false}, http.StatusOK)
	assertFlags("director", false, false)
	put("lawyer", map[string]any{"provider_config_id": other}, http.StatusOK)
	assertFlags("lawyer", false, false)
}

func TestKeeperImageConsent(t *testing.T) {
	initTestDB(t)
	r := adminConfigRouter()
	for _, tc := range []struct {
		role   string
		flag   any
		status int
	}{
		{"director", true, 200}, {"director_nsfw", true, 200}, {"director", false, 200},
		{"director", "true", 400}, {"compiler", true, 400}, {"painter", true, 400},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, jsonReq("PUT", "/admin/config/agents/"+tc.role, map[string]any{"model_name": "test", "supports_image_input": tc.flag}))
		if w.Code != tc.status {
			t.Fatalf("%s 的图片输入 %v 返回 %d: %s", tc.role, tc.flag, w.Code, w.Body.String())
		}
		if w.Code == 200 {
			var cfg models.AgentConfig
			if err := models.DB.Where("role = ?", tc.role).First(&cfg).Error; err != nil || cfg.SupportsImageInput != tc.flag {
				t.Fatalf("未保存 %s 的图片授权: %v", tc.role, err)
			}
		}
	}
}

func TestAdminUpdateAgent_SupportsPDFInput(t *testing.T) {
	initTestDB(t)
	r := adminConfigRouter()
	for _, tc := range []struct {
		flag any
		want bool
		code int
	}{
		{true, true, http.StatusOK},
		{"true", true, http.StatusBadRequest},
		{false, false, http.StatusOK},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, jsonReq("PUT", "/admin/config/agents/compiler", map[string]any{
			"model_name": "pdf-model", "supports_pdf_input": tc.flag,
		}))
		if w.Code != tc.code {
			t.Fatalf("flag %v: status %d: %s", tc.flag, w.Code, w.Body.String())
		}
		var cfg models.AgentConfig
		if err := models.DB.Where("role = ?", models.AgentRoleCompiler).First(&cfg).Error; err != nil {
			t.Fatal(err)
		}
		if cfg.SupportsPDFInput != tc.want {
			t.Fatalf("stored PDF capability = %t, want %t", cfg.SupportsPDFInput, tc.want)
		}
	}
}

func TestAdminPingProvider_DiffusionImagePassesOptions(t *testing.T) {
	initTestDB(t)
	pid := seedProvider(t, "Painter")

	ctrl := gomock.NewController(t)
	imageProv := &fakeImageProvider{base64Data: "ZmFrZS1pbWFnZQ==", mimeType: "image/png"}
	mockFac := mocks.NewMockProviderFactory(ctrl)
	mockFac.EXPECT().NewProvider(gomock.Any(), "nai-diffusion-4-5-full", 0, float32(0), false, "none", 0, false).Return(imageProv)

	r := gin.New()
	r.POST("/admin/config/providers/:id/ping", withAuth(1, "admin", "admin"), func(c *gin.Context) {
		adminPingProviderWithFactory(c, mockFac)
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("POST", fmt.Sprintf("/admin/config/providers/%d/ping", pid), map[string]any{
		"model_name":     "nai-diffusion-4-5-full",
		"role":           "painter",
		"diffusion_mode": true,
	}))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	if !imageProv.opts.Diffusion {
		t.Fatalf("GenerateImage opts = %+v, want Diffusion=true", imageProv.opts)
	}
}

// TestAdminUpdateAgent_PainterNSFWRoleAccepted 覆盖 painter_nsfw 是合法角色,且 diffusion_mode 同样可落库。
func TestAdminUpdateAgent_PainterNSFWRoleAccepted(t *testing.T) {
	initTestDB(t)
	r := adminConfigRouter()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("PUT", "/admin/config/agents/painter_nsfw", map[string]any{
		"model_name":     "nai-diffusion-4-5-full",
		"diffusion_mode": true,
		"is_active":      true,
	}))
	if w.Code != http.StatusOK {
		t.Fatalf("PUT painter_nsfw want 200, got %d: %s", w.Code, w.Body.String())
	}

	var cfg models.AgentConfig
	if err := models.DB.Where("role = ?", "painter_nsfw").First(&cfg).Error; err != nil {
		t.Fatalf("painter_nsfw AgentConfig not found: %v", err)
	}
	if !cfg.DiffusionMode || cfg.ModelName != "nai-diffusion-4-5-full" {
		t.Fatalf("stored config = %+v", cfg)
	}
}

// TestAdminUpdateAgent_PainterHQRoleAccepted 覆盖 painter_hq 是合法角色,且 diffusion_mode 同样可落库。
func TestAdminUpdateAgent_PainterHQRoleAccepted(t *testing.T) {
	initTestDB(t)
	r := adminConfigRouter()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("PUT", "/admin/config/agents/painter_hq", map[string]any{
		"model_name":     "gpt-image-1",
		"diffusion_mode": true,
		"is_active":      true,
	}))
	if w.Code != http.StatusOK {
		t.Fatalf("PUT painter_hq want 200, got %d: %s", w.Code, w.Body.String())
	}

	var cfg models.AgentConfig
	if err := models.DB.Where("role = ?", "painter_hq").First(&cfg).Error; err != nil {
		t.Fatalf("painter_hq AgentConfig not found: %v", err)
	}
	if !cfg.DiffusionMode || cfg.ModelName != "gpt-image-1" || !cfg.IsActive {
		t.Fatalf("stored config = %+v", cfg)
	}
}

// TestAdminUpdateAgent_DirectorNSFWRoleAccepted 覆盖 director_nsfw 是合法角色：创建分支与更新分支都能落库，
// 包括单独填写的 context_window 和 is_active。
func TestAdminUpdateAgent_DirectorNSFWRoleAccepted(t *testing.T) {
	initTestDB(t)
	r := adminConfigRouter()

	// 创建分支：director_nsfw 行不存在。
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("PUT", "/admin/config/agents/director_nsfw", map[string]any{
		"model_name":     "gpt-4o",
		"context_window": 64000,
		"is_active":      true,
	}))
	if w.Code != http.StatusOK {
		t.Fatalf("create PUT director_nsfw want 200, got %d: %s", w.Code, w.Body.String())
	}
	var cfg models.AgentConfig
	if err := models.DB.Where("role = ?", "director_nsfw").First(&cfg).Error; err != nil {
		t.Fatalf("director_nsfw AgentConfig not found: %v", err)
	}
	if cfg.ModelName != "gpt-4o" || cfg.ContextWindow != 64000 || !cfg.IsActive {
		t.Fatalf("created config = %+v", cfg)
	}

	// 更新分支：行已存在，关闭启用开关。
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, jsonReq("PUT", "/admin/config/agents/director_nsfw", map[string]any{
		"model_name":     "gpt-4o-mini",
		"context_window": 32000,
		"is_active":      false,
	}))
	if w2.Code != http.StatusOK {
		t.Fatalf("update PUT director_nsfw want 200, got %d: %s", w2.Code, w2.Body.String())
	}
	if err := models.DB.Where("role = ?", "director_nsfw").First(&cfg).Error; err != nil {
		t.Fatalf("director_nsfw AgentConfig not found after update: %v", err)
	}
	if cfg.ModelName != "gpt-4o-mini" || cfg.ContextWindow != 32000 || cfg.IsActive {
		t.Fatalf("updated config = %+v", cfg)
	}
}

// TestAdminUpdateAgent_DiffusionTranslatorRoleAccepted 覆盖 diffusion_translator 是合法角色并可落库。
func TestAdminUpdateAgent_DiffusionTranslatorRoleAccepted(t *testing.T) {
	initTestDB(t)
	r := adminConfigRouter()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("PUT", "/admin/config/agents/diffusion_translator", map[string]any{
		"model_name":  "gpt-4o-mini",
		"temperature": 0.2,
		"is_active":   true,
	}))
	if w.Code != http.StatusOK {
		t.Fatalf("PUT diffusion_translator want 200, got %d: %s", w.Code, w.Body.String())
	}

	var cfg models.AgentConfig
	if err := models.DB.Where("role = ?", "diffusion_translator").First(&cfg).Error; err != nil {
		t.Fatalf("diffusion_translator AgentConfig not found: %v", err)
	}
	if cfg.ModelName != "gpt-4o-mini" || !cfg.IsActive {
		t.Fatalf("stored config = %+v", cfg)
	}
}

func TestAdminPingProvider_PainterNSFWUsesImageMode(t *testing.T) {
	initTestDB(t)
	pid := seedProvider(t, "Painter")

	ctrl := gomock.NewController(t)
	imageProv := &fakeImageProvider{base64Data: "ZmFrZS1pbWFnZQ==", mimeType: "image/png"}
	mockFac := mocks.NewMockProviderFactory(ctrl)
	mockFac.EXPECT().NewProvider(gomock.Any(), "dall-e-3", 0, float32(0), false, "none", 0, false).Return(imageProv)

	r := gin.New()
	r.POST("/admin/config/providers/:id/ping", withAuth(1, "admin", "admin"), func(c *gin.Context) {
		adminPingProviderWithFactory(c, mockFac)
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("POST", fmt.Sprintf("/admin/config/providers/%d/ping", pid), map[string]any{
		"model_name": "dall-e-3",
		"role":       "painter_nsfw",
	}))
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	if !imageProv.called || imageProv.chatCalled {
		t.Fatalf("painter_nsfw ping must use image generation, called=%v chatCalled=%v", imageProv.called, imageProv.chatCalled)
	}
}

func TestAdminPingProvider_PainterHQUsesImageMode(t *testing.T) {
	initTestDB(t)
	pid := seedProvider(t, "Painter")

	ctrl := gomock.NewController(t)
	imageProv := &fakeImageProvider{base64Data: "ZmFrZS1pbWFnZQ==", mimeType: "image/png"}
	mockFac := mocks.NewMockProviderFactory(ctrl)
	mockFac.EXPECT().NewProvider(gomock.Any(), "gpt-image-1", 0, float32(0), false, "none", 0, false).Return(imageProv)

	r := gin.New()
	r.POST("/admin/config/providers/:id/ping", withAuth(1, "admin", "admin"), func(c *gin.Context) {
		adminPingProviderWithFactory(c, mockFac)
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("POST", fmt.Sprintf("/admin/config/providers/%d/ping", pid), map[string]any{
		"model_name": "gpt-image-1",
		"role":       "painter_hq",
	}))
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	if !imageProv.called || imageProv.chatCalled {
		t.Fatalf("painter_hq ping must use image generation, called=%v chatCalled=%v", imageProv.called, imageProv.chatCalled)
	}
}

func TestAdminUpdateAgent_ImageViaChatRoundTrip(t *testing.T) {
	initTestDB(t)
	r := adminConfigRouter()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("PUT", "/admin/config/agents/painter", map[string]any{
		"model_name":     "gpt-image-1",
		"image_via_chat": true,
		"is_active":      true,
	}))
	if w.Code != http.StatusOK {
		t.Fatalf("PUT want 200, got %d: %s", w.Code, w.Body.String())
	}
	t.Logf("PUT response: %s", w.Body.String())

	var cfg models.AgentConfig
	models.DB.Where("role = ?", "painter").First(&cfg)
	if !cfg.ImageViaChat {
		t.Fatalf("DB: ImageViaChat = false, want true after PUT")
	}

	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, jsonReq("GET", "/admin/config/agents", nil))
	t.Logf("GET response: %s", w2.Body.String())
	if w2.Code != http.StatusOK {
		t.Fatalf("GET want 200, got %d", w2.Code)
	}
}

// TestAdminUpdateAgent_ContextWindowRoundTrip 覆盖 context_window 在创建分支
// （agentCfg 字面量）与更新分支（updates map）两条路径都能正确落库，且未显式传值
// 时不会意外写成非零默认值（0 = 不整体裁剪历史）。
func TestAdminUpdateAgent_ContextWindowRoundTrip(t *testing.T) {
	initTestDB(t)
	r := adminConfigRouter()

	// 创建分支：首次 PUT 时 director 行不存在，走 agentCfg 字面量。
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("PUT", "/admin/config/agents/director", map[string]any{
		"model_name":     "gpt-4o",
		"context_window": 128000,
	}))
	if w.Code != http.StatusOK {
		t.Fatalf("create PUT want 200, got %d: %s", w.Code, w.Body.String())
	}
	var cfg models.AgentConfig
	models.DB.Where("role = ?", "director").First(&cfg)
	if cfg.ContextWindow != 128000 {
		t.Fatalf("create: ContextWindow = %d, want 128000", cfg.ContextWindow)
	}

	// 更新分支：director 行已存在，走 updates map；不传 context_window 时应回落为 0，
	// 而不是保留上一次的值——与 max_tokens 等其他数值字段的既有语义一致。
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, jsonReq("PUT", "/admin/config/agents/director", map[string]any{
		"model_name": "gpt-4o",
	}))
	if w2.Code != http.StatusOK {
		t.Fatalf("update PUT want 200, got %d: %s", w2.Code, w2.Body.String())
	}
	models.DB.Where("role = ?", "director").First(&cfg)
	if cfg.ContextWindow != 0 {
		t.Fatalf("update without context_window: ContextWindow = %d, want 0", cfg.ContextWindow)
	}
}
