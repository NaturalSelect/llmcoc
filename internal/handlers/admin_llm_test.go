package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/llmcoc/server/internal/middleware"
	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
)

func adminLLMRouter() *gin.Engine {
	r := gin.New()
	admin := r.Group("/admin/llm", withAuth(1, "admin", "admin"))
	admin.GET("/stats", AdminGetLLMStats)
	admin.DELETE("/stats", AdminResetLLMStats)
	return r
}

func adminSessionContextRouter() *gin.Engine {
	r := gin.New()
	admin := r.Group("/admin", withAuth(1, "admin", "admin"))
	admin.GET("/sessions/:id/context", AdminGetSessionContext)
	return r
}

func TestAdminGetKPDebug(t *testing.T) {
	initTestDB(t)
	sid, host := seedPlayingSession(t)
	path := "/sessions/" + itoa(sid)
	get := func(role, url string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := gin.New()
		r.Use(withAuth(host, "tester", role))
		r.GET("/sessions/:id", GetSession)
		r.GET("/sessions/:id/handbook", GetSessionHandbook)
		r.GET("/admin/sessions/:id/kp-debug", middleware.AdminRequired(), AdminGetKPDebug)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, jsonReq(http.MethodGet, url, nil))
		if w.Code != status {
			t.Fatalf("%s 应返回 %d，实际为 %d：%s", url, status, w.Code, w.Body.String())
		}
		return w
	}
	debugPath := "/admin" + path + "/kp-debug"
	get("admin", "/admin/sessions/abc/kp-debug", http.StatusBadRequest)
	get("admin", "/admin/sessions/9999/kp-debug", http.StatusNotFound)
	empty := get("admin", debugPath, http.StatusOK)
	var snapshot map[string]any
	if err := json.Unmarshal(empty.Body.Bytes(), &snapshot); err != nil || snapshot["kp_hint"] != "" || snapshot["kp_continuity"] != nil || snapshot["progression"] != nil {
		t.Fatalf("尚未留笺的房间应返回空记录：%s", empty.Body.String())
	}

	notes := &models.KeeperContinuity{
		DayPlan:   &models.KeeperDayPlan{Date: "1924-09-03", Text: "私笺：午后站长外出"},
		Plan:      "私笺：若仍在车站，接上回电",
		Adventure: "寻找证人",
		Shift:     "签名不同",
		Threads:   map[string]string{"回电": "午后"},
	}
	progress := &models.SessionProgression{Revealed: map[string]bool{"key": true}, Flags: map[string]bool{"key_found": true}, Visited: map[string]string{"cellar": "从后窗进入"}}
	room := models.GameSession{ID: sid, KPHint: "私笺：候车室", Introspection: "不应返回的内部字段"}
	room.KPContinuity.Data = notes
	room.Progression.Data = progress
	if err := models.DB.Model(&room).Updates(&room).Error; err != nil {
		t.Fatal(err)
	}
	get("user", debugPath, http.StatusForbidden)
	for _, url := range []string{path, path + "/handbook"} {
		body := get("user", url, http.StatusOK).Body.String()
		if strings.Contains(body, "私笺") || strings.Contains(body, "key_found") {
			t.Fatalf("玩家接口泄露调试内容：%s", url)
		}
	}
	w := get("admin", debugPath, http.StatusOK)
	var got struct {
		Scene       string                     `json:"kp_hint"`
		Continuity  *models.KeeperContinuity   `json:"kp_continuity"`
		Progression *models.SessionProgression `json:"progression"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Scene != room.KPHint || !reflect.DeepEqual(got.Continuity, notes) || !reflect.DeepEqual(got.Progression, progress) {
		t.Fatalf("管理员调试信息不完整：%s", w.Body.String())
	}
	if w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), room.Introspection) {
		t.Fatal("调试信息不应包含内部字段，也不应被缓存")
	}
}

func TestAdminGetLLMStats_Empty(t *testing.T) {
	initTestDB(t)
	llm.ResetStats()
	r := adminLLMRouter()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/admin/llm/stats", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp llm.StatsResult
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Overall.Count != 0 {
		t.Fatalf("want empty overall count, got %d", resp.Overall.Count)
	}
}

func TestAdminGetLLMStats_ReflectsPersistedRows(t *testing.T) {
	initTestDB(t)
	llm.ResetStats()
	t.Cleanup(llm.ResetStats)

	if err := models.DB.Create(&models.LLMLatencyStat{
		Role: "writer", Model: "gpt-4o", Method: "chat",
		Count: 4, SumMs: 800, ErrCount: 1, MaxMs: 300,
		PromptTokens: 1000, OutputTokens: 200, CacheReadTokens: 800, CacheCreationTokens: 100,
	}).Error; err != nil {
		t.Fatalf("seed latency stat: %v", err)
	}
	llm.LoadStats()

	r := adminLLMRouter()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/admin/llm/stats", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp llm.StatsResult
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Overall.Count != 4 || resp.Overall.AvgMs != 200 || resp.Overall.ErrCount != 1 {
		t.Fatalf("unexpected overall stats: %+v", resp.Overall)
	}
	if resp.Overall.CacheReadTokens != 800 || resp.Overall.PromptTokens != 1000 {
		t.Fatalf("unexpected overall cache token stats: %+v", resp.Overall)
	}
	if resp.Overall.CacheHitRate != 0.8 {
		t.Fatalf("unexpected overall cache hit rate: got %v, want 0.8", resp.Overall.CacheHitRate)
	}
	if len(resp.ByRole) != 1 || resp.ByRole[0].Key != "writer" {
		t.Fatalf("unexpected by-role stats: %+v", resp.ByRole)
	}
	if resp.ByRole[0].CacheHitRate != 0.8 {
		t.Fatalf("unexpected by-role cache hit rate: got %v, want 0.8", resp.ByRole[0].CacheHitRate)
	}
}

func TestAdminResetLLMStats_ClearsMemoryAndDB(t *testing.T) {
	initTestDB(t)
	llm.ResetStats()

	if err := models.DB.Create(&models.LLMLatencyStat{
		Role: "director", Model: "gpt-4o", Method: "chat", Count: 2, SumMs: 100,
	}).Error; err != nil {
		t.Fatalf("seed latency stat: %v", err)
	}
	llm.LoadStats()

	r := adminLLMRouter()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("DELETE", "/admin/llm/stats", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	if got := llm.Stats().Overall.Count; got != 0 {
		t.Fatalf("memory stats after reset = %d, want 0", got)
	}
	var count int64
	models.DB.Model(&models.LLMLatencyStat{}).Count(&count)
	if count != 0 {
		t.Fatalf("db rows after reset = %d, want 0", count)
	}
}

func TestAdminGetSessionContext_ReturnsAgentTranscriptSummary(t *testing.T) {
	initTestDB(t)
	const sessionID = 42

	turns := []models.TranscriptTurn{
		{Seq: 0, Round: 1, Messages: []models.TranscriptMsg{{Role: "user", Content: "第一轮"}}},
		{Seq: 1, Round: 2, Messages: []models.TranscriptMsg{{Role: "user", Content: "第二轮内容更长一些"}}},
	}
	data := models.TranscriptData{
		NextSeq: 2,
		Stats: []models.TurnCacheStat{
			{Seq: 0, Round: 1, Calls: 1, PromptTokens: 100, CacheReadTokens: 0},
			{Seq: 1, Round: 2, Calls: 1, PromptTokens: 200, CacheReadTokens: 190},
		},
	}
	if err := models.SaveTranscript(sessionID, "director", 1, data, models.TranscriptTurnChanges{Insert: turns}); err != nil {
		t.Fatalf("seed agent transcript: %v", err)
	}

	r := adminSessionContextRouter()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", fmt.Sprintf("/admin/sessions/%d/context", sessionID), nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		Agents []struct {
			AgentKey       string                 `json:"agent_key"`
			Turns          int                    `json:"turns"`
			NextSeq        int                    `json:"next_seq"`
			EstimatedRunes int64                  `json:"estimated_runes"`
			RecentStats    []models.TurnCacheStat `json:"recent_stats"`
		} `json:"agents"`
	}
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(resp.Agents) != 1 {
		t.Fatalf("want 1 agent, got %d: %+v", len(resp.Agents), resp.Agents)
	}
	agent := resp.Agents[0]
	if agent.AgentKey != "director" || agent.Turns != 2 || agent.NextSeq != 2 {
		t.Fatalf("unexpected agent summary: %+v", agent)
	}
	wantRunes := int64(len([]rune("第一轮")) + len([]rune("第二轮内容更长一些")))
	if agent.EstimatedRunes != wantRunes {
		t.Fatalf("estimated runes = %d, want %d", agent.EstimatedRunes, wantRunes)
	}
	if len(agent.RecentStats) != 2 || agent.RecentStats[1].CacheReadTokens != 190 {
		t.Fatalf("unexpected recent stats: %+v", agent.RecentStats)
	}
}

func TestAdminGetSessionContext_NoTranscriptReturnsEmptyList(t *testing.T) {
	initTestDB(t)

	r := adminSessionContextRouter()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/admin/sessions/9999/context", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		Agents []any `json:"agents"`
	}
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(resp.Agents) != 0 {
		t.Fatalf("want empty agents, got %+v", resp.Agents)
	}
}

func TestAdminGetSessionContext_InvalidIDReturnsBadRequest(t *testing.T) {
	initTestDB(t)

	r := adminSessionContextRouter()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/admin/sessions/not-a-number/context", nil))

	if w.Code != http.StatusBadRequest {
		t.Fatalf("want 400, got %d: %s", w.Code, w.Body.String())
	}
}
