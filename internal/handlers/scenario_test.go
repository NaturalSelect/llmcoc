package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/llmcoc/server/internal/middleware"
	"github.com/llmcoc/server/internal/models"
)

func scenarioRouter(userID uint, isAdmin bool) *gin.Engine {
	role := "user"
	if isAdmin {
		role = "admin"
	}
	r := gin.New()
	auth := withAuth(userID, "tester", role)
	r.GET("/scenarios", auth, ListScenarios)
	r.GET("/scenarios/:id", auth, GetScenario)
	r.GET("/scenarios/:id/module", auth, GetScenarioModule)
	r.POST("/scenarios", auth, middleware.AdminRequired(), CreateScenario)
	r.POST("/scenarios/upload", auth, middleware.AdminRequired(), UploadScenario)
	r.POST("/admin/scenarios/:id/revisions", auth, middleware.AdminRequired(), AdminCreateScenarioRevision)
	r.DELETE("/scenarios", auth, ClearScenarios)
	return r
}

func TestListScenarios_Empty(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "u", "user", 0, 3)
	r := scenarioRouter(uid, false)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/scenarios", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	var resp ScenarioListResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(resp.Items) != 0 {
		t.Errorf("want empty, got %d", len(resp.Items))
	}
	if resp.Total != 0 {
		t.Errorf("total = %d, want 0", resp.Total)
	}
	if resp.Page != 1 || resp.PageSize != 20 || resp.TotalPages != 1 {
		t.Errorf("pagination = page %d size %d totalPages %d, want 1/20/1", resp.Page, resp.PageSize, resp.TotalPages)
	}
}

func TestListScenarios_Active(t *testing.T) {
	initTestDB(t)
	seedScenario(t, "Active Scenario")
	// Create an inactive scenario (GORM skips false for default:true columns, so use Exec).
	inactiveID := seedScenario(t, "Inactive")
	models.DB.Exec("UPDATE scenarios SET is_active = false WHERE id = ?", inactiveID)

	uid := seedUser(t, "u", "user", 0, 3)
	r := scenarioRouter(uid, false)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/scenarios", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	var resp ScenarioListResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(resp.Items) != 1 {
		t.Errorf("want 1 active scenario, got %d", len(resp.Items))
	}
	if resp.Total != 1 {
		t.Errorf("total = %d, want 1", resp.Total)
	}
}

func TestListScenarios_PaginatesSecondPage(t *testing.T) {
	initTestDB(t)
	for i := 1; i <= 25; i++ {
		seedScenario(t, fmt.Sprintf("Scenario %02d", i))
	}
	uid := seedUser(t, "u", "user", 0, 3)
	r := scenarioRouter(uid, false)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/scenarios?page=2&page_size=20", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	var resp ScenarioListResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(resp.Items) != 5 {
		t.Errorf("want 5 items, got %d", len(resp.Items))
	}
	if resp.Total != 25 {
		t.Errorf("total = %d, want 25", resp.Total)
	}
	if resp.Page != 2 || resp.PageSize != 20 || resp.TotalPages != 2 {
		t.Errorf("pagination = page %d size %d totalPages %d, want 2/20/2", resp.Page, resp.PageSize, resp.TotalPages)
	}
}

func TestGetScenario_Found(t *testing.T) {
	initTestDB(t)
	sid := seedScenario(t, "The Haunted House")
	uid := seedUser(t, "u", "user", 0, 3)
	r := scenarioRouter(uid, false)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", fmt.Sprintf("/scenarios/%d", sid), nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", w.Code)
	}
	var resp map[string]any
	json.NewDecoder(w.Body).Decode(&resp)
	if resp["name"] != "The Haunted House" {
		t.Errorf("name = %v, want 'The Haunted House'", resp["name"])
	}
}

func TestGetScenario_HidesLegacyTags(t *testing.T) {
	initTestDB(t)
	sid := seedScenario(t, "Legacy Scenario")
	stored := `{"tags":"悬疑","content":{"setting":"旧港","tone_tags":["noir"]},"legacy_field":true}`
	if err := models.DB.Model(&models.Scenario{}).Where("id = ?", sid).Update("content", stored).Error; err != nil {
		t.Fatal(err)
	}
	uid := seedUser(t, "admin", "admin", 0, 3)
	r := scenarioRouter(uid, true)
	for _, suffix := range []string{"", "/module"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, jsonReq("GET", fmt.Sprintf("/scenarios/%d%s", sid, suffix), nil))
		if w.Code != http.StatusOK {
			t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
		}
		body := w.Body.String()
		if strings.Contains(body, `"tags"`) || !strings.Contains(body, `"tone_tags":["noir"]`) || !strings.Contains(body, `"legacy_field":true`) {
			t.Errorf("response should only omit legacy tags: %s", body)
		}
	}
}

func TestGetScenario_NotFound(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "u", "user", 0, 3)
	r := scenarioRouter(uid, false)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("GET", "/scenarios/9999", nil))

	if w.Code != http.StatusNotFound {
		t.Errorf("want 404, got %d", w.Code)
	}
}

func TestCreateScenario_Success(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "admin", "admin", 0, 3)
	r := scenarioRouter(uid, true)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("POST", "/scenarios", map[string]any{
		"name":    "Dark Shadows",
		"tags":    "悬疑",
		"content": map[string]any{},
	}))

	if w.Code != http.StatusCreated {
		t.Fatalf("want 201, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	json.NewDecoder(w.Body).Decode(&resp)
	if resp["name"] != "Dark Shadows" {
		t.Errorf("name = %v, want 'Dark Shadows'", resp["name"])
	}
	if _, exists := resp["tags"]; exists || strings.Contains(w.Body.String(), `"tags"`) {
		t.Errorf("response should not contain tags: %v", resp)
	}
	// Defaults should be applied.
	if resp["difficulty"] != "normal" {
		t.Errorf("difficulty = %v, want 'normal'", resp["difficulty"])
	}
}

func TestCreateScenario_InvalidBody(t *testing.T) {
	initTestDB(t)
	uid := seedUser(t, "admin", "admin", 0, 3)
	r := scenarioRouter(uid, true)

	w := httptest.NewRecorder()
	// Missing required "name" field.
	r.ServeHTTP(w, jsonReq("POST", "/scenarios", map[string]any{
		"content": map[string]any{},
	}))

	if w.Code != http.StatusBadRequest {
		t.Errorf("want 400, got %d", w.Code)
	}
}

// TestClearScenarios_SoftDeletesAllActive 验证清空接口把所有在架剧本软删除（is_active=false），
// 已经软删除过的剧本不受影响，列表接口随后查不到任何剧本。
func TestClearScenarios_SoftDeletesAllActive(t *testing.T) {
	initTestDB(t)
	seedScenario(t, "Scenario A")
	seedScenario(t, "Scenario B")
	alreadyInactive := seedScenario(t, "Already Inactive")
	models.DB.Exec("UPDATE scenarios SET is_active = false WHERE id = ?", alreadyInactive)

	uid := seedUser(t, "admin", "admin", 0, 3)
	r := scenarioRouter(uid, true)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, jsonReq("DELETE", "/scenarios", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	json.NewDecoder(w.Body).Decode(&resp)
	if resp["count"].(float64) != 2 {
		t.Errorf("count = %v, want 2", resp["count"])
	}

	var remaining int64
	models.DB.Model(&models.Scenario{}).Where("is_active = ?", true).Count(&remaining)
	if remaining != 0 {
		t.Errorf("remaining active scenarios = %d, want 0", remaining)
	}
}

func scenarioHTTP(t *testing.T, r *gin.Engine, req *http.Request, want int) string {
	t.Helper()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != want {
		t.Fatalf("%s %s: want %d, got %d: %s", req.Method, req.URL, want, w.Code, w.Body.String())
	}
	return w.Body.String()
}

func TestScenarioProgression_CreateUploadAndSeed(t *testing.T) {
	initTestDB(t)
	r := scenarioRouter(seedUser(t, "admin", "admin", 0, 3), true)
	dir := t.TempDir()
	for i, tc := range []struct{ body, field string }{
		{`{"name":"无来源","content":{"scenes":[{"id":"hall","on_enter":{"requires_all":["key"]}}]}}`, "scenes[0].on_enter"},
		{`{"name":"非法标记","content":{"clues":[{"on_reveal":{"id":"note","set_flags":["bad flag"]}}]}}`, "clues[0].on_reveal"},
		{`{"name":"错误类型","content":{"clues":[{"on_reveal":{"id":"note","set_flags":true}}]}}`, "set_flags"},
		{`{"name":"字段拼错","content":{"scenes":[{"id":"hall","on_enter":{"requires_any":["key"]}}]}}`, "requires_any"},
		{`{"name":"坏格式","content":{}} {}`, "JSON"},
	} {
		for _, req := range []*http.Request{
			httptest.NewRequest("POST", "/scenarios", strings.NewReader(tc.body)),
			onlineUpload(t, "/scenarios/upload", "scenario.json", []byte(tc.body)),
		} {
			if got := scenarioHTTP(t, r, req, 400); !strings.Contains(got, tc.field) {
				t.Errorf("%s: missing %q in %s", req.URL, tc.field, got)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.json", i)), []byte(tc.body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "bad-flat.json"), []byte(`{"scenes":[{"id":"hall","on_enter":{}}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	const valid = `{"name":"合法","content":{"clues":[{"on_reveal":{"id":"note","set_flags":["key"]}}],"scenes":[{"id":"hall","on_enter":{"requires_all":["key"]}}]}}`
	if err := os.WriteFile(filepath.Join(dir, "good.json"), []byte(valid), 0600); err != nil {
		t.Fatal(err)
	}
	SeedScenarios(dir)
	var saved []models.Scenario
	if err := models.DB.Find(&saved).Error; err != nil || len(saved) != 1 || saved[0].Name != "合法" || !saved[0].Content.Data.HasProgression() {
		t.Fatalf("seed: %+v, err=%v", saved, err)
	}
	scenarioHTTP(t, r, onlineUpload(t, "/scenarios/upload", "scenario.json", []byte(valid)), 409)
	for _, req := range []*http.Request{
		httptest.NewRequest("POST", "/scenarios", strings.NewReader(strings.Replace(valid, "合法", "创建", 1))),
		onlineUpload(t, "/scenarios/upload", "scenario.json", []byte(strings.Replace(valid, "合法", "上传", 1))),
	} {
		if got := scenarioHTTP(t, r, req, 201); !strings.Contains(got, "on_reveal") || !strings.Contains(got, "on_enter") {
			t.Fatalf("admin response lost rules: %s", got)
		}
	}
}

func TestScenarioPrivateFields(t *testing.T) {
	const fields = `"Clues":[{"summary":"铜钥匙","ON_REVEAL":{"id":"key","set_flags":["unlocked"],"kp_note":"线索私注"}}],"SCENES":[{"id":"hall","name":"大厅","On_Enter":{"requires_all":["unlocked"],"kp_note":"场景私注"}}]`
	for name, raw := range map[string]string{
		"包装且无HO": `{"Content":{` + fields + `}}`,
		"扁平含HO":  `{` + fields + `,"HANDOUTS":[{"code":"HO1","public_hook":"招募钩子","SeCrEt":"秘密任务"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			initTestDB(t)
			uid := seedUser(t, "player", "user", 0, 3)
			admin := sessionTableRouter(seedUser(t, "admin", "admin", 0, 3), "admin", "admin")
			r := sessionTableRouter(uid, "player", "user")
			auth := withAuth(uid, "player", "user")
			r.POST("/sessions", auth, CreateSession)
			r.GET("/sessions", auth, ListSessions)
			r.GET("/sessions/my-history", auth, ListMyHistorySessions)
			r.GET("/sessions/my-favorites", auth, ListMyFavoriteSessions)
			s := models.Scenario{Name: "旧港"}
			s.Data.Data = json.RawMessage(raw)
			if err := models.DB.Create(&s).Error; err != nil {
				t.Fatal(err)
			}
			view := s
			sanitizeScenarioPrivateFields(&view, false)
			if s.Content.Data.Clues[0].OnReveal == nil || s.Content.Data.Scenes[0].OnEnter == nil || !strings.Contains(string(s.Data.Data), "线索私注") {
				t.Fatal("sanitizing changed the shared scenario")
			}
			checkPublic := func(path, body string) {
				t.Helper()
				lower := strings.ToLower(body)
				for _, key := range []string{"on_reveal", "on_enter", "unlocked", "线索私注", "场景私注", "秘密任务"} {
					if strings.Contains(lower, key) {
						t.Fatalf("%s leaked %q: %s", path, key, body)
					}
				}
				if !strings.Contains(body, "铜钥匙") || (!strings.HasSuffix(path, "/debrief") && strings.Contains(raw, "招募钩子") && !strings.Contains(body, "招募钩子")) {
					t.Fatalf("%s lost public content: %s", path, body)
				}
			}
			created := scenarioHTTP(t, r, jsonReq("POST", "/sessions", gin.H{"name": "旧房间", "scenario_id": s.ID}), 201)
			checkPublic("create", created)
			var room models.GameSession
			if err := json.Unmarshal([]byte(created), &room); err != nil {
				t.Fatal(err)
			}
			scenario := fmt.Sprintf("/scenarios/%d", s.ID)
			session := fmt.Sprintf("/sessions/%d", room.ID)
			for _, path := range []string{"/scenarios", scenario, scenario + "/module", session, "/sessions"} {
				checkPublic(path, scenarioHTTP(t, r, jsonReq("GET", path, nil), 200))
			}
			if err := models.DB.Model(&models.GameSession{}).Where("id = ?", room.ID).Update("status", models.SessionStatusEnded).Error; err != nil {
				t.Fatal(err)
			}
			if err := models.DB.Create(&models.SessionPlayer{SessionID: room.ID, UserID: uid, CharacterCardID: seedCard(t, uid, "玩家")}).Error; err != nil {
				t.Fatal(err)
			}
			if err := models.DB.Create(&models.SessionFavorite{SessionID: room.ID, UserID: uid}).Error; err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{"/sessions/my-history", "/sessions/my-favorites", session + "/debrief"} {
				checkPublic(path, scenarioHTTP(t, r, jsonReq("GET", path, nil), 200))
			}
			for _, path := range []string{"/scenarios", scenario, scenario + "/module", session, session + "/debrief"} {
				body := scenarioHTTP(t, admin, jsonReq("GET", path, nil), 200)
				if !strings.Contains(body, "线索私注") || (!strings.HasSuffix(path, "/debrief") && !strings.Contains(body, "场景私注")) {
					t.Errorf("admin %s lost rules: %s", path, body)
				}
			}
		})
	}
}

func TestAdminCreateScenarioRevision(t *testing.T) {
	initTestDB(t)
	if err := models.DB.AutoMigrate(&models.OnlineModule{}); err != nil {
		t.Fatal(err)
	}
	uid := seedUser(t, "admin", "admin", 0, 3)
	source := models.Scenario{Name: "原版", AdminOnly: true}
	source.Data.Data = json.RawMessage(`{"author":"作者","max_players":2,"content":{
		"setting":"旧港","handouts":[{"code":"HO1","secret":"私密任务"}],
		"scenes":[{"id":"dock","name":"码头"}],
		"clues":[{"nature":"隐藏","summary":"账本","on_reveal":{"id":"ledger","kp_note":"旧规则"}},{"nature":"真实","summary":"钥匙","source":"书架"}]}}`)
	room := models.GameSession{Name: "旧房间", CreatedBy: uid, Status: models.SessionStatusPlaying}
	if err := models.DB.Create(&source).Error; err != nil {
		t.Fatal(err)
	}
	room.ScenarioID = source.ID
	if err := models.DB.Create(&room).Error; err != nil {
		t.Fatal(err)
	}
	module := seedOnlineModule(t, models.OnlineModuleStatusExtracted, func(m *models.OnlineModule) { m.ScenarioID = &source.ID })
	const story = "  最新原文\r\n第二行\n"
	logs := []models.ScenarioGenerationLog{
		{ScenarioID: source.ID, ScenarioName: source.Name, StoryDocument: "旧稿", CreatedAt: time.Now().Add(time.Hour)},
		{ScenarioID: source.ID, ScenarioName: source.Name, StoryDocument: story, LogText: "旧模型对话"},
	}
	if err := models.DB.Create(&logs).Error; err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/admin/scenarios/%d/revisions", source.ID)
	body := json.RawMessage(`{"name":" 新版 ","scenes":[{"id":"vault","name":"金库","description":"铁门","triggers":["抵达"],"on_enter":{"requires_all":["found"],"kp_note":"开门"}}],"clue_rules":[{"id":"key","set_flags":["found"]},null]}`)
	r := scenarioRouter(uid, true)
	got := scenarioHTTP(t, r, jsonReq("POST", path, body), 201)
	var rev models.Scenario
	if err := models.DB.Where("name = ?", "新版").First(&rev).Error; err != nil {
		t.Fatal(err)
	}
	if rev.ID == source.ID || !rev.AdminOnly || !rev.IsActive || rev.Author != "作者" || rev.MaxPlayers != 2 || !strings.Contains(got, "开门") {
		t.Fatalf("revision: %s", got)
	}
	sc := rev.Content.Data
	if sc.Setting != "旧港" || len(sc.Handouts) != 1 || sc.Handouts[0].Secret != "私密任务" || len(sc.Scenes) != 1 || sc.Scenes[0].ID != "vault" || sc.Scenes[0].OnEnter == nil || sc.Scenes[0].OnEnter.KPNote != "开门" {
		t.Fatalf("revision content: %+v", sc)
	}
	if len(sc.Clues) != 2 || sc.Clues[0].Summary != "钥匙" || sc.Clues[0].Source != "书架" || sc.Clues[0].OnReveal == nil || sc.Clues[0].OnReveal.ID != "key" || sc.Clues[1].Summary != "账本" || sc.Clues[1].OnReveal != nil {
		t.Fatalf("clue order or replacement: %+v", sc.Clues)
	}
	var log models.ScenarioGenerationLog
	if err := models.DB.Where("scenario_id = ?", rev.ID).First(&log).Error; err != nil || log.StoryDocument != story || log.ScenarioName != rev.Name || !strings.Contains(log.LogText, "原文") || strings.Contains(log.LogText, "旧模型对话") {
		t.Fatalf("story: %+v, err=%v", log, err)
	}
	var original models.GameSession
	if err := models.DB.Preload("Scenario").First(&original, room.ID).Error; err != nil {
		t.Fatal(err)
	}
	if original.ScenarioID != source.ID || !original.Scenario.IsActive || original.Scenario.Content.Data.Scenes[0].ID != "dock" || original.Scenario.Content.Data.Clues[1].OnReveal == nil || generationLogCount(t, source.ID) != 2 {
		t.Fatalf("changed source or room: %+v", original)
	}
	if link := loadOnlineModule(t, module.ID).ScenarioID; link == nil || *link != source.ID {
		t.Fatalf("changed online module: %+v", link)
	}
	scenarioHTTP(t, r, jsonReq("POST", path, body), 409)
}

func TestAdminCreateScenarioRevision_RejectsInvalidInput(t *testing.T) {
	initTestDB(t)
	id := seedScenario(t, "原版")
	path := fmt.Sprintf("/admin/scenarios/%d/revisions", id)
	admin := scenarioRouter(seedUser(t, "admin", "admin", 0, 3), true)
	player := scenarioRouter(seedUser(t, "player", "user", 0, 3), false)
	const valid = `{"name":"新版","scenes":[],"clue_rules":[]}`
	scenarioHTTP(t, player, jsonReq("POST", path, json.RawMessage(valid)), 403)
	scenarioHTTP(t, admin, jsonReq("POST", "/admin/scenarios/0/revisions", json.RawMessage(valid)), 400)
	scenarioHTTP(t, admin, jsonReq("POST", "/admin/scenarios/9999/revisions", json.RawMessage(valid)), 404)
	for _, tc := range []struct{ body, field string }{
		{`{"name":" ","scenes":[],"clue_rules":[]}`, "name"},
		{`{"name":"新版","clue_rules":[]}`, "scenes"},
		{`{"name":"新版","scenes":[],"clue_rules":null}`, "clue_rules"},
		{`{"name":"新版","scenes":[],"clue_rules":[null]}`, "clue_rules"},
		{`{"name":"新版","scenes":[],"clue_rules":[],"admin_only":false}`, "admin_only"},
		{`{"name":"新版","scenes":[],"clue_rules":[{"id":"x","summary":"替换正文"}]}`, "summary"},
		{`{"name":"新版","scenes":[{"id":"x","name":" "}],"clue_rules":[]}`, "scenes[0].name"},
		{`{"name":"新版","scenes":[{"name":"大厅"}],"clue_rules":[]}`, "scenes[0].id"},
		{`{"name":"新版","scenes":[{"id":"x","name":"门"},{"id":"x","name":"窗"}],"clue_rules":[]}`, "scenes[1].id"},
		{`{"name":"新版","scenes":[{"id":"x","name":"门","on_enter":{"requires_all":["key"]}}],"clue_rules":[]}`, "requires_all"},
		{valid + "{}", "JSON"},
	} {
		got := scenarioHTTP(t, admin, httptest.NewRequest("POST", path, strings.NewReader(tc.body)), 400)
		if !strings.Contains(got, tc.field) {
			t.Errorf("%s: missing %q in %s", tc.body, tc.field, got)
		}
	}
	seedGenerationLog(t, id)
	if err := models.DB.Create(&models.ScenarioGenerationLog{ScenarioID: id, StoryDocument: "  "}).Error; err != nil {
		t.Fatal(err)
	}
	scenarioHTTP(t, admin, jsonReq("POST", path, json.RawMessage(valid)), 201)
	var rev models.Scenario
	if err := models.DB.Where("name = ?", "新版").First(&rev).Error; err != nil || generationLogCount(t, rev.ID) != 0 {
		t.Fatalf("empty latest story must not fall back: %v", err)
	}
}

func TestAdminCreateScenarioRevision_StoryFailureRollsBack(t *testing.T) {
	initTestDB(t)
	id := seedScenario(t, "原版")
	seedGenerationLog(t, id)
	if err := models.DB.Exec(`CREATE TRIGGER reject_copy BEFORE INSERT ON scenario_generation_logs BEGIN SELECT RAISE(ABORT, 'write failed'); END`).Error; err != nil {
		t.Fatal(err)
	}
	r := scenarioRouter(seedUser(t, "admin", "admin", 0, 3), true)
	path := fmt.Sprintf("/admin/scenarios/%d/revisions", id)
	scenarioHTTP(t, r, jsonReq("POST", path, json.RawMessage(`{"name":"新版","scenes":[],"clue_rules":[]}`)), 500)
	var n int64
	if err := models.DB.Model(&models.Scenario{}).Count(&n).Error; err != nil || n != 1 || generationLogCount(t, id) != 1 {
		t.Fatalf("partial revision saved: scenarios=%d, err=%v", n, err)
	}
}
