package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/llmcoc/server/internal/models"
)

func charRouter(userID uint) *gin.Engine {
	r := gin.New()
	auth := withAuth(userID, "tester", "user")
	r.GET("/characters", auth, ListCharacters)
	r.GET("/characters/dead", auth, ListDeadCharacters)
	r.POST("/characters", auth, CreateCharacter)
	r.GET("/characters/:id", auth, GetCharacter)
	r.PUT("/characters/:id", auth, UpdateCharacter)
	r.DELETE("/characters/:id", auth, DeleteCharacter)
	r.DELETE("/characters/:id/spells/:name", auth, ForgetCharacterSpell)
	r.DELETE("/characters/:id/social-relations/:name", auth, RemoveCharacterSocialRelation)
	return r
}

// ── ListCharacters ─────────────────────────────────────────────────────────────

func TestListCharacters_Empty(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "alice", "user", 0, 3)
	r := charRouter(uid)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/characters", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	var resp PaginatedResponse[models.CharacterCard]
	json.NewDecoder(w.Body).Decode(&resp)
	if len(resp.Items) != 0 {
		t.Errorf("want empty list, got %d", len(resp.Items))
	}
}

func TestListCharacters_OnlyOwn(t *testing.T) {
	initTestDB(t)
	uid1 := seedUser(t, "alice", "user", 0, 3)
	uid2 := seedUser(t, "bob", "user", 0, 3)
	seedCard(t, uid1, "Card A")
	seedCard(t, uid2, "Card B")

	r := charRouter(uid1)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/characters", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	var resp PaginatedResponse[models.CharacterCard]
	json.NewDecoder(w.Body).Decode(&resp)
	if len(resp.Items) != 1 {
		t.Errorf("want 1 card (own only), got %d", len(resp.Items))
	}
}

func TestListCharacters_PaginatesSecondPage(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "alice", "user", 0, 3)
	for i := 0; i < 25; i++ {
		seedCard(t, uid, fmt.Sprintf("Card %d", i))
	}

	r := charRouter(uid)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/characters?page=2&page_size=20", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	var resp PaginatedResponse[models.CharacterCard]
	json.NewDecoder(w.Body).Decode(&resp)
	if len(resp.Items) != 5 {
		t.Errorf("want 5 items, got %d", len(resp.Items))
	}
	if resp.Total != 25 || resp.TotalPages != 2 {
		t.Errorf("total=%d totalPages=%d, want 25/2", resp.Total, resp.TotalPages)
	}
}

// ── ListDeadCharacters ────────────────────────────────────────────────────────

func TestListDeadCharacters_PaginatesSecondPage(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "alice", "user", 0, 3)
	for i := 0; i < 25; i++ {
		cid := seedCard(t, uid, fmt.Sprintf("Dead %d", i))
		// GORM 对 default:true 字段跳过零值(false)写入，需用 Exec 直接置为死亡状态。
		if err := models.DB.Exec("UPDATE character_cards SET is_active = false WHERE id = ?", cid).Error; err != nil {
			t.Fatalf("mark dead: %v", err)
		}
	}

	r := charRouter(uid)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/characters/dead?page=2&page_size=20", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	var resp PaginatedResponse[models.CharacterCard]
	json.NewDecoder(w.Body).Decode(&resp)
	if len(resp.Items) != 5 {
		t.Errorf("want 5 items, got %d", len(resp.Items))
	}
	if resp.Total != 25 || resp.TotalPages != 2 {
		t.Errorf("total=%d totalPages=%d, want 25/2", resp.Total, resp.TotalPages)
	}
}

// ── GetCharacter ───────────────────────────────────────────────────────────────

func TestGetCharacter_OwnCard(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "alice", "user", 0, 3)
	cid := seedCard(t, uid, "My Card")

	r := charRouter(uid)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", fmt.Sprintf("/characters/%d", cid), nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
}

func TestGetCharacter_OtherCard_Forbidden(t *testing.T) {
	initTestDB(t)
	uid1 := seedUser(t, "alice", "user", 0, 3)
	uid2 := seedUser(t, "bob", "user", 0, 3)
	cid := seedCard(t, uid2, "Bob's Card")

	r := charRouter(uid1)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", fmt.Sprintf("/characters/%d", cid), nil))

	if w.Code != http.StatusForbidden {
		t.Errorf("want 403, got %d", w.Code)
	}
}

func TestGetCharacter_NotFound(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "alice", "user", 0, 3)
	r := charRouter(uid)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/characters/9999", nil))
	if w.Code != http.StatusNotFound {
		t.Errorf("want 404, got %d", w.Code)
	}
}

// ── CreateCharacter ────────────────────────────────────────────────────────────

func TestCreateCharacter_Success(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "alice", "user", 0, 3)

	r := charRouter(uid)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("POST", "/characters", map[string]any{
		"name":   "Investigator",
		"age":    25,
		"gender": "男",
		"assets": []map[string]any{{"name": "老宅", "category": "不动产", "note": "祖宅"}},
	}))

	if w.Code != http.StatusCreated {
		t.Fatalf("want 201, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp["name"] != "Investigator" {
		t.Fatalf("unexpected character: %v", resp)
	}
	if _, ok := resp["assets"]; ok {
		t.Error("created character still exposes assets")
	}
	if models.DB.Migrator().HasColumn(&models.CharacterCard{}, "assets") {
		t.Error("new character_cards table should not have an assets column")
	}
}

func TestCharacterTextLimits_CreateAndUpdate(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "alice", "user", 0, 3)
	r := charRouter(uid)
	if err := models.SetSiteSetting(models.CharacterAppearanceMaxCharsKey, "3"); err != nil {
		t.Fatal(err)
	}
	if err := models.SetSiteSetting(models.CharacterTraitsMaxCharsKey, "5"); err != nil {
		t.Fatal(err)
	}
	submit := func(method, path, appearance, traits string, want int) models.CharacterCard {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, jsonReq(method, path, map[string]any{
			"name": "调查员", "gender": "女", "age": 25, "appearance": appearance, "traits": traits,
		}))
		if w.Code != want {
			t.Fatalf("%s %s 返回 %d，预期 %d：%s", method, path, w.Code, want, w.Body.String())
		}
		var card models.CharacterCard
		if want < 400 {
			if err := json.Unmarshal(w.Body.Bytes(), &card); err != nil {
				t.Fatal(err)
			}
		}
		return card
	}
	submit("POST", "/characters", "灰色短发", "她很守时。", http.StatusBadRequest)
	submit("POST", "/characters", "短发", "她十分守时。", http.StatusBadRequest)
	card := submit("POST", "/characters", "短发𠮷", "她很守时。", http.StatusCreated)
	path := fmt.Sprintf("/characters/%d", card.ID)
	if err := models.SetSiteSetting(models.CharacterAppearanceMaxCharsKey, "2"); err != nil {
		t.Fatal(err)
	}
	submit("PUT", path, "长卷发", "她很耐心。", http.StatusBadRequest)
	submit("PUT", path, "短发", "她从不迟到。", http.StatusBadRequest)
	updated := submit("PUT", path, card.Appearance, "她很耐心。", http.StatusOK)
	if updated.Appearance != "短发𠮷" || updated.Traits != "她很耐心。" {
		t.Fatalf("修改性格不应截断已保存的外貌：%q，%q", updated.Appearance, updated.Traits)
	}
}

func TestRegenGuidanceLimit(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "alice", "user", 1, 3)
	cid := seedCard(t, uid, "调查员")
	r := charRouter(uid)
	r.GET("/shop/costs", GetShopCosts)
	h := NewCharacterHandlers()
	regen := r.Group("/characters/:id", withAuth(uid, "alice", "user"))
	regen.POST("/regenerate-appearance", h.RegenerateAppearance)
	regen.POST("/regenerate-traits", h.RegenerateTraits)
	regen.POST("/regenerate-backstory", h.RegenerateBackstory)

	if err := models.SetSiteSetting(models.RegenGuidanceMaxCharsKey, "4"); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/shop/costs", nil))
	if got := decodeBody(t, w)[models.RegenGuidanceMaxCharsKey]; got != float64(4) {
		t.Fatalf("玩家收到的指导语上限错误：%v", got)
	}

	// NOTE: 余额不足使通过指导语校验的请求停在扣费检查，不会调用模型。
	for _, field := range []string{"appearance", "traits", "backstory"} {
		path := fmt.Sprintf("/characters/%d/regenerate-%s", cid, field)
		for _, tc := range []struct {
			body any
			want int
		}{
			{nil, http.StatusPaymentRequired},
			{gin.H{"guidance": "  𠮷\n短发  "}, http.StatusPaymentRequired},
			{gin.H{"guidance": "𠮷\n短卷发"}, http.StatusBadRequest},
		} {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, jsonReq("POST", path, tc.body))
			if w.Code != tc.want {
				t.Fatalf("%s 指导语 %v 返回 %d，预期 %d：%s", field, tc.body, w.Code, tc.want, w.Body.String())
			}
			if tc.want == http.StatusBadRequest && !strings.Contains(w.Body.String(), "不能超过4字") {
				t.Fatalf("超长提示未说明实际限制：%s", w.Body.String())
			}
		}
	}
}

func TestCreateCharacter_RejectsClientStats(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "alice", "user", 0, 3)

	r := charRouter(uid)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("POST", "/characters", map[string]any{
		"name":   "Cheater",
		"age":    25,
		"gender": "男",
		"stats":  map[string]any{"str": 90, "con": 90, "siz": 90, "dex": 90, "app": 90, "int": 90, "pow": 90, "edu": 90, "luck": 90},
	}))

	if w.Code != http.StatusBadRequest {
		t.Fatalf("want 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestCreateCharacter_SlotFull(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "alice", "user", 0, 1) // only 1 slot
	seedCard(t, uid, "Existing")

	r := charRouter(uid)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("POST", "/characters", map[string]any{
		"name": "Second Card",
	}))

	if w.Code != http.StatusForbidden {
		t.Errorf("want 403 (slot full), got %d", w.Code)
	}
}

func TestCreateCharacter_InvalidBody(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "alice", "user", 0, 3)
	r := charRouter(uid)
	w := httptest.NewRecorder()
	// Missing required "name" field.
	r.ServeHTTP(w, jsonReq("POST", "/characters", map[string]any{}))
	if w.Code != http.StatusBadRequest {
		t.Errorf("want 400, got %d", w.Code)
	}
}

// ── UpdateCharacter ────────────────────────────────────────────────────────────

func TestUpdateCharacter_Success(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "alice", "user", 0, 3)
	cid := seedCard(t, uid, "Old Name")

	r := charRouter(uid)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("PUT", fmt.Sprintf("/characters/%d", cid), map[string]any{
		"name": "New Name",
	}))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	var card models.CharacterCard
	models.DB.First(&card, cid)
	if card.Name != "New Name" {
		t.Errorf("name = %q, want 'New Name'", card.Name)
	}
}

func TestUpdateCharacter_IgnoresLegacyAssets(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "alice", "user", 0, 3)
	cid := seedCard(t, uid, "Old Name")
	if err := models.DB.Exec("ALTER TABLE character_cards ADD COLUMN assets TEXT").Error; err != nil {
		t.Fatal(err)
	}
	const legacy = `[{"name":"老宅"}]`
	if err := models.DB.Exec("UPDATE character_cards SET assets = ? WHERE id = ?", legacy, cid).Error; err != nil {
		t.Fatal(err)
	}
	if err := models.DB.AutoMigrate(&models.CharacterCard{}); err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	charRouter(uid).ServeHTTP(w, jsonReq("PUT", fmt.Sprintf("/characters/%d", cid), map[string]any{
		"name":   "New Name",
		"assets": []string{},
	}))
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if _, ok := resp["assets"]; ok || resp["name"] != "New Name" {
		t.Fatalf("unexpected updated character: %v", resp)
	}
	var stored string
	if err := models.DB.Raw("SELECT assets FROM character_cards WHERE id = ?", cid).Scan(&stored).Error; err != nil {
		t.Fatal(err)
	}
	if stored != legacy {
		t.Fatalf("legacy assets changed: %q", stored)
	}
}

func TestUpdateCharacter_Forbidden(t *testing.T) {
	initTestDB(t)
	uid1 := seedUser(t, "alice", "user", 0, 3)
	uid2 := seedUser(t, "bob", "user", 0, 3)
	cid := seedCard(t, uid2, "Bob's")

	r := charRouter(uid1)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("PUT", fmt.Sprintf("/characters/%d", cid), map[string]any{
		"name": "Hijacked",
	}))

	if w.Code != http.StatusForbidden {
		t.Errorf("want 403, got %d", w.Code)
	}
}

// ── DeleteCharacter ────────────────────────────────────────────────────────────

func TestDeleteCharacter_Success(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "alice", "user", 0, 3)
	cid := seedCard(t, uid, "ToDelete")

	r := charRouter(uid)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("DELETE", fmt.Sprintf("/characters/%d", cid), nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	// Soft delete: is_active = false.
	var card models.CharacterCard
	models.DB.First(&card, cid)
	if card.IsActive {
		t.Error("card should be soft-deleted (is_active=false)")
	}
}

func TestDeleteCharacter_Forbidden(t *testing.T) {
	initTestDB(t)
	uid1 := seedUser(t, "alice", "user", 0, 3)
	uid2 := seedUser(t, "bob", "user", 0, 3)
	cid := seedCard(t, uid2, "Bob's")

	r := charRouter(uid1)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("DELETE", fmt.Sprintf("/characters/%d", cid), nil))

	if w.Code != http.StatusForbidden {
		t.Errorf("want 403, got %d", w.Code)
	}
}

// ── ForgetCharacterSpell ────────────────────────────────────────────────────────

func TestCharacterRelationJournalVisibilityAndRemoval(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "alice", "user", 0, 3)
	card := models.CharacterCard{UserID: uid, Name: "艾米"}
	card.SocialRelations.Data = []models.SocialRelation{
		{Name: "海伦", Journal: &models.RelationJournal{Entries: []models.RelationEntry{{SessionID: 1, Text: "我们去过码头"}}}},
		{Name: "罗伊"},
	}
	card.NPCDiaries.Data = map[string]models.RelationJournal{"海伦": {Summary: "暗中调查"}, "罗伊": {Summary: "另有隐情"}}
	if err := models.DB.Create(&card).Error; err != nil {
		t.Fatal(err)
	}
	r := charRouter(uid)
	path := fmt.Sprintf("/characters/%d", card.ID)
	get := httptest.NewRecorder()
	r.ServeHTTP(get, jsonReq("GET", path, nil))
	if get.Code != http.StatusOK || !strings.Contains(get.Body.String(), "我们去过码头") || strings.Contains(get.Body.String(), "暗中调查") {
		t.Fatalf("卡面应只展示公开经历：%s", get.Body.String())
	}
	del := httptest.NewRecorder()
	r.ServeHTTP(del, jsonReq("DELETE", path+"/social-relations/"+url.PathEscape("海伦"), nil))
	if del.Code != http.StatusOK || strings.Contains(del.Body.String(), "我们去过码头") || strings.Contains(del.Body.String(), "另有隐情") {
		t.Fatalf("删除关系返回错误：%s", del.Body.String())
	}
	var saved models.CharacterCard
	if err := models.DB.First(&saved, card.ID).Error; err != nil {
		t.Fatal(err)
	}
	if len(saved.SocialRelations.Data) != 1 || saved.SocialRelations.Data[0].Name != "罗伊" || len(saved.NPCDiaries.Data) != 1 || saved.NPCDiaries.Data["罗伊"].Summary != "另有隐情" {
		t.Fatal("未按关系同时删除公开和私人记录")
	}
}

func TestForgetCharacterSpell_Success(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "alice", "user", 0, 3)
	card := models.CharacterCard{
		UserID:             uid,
		Name:               "Investigator",
		IsActive:           true,
		Stats:              models.JSONField[models.CharacterStats]{Data: models.CharacterStats{CON: 50, SIZ: 50, POW: 50, SAN: 50}},
		Skills:             models.JSONField[map[string]int]{Data: map[string]int{}},
		Spells:             models.JSONField[[]string]{Data: []string{"日光咒", "枯萎术"}},
		CthulhuMythosSkill: 5,
	}
	if err := models.DB.Create(&card).Error; err != nil {
		t.Fatalf("seed card: %v", err)
	}

	r := charRouter(uid)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("DELETE", fmt.Sprintf("/characters/%d/spells/%s", card.ID, url.PathEscape("日光咒")), nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp models.CharacterCard
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Spells.Data) != 1 || resp.Spells.Data[0] != "枯萎术" {
		t.Fatalf("spell not removed: %#v", resp.Spells.Data)
	}
	if resp.CthulhuMythosSkill != 4 {
		t.Fatalf("want cthulhu_mythos_skill=4, got %d", resp.CthulhuMythosSkill)
	}
	if resp.Stats.Data.MaxSAN != 95 {
		t.Fatalf("want max_san=95, got %d", resp.Stats.Data.MaxSAN)
	}
}

func TestForgetCharacterSpell_SANNotAutoRaised(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "alice", "user", 0, 3)
	card := models.CharacterCard{
		UserID:             uid,
		Name:               "Investigator",
		IsActive:           true,
		Stats:              models.JSONField[models.CharacterStats]{Data: models.CharacterStats{CON: 50, SIZ: 50, POW: 50, SAN: 40}},
		Skills:             models.JSONField[map[string]int]{Data: map[string]int{}},
		Spells:             models.JSONField[[]string]{Data: []string{"日光咒"}},
		CthulhuMythosSkill: 5,
	}
	if err := models.DB.Create(&card).Error; err != nil {
		t.Fatalf("seed card: %v", err)
	}

	r := charRouter(uid)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("DELETE", fmt.Sprintf("/characters/%d/spells/%s", card.ID, url.PathEscape("日光咒")), nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp models.CharacterCard
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Stats.Data.MaxSAN != 95 {
		t.Fatalf("want max_san=95, got %d", resp.Stats.Data.MaxSAN)
	}
	if resp.Stats.Data.SAN != 40 {
		t.Fatalf("SAN should not auto-rise, want 40, got %d", resp.Stats.Data.SAN)
	}
}

func TestForgetCharacterSpell_NotLearned(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "alice", "user", 0, 3)
	card := models.CharacterCard{
		UserID:             uid,
		Name:               "Investigator",
		IsActive:           true,
		Stats:              models.JSONField[models.CharacterStats]{Data: models.CharacterStats{CON: 50, SIZ: 50, POW: 50}},
		Skills:             models.JSONField[map[string]int]{Data: map[string]int{}},
		Spells:             models.JSONField[[]string]{Data: []string{"枯萎术"}},
		CthulhuMythosSkill: 5,
	}
	if err := models.DB.Create(&card).Error; err != nil {
		t.Fatalf("seed card: %v", err)
	}

	r := charRouter(uid)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("DELETE", fmt.Sprintf("/characters/%d/spells/%s", card.ID, url.PathEscape("不存在的法术")), nil))

	if w.Code != http.StatusNotFound {
		t.Fatalf("want 404, got %d: %s", w.Code, w.Body.String())
	}

	var reloaded models.CharacterCard
	if err := models.DB.First(&reloaded, card.ID).Error; err != nil {
		t.Fatalf("reload card: %v", err)
	}
	if len(reloaded.Spells.Data) != 1 || reloaded.Spells.Data[0] != "枯萎术" {
		t.Fatalf("spells should be unchanged: %#v", reloaded.Spells.Data)
	}
	if reloaded.CthulhuMythosSkill != 5 {
		t.Fatalf("cthulhu_mythos_skill should be unchanged, want 5, got %d", reloaded.CthulhuMythosSkill)
	}
}

func TestForgetCharacterSpell_CardNotFound(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "alice", "user", 0, 3)
	r := charRouter(uid)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("DELETE", "/characters/9999/spells/whatever", nil))
	if w.Code != http.StatusNotFound {
		t.Errorf("want 404, got %d", w.Code)
	}
}

func TestForgetCharacterSpell_OtherCard_Forbidden(t *testing.T) {
	initTestDB(t)
	uid1 := seedUser(t, "alice", "user", 0, 3)
	uid2 := seedUser(t, "bob", "user", 0, 3)
	card := models.CharacterCard{
		UserID:   uid2,
		Name:     "Bob's",
		IsActive: true,
		Stats:    models.JSONField[models.CharacterStats]{},
		Skills:   models.JSONField[map[string]int]{Data: map[string]int{}},
		Spells:   models.JSONField[[]string]{Data: []string{"日光咒"}},
	}
	if err := models.DB.Create(&card).Error; err != nil {
		t.Fatalf("seed card: %v", err)
	}
	r := charRouter(uid1)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("DELETE", fmt.Sprintf("/characters/%d/spells/%s", card.ID, url.PathEscape("日光咒")), nil))
	if w.Code != http.StatusForbidden {
		t.Errorf("want 403, got %d", w.Code)
	}
}

func TestForgetCharacterSpell_CthulhuFloorAtZero(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "alice", "user", 0, 3)
	card := models.CharacterCard{
		UserID:             uid,
		Name:               "Investigator",
		IsActive:           true,
		Stats:              models.JSONField[models.CharacterStats]{Data: models.CharacterStats{CON: 50, SIZ: 50, POW: 50}},
		Skills:             models.JSONField[map[string]int]{Data: map[string]int{}},
		Spells:             models.JSONField[[]string]{Data: []string{"日光咒"}},
		CthulhuMythosSkill: 0,
	}
	if err := models.DB.Create(&card).Error; err != nil {
		t.Fatalf("seed card: %v", err)
	}

	r := charRouter(uid)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("DELETE", fmt.Sprintf("/characters/%d/spells/%s", card.ID, url.PathEscape("日光咒")), nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp models.CharacterCard
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.CthulhuMythosSkill != 0 {
		t.Fatalf("cthulhu_mythos_skill should not go negative, want 0, got %d", resp.CthulhuMythosSkill)
	}
	if resp.Stats.Data.MaxSAN != 99 {
		t.Fatalf("want max_san=99, got %d", resp.Stats.Data.MaxSAN)
	}
}

func TestForgetCharacterSpell_NonHuman_MaxSANStays99(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "alice", "user", 0, 3)
	card := models.CharacterCard{
		UserID:             uid,
		Name:               "Ghoul",
		Race:               "食尸鬼",
		IsActive:           true,
		Stats:              models.JSONField[models.CharacterStats]{Data: models.CharacterStats{CON: 50, SIZ: 50, POW: 50}},
		Skills:             models.JSONField[map[string]int]{Data: map[string]int{}},
		Spells:             models.JSONField[[]string]{Data: []string{"日光咒"}},
		CthulhuMythosSkill: 5,
	}
	if err := models.DB.Create(&card).Error; err != nil {
		t.Fatalf("seed card: %v", err)
	}

	r := charRouter(uid)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("DELETE", fmt.Sprintf("/characters/%d/spells/%s", card.ID, url.PathEscape("日光咒")), nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp models.CharacterCard
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.CthulhuMythosSkill != 4 {
		t.Fatalf("want cthulhu_mythos_skill=4, got %d", resp.CthulhuMythosSkill)
	}
	if resp.Stats.Data.MaxSAN != 99 {
		t.Fatalf("non-human max_san should stay 99, got %d", resp.Stats.Data.MaxSAN)
	}
}
