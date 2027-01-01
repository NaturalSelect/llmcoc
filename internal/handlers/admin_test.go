package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/agent"
	"github.com/llmcoc/server/internal/services/rulebook"
)

func adminRouter() *gin.Engine {
	r := gin.New()
	admin := r.Group("/admin", withAuth(1, "admin", "admin"))
	admin.GET("/users", AdminListUsers)
	admin.GET("/scenarios", AdminListScenarios)
	admin.GET("/scenarios/:id/generation-log", AdminGetScenarioGenerationLog)
	admin.POST("/recharge", AdminRechargeCoins)
	admin.PUT("/users/:id/role", AdminSetRole)
	admin.GET("/recharge/history", AdminGetRechargeHistory)
	admin.GET("/users/:id/characters", AdminListUserCharacters)
	admin.POST("/shop/items", AdminCreateShopItem)
	admin.DELETE("/shop/items/:id", AdminDeleteShopItem)
	admin.GET("/cache/entry", AdminGetCacheEntry)
	admin.POST("/sessions/end-all", AdminEndAllSessions)
	return r
}

func TestAdminListUsers_Empty(t *testing.T) {
	initTestDB(t)
	r := adminRouter()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/admin/users", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	var resp PaginatedResponse[models.User]
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(resp.Items) != 0 {
		t.Errorf("want empty list, got %d items", len(resp.Items))
	}
	if resp.Total != 0 {
		t.Errorf("total = %d, want 0", resp.Total)
	}
}

func TestAdminListUsers_HasUsers(t *testing.T) {
	initTestDB(t)
	seedUser(t, "alice", "user", 0, 3)
	seedUser(t, "bob", "user", 0, 3)
	r := adminRouter()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/admin/users", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	var resp PaginatedResponse[models.User]
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(resp.Items) != 2 {
		t.Errorf("want 2 users, got %d", len(resp.Items))
	}
	if resp.Total != 2 {
		t.Errorf("total = %d, want 2", resp.Total)
	}
}

func TestAdminListUsers_PaginatesSecondPage(t *testing.T) {
	initTestDB(t)
	for i := 1; i <= 25; i++ {
		seedUser(t, fmt.Sprintf("user%02d", i), "user", 0, 3)
	}
	r := adminRouter()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/admin/users?page=2&page_size=20", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	var resp PaginatedResponse[models.User]
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(resp.Items) != 5 {
		t.Errorf("want 5 items, got %d", len(resp.Items))
	}
	if resp.Total != 25 || resp.TotalPages != 2 {
		t.Errorf("total=%d totalPages=%d, want 25/2", resp.Total, resp.TotalPages)
	}
}

func TestAdminListScenarios_Empty(t *testing.T) {
	initTestDB(t)
	r := adminRouter()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/admin/scenarios", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp AdminScenarioListResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(resp.Items) != 0 {
		t.Errorf("want empty items, got %d", len(resp.Items))
	}
	if resp.Total != 0 {
		t.Errorf("total = %d, want 0", resp.Total)
	}
	if resp.Page != 1 || resp.PageSize != 20 || resp.TotalPages != 1 {
		t.Errorf("pagination = page %d size %d totalPages %d, want 1/20/1", resp.Page, resp.PageSize, resp.TotalPages)
	}
}

func TestAdminListScenarios_PaginatesFirstPage(t *testing.T) {
	initTestDB(t)
	for i := 1; i <= 25; i++ {
		seedScenario(t, fmt.Sprintf("Scenario %02d", i))
	}
	r := adminRouter()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/admin/scenarios?page=1&page_size=10", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp AdminScenarioListResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(resp.Items) != 10 {
		t.Errorf("want 10 items, got %d", len(resp.Items))
	}
	if resp.Total != 25 {
		t.Errorf("total = %d, want 25", resp.Total)
	}
	if resp.TotalPages != 3 {
		t.Errorf("total_pages = %d, want 3", resp.TotalPages)
	}
	if resp.Page != 1 || resp.PageSize != 10 {
		t.Errorf("pagination = page %d size %d, want 1/10", resp.Page, resp.PageSize)
	}
}

func TestAdminListScenarios_PaginatesThirdPage(t *testing.T) {
	initTestDB(t)
	for i := 1; i <= 25; i++ {
		seedScenario(t, fmt.Sprintf("Scenario %02d", i))
	}
	r := adminRouter()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/admin/scenarios?page=3&page_size=10", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp AdminScenarioListResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(resp.Items) != 5 {
		t.Errorf("want 5 items, got %d", len(resp.Items))
	}
	if resp.Total != 25 {
		t.Errorf("total = %d, want 25", resp.Total)
	}
	if resp.TotalPages != 3 {
		t.Errorf("total_pages = %d, want 3", resp.TotalPages)
	}
}

func TestAdminListScenarios_ExcludesInactive(t *testing.T) {
	initTestDB(t)
	for i := 1; i <= 3; i++ {
		seedScenario(t, fmt.Sprintf("Active %d", i))
	}
	inactiveID := seedScenario(t, "Inactive")
	models.DB.Exec("UPDATE scenarios SET is_active = false WHERE id = ?", inactiveID)
	r := adminRouter()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/admin/scenarios?page=1&page_size=10", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp AdminScenarioListResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(resp.Items) != 3 {
		t.Errorf("want 3 active items, got %d", len(resp.Items))
	}
	if resp.Total != 3 {
		t.Errorf("total = %d, want 3", resp.Total)
	}
}

func TestAdminListScenarios_InvalidPagination(t *testing.T) {
	tests := []string{
		"/admin/scenarios?page=0",
		"/admin/scenarios?page=bad",
		"/admin/scenarios?page_size=0",
		"/admin/scenarios?page_size=bad",
		"/admin/scenarios?page_size=101",
	}

	for _, path := range tests {
		t.Run(path, func(t *testing.T) {
			initTestDB(t)
			r := adminRouter()

			w := httptest.NewRecorder()
			r.ServeHTTP(w, jsonReq("GET", path, nil))

			if w.Code != http.StatusBadRequest {
				t.Fatalf("want 400, got %d: %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestAdminGetScenarioGenerationLog_ReturnsLog(t *testing.T) {
	initTestDB(t)
	scenarioID := seedScenario(t, "Generated")
	if err := models.DB.Create(&models.ScenarioGenerationLog{
		ScenarioID:   scenarioID,
		ScenarioName: "Generated",
		LogText:      "[Architect]\nuser: prompt\nassistant: response",
	}).Error; err != nil {
		t.Fatalf("seed generation log: %v", err)
	}
	r := adminRouter()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", fmt.Sprintf("/admin/scenarios/%d/generation-log", scenarioID), nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp AdminScenarioGenerationLogResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !resp.HasLog || resp.ScenarioID != scenarioID || resp.LogText == "" {
		t.Fatalf("unexpected response: %+v", resp)
	}
}

func TestAdminGetScenarioGenerationLog_NoLog(t *testing.T) {
	initTestDB(t)
	scenarioID := seedScenario(t, "Manual")
	r := adminRouter()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", fmt.Sprintf("/admin/scenarios/%d/generation-log", scenarioID), nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp AdminScenarioGenerationLogResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.HasLog || resp.LogText != "" || resp.ScenarioID != scenarioID {
		t.Fatalf("unexpected response: %+v", resp)
	}
}

func TestAdminGetCacheEntry_ReturnsEntry(t *testing.T) {
	initTestDB(t)
	agent.ClearLawyerCacheAll()
	t.Cleanup(agent.ClearLawyerCacheAll)
	t.Cleanup(agent.WaitLawyerBackfill)
	key := "#手枪 #伤害"
	value := "手枪伤害为1D10。"
	hashes := make(agent.LawyerCacheHashes)
	for _, source := range rulebook.Catalog() {
		hashes[source.Path] = "hash:" + source.Path
	}
	payload := map[string]any{
		"hashes":   hashes,
		"saved_at": "2026-01-01T00:00:00Z",
		"entries":  []map[string]string{{"key": key, "value": value}},
	}
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal cache payload: %v", err)
	}
	path := filepath.Join(t.TempDir(), "lawyer_cache.json")
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatalf("write cache payload: %v", err)
	}
	t.Setenv("LAWYER_CACHE_PATH", path)
	agent.LoadLawyerCache(hashes)
	r := adminRouter()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/admin/cache/entry?key="+url.QueryEscape(key), nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp agent.CacheEntry
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Key != key || resp.Value != value {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if want := int64(len(key) + len(value)); resp.Size != want {
		t.Fatalf("size = %d, want %d", resp.Size, want)
	}
}

func TestAdminGetCacheEntry_MissingKey(t *testing.T) {
	r := adminRouter()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/admin/cache/entry", nil))

	if w.Code != http.StatusBadRequest {
		t.Fatalf("want 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestAdminGetCacheEntry_NotFound(t *testing.T) {
	initTestDB(t)
	agent.ClearLawyerCacheAll()
	t.Cleanup(agent.ClearLawyerCacheAll)
	r := adminRouter()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/admin/cache/entry?key="+url.QueryEscape("不存在"), nil))

	if w.Code != http.StatusNotFound {
		t.Fatalf("want 404, got %d: %s", w.Code, w.Body.String())
	}
}

func TestAdminRechargeCoins_Success(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "charlie", "user", 100, 3)

	adminID := seedUser(t, "admin1", "admin", 0, 3)
	r := gin.New()
	r.POST("/admin/recharge", withAuth(adminID, "admin1", "admin"), AdminRechargeCoins)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("POST", "/admin/recharge", map[string]any{
		"user_id": uid,
		"amount":  50,
		"note":    "test recharge",
	}))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}

	// Verify coins updated in DB.
	var u models.User
	models.DB.First(&u, uid)
	if u.Coins != 150 {
		t.Errorf("want 150 coins, got %d", u.Coins)
	}
}

func TestAdminRechargeCoins_UserNotFound(t *testing.T) {
	initTestDB(t)
	r := adminRouter()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("POST", "/admin/recharge", map[string]any{
		"user_id": 9999,
		"amount":  10,
	}))

	if w.Code != http.StatusNotFound {
		t.Errorf("want 404, got %d", w.Code)
	}
}

func TestAdminRechargeCoins_InvalidBody(t *testing.T) {
	initTestDB(t)
	r := adminRouter()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("POST", "/admin/recharge", map[string]any{
		"amount": -1, // missing user_id, negative amount
	}))

	if w.Code != http.StatusBadRequest {
		t.Errorf("want 400, got %d", w.Code)
	}
}

func TestAdminSetRole_Success(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "diana", "user", 0, 3)

	r := gin.New()
	r.PUT("/admin/users/:id/role", withAuth(1, "admin", "admin"), AdminSetRole)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("PUT", fmt.Sprintf("/admin/users/%d/role", uid), map[string]any{
		"role": "admin",
	}))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	var u models.User
	models.DB.First(&u, uid)
	if u.Role != "admin" {
		t.Errorf("role = %q, want admin", u.Role)
	}
}

func TestAdminSetRole_UserNotFound(t *testing.T) {
	initTestDB(t)
	r := gin.New()
	r.PUT("/admin/users/:id/role", withAuth(1, "admin", "admin"), AdminSetRole)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("PUT", "/admin/users/9999/role", map[string]any{
		"role": "admin",
	}))

	if w.Code != http.StatusNotFound {
		t.Errorf("want 404, got %d", w.Code)
	}
}

func TestAdminSetRole_InvalidRole(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "ed", "user", 0, 3)
	r := gin.New()
	r.PUT("/admin/users/:id/role", withAuth(1, "admin", "admin"), AdminSetRole)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("PUT", fmt.Sprintf("/admin/users/%d/role", uid), map[string]any{
		"role": "superuser", // invalid
	}))

	if w.Code != http.StatusBadRequest {
		t.Errorf("want 400, got %d", w.Code)
	}
}

func TestAdminSetRole_RejectsBotAccount(t *testing.T) {
	initTestDB(t)
	botID := seedUser(t, "bot", models.RoleBot, 0, 0)
	r := gin.New()
	r.PUT("/admin/users/:id/role", withAuth(1, "admin", "admin"), AdminSetRole)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("PUT", fmt.Sprintf("/admin/users/%d/role", botID), map[string]any{
		"role": "admin",
	}))

	if w.Code != http.StatusBadRequest {
		t.Fatalf("want 400, got %d: %s", w.Code, w.Body.String())
	}
	var u models.User
	models.DB.First(&u, botID)
	if u.Role != models.RoleBot {
		t.Errorf("role = %q, want the bot role to stay", u.Role)
	}
}

func TestAdminBanUser_RejectsBotAccount(t *testing.T) {
	initTestDB(t)
	botID := seedUser(t, "bot", models.RoleBot, 0, 0)
	r := gin.New()
	r.PUT("/admin/users/:id/ban", withAuth(1, "admin", "admin"), AdminBanUser)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("PUT", fmt.Sprintf("/admin/users/%d/ban", botID), map[string]any{
		"reason": "x",
	}))

	if w.Code != http.StatusBadRequest {
		t.Fatalf("want 400, got %d: %s", w.Code, w.Body.String())
	}
	var u models.User
	models.DB.First(&u, botID)
	if u.IsBanned {
		t.Error("bot account must not be bannable")
	}
}

func TestAdminGetRechargeHistory(t *testing.T) {
	initTestDB(t)
	r := adminRouter()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/admin/recharge/history", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	var resp PaginatedResponse[models.CoinRecharge]
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(resp.Items) != 0 {
		t.Errorf("want empty, got %d", len(resp.Items))
	}
}

func TestAdminGetRechargeHistory_PaginatesSecondPage(t *testing.T) {
	initTestDB(t)
	adminID := seedUser(t, "admin", "admin", 0, 3)
	userID := seedUser(t, "u", "user", 0, 3)
	for i := 0; i < 25; i++ {
		if err := models.DB.Create(&models.CoinRecharge{UserID: userID, Amount: 100, AdminID: adminID}).Error; err != nil {
			t.Fatalf("create recharge: %v", err)
		}
	}
	r := adminRouter()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/admin/recharge/history?page=2&page_size=20", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	var resp PaginatedResponse[models.CoinRecharge]
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(resp.Items) != 5 {
		t.Errorf("want 5 items, got %d", len(resp.Items))
	}
	if resp.Total != 25 || resp.TotalPages != 2 {
		t.Errorf("total=%d totalPages=%d, want 25/2", resp.Total, resp.TotalPages)
	}
}

func TestAdminListUserCharacters_PaginatesSecondPage(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "alice", "user", 0, 3)
	for i := 0; i < 25; i++ {
		seedCard(t, uid, fmt.Sprintf("Card %d", i))
	}

	r := adminRouter()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", fmt.Sprintf("/admin/users/%d/characters?page=2&page_size=20", uid), nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	var resp PaginatedResponse[models.CharacterCard]
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(resp.Items) != 5 {
		t.Errorf("want 5 items, got %d", len(resp.Items))
	}
	if resp.Total != 25 || resp.TotalPages != 2 {
		t.Errorf("total=%d totalPages=%d, want 25/2", resp.Total, resp.TotalPages)
	}
}

func TestAdminCreateShopItem_Success(t *testing.T) {
	initTestDB(t)
	r := adminRouter()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("POST", "/admin/shop/items", map[string]any{
		"name":      "卡槽扩充",
		"item_type": "card_slot",
		"price":     100,
		"value":     1,
	}))

	if w.Code != http.StatusCreated {
		t.Fatalf("want 201, got %d: %s", w.Code, w.Body.String())
	}
	var item models.ShopItem
	models.DB.First(&item)
	if item.Name != "卡槽扩充" {
		t.Errorf("name = %q, want 卡槽扩充", item.Name)
	}
}

func TestAdminCreateShopItem_InvalidBody(t *testing.T) {
	initTestDB(t)
	r := adminRouter()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("POST", "/admin/shop/items", "not json"))

	if w.Code != http.StatusBadRequest {
		t.Errorf("want 400, got %d", w.Code)
	}
}

func TestAdminDeleteShopItem_Success(t *testing.T) {
	initTestDB(t)
	r := adminRouter()
	itemID := seedShopItem(t, "左轮手枪(.38)", 120, models.ItemTypeWeapon, 1)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("DELETE", fmt.Sprintf("/admin/shop/items/%d", itemID), nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}

	var item models.ShopItem
	models.DB.First(&item, itemID)
	if item.IsActive {
		t.Fatalf("want inactive item after delete")
	}
}

func TestAdminDeleteShopItem_NotFound(t *testing.T) {
	initTestDB(t)
	r := adminRouter()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("DELETE", "/admin/shop/items/9999", nil))

	if w.Code != http.StatusNotFound {
		t.Fatalf("want 404, got %d", w.Code)
	}
}

// ── AdminEndAllSessions ──────────────────────────────────────────────────────

func TestAdminEndAllSessions_NoActiveSessions(t *testing.T) {
	initTestDB(t)
	r := adminRouter()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("POST", "/admin/sessions/end-all", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	json.NewDecoder(w.Body).Decode(&resp)
	if count, _ := resp["count"].(float64); count != 0 {
		t.Errorf("count = %v, want 0", resp["count"])
	}
}

// TestAdminEndAllSessions_EndsLobbyAndPlayingOnly 验证批量结束只处理 lobby/playing 房间，
// 已结束的房间不受影响也不计入结果。
func TestAdminEndAllSessions_EndsLobbyAndPlayingOnly(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "owner", "user", 0, 3)
	sID := seedScenario(t, "S")

	lobby := models.GameSession{Name: "Lobby", ScenarioID: sID, Status: models.SessionStatusLobby, MaxPlayers: 4, CreatedBy: uid}
	models.DB.Create(&lobby)
	playing := models.GameSession{Name: "Playing", ScenarioID: sID, Status: models.SessionStatusPlaying, MaxPlayers: 4, CreatedBy: uid}
	models.DB.Create(&playing)
	ended := models.GameSession{Name: "Ended", ScenarioID: sID, Status: models.SessionStatusEnded, MaxPlayers: 4, CreatedBy: uid}
	models.DB.Create(&ended)

	r := adminRouter()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("POST", "/admin/sessions/end-all", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	json.NewDecoder(w.Body).Decode(&resp)
	if count, _ := resp["count"].(float64); count != 2 {
		t.Errorf("count = %v, want 2", resp["count"])
	}

	var got models.GameSession
	models.DB.First(&got, lobby.ID)
	if got.Status != models.SessionStatusEnded {
		t.Errorf("lobby session status = %q, want ended", got.Status)
	}
	models.DB.First(&got, playing.ID)
	if got.Status != models.SessionStatusEnded {
		t.Errorf("playing session status = %q, want ended", got.Status)
	}
}

// TestAdminEndAllSessions_DoesNotChargeCost 验证强制批量结束不收取 end_session_cost，
// 即使玩家金币为 0 也能成功结束（区别于玩家自行结束需要付费）。
func TestAdminEndAllSessions_DoesNotChargeCost(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "brokeowner", "user", 0, 3)
	sID := seedScenario(t, "S")
	cardID := seedCard(t, uid, "Card")
	sess := models.GameSession{Name: "Playing", ScenarioID: sID, Status: models.SessionStatusPlaying, MaxPlayers: 4, CreatedBy: uid}
	models.DB.Create(&sess)
	models.DB.Create(&models.SessionPlayer{SessionID: sess.ID, UserID: uid, CharacterCardID: cardID})

	r := adminRouter()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("POST", "/admin/sessions/end-all", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}

	var got models.GameSession
	models.DB.First(&got, sess.ID)
	if got.Status != models.SessionStatusEnded {
		t.Errorf("status = %q, want ended", got.Status)
	}
	// NOTE: RunEndSession 的 fallback 结算会发放少量金币，这里只需确认没有因 0 金币被拒绝(无 402)。
}
