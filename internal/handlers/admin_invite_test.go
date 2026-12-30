package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/llmcoc/server/internal/models"
)

func adminSettingsRouter() *gin.Engine {
	r := gin.New()
	adm := r.Group("/admin/config", withAuth(1, "admin", "admin"))
	adm.GET("/settings", AdminGetSiteSettings)
	adm.PUT("/settings/:key", AdminUpdateSiteSetting)
	return r
}

func TestAdminUpdateSiteSetting_RelationJournalLimits(t *testing.T) {
	initTestDB(t)
	r := adminSettingsRouter()
	put := func(raw string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, jsonReq("PUT", "/admin/config/settings/"+models.RelationJournalLimitsKey, map[string]string{"value": raw}))
		if w.Code != want {
			t.Fatalf("%s: got %d, want %d: %s", raw, w.Code, want, w.Body.String())
		}
	}
	limits := models.DefaultRelationJournalLimits()
	limits.EntryLimit, limits.KeepRecent = 2, 2
	limits.Entry.Target = limits.Entry.Max
	put(limits.SettingValue(), http.StatusOK)
	for _, invalid := range []string{
		`{`, `{}`, `{"entry_limit":1,"keep_recent":1}`,
		strings.Replace(limits.SettingValue(), `"entry_limit":2`, `"entry_limit":1.5`, 1),
	} {
		put(invalid, http.StatusBadRequest)
	}
	for _, change := range []func(*models.RelationJournalLimits){
		func(l *models.RelationJournalLimits) { l.KeepRecent = 0 },
		func(l *models.RelationJournalLimits) { l.EntryLimit = 1 },
		func(l *models.RelationJournalLimits) { l.Note.Target = -1 },
		func(l *models.RelationJournalLimits) { l.Entry.Target++ },
		func(l *models.RelationJournalLimits) { l.Draft.Max = 0 },
		func(l *models.RelationJournalLimits) { l.Summary.Max = l.Summary.Target - 1 },
	} {
		invalid := limits
		change(&invalid)
		put(invalid.SettingValue(), http.StatusBadRequest)
	}
	if got := models.LoadRelationJournalLimits(); got != limits {
		t.Fatalf("非法更新不应覆盖已保存的阈值：%+v", got)
	}
}

func TestAdminUpdateSiteSetting_CharacterTextLimits(t *testing.T) {
	initTestDB(t)
	r := adminSettingsRouter()
	for _, key := range []string{models.CharacterAppearanceMaxCharsKey, models.CharacterTraitsMaxCharsKey, models.RegenGuidanceMaxCharsKey} {
		for _, value := range []string{" 120 ", "0", "-1", "1.5", "abc"} {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, jsonReq("PUT", "/admin/config/settings/"+key, map[string]string{"value": value}))
			want := http.StatusBadRequest
			if value == " 120 " {
				want = http.StatusOK
			}
			if w.Code != want || models.GetSiteSetting(key, "") != "120" {
				t.Fatalf("字数上限 %s 写入 %q 后状态或保存值错误：%d %s", key, value, w.Code, w.Body.String())
			}
		}
	}
}

func TestAdminUpdateSiteSetting_MaxConsecutiveEmptyRounds(t *testing.T) {
	initTestDB(t)
	r := adminSettingsRouter()
	const key = "max_consecutive_empty_rounds"
	for _, tc := range []struct {
		value string
		code  int
	}{
		{" 1 ", http.StatusOK},
		{"0", http.StatusBadRequest},
		{"-1", http.StatusBadRequest},
		{"1.5", http.StatusBadRequest},
		{"abc", http.StatusBadRequest},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, jsonReq("PUT", "/admin/config/settings/"+key, map[string]any{"value": tc.value}))
		if w.Code != tc.code {
			t.Errorf("value %q: got %d, want %d", tc.value, w.Code, tc.code)
		}
		if got := models.GetSiteSetting(key, ""); got != "1" {
			t.Fatalf("after value %q: stored %q, want 1", tc.value, got)
		}
	}
}

func adminInviteRouter() *gin.Engine {
	r := gin.New()
	adm := r.Group("/admin", withAuth(1, "admin", "admin"))
	adm.GET("/invite-codes", AdminListInviteCodes)
	return r
}

func TestAdminListInviteCodes_Empty(t *testing.T) {
	initTestDB(t)
	r := adminInviteRouter()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/admin/invite-codes", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	var resp PaginatedResponse[models.InviteCode]
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(resp.Items) != 0 {
		t.Errorf("want empty, got %d", len(resp.Items))
	}
}

func TestAdminListInviteCodes_PaginatesSecondPage(t *testing.T) {
	initTestDB(t)
	adminID := seedUser(t, "admin", "admin", 0, 3)
	for i := 0; i < 25; i++ {
		code, err := generateInviteCode()
		if err != nil {
			t.Fatalf("generateInviteCode: %v", err)
		}
		if err := models.DB.Create(&models.InviteCode{Code: code, CreatedBy: adminID}).Error; err != nil {
			t.Fatalf("create invite code: %v", err)
		}
	}
	r := adminInviteRouter()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/admin/invite-codes?page=2&page_size=20", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	var resp PaginatedResponse[models.InviteCode]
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

func TestAdminListInviteCodes_InvalidPagination(t *testing.T) {
	initTestDB(t)
	r := adminInviteRouter()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/admin/invite-codes?page=0", nil))

	if w.Code != http.StatusBadRequest {
		t.Errorf("want 400, got %d", w.Code)
	}
}

// TestAdminUpdateBalanceRules_2000Succeeds verifies that exactly 2000 runes is accepted.
func TestAdminUpdateBalanceRules_2000Succeeds(t *testing.T) {
	initTestDB(t)
	r := adminSettingsRouter()

	val := strings.Repeat("平", 2000)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("PUT", "/admin/config/settings/balance_rules", map[string]any{"value": val}))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	json.NewDecoder(w.Body).Decode(&resp)
	if resp["key"] != "balance_rules" {
		t.Errorf("key = %v, want balance_rules", resp["key"])
	}
}

// TestAdminUpdateBalanceRules_2001Fails verifies that 2001 runes returns 400 with Chinese error.
func TestAdminUpdateBalanceRules_2001Fails(t *testing.T) {
	initTestDB(t)
	r := adminSettingsRouter()

	val := strings.Repeat("平", 2001)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("PUT", "/admin/config/settings/balance_rules", map[string]any{"value": val}))

	if w.Code != http.StatusBadRequest {
		t.Fatalf("want 400, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	json.NewDecoder(w.Body).Decode(&resp)
	if errMsg, _ := resp["error"].(string); !strings.Contains(errMsg, "2000") {
		t.Errorf("error should mention 2000, got %q", errMsg)
	}
}

// TestAdminUpdateBalanceRules_EmptySucceeds verifies that empty string is accepted (no rules).
func TestAdminUpdateBalanceRules_EmptySucceeds(t *testing.T) {
	initTestDB(t)
	r := adminSettingsRouter()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("PUT", "/admin/config/settings/balance_rules", map[string]any{"value": ""}))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200 for empty value, got %d: %s", w.Code, w.Body.String())
	}

	stored := models.GetSiteSetting("balance_rules", "MISSING")
	if stored != "" {
		t.Errorf("stored balance_rules = %q, want empty string", stored)
	}
}

// TestAdminUpdateSiteSetting_OtherKeySucceeds verifies other settings are unaffected.
func TestAdminUpdateSiteSetting_OtherKeySucceeds(t *testing.T) {
	initTestDB(t)
	r := adminSettingsRouter()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("PUT", "/admin/config/settings/initial_coins", map[string]any{"value": "999"}))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	stored := models.GetSiteSetting("initial_coins", "0")
	if stored != "999" {
		t.Errorf("initial_coins = %q, want 999", stored)
	}
}

// TestAdminUpdateSiteSetting_OtherKeyRejectsEmpty verifies other settings still reject empty value.
func TestAdminUpdateSiteSetting_OtherKeyRejectsEmpty(t *testing.T) {
	initTestDB(t)
	r := adminSettingsRouter()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("PUT", "/admin/config/settings/initial_coins", map[string]any{"value": ""}))

	if w.Code != http.StatusBadRequest {
		t.Fatalf("want 400 for empty value on non-balance key, got %d", w.Code)
	}
}

// TestAdminUpdateBalanceRules_DefaultFallback verifies GetSiteSetting returns
// models.DefaultBalanceRules when the key is absent from the database.
func TestAdminUpdateBalanceRules_DefaultFallback(t *testing.T) {
	initTestDB(t)
	got := models.GetSiteSetting("balance_rules", models.DefaultBalanceRules)
	if got != models.DefaultBalanceRules {
		t.Errorf("expected default balance rules when key missing, got %q", got)
	}
}

// TestAdminUpdateBalanceRules_TrimsWhitespace verifies leading/trailing spaces are trimmed.
func TestAdminUpdateBalanceRules_TrimsWhitespace(t *testing.T) {
	initTestDB(t)
	r := adminSettingsRouter()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("PUT", "/admin/config/settings/balance_rules", map[string]any{"value": "  规则文本  "}))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	stored := models.GetSiteSetting("balance_rules", "MISSING")
	if stored != "规则文本" {
		t.Errorf("stored value should be trimmed, got %q", stored)
	}
}
