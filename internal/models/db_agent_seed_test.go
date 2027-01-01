// NOTE: db_agent_seed_test.go 验证 seedDefaultAgentConfigs 对已下线 Agent 角色的清理，
// 以及为 diffusion_translator 播种默认启用的配置行。
package models

import (
	"slices"
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func openSeedTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("get sql db: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	if err := db.AutoMigrate(&LLMProviderConfig{}, &AgentConfig{}); err != nil {
		t.Fatalf("auto-migrate: %v", err)
	}
	prev := DB
	DB = db
	t.Cleanup(func() {
		DB = prev
		_ = sqlDB.Close()
	})
	return db
}

func TestSeedDefaultAgentConfigs_RemovesTranslator(t *testing.T) {
	db := openSeedTestDB(t)

	if err := db.Create(&AgentConfig{Role: "translator", ModelName: "gpt-4o", IsActive: true}).Error; err != nil {
		t.Fatalf("seed legacy translator row: %v", err)
	}

	seedDefaultAgentConfigs()

	var count int64
	db.Model(&AgentConfig{}).Where("role = ?", "translator").Count(&count)
	if count != 0 {
		t.Errorf("translator rows after seed = %d, want 0", count)
	}
	db.Model(&AgentConfig{}).Where("role = ?", string(AgentRoleLawyer)).Count(&count)
	if count != 1 {
		t.Errorf("lawyer rows after seed = %d, want 1 (seed should still create active roles)", count)
	}
}

func TestSeedDefaultAgentConfigs_RemovesEvaluatorAndGrowth(t *testing.T) {
	db := openSeedTestDB(t)

	for _, role := range []string{"evaluator", "growth"} {
		if err := db.Create(&AgentConfig{Role: AgentRole(role), ModelName: "gpt-4o", IsActive: true}).Error; err != nil {
			t.Fatalf("seed legacy %s row: %v", role, err)
		}
	}

	seedDefaultAgentConfigs()

	for _, role := range []string{"evaluator", "growth"} {
		var count int64
		db.Model(&AgentConfig{}).Where("role = ?", role).Count(&count)
		if count != 0 {
			t.Errorf("%s rows after seed = %d, want 0", role, count)
		}
	}
}

func TestSeedDefaultAgentConfigs_RemovesRetiredRoles(t *testing.T) {
	db := openSeedTestDB(t)
	retired := []string{"npc", "npc_nsfw", "dramaturg", "writer", "writer_nsfw"}

	for _, role := range retired {
		if err := db.Create(&AgentConfig{Role: AgentRole(role), ModelName: "gpt-4o", IsActive: true}).Error; err != nil {
			t.Fatalf("seed legacy %s row: %v", role, err)
		}
	}

	seedDefaultAgentConfigs()

	for _, role := range retired {
		var count int64
		db.Model(&AgentConfig{}).Where("role = ?", role).Count(&count)
		if count != 0 {
			t.Errorf("%s rows after seed = %d, want 0", role, count)
		}
	}
	var count int64
	db.Model(&AgentConfig{}).Where("role = ?", string(AgentRoleLawyer)).Count(&count)
	if count != 1 {
		t.Errorf("lawyer rows after seed = %d, want 1 (seed should still create active roles)", count)
	}
}

// NOTE: NPC 和 dramaturg 的历史数据应被清理，两个 Writer 角色的统计和转录在重复启动后仍要保留。
func TestPurgeRetiredAgentData(t *testing.T) {
	db := openSeedTestDB(t)
	if err := db.AutoMigrate(&LLMLatencyStat{}, &AgentTranscript{}, &AgentTranscriptTurn{}, &SiteSetting{}); err != nil {
		t.Fatalf("auto-migrate: %v", err)
	}

	for _, role := range []string{"npc", "npc_nsfw", "dramaturg", "director", "writer", "writer_nsfw"} {
		if err := db.Create(&LLMLatencyStat{Role: role, Model: "gpt-4o", Method: "chat", Count: 1}).Error; err != nil {
			t.Fatalf("seed stat %s: %v", role, err)
		}
	}
	for _, key := range []string{"npc:老板", "npc:醉汉", "dramaturg", "director", "writer", "writer_nsfw"} {
		if err := db.Create(&AgentTranscript{SessionID: 1, AgentKey: key}).Error; err != nil {
			t.Fatalf("seed transcript %s: %v", key, err)
		}
		if err := db.Create(&AgentTranscriptTurn{SessionID: 1, AgentKey: key, Seq: 0}).Error; err != nil {
			t.Fatalf("seed transcript turn %s: %v", key, err)
		}
	}

	for _, key := range []string{"dramaturg_history_max_tokens", "max_consecutive_empty_rounds"} {
		if err := db.Create(&SiteSetting{Key: key, Value: "7"}).Error; err != nil {
			t.Fatalf("seed setting %s: %v", key, err)
		}
	}

	for range 2 {
		purgeRetiredAgentData()
		seedDefaultAgentConfigs()
		seedDefaultSiteSettings()
	}

	if got := GetSiteSetting("dramaturg_history_max_tokens", ""); got != "" {
		t.Errorf("retired setting still present: %q", got)
	}
	if got := GetSiteSetting("max_consecutive_empty_rounds", ""); got != "7" {
		t.Errorf("unrelated setting = %q, want 7", got)
	}

	want := []string{"director", "writer", "writer_nsfw"}
	var roles []string
	db.Model(&LLMLatencyStat{}).Order("role").Pluck("role", &roles)
	if !slices.Equal(roles, want) {
		t.Errorf("remaining stat roles = %v, want %v", roles, want)
	}
	var keys []string
	db.Model(&AgentTranscript{}).Order("agent_key").Pluck("agent_key", &keys)
	if !slices.Equal(keys, want) {
		t.Errorf("remaining transcript keys = %v, want %v", keys, want)
	}
	var turnKeys []string
	db.Model(&AgentTranscriptTurn{}).Order("agent_key").Pluck("agent_key", &turnKeys)
	if !slices.Equal(turnKeys, want) {
		t.Errorf("remaining transcript turn keys = %v, want %v", turnKeys, want)
	}
}

func TestSeedDefaultAgentConfigs_SeedsDiffusionTranslator(t *testing.T) {
	db := openSeedTestDB(t)

	seedDefaultAgentConfigs()

	var cfg AgentConfig
	if err := db.Where("role = ?", string(AgentRoleDiffusionTranslator)).First(&cfg).Error; err != nil {
		t.Fatalf("diffusion_translator row not seeded: %v", err)
	}
	if !cfg.IsActive {
		t.Error("diffusion_translator should be active by default so enabling a painter's diffusion mode works out of the box")
	}
	if cfg.Temperature > 0.5 {
		t.Errorf("temperature = %v, want a low value so the tag output stays faithful to the scene", cfg.Temperature)
	}
}

func TestSeedDefaultAgentConfigs_SeedsPainterHQ(t *testing.T) {
	db := openSeedTestDB(t)

	seedDefaultAgentConfigs()

	var cfg AgentConfig
	if err := db.Where("role = ?", string(AgentRolePainterHQ)).First(&cfg).Error; err != nil {
		t.Fatalf("painter_hq row not seeded: %v", err)
	}
	if cfg.IsActive {
		t.Error("painter_hq should be inactive by default so portraits fail loudly until an admin binds an image model")
	}
}

func TestSeedDefaultAgentConfigs_SeedsEmbeddingInactive(t *testing.T) {
	db := openSeedTestDB(t)

	seedDefaultAgentConfigs()

	var cfg AgentConfig
	if err := db.Where("role = ?", string(AgentRoleEmbedding)).First(&cfg).Error; err != nil {
		t.Fatalf("embedding row not seeded: %v", err)
	}
	if cfg.IsActive {
		t.Error("embedding should be inactive by default so the Lawyer cache keeps using tag matching until an admin binds an embedding model")
	}
	if cfg.ModelName != "text-embedding-3-small" {
		t.Errorf("model = %q, want text-embedding-3-small", cfg.ModelName)
	}
}

func TestSeedDefaultAgentConfigs_SeedsSystemOneInactive(t *testing.T) {
	db := openSeedTestDB(t)

	seedDefaultAgentConfigs()

	var cfg AgentConfig
	if err := db.Where("role = ?", string(AgentRoleSystemOne)).First(&cfg).Error; err != nil {
		t.Fatalf("systemone row not seeded: %v", err)
	}
	if cfg.IsActive {
		t.Error("systemone should be inactive by default so player input is not sent to a third party until an admin binds a TypeSafe key")
	}
	if cfg.ModelName != "gemini-decision-1" {
		t.Errorf("model = %q, want gemini-decision-1", cfg.ModelName)
	}
}

func TestSeedDefaultAgentConfigs_SeedsCompanionInactive(t *testing.T) {
	db := openSeedTestDB(t)

	seedDefaultAgentConfigs()

	var cfg AgentConfig
	if err := db.Where("role = ?", string(AgentRoleCompanion)).First(&cfg).Error; err != nil {
		t.Fatalf("companion row not seeded: %v", err)
	}
	if cfg.IsActive {
		t.Error("companion should be inactive by default so rooms cannot add an AI player until an admin binds a function-calling model")
	}
}

func TestSeedDefaultAgentConfigs_SeedsChoreInactive(t *testing.T) {
	db := openSeedTestDB(t)

	seedDefaultAgentConfigs()

	var cfg AgentConfig
	if err := db.Where("role = ?", string(AgentRoleChore)).First(&cfg).Error; err != nil {
		t.Fatalf("chore row not seeded: %v", err)
	}
	if cfg.IsActive {
		t.Error("chore should be inactive by default so character generation and other chores use the normal Director's model until an admin binds one")
	}
}

func TestSeedDefaultAgentConfigs_SeedsDirectorNSFWInactive(t *testing.T) {
	db := openSeedTestDB(t)

	seedDefaultAgentConfigs()

	var cfg AgentConfig
	if err := db.Where("role = ?", string(AgentRoleDirectorNSFW)).First(&cfg).Error; err != nil {
		t.Fatalf("director_nsfw row not seeded: %v", err)
	}
	if cfg.IsActive {
		t.Error("director_nsfw should be inactive by default so every cycle keeps using the Director until an admin binds one")
	}
	if !cfg.WithJailbreak {
		t.Error("director_nsfw should carry the Director's jailbreak default")
	}
}

func TestSeedDefaultAgentConfigs_PreservesResponsesSettings(t *testing.T) {
	db := openSeedTestDB(t)
	seedDefaultAgentConfigs()

	var config AgentConfig
	if err := db.Where("role = ?", AgentRoleDirector).First(&config).Error; err != nil {
		t.Fatal(err)
	}
	if config.ResponsesFast || config.ResponsesContinuation {
		t.Fatalf("Responses settings must default to off: %+v", config)
	}
	if err := db.Model(&config).Updates(AgentConfig{ResponsesFast: true, ResponsesContinuation: true}).Error; err != nil {
		t.Fatal(err)
	}
	seedDefaultAgentConfigs()
	if err := db.First(&config, config.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !config.ResponsesFast || !config.ResponsesContinuation {
		t.Fatal("seeding reset a saved Responses setting")
	}
}

func TestSeedDefaultSiteSettings_SeedsNSFWRouteThresholdWithoutOverwriting(t *testing.T) {
	db := openSeedTestDB(t)
	if err := db.AutoMigrate(&SiteSetting{}); err != nil {
		t.Fatalf("auto-migrate: %v", err)
	}

	seedDefaultSiteSettings()
	if got := GetSiteSetting("nsfw_route_threshold", "MISSING"); got != DefaultNSFWRouteThreshold {
		t.Fatalf("seeded nsfw_route_threshold = %q, want %q", got, DefaultNSFWRouteThreshold)
	}

	if err := SetSiteSetting("nsfw_route_threshold", "0.35"); err != nil {
		t.Fatalf("SetSiteSetting: %v", err)
	}
	seedDefaultSiteSettings()
	if got := GetSiteSetting("nsfw_route_threshold", "MISSING"); got != "0.35" {
		t.Errorf("re-seeding must not overwrite an admin-set value, got %q", got)
	}
}

func TestSeedDefaultSiteSettings_SeedsLawyerSimilarityWithoutOverwriting(t *testing.T) {
	db := openSeedTestDB(t)
	if err := db.AutoMigrate(&SiteSetting{}); err != nil {
		t.Fatalf("auto-migrate: %v", err)
	}

	seedDefaultSiteSettings()
	if got := GetSiteSetting("lawyer_cache_min_similarity", "MISSING"); got != DefaultLawyerCacheMinSimilarity {
		t.Fatalf("seeded lawyer_cache_min_similarity = %q, want %q", got, DefaultLawyerCacheMinSimilarity)
	}

	if err := SetSiteSetting("lawyer_cache_min_similarity", "0.55"); err != nil {
		t.Fatalf("SetSiteSetting: %v", err)
	}
	seedDefaultSiteSettings()
	if got := GetSiteSetting("lawyer_cache_min_similarity", "MISSING"); got != "0.55" {
		t.Errorf("re-seeding must not overwrite an admin-set value, got %q", got)
	}
}

func TestSeedDefaultSiteSettings_RelationJournalLimits(t *testing.T) {
	db := openSeedTestDB(t)
	if err := db.AutoMigrate(&SiteSetting{}); err != nil {
		t.Fatal(err)
	}
	defaults := DefaultRelationJournalLimits()
	if got := LoadRelationJournalLimits(); got != defaults {
		t.Fatalf("缺失设置时未沿用默认阈值：%+v", got)
	}
	seedDefaultSiteSettings()
	if got := GetSiteSetting(RelationJournalLimitsKey, ""); got != defaults.SettingValue() {
		t.Fatalf("未播种关系历史设置：%s", got)
	}
	custom := defaults
	custom.EntryLimit = 12
	if err := SetSiteSetting(RelationJournalLimitsKey, custom.SettingValue()); err != nil {
		t.Fatal(err)
	}
	seedDefaultSiteSettings()
	if got := LoadRelationJournalLimits(); got != custom {
		t.Fatalf("重新播种覆盖了自定义阈值：%+v", got)
	}
	custom.KeepRecent = 13
	if err := SetSiteSetting(RelationJournalLimitsKey, custom.SettingValue()); err != nil {
		t.Fatal(err)
	}
	if got := LoadRelationJournalLimits(); got != defaults {
		t.Fatalf("非法配置应整体回落：%+v", got)
	}
}

func TestSeedDefaultSiteSettings_CharacterTextLimits(t *testing.T) {
	db := openSeedTestDB(t)
	if err := db.AutoMigrate(&SiteSetting{}); err != nil {
		t.Fatal(err)
	}
	defaults := CharacterTextLimits{Appearance: 100, Traits: 100}
	if got := LoadCharacterTextLimits(); got != defaults {
		t.Fatalf("缺失设置时应回落到默认字数：%+v", got)
	}
	seedDefaultSiteSettings()
	for _, key := range []string{CharacterAppearanceMaxCharsKey, CharacterTraitsMaxCharsKey} {
		if got := GetSiteSetting(key, ""); got != "100" {
			t.Fatalf("默认字数上限错误：%s = %q", key, got)
		}
	}
	if err := SetSiteSetting(CharacterTraitsMaxCharsKey, "135"); err != nil {
		t.Fatal(err)
	}
	if err := SetSiteSetting(CharacterAppearanceMaxCharsKey, "-1"); err != nil {
		t.Fatal(err)
	}
	seedDefaultSiteSettings()
	if got := LoadCharacterTextLimits(); got.Appearance != 100 || got.Traits != 135 {
		t.Fatalf("仅非法字段应回落，重新播种不能覆盖自定义上限：%+v", got)
	}
}

func TestSeedDefaultSiteSettings_RegenGuidanceLimit(t *testing.T) {
	db := openSeedTestDB(t)
	if err := db.AutoMigrate(&SiteSetting{}); err != nil {
		t.Fatal(err)
	}
	seedDefaultSiteSettings()
	if got := GetSiteSetting(RegenGuidanceMaxCharsKey, ""); got != "200" {
		t.Fatalf("重新生成指导语默认上限应为 200，实际为 %q", got)
	}
	if err := SetSiteSetting(RegenGuidanceMaxCharsKey, "500"); err != nil {
		t.Fatal(err)
	}
	seedDefaultSiteSettings()
	if got := LoadRegenGuidanceLimit(); got != 500 {
		t.Fatalf("重新播种不应覆盖指导语上限，实际为 %d", got)
	}
	if err := SetSiteSetting(RegenGuidanceMaxCharsKey, "0"); err != nil {
		t.Fatal(err)
	}
	if got := LoadRegenGuidanceLimit(); got != 200 {
		t.Fatalf("非法指导语上限应回落到 200，实际为 %d", got)
	}
}

func TestSeedDefaultSiteSettings_MaxConsecutiveEmptyRounds(t *testing.T) {
	db := openSeedTestDB(t)
	if err := db.AutoMigrate(&SiteSetting{}); err != nil {
		t.Fatal(err)
	}
	const key = "max_consecutive_empty_rounds"
	seedDefaultSiteSettings()
	if got := GetSiteSetting(key, ""); got != "3" {
		t.Fatalf("seeded %s = %q, want 3", key, got)
	}
	if err := SetSiteSetting(key, "5"); err != nil {
		t.Fatal(err)
	}
	seedDefaultSiteSettings()
	if got := GetSiteSetting(key, ""); got != "5" {
		t.Errorf("re-seeding changed %s to %q", key, got)
	}
}

func TestSeedDefaultSiteSettings_SeedsSessionRetentionWithoutOverwriting(t *testing.T) {
	db := openSeedTestDB(t)
	if err := db.AutoMigrate(&SiteSetting{}); err != nil {
		t.Fatalf("auto-migrate: %v", err)
	}

	seedDefaultSiteSettings()
	if got := GetSiteSetting("session_retention_days", "MISSING"); got != "30" {
		t.Fatalf("seeded session_retention_days = %q, want 30", got)
	}

	if err := SetSiteSetting("session_retention_days", "0"); err != nil {
		t.Fatalf("SetSiteSetting: %v", err)
	}
	seedDefaultSiteSettings()
	if got := GetSiteSetting("session_retention_days", "MISSING"); got != "0" {
		t.Errorf("re-seeding must not overwrite an admin-set value (0 disables purge), got %q", got)
	}
}

func TestSeedDefaultSiteSettings_SeedsInputGuardThresholdWithoutOverwriting(t *testing.T) {
	db := openSeedTestDB(t)
	if err := db.AutoMigrate(&SiteSetting{}); err != nil {
		t.Fatalf("auto-migrate: %v", err)
	}

	seedDefaultSiteSettings()
	if got := GetSiteSetting("input_guard_block_threshold", "MISSING"); got != DefaultInputGuardBlockThreshold {
		t.Fatalf("seeded input_guard_block_threshold = %q, want %q", got, DefaultInputGuardBlockThreshold)
	}

	if err := SetSiteSetting("input_guard_block_threshold", "0.65"); err != nil {
		t.Fatalf("SetSiteSetting: %v", err)
	}
	seedDefaultSiteSettings()
	if got := GetSiteSetting("input_guard_block_threshold", "MISSING"); got != "0.65" {
		t.Errorf("re-seeding must not overwrite an admin-set value, got %q", got)
	}
}
