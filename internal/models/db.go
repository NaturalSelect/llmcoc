// NOTE: Package models handles database initialization and schema migrations.
package models

import (
	"errors"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/llmcoc/server/internal/config"
	"github.com/llmcoc/server/internal/logging"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var DB *gorm.DB

func OpenPostgres(dsn string) (*gorm.DB, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, errors.New("请设置 DATABASE_URL 或 database.dsn 指向 PostgreSQL")
	}
	// NOTE: 驱动的解析错误可能包含原始连接串，连接阶段和离线导入都不打印 SQL 或参数。
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		return nil, errors.New("无法连接 PostgreSQL，请检查数据库地址、凭据和服务状态")
	}
	return db, nil
}

func LockSchema(tx *gorm.DB) error {
	var locked bool
	if err := tx.Raw("SELECT pg_try_advisory_xact_lock(hashtext('llmcoc.schema'), hashtext(current_schema()))").Row().Scan(&locked); err != nil {
		return err
	}
	if !locked {
		return errors.New("另一个进程正在初始化或迁移数据库")
	}
	return nil
}

func InitDB() error {
	db, err := OpenPostgres(config.Global.Database.DSN)
	if err != nil {
		return err
	}
	if err := initSchema(db, config.Global.Database.Path); err != nil {
		pool, _ := db.DB()
		_ = pool.Close()
		return err
	}
	DB = db.Session(&gorm.Session{
		Logger: logger.New(log.New(os.Stdout, "\r\n", log.LstdFlags), logger.Config{
			SlowThreshold:             200 * time.Millisecond,
			LogLevel:                  logger.Warn,
			IgnoreRecordNotFoundError: true,
			ParameterizedQueries:      true,
		}),
	})
	backfillLegacyItems()
	purgeRetiredAgentData()
	backfillTranscriptTurns()
	seedDefaultData()
	logging.For("models").Info("PostgreSQL initialized")
	return nil
}

func initSchema(db *gorm.DB, legacyPath string) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := LockSchema(tx); err != nil {
			return err
		}
		if !tx.Migrator().HasTable(&User{}) {
			for _, path := range []string{legacyPath, legacyPath + "-wal"} {
				info, err := os.Stat(path)
				if err != nil && !errors.Is(err, os.ErrNotExist) {
					return err
				}
				if err == nil && info.Size() > 0 {
					return errors.New("检测到旧 SQLite 库，请先停服并执行 docker compose run --rm migrate")
				}
			}
		}
		return PrepareSchema(tx)
	})
}

// NOTE: 导入也按此顺序写入，外键引用的父表必须排在子表之前。
func SchemaModels() []any {
	return []any{
		&User{},
		&CharacterCard{},
		&CharacterDraft{},
		&Scenario{},
		&ScenarioGenerationLog{},
		&GameSession{},
		&StorytellerPreset{},
		&SessionPlayer{},
		&SessionFavorite{},
		&SessionNPC{},
		&SessionNPCMemory{},
		&SessionTurnAction{},
		&SessionOOCMessage{},
		&SessionClue{},
		&SessionNote{},
		&Message{},
		&ShopItem{},
		&Transaction{},
		&CoinRecharge{},
		&AuctionListing{},
		&LLMProviderConfig{},
		&AgentConfig{},
		&GameEvaluation{},
		&SiteSetting{},
		&InviteCode{},
		&Announcement{},
		&LawyerCacheStats{},
		&LLMLatencyStat{},
		&AgentTranscript{},
		&AgentTranscriptTurn{},
		&ClassifierLog{},
		&OnlineModule{},
		&OnlineModuleDocument{},
	}
}

func PrepareSchema(db *gorm.DB) error {
	// NOTE: 列存在后不能再回填，否则会覆盖后台配置和对局中已推进的时间。
	needsJailbreakBackfill := !db.Migrator().HasColumn(&AgentConfig{}, "WithJailbreak")
	needsGameTimeBackfill := !db.Migrator().HasColumn(&GameSession{}, "GameTime")
	if err := db.AutoMigrate(SchemaModels()...); err != nil {
		return err
	}

	if needsJailbreakBackfill {
		if err := db.Model(&AgentConfig{}).Where("role = ?", AgentRoleDirector).
			UpdateColumn("with_jailbreak", true).Error; err != nil {
			return err
		}
	}

	if needsGameTimeBackfill {
		return backfillGameTime(db)
	}
	return nil
}

// purgeRetiredAgentData 清掉已下线的 npc / npc_nsfw 角色留在库里的死数据：延迟统计行（不清的话后台
// 「按角色」统计会一直显示它们）和 NPC 的会话记录（agent_key 形如 npc:<名字>，后台会话上下文页会列出）。
// 两者都已不再被读取，删除不可恢复；可重复执行。
func purgeRetiredAgentData() {
	DB.Where("role IN ?", []string{"npc", "npc_nsfw"}).Delete(&LLMLatencyStat{})
	DB.Where("agent_key LIKE ?", "npc:%").Delete(&AgentTranscript{})
	DB.Where("agent_key LIKE ?", "npc:%").Delete(&AgentTranscriptTurn{})
}

func seedDefaultData() {
	if _, err := EnsureCompanionUser(); err != nil {
		logging.For("models").Error("seed companion user failed", "err", err)
	}
	if err := seedStorytellerPresets(); err != nil {
		logging.For("models").Error("seed storyteller presets failed", "err", err)
	}
	seedDefaultShopItems()
	seedDefaultAgentConfigs()
	seedDefaultSiteSettings()
}

func seedDefaultSiteSettings() {
	defaults := map[string]string{
		"require_invite_code":        "false",
		"initial_coins":              "600",
		"initial_card_slots":         "3",
		"regenerate_appearance_cost": "100",
		"regenerate_backstory_cost":  "100",
		"regenerate_traits_cost":     "100",
		"regenerate_portrait_cost":   "100",
		"revive_base_cost":           "2000",
		"end_session_cost":           "200",
		"sanatorium_cost":            "50",
		// NOTE: dramaturg_history_max_tokens 专用于剧构顾问自己的进度对话历史。
		"dramaturg_history_max_tokens": "100000",
		"max_consecutive_empty_rounds": strconv.Itoa(DefaultMaxConsecutiveEmptyRounds),
		"max_character_drafts":         "3",
		// NOTE: 全局 NSFW 总开关（区别于房间级 enable_nsfw）；默认允许，保持升级前后行为一致。
		"allow_nsfw": "true",
		// NOTE: 默认平衡调整规则，与 models.DefaultBalanceRules 保持同一来源；
		// 已有该 key（含空字符串）时绝不覆盖。
		"balance_rules": DefaultBalanceRules,
		// NOTE: Lawyer 规则缓存向量检索的相似度阈值，仅在启用 embedding 角色后生效；合法范围 [-1, 1]。
		"lawyer_cache_min_similarity": DefaultLawyerCacheMinSimilarity,
		// NOTE: 玩家输入越权分类的拦截阈值，仅在启用 systemone 角色后生效；合法范围 (0, 1]。
		"input_guard_block_threshold": DefaultInputGuardBlockThreshold,
		// NOTE: director_nsfw 路由的切换阈值，仅在启用 director_nsfw 与 systemone 角色且房间开启 NSFW 后生效；合法范围 (0, 1]。
		"nsfw_route_threshold": DefaultNSFWRouteThreshold,
		// NOTE: 已结束房间的保留天数，按结束时间（updated_at）计算，0 表示不自动回收；被收藏的房间永不回收。
		"session_retention_days": "30",
	}
	for k, v := range defaults {
		var s SiteSetting
		if DB.Where("key = ?", k).First(&s).Error != nil {
			DB.Create(&SiteSetting{Key: k, Value: v})
		}
	}
}

func seedDefaultShopItems() {
	// Seed default shop items
	var count int64
	DB.Model(&ShopItem{}).Count(&count)
	if count == 0 {
		items := []ShopItem{
			{
				Name:        "人物卡槽位扩展 +1",
				Description: "永久增加 1 个人物卡槽位,让你可以保存更多的调查员档案。",
				ItemType:    ItemTypeCardSlot,
				Price:       10,
				Value:       1,
				IsActive:    true,
			},
			{
				Name:        "人物卡槽位扩展 +3",
				Description: "永久增加 3 个人物卡槽位,特惠套装。",
				ItemType:    ItemTypeCardSlot,
				Price:       25,
				Value:       3,
				IsActive:    true,
			},
			{
				Name:        "强光手电筒",
				Description: "黄铜外壳干电池手电筒，在黑暗地窖与雨夜雾区中提供稳定照明。",
				ItemType:    ItemTypeEquipment,
				Price:       20,
				Value:       1,
				IsActive:    true,
			},
			{
				Name:        "急救包",
				Description: "1920年代便携医用急救包，内含绷带、碘酒与止血钳，急救检定时可提供可靠支援。",
				ItemType:    ItemTypeEquipment,
				Price:       30,
				Value:       1,
				IsActive:    true,
			},
			{
				Name:        "撬锁工具组",
				Description: "一套精细的钢制钩针与张力扳手，供锁匠技能应对紧锁的门扉与箱匣。",
				ItemType:    ItemTypeAccessory,
				Price:       45,
				Value:       1,
				IsActive:    true,
			},
			{
				Name:        "防身左轮手枪",
				Description: ".38口径短管左轮手枪（伤害 1D10，装弹 6 发），调查员应对危急局面的最后防线。",
				ItemType:    ItemTypeWeapon,
				Price:       80,
				Value:       1,
				IsActive:    true,
			},
		}
		DB.Create(&items)
	}
}

func seedDefaultAgentConfigs() {
	// Remove obsolete agent roles that no longer exist in the pipeline.
	// NOTE: providence 已改名为 dramaturg，需清理老库中遗留的 providence 行，否则会在后台Agent列表里以裸role字符串显示。
	// translator 已移除（architect 直接用 ask_lawyer 核验锚点），同理清理老库遗留行。
	// evaluator / growth 已移除（评分和技能提升改由 Director 在 end_game 里填写），同理清理老库遗留行。
	// npc / npc_nsfw 已移除（NPC 改由 Director 直接扮演），同理清理老库遗留行。
	DB.Where("role IN ?", []string{"judger", "editor", "lore_researcher", "encounter_designer", "anti_cheat", "providence", "translator", "evaluator", "growth", "npc", "npc_nsfw"}).Delete(&AgentConfig{})

	var provID *uint
	var prov LLMProviderConfig
	if DB.First(&prov).Error == nil {
		id := prov.ID
		provID = &id
	}

	const model = "gpt-4o"

	// Ensure each active agent has a config row (upsert-style: create only if missing).
	required := []AgentConfig{
		{Role: AgentRoleDirector, ProviderConfigID: provID, ModelName: model, MaxTokens: 2200, Temperature: 0.5, ThinkingLevel: "low", IsActive: true, WithJailbreak: true},
		// NOTE: director_nsfw 默认关闭，需要管理员单独绑定 provider 才会被路由；未启用时一律由 Director 执行。参数与 Director 相同。
		{Role: AgentRoleDirectorNSFW, ProviderConfigID: provID, ModelName: model, MaxTokens: 2200, Temperature: 0.5, ThinkingLevel: "low", IsActive: false, WithJailbreak: true},
		{Role: AgentRoleArchitect, ProviderConfigID: provID, ModelName: model, MaxTokens: 4000, Temperature: 0.5, ThinkingLevel: "low", IsActive: true},
		{Role: AgentRoleQAGuard, ProviderConfigID: provID, ModelName: model, MaxTokens: 2200, Temperature: 0.5, ThinkingLevel: "low", IsActive: true},
		{Role: AgentRoleWriter, ProviderConfigID: provID, ModelName: model, MaxTokens: 1800, Temperature: 0.5, ThinkingLevel: "low", IsActive: true},
		// NOTE: writer_nsfw 默认关闭,需要管理员单独绑定 provider 才会被路由;未启用时自动回落默认 Writer。
		{Role: AgentRoleWriterNSFW, ProviderConfigID: provID, ModelName: model, MaxTokens: 1800, Temperature: 0.5, ThinkingLevel: "low", IsActive: false},
		{Role: AgentRoleLawyer, ProviderConfigID: provID, ModelName: model, MaxTokens: 1400, Temperature: 0.5, ThinkingLevel: "low", IsActive: true},
		{Role: AgentRolePainter, ProviderConfigID: provID, ModelName: "dall-e-3", MaxTokens: 0, Temperature: 0.0, ThinkingLevel: "none", IsActive: false},
		// NOTE: painter_nsfw 默认关闭,需要管理员单独绑定 provider 才会放行 nsfw=true 的配图;未启用时这类请求被拒绝。
		{Role: AgentRolePainterNSFW, ProviderConfigID: provID, ModelName: "dall-e-3", MaxTokens: 0, Temperature: 0.0, ThinkingLevel: "none", IsActive: false},
		// NOTE: painter_hq 默认关闭,需要管理员绑定高质量图片模型;未启用时立绘生成直接报错,不回落默认 Painter。
		{Role: AgentRolePainterHQ, ProviderConfigID: provID, ModelName: "gpt-image-1", MaxTokens: 0, Temperature: 0.0, ThinkingLevel: "none", IsActive: false},
		// NOTE: embedding 默认关闭，需要管理员绑定 OpenAI 兼容的嵌入模型；未启用时 Lawyer 规则缓存退回标签子串匹配。
		{Role: AgentRoleEmbedding, ProviderConfigID: provID, ModelName: "text-embedding-3-small", MaxTokens: 0, Temperature: 0.0, ThinkingLevel: "none", IsActive: false},
		// NOTE: systemone 默认关闭，需要管理员绑定填了 TypeSafe Key 的 provider；未启用时玩家输入不经过分类直接放行。
		{Role: AgentRoleSystemOne, ProviderConfigID: provID, ModelName: "gemini-decision-1", MaxTokens: 0, Temperature: 0.0, ThinkingLevel: "none", IsActive: false},
		// NOTE: diffusion_translator 只输出一行标签,低温度减少擅自添加画面元素;仅在 Painter 开启 diffusion_mode 时才会被调用。
		{Role: AgentRoleDiffusionTranslator, ProviderConfigID: provID, ModelName: model, MaxTokens: 800, Temperature: 0.3, ThinkingLevel: "low", IsActive: true},
		{Role: AgentRoleParser, ProviderConfigID: provID, ModelName: model, MaxTokens: 4000, Temperature: 0.1, ThinkingLevel: "low", IsActive: true},
		// NOTE: Compiler 负责把故事文本忠实编译为结构化ScenarioContent；低温度以减少编译时的擅自发挥。
		// 编译是多轮工具调用：每次调用只写草稿的一部分，所以单次响应的 token 压力远小于旧的整份 JSON 提交，
		// 但模型可能在一轮里并行发出多个写入调用，MaxTokens 仍需留足余量。
		{Role: AgentRoleCompiler, ProviderConfigID: provID, ModelName: model, MaxTokens: 128000, Temperature: 0.15, ThinkingLevel: "low", IsActive: true},
		// NOTE: dramaturg 默认关闭,需要管理员单独绑定 provider 才会被路由;未启用时该工具不会
		// 出现在Director工具列表中,Director按自身[ACTIVE-PACING]规则自行判断节奏,不影响主流程。
		{Role: AgentRoleDramaturg, ProviderConfigID: provID, ModelName: model, MaxTokens: 500, Temperature: 0.5, ThinkingLevel: "low", IsActive: false},
		// NOTE: companion 默认关闭，需要管理员绑定支持 function calling 的模型；未启用时房间里不能添加 AI 陪玩。
		{Role: AgentRoleCompanion, ProviderConfigID: provID, ModelName: model, MaxTokens: 1500, Temperature: 0.7, ThinkingLevel: "low", IsActive: false},
		// NOTE: chore 默认关闭：播种出来的行绑的是第一个 provider 加 gpt-4o，直接启用会悄悄换掉人物卡生成等功能原来用的 Writer 模型；
		// 未启用时这些杂活回落到 Writer，管理员绑定后再启用。
		{Role: AgentRoleChore, ProviderConfigID: provID, ModelName: model, MaxTokens: 2200, Temperature: 0.7, ThinkingLevel: "low", IsActive: false},
	}
	for _, ag := range required {
		var existing AgentConfig
		if DB.Where("role = ?", ag.Role).First(&existing).Error != nil {
			DB.Create(&ag)
			// NOTE: IsActive 带 default:true，Create 会把零值 false 换成 true，需要显式回写才能真正默认关闭。
			if ag.Role == AgentRolePainterHQ || ag.Role == AgentRoleEmbedding || ag.Role == AgentRoleSystemOne || ag.Role == AgentRoleCompanion || ag.Role == AgentRoleChore || ag.Role == AgentRoleDirectorNSFW {
				DB.Model(&ag).Update("is_active", false)
			}
		}
	}
}
