package main

import (
	"bytes"
	"crypto/sha256"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/pgtest"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func legacyDB(t *testing.T) (string, *gorm.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "llmcoc.db")
	db, err := gorm.Open(sqlite.Open(path+"?_journal_mode=WAL&_foreign_keys=on"), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := db.DB()
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = pool.Close() })
	if err := models.PrepareSchema(db); err != nil {
		t.Fatal(err)
	}
	execSQL(t, db, "PRAGMA wal_checkpoint(TRUNCATE)")
	execSQL(t, db, "PRAGMA wal_autocheckpoint=0")
	return path, db
}

func execSQL(t *testing.T, db *gorm.DB, query string, args ...any) {
	t.Helper()
	if err := db.Exec(query, args...).Error; err != nil {
		t.Fatal(err)
	}
}

func snapshotHashes(t *testing.T, path string) [][32]byte {
	t.Helper()
	var hashes [][32]byte
	for _, suffix := range []string{"", "-wal", "-shm"} {
		b, err := os.ReadFile(path + suffix)
		if err != nil || len(b) == 0 {
			t.Fatalf("file %q missing or empty: %v", suffix, err)
		}
		hashes = append(hashes, sha256.Sum256(b))
	}
	return hashes
}

func TestPostgresImport(t *testing.T) {
	target := pgtest.Open(t)
	path, old := legacyDB(t)
	const inventory = `[ {"name":"药品", "quantity":2, "extra":true} ]`
	const snapshot = `{"id": 5,"name":"预设"}`
	created := time.Date(2026, 10, 1, 11, 30, 22, 456789000, time.FixedZone("east", 8*3600))
	execSQL(t, old, `INSERT INTO users (id, username, email, password_hash, is_banned, coins, card_slots, warehouse, created_at) VALUES (7, 'alice', 'alice@test', 'hashed', 1, 81, 0, ?, ?)`, inventory, created)
	execSQL(t, old, `INSERT INTO users (id, username, email, password_hash) VALUES (999, 'gone', 'gone@test', 'xxx')`)
	execSQL(t, old, `DELETE FROM users WHERE id=999`)
	execSQL(t, old, `INSERT INTO character_cards (id, user_id, name, stats, skills, portrait_hash, is_active) VALUES (8, 7, '调查员', '{}', '{}', 'portrait', 0)`)
	execSQL(t, old, `INSERT INTO scenarios (id, name, content) VALUES (9, '测试', '{"content":{"game_start_time":"1923-10-15T18:00"}}')`)
	execSQL(t, old, `INSERT INTO game_sessions (id, name, scenario_id, created_by, storyteller, status, turn_round) VALUES (10, '旧房间', 9, 7, ?, 'playing', 3)`, snapshot)
	execSQL(t, old, `ALTER TABLE game_sessions DROP COLUMN game_time`)
	npcText := strings.Repeat("旧档案", 80)
	execSQL(t, old, `INSERT INTO session_npcs (session_id, name, race, occupation, attitude, goal, risk_pref, location, wound_state)
		VALUES (10, ?, ?, ?, ?, ?, ?, ?, ?)`, npcText, npcText, npcText, npcText, npcText, npcText, npcText, npcText)
	execSQL(t, old, `INSERT INTO llm_provider_configs (id, name, provider, api_key, is_active) VALUES (3, 'provider', 'custom', 'test-key', 0)`)
	execSQL(t, old, `INSERT INTO agent_configs (role, provider_config_id, max_tokens) VALUES ('director', 3, 0)`)
	execSQL(t, old, `ALTER TABLE agent_configs DROP COLUMN with_jailbreak`)
	execSQL(t, old, `INSERT INTO agent_transcripts (session_id, agent_key, data) VALUES (10, 'director', '{"next_seq":1,"writer_seen":77}')`)
	execSQL(t, old, `INSERT INTO agent_transcript_turns (session_id, agent_key, seq, turn) VALUES (10, 'director', 0, '{"seq":0,"floor":5}')`)
	execSQL(t, old, `INSERT INTO site_settings (key, value) VALUES ('自定义', ''), ('initial_coins', '0')`)
	for range 103 {
		execSQL(t, old, `INSERT INTO messages (session_id, role, content, user_id, writer_direction) VALUES (10, 'assistant', '历史正文', NULL, '指令')`)
	}
	before := snapshotHashes(t, path)
	if err := migrate(path, target); err != nil {
		t.Fatal(err)
	}
	for i, hash := range snapshotHashes(t, path) {
		if hash != before[i] {
			t.Fatalf("source file %d changed", i)
		}
	}
	for _, check := range []string{
		`SELECT count(*)=1 FROM users`,
		`SELECT password_hash='hashed' AND coins=81 AND card_slots=0 AND is_banned FROM users WHERE id=7`,
		`SELECT NOT is_active AND portrait_hash='portrait' FROM character_cards WHERE id=8`,
		`SELECT game_time='1923-10-15T19:00' FROM game_sessions WHERE id=10`,
		`SELECT api_key='test-key' AND NOT is_active FROM llm_provider_configs WHERE id=3`,
		`SELECT with_jailbreak AND max_tokens=0 AND provider_config_id=3 FROM agent_configs WHERE role='director'`,
		`SELECT count(*)=103 FROM messages WHERE user_id IS NULL AND content='历史正文' AND writer_direction='指令'`,
		`SELECT count(*)=2 FROM site_settings`,
	} {
		var ok bool
		if err := target.Raw(check).Row().Scan(&ok); err != nil || !ok {
			t.Fatalf("check failed: %s: %v", check, err)
		}
	}
	var npc models.SessionNPC
	if err := target.Where("session_id = ?", 10).First(&npc).Error; err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{npc.Name, npc.Race, npc.Occupation, npc.Attitude, npc.Goal, npc.RiskPref, npc.Location, npc.WoundState} {
		if field != npcText {
			t.Fatal("NPC text changed during import")
		}
	}
	var gotTime time.Time
	var warehouse, storyteller string
	if err := target.Raw(`SELECT created_at, warehouse, (SELECT storyteller FROM game_sessions WHERE id=10) FROM users WHERE id=7`).Row().Scan(&gotTime, &warehouse, &storyteller); err != nil || !gotTime.Equal(created) || warehouse != inventory || storyteller != snapshot {
		t.Fatalf("timestamp or JSON changed: %v", err)
	}
	user := models.User{Username: "next", Email: "next@test", PasswordHash: "hash"}
	if err := target.Create(&user).Error; err != nil || user.ID != 1000 {
		t.Fatalf("new user id = %d: %v", user.ID, err)
	}
	prev := models.DB
	models.DB = target
	t.Cleanup(func() { models.DB = prev })
	rec, found, err := models.LoadTranscript(10, "director")
	data := rec.Data.Data
	if err != nil || !found || data.NextSeq != 1 || data.WriterSeen != 77 || len(data.Turns) != 1 || data.Turns[0].Seq != 0 || data.Turns[0].Floor != 5 {
		t.Fatalf("history lost: %v", err)
	}
	data.NextSeq++
	if err := models.SaveTranscript(10, "director", 1, data, models.TranscriptTurnChanges{Insert: []models.TranscriptTurn{{Seq: 1, Floor: 6}}}); err != nil {
		t.Fatal(err)
	}
	if err := migrate(path, target); err == nil || !strings.Contains(err.Error(), "拒绝覆盖") {
		t.Fatalf("second run: %v", err)
	}
	rec, _, err = models.LoadTranscript(10, "director")
	if err != nil || len(rec.Data.Data.Turns) != 2 {
		t.Fatalf("new turns overwritten: %v", err)
	}
}

func TestPostgresImportScenarioSourceFiles(t *testing.T) {
	target := pgtest.Open(t)
	path, old := legacyDB(t)
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	const primary = "正文.md"
	const illustration = "插图/地图,一层.png"
	editions := []models.Scenario{{Name: "旧港", SourceBacked: true}, {Name: "新港", SourceBacked: true}}
	for i := range editions {
		scenario := &editions[i]
		if err := old.Create(scenario).Error; err != nil {
			t.Fatal(err)
		}
		header := models.ScenarioSource{ScenarioID: scenario.ID, PrimaryPath: primary}
		files := []models.ScenarioSourceFile{
			{Path: primary, Kind: "md", OriginalBytes: []byte(scenario.Name), Text: scenario.Name},
			{Path: illustration, Kind: "png", Origin: primary, OriginalBytes: picture.Bytes()},
		}
		if err := old.Transaction(func(tx *gorm.DB) error { return models.StoreScenarioSource(tx, header, files) }); err != nil {
			t.Fatal(err)
		}
	}
	if err := migrate(path, target); err != nil {
		t.Fatal(err)
	}
	for _, scenario := range editions {
		source, err := models.OpenScenarioSource(target, scenario.ID)
		if err != nil {
			t.Fatal(err)
		}
		if text, err := source.Text(primary); err != nil || text != scenario.Name {
			t.Fatalf("模组 %d 的同名正文丢失或串版：%v", scenario.ID, err)
		}
		if data, err := source.Image(illustration); err != nil || !bytes.Equal(data, picture.Bytes()) {
			t.Fatalf("模组 %d 的图片原件丢失或被改写：%v", scenario.ID, err)
		}
	}
}

func TestPostgresImportRollbackAndRetry(t *testing.T) {
	target := pgtest.Open(t)
	path, old := legacyDB(t)
	execSQL(t, old, `INSERT INTO users (username, email, password_hash) VALUES ('alice', 'a@test', 'hash')`)
	execSQL(t, old, `INSERT INTO llm_provider_configs (name, provider, api_key) VALUES ('test', 'custom', ?)`, strings.Repeat("secret", 100))
	err := migrate(path, target)
	if err == nil || !strings.Contains(err.Error(), "llm_provider_configs") || strings.Contains(err.Error(), "secret") {
		t.Fatalf("expected redacted column length error, got %v", err)
	}
	if target.Migrator().HasTable(&models.User{}) {
		t.Fatal("failed migration left users behind")
	}
	execSQL(t, old, `UPDATE llm_provider_configs SET api_key='ok'`)
	if err := migrate(path, target); err != nil {
		t.Fatal(err)
	}
}

func TestRejectInvalidSQLite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "source.db")
	if err := migrate(path, nil); err == nil {
		t.Fatal("accepted missing source")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("missing source was created")
	}
	for _, data := range []string{"", "not a database"} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if err := migrate(path, nil); err == nil {
			t.Fatal("accepted invalid database")
		}
	}
}

func TestRejectBrokenForeignKeys(t *testing.T) {
	path, db := legacyDB(t)
	execSQL(t, db, "PRAGMA foreign_keys=OFF")
	execSQL(t, db, `INSERT INTO character_cards (user_id, name, stats, skills) VALUES (71, '测试', '{}', '{}')`)
	if err := migrate(path, nil); err == nil || !strings.Contains(err.Error(), "外键") {
		t.Fatalf("invalid reference: %v", err)
	}
}
