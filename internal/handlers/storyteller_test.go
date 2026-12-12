package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/llmcoc/server/internal/middleware"
	"github.com/llmcoc/server/internal/models"
)

func storytellerRouter(t *testing.T, role string) *gin.Engine {
	t.Helper()
	uid := seedUser(t, role, models.Role(role), 0, 3)
	r := sessionCRUDRouter(uid, role, role)
	r.GET("/sessions/storytellers", withAuth(uid, role, role), ListStorytellers)
	admin := r.Group("/admin", withAuth(uid, role, role), middleware.AdminRequired())
	admin.GET("/storytellers", AdminListStorytellers)
	admin.POST("/storytellers", AdminCreateStoryteller)
	admin.PUT("/storytellers/:id", AdminUpdateStoryteller)
	return r
}

func storytellerRequestBody(t *testing.T, r http.Handler, method, path string, payload any, status int) string {
	t.Helper()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq(method, path, payload))
	if w.Code != status {
		t.Fatalf("%s %s: got %d, want %d: %s", method, path, w.Code, status, w.Body.String())
	}
	return w.Body.String()
}

func TestStorytellerAvailabilityAndRoomPrivacy(t *testing.T) {
	initTestDB(t)
	r := storytellerRouter(t, "user")
	sid := seedScenario(t, "模组")
	presets := []models.StorytellerPreset{
		{Name: "普通", Description: "公开简介", Personality: "私有性格", Pacing: "私有节奏", IsActive: true},
		{Name: "限定", Description: "夜晚", Personality: "私有性格", Pacing: "私有节奏", IsActive: true, NSFW: true},
		{Name: "停用"},
	}
	if err := models.DB.Create(&presets).Error; err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"GET", "POST", "PUT"} {
		path := "/admin/storytellers"
		if method == "PUT" {
			path += "/1"
		}
		storytellerRequestBody(t, r, method, path, nil, 403)
	}
	checkPublic := func(body string) {
		t.Helper()
		for _, secret := range []string{"私有", "personality", "pacing", "seed_key", "\"storyteller\""} {
			if strings.Contains(body, secret) {
				t.Fatalf("public response leaks %q: %s", secret, body)
			}
		}
	}
	for _, tc := range []struct{ site, room bool }{{true, false}, {false, false}, {false, true}, {true, true}} {
		models.SetSiteSetting("allow_nsfw", fmt.Sprint(tc.site))
		enabled := tc.site && tc.room
		body := storytellerRequestBody(t, r, "GET", fmt.Sprintf("/sessions/storytellers?enable_nsfw=%t", tc.room), nil, 200)
		checkPublic(body)
		if !strings.Contains(body, "公开简介") || strings.Contains(body, "停用") || strings.Contains(body, "限定") != enabled || strings.Contains(body, "is_active") {
			t.Fatalf("site=%t room=%t: %s", tc.site, tc.room, body)
		}
		for _, id := range []uint{presets[0].ID, presets[1].ID, presets[2].ID, 9999} {
			status := 400
			if id == presets[0].ID || (id == presets[1].ID && enabled) {
				status = 201
			}
			checkPublic(storytellerRequestBody(t, r, "POST", "/sessions", map[string]any{
				"name": "房间", "scenario_id": sid, "enable_nsfw": tc.room, "storyteller_id": id,
				"storyteller": map[string]any{"personality": "伪造"}, "nsfw": false,
			}, status))
		}
	}
	var rooms []models.GameSession
	if err := models.DB.Find(&rooms).Error; err != nil || len(rooms) != 5 {
		t.Fatalf("created %d rooms: %v", len(rooms), err)
	}
	for _, room := range rooms {
		snapshot := room.Storyteller.Data
		if snapshot == nil || snapshot.Personality != "私有性格" || snapshot.NSFW != (snapshot.ID == presets[1].ID) || (snapshot.NSFW && !room.EnableNSFW) {
			t.Fatalf("unexpected snapshot: %+v", snapshot)
		}
	}
	checkPublic(storytellerRequestBody(t, r, "GET", "/sessions", nil, 200))
	checkPublic(storytellerRequestBody(t, r, "GET", fmt.Sprintf("/sessions/%d", rooms[0].ID), nil, 200))
}

func TestStorytellerAdminEditsAffectOnlyNewRooms(t *testing.T) {
	initTestDB(t)
	admin, player := storytellerRouter(t, "admin"), storytellerRouter(t, "user")
	sid := seedScenario(t, "模组")
	form := map[string]any{
		"id": 200, "seed_key": "midnight", "name": "  原名  ", "description": " 简介 ",
		"personality": " 性格甲 ", "pacing": " 节奏甲 ", "nsfw": true, "is_active": true,
	}
	const path = "/admin/storytellers"
	storytellerRequestBody(t, admin, "POST", path, form, 201)
	var p models.StorytellerPreset
	if err := models.DB.First(&p).Error; err != nil || p.ID == 200 || p.SeedKey != nil || p.Name != "原名" || p.Description != "简介" {
		t.Fatalf("persisted preset: %+v, %v", p, err)
	}
	edit := fmt.Sprintf("%s/%d", path, p.ID)
	room := map[string]any{"scenario_id": sid, "name": "房间", "enable_nsfw": true, "storyteller_id": p.ID}
	storytellerRequestBody(t, player, "POST", "/sessions", room, 201)
	form["name"], form["personality"], form["pacing"], form["nsfw"] = "新名", "性格乙", "节奏乙", false
	storytellerRequestBody(t, admin, "PUT", edit, form, 200)
	room["enable_nsfw"] = false
	storytellerRequestBody(t, player, "POST", "/sessions", room, 201)
	form["is_active"] = false
	storytellerRequestBody(t, admin, "PUT", edit, form, 200)
	storytellerRequestBody(t, player, "POST", "/sessions", room, 400)
	room["storyteller_id"] = 0
	storytellerRequestBody(t, player, "POST", "/sessions", room, 201)
	var rooms []models.GameSession
	if err := models.DB.Order("id").Find(&rooms).Error; err != nil || len(rooms) != 3 {
		t.Fatalf("created %d rooms: %v", len(rooms), err)
	}
	for i, want := range []models.StorytellerSnapshot{
		{ID: p.ID, Name: "原名", Personality: "性格甲", Pacing: "节奏甲", NSFW: true},
		{ID: p.ID, Name: "新名", Personality: "性格乙", Pacing: "节奏乙"},
	} {
		if got := rooms[i].Storyteller.Data; got == nil || *got != want {
			t.Fatalf("room %d: %+v, want %+v", i, got, want)
		}
	}
	if rooms[2].Storyteller.Data != nil {
		t.Fatal("default should not store a preset")
	}
	var page PaginatedResponse[models.StorytellerPreset]
	body := storytellerRequestBody(t, admin, "GET", path+"?page_size=1", nil, 200)
	if err := json.Unmarshal([]byte(body), &page); err != nil || page.Total != 1 || len(page.Items) != 1 || page.Items[0].IsActive || page.Items[0].Pacing != "节奏乙" {
		t.Fatalf("admin list: %s, %v", body, err)
	}
}

func TestStorytellerAdminValidation(t *testing.T) {
	initTestDB(t)
	r := storytellerRouter(t, "admin")
	form := map[string]any{"name": "名", "description": "简介", "personality": "性格", "pacing": "节奏"}
	for field, max := range map[string]int{"name": 40, "description": 200, "personality": 2000, "pacing": 1000} {
		for _, value := range []string{" \t\n", strings.Repeat("字", max+1)} {
			form[field] = value
			storytellerRequestBody(t, r, "POST", "/admin/storytellers", form, 400)
		}
		form[field] = strings.Repeat("字", max)
	}
	storytellerRequestBody(t, r, "PUT", "/admin/storytellers/123", form, 404)
	storytellerRequestBody(t, r, "POST", "/admin/storytellers", form, 201)
}
