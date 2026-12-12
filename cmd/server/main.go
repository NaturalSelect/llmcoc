// NOTE: Package main is the entry point for the LLM-COC server application.
// It initializes the database, configures the Gin router, sets up all API
// endpoints, and embeds the frontend web assets.
package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-contrib/gzip"
	"github.com/gin-gonic/gin"
	"github.com/llmcoc/server/internal/config"
	"github.com/llmcoc/server/internal/handlers"
	"github.com/llmcoc/server/internal/logging"
	"github.com/llmcoc/server/internal/middleware"
	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/agent"
	"github.com/llmcoc/server/internal/services/imagestore"
	"github.com/llmcoc/server/internal/services/llm"
	"github.com/llmcoc/server/internal/services/onlinemod"
	"github.com/llmcoc/server/internal/services/rulebook"
)

//go:embed all:dist
var distFS embed.FS

var log = logging.For("main")

func main() {
	// Load config
	cfgPath := os.Getenv("CONFIG_PATH")
	if cfgPath == "" {
		cfgPath = "config.yaml"
	}
	if err := config.Load(cfgPath); err != nil {
		log.Error("failed to load config", "err", err)
		os.Exit(1)
	}

	// Init DB
	if err := models.InitDB(); err != nil {
		log.Error("failed to init database", "err", err)
		os.Exit(1)
	}

	// NOTE: 重启后内存里的 Writer 队列已经丢失，遗留的 pending 正文永远写不完，会卡住 Director 的正文投递。
	handlers.FailOrphanWriters()
	// NOTE: 同理，上次进程退出时还在跑的线上模组下载和提取任务已经不存在，要把它们从「进行中」里放出来。
	handlers.FailOrphanOnlineTasks()

	// NOTE: 立绘目录若落在配图目录之内，每日的配图引用清理会把没有消息引用的立绘当成孤儿删掉，所以直接拒绝启动。
	if nested, err := imagestore.PortraitDirNested(); err != nil {
		log.Error("failed to compare portrait and image directories", "err", err)
		os.Exit(1)
	} else if nested {
		log.Error("portrait directory must not be inside the image directory",
			"portrait_dir", imagestore.PortraitDir(), "image_dir", imagestore.DefaultDir())
		os.Exit(1)
	}

	// Seed scenarios from scenarios/ directory
	handlers.SeedScenarios("scenarios")
	handlers.SeedDebugScenario()

	// NOTE: 只有配置了 MINERU_TOKEN 才会把本地提取失败的 PDF 发到 MinerU；没配置时不会有任何 PDF 离开本机。
	if mu := onlinemod.NewMinerU(os.Getenv("MINERU_TOKEN")); mu.Configured() {
		handlers.ConfigureOnlineOCR(mu)
		log.Info("online module PDF OCR fallback enabled", "provider", "mineru")
	}

	// Seed default shop items
	handlers.SeedShopItems()

	// Load fixed COC reference documents for the Lawyer agent.
	rbPath := os.Getenv("RULEBOOK_PATH")
	if rbPath == "" {
		rbPath = "COC_kp.md"
	}
	spellPath := os.Getenv("SPELLBOOK_PATH")
	if spellPath == "" {
		spellPath = "COC_spell.md"
	}
	monsterPath := os.Getenv("MONSTERBOOK_PATH")
	if monsterPath == "" {
		monsterPath = "COC_monster.md"
	}

	lawyerCacheEnabled := false
	lawyerCacheHashes := agent.LawyerCacheHashes{}
	if hash, err := rulebook.FileHash(rbPath); err != nil {
		log.Warn("failed to hash rulebook, lawyer cache persistence disabled", "path", rbPath, "err", err)
	} else {
		rulebook.GlobalHash = hash
		lawyerCacheHashes.RulebookHash = hash
	}
	if hash, err := rulebook.FileHash(spellPath); err != nil {
		log.Warn("failed to hash spellbook, lawyer cache persistence disabled", "path", spellPath, "err", err)
	} else {
		lawyerCacheHashes.SpellbookHash = hash
	}
	if hash, err := rulebook.FileHash(monsterPath); err != nil {
		log.Warn("failed to hash monsterbook, lawyer cache persistence disabled", "path", monsterPath, "err", err)
	} else {
		lawyerCacheHashes.MonsterbookHash = hash
	}
	if err := rulebook.Load(rbPath); err != nil {
		log.Warn("failed to load rulebook, lawyer agent will have no rule data", "path", rbPath, "err", err)
	} else {
		log.Info("rulebook loaded", "path", rbPath)
	}
	if err := rulebook.LoadSpellBook(spellPath); err != nil {
		log.Warn("failed to load spellbook, lawyer spell lookup unavailable", "path", spellPath, "err", err)
	} else {
		log.Info("spellbook loaded", "path", spellPath)
	}
	if err := rulebook.LoadMonsterBook(monsterPath); err != nil {
		log.Warn("failed to load monsterbook, lawyer monster lookup unavailable", "path", monsterPath, "err", err)
	} else {
		log.Info("monsterbook loaded", "path", monsterPath)
	}
	if lawyerCacheHashes.RulebookHash != "" && lawyerCacheHashes.SpellbookHash != "" && lawyerCacheHashes.MonsterbookHash != "" {
		lawyerCacheEnabled = true
		agent.LoadLawyerCache(lawyerCacheHashes)
		agent.LoadLawyerCacheStats()
	}
	llm.LoadStats()
	var stopStatsPersistence func()
	var saveLawyerCacheOnce sync.Once
	saveLawyerCache := func() {
		if !lawyerCacheEnabled {
			return
		}
		saveLawyerCacheOnce.Do(func() {
			log.Info("saving lawyer cache to disk")
			agent.SaveLawyerCache(lawyerCacheHashes)
		})
	}
	if lawyerCacheEnabled {
		stopStatsPersistence = agent.StartLawyerCacheStatsPersistence(30 * time.Second)
	}
	// NOTE: LLM 延迟统计不依赖规则书哈希，与 lawyerCacheEnabled 无关，始终启动；
	// 用 sync.OnceFunc 包一层使其可安全重复调用（下方 defer 与 select 分支都会调用一次）。
	stopLLMStatsPersistence := sync.OnceFunc(llm.StartStatsPersistence(30 * time.Second))
	defer func() {
		if stopStatsPersistence != nil {
			stopStatsPersistence()
		}
		stopLLMStatsPersistence()
		saveLawyerCache()
	}()
	cleanupCtx, stopPurge := context.WithCancel(context.Background())
	defer stopPurge()
	handlers.StartSessionPurge(cleanupCtx, 24*time.Hour)
	models.StartWALCheckpoint(cleanupCtx, 5*time.Minute)

	// Create Gin engine
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(gin.LoggerWithFormatter(func(param gin.LogFormatterParams) string {
		// WARN-level behavior: only keep client/server error request logs.
		if param.StatusCode < http.StatusBadRequest {
			return ""
		}
		return fmt.Sprintf("[GIN-WARN] %s | %3d | %13v | %15s | %-7s %s\n",
			param.TimeStamp.Format("2006/01/02 - 15:04:05"),
			param.StatusCode,
			param.Latency,
			param.ClientIP,
			param.Method,
			param.Path,
		)
	}), gin.Recovery())

	// CORS
	r.Use(cors.New(cors.Config{
		AllowOrigins:     []string{"*"},
		AllowMethods:     []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"},
		AllowHeaders:     []string{"Origin", "Content-Type", "Authorization"},
		ExposeHeaders:    []string{"Content-Length"},
		AllowCredentials: false,
	}))

	// Gzip 压缩前端静态资源与常规 API 响应。
	// NOTE: 必须排除 WebSocket 升级接口，否则 gzip 缓冲会破坏握手。
	// 聊天的 /chat、/kp-turn、/kp-stop 和线上模组编译都是立即返回的 JSON，不需要排除。
	r.Use(gzip.Gzip(gzip.DefaultCompression, gzip.WithExcludedPathsRegexs([]string{
		`^/api/sessions/[^/]+/ws$`,
		`^/api/scenarios/generate/ws$`,
		`^/api/scenarios/compile-story/ws$`,
		`^/api/admin/online-modules/ws$`,
		`^/api/admin/companion-cards/generate/ws$`,
	})))

	// ─── API routes ───────────────────────────────────────────────────────────
	api := r.Group("/api")
	api.GET("/images/:hash", handlers.ServeImage)
	api.GET("/portraits/:hash", handlers.ServePortrait)

	// Auth (public)
	auth := api.Group("/auth")
	{
		auth.POST("/register", handlers.Register)
		auth.POST("/login", handlers.Login)
		auth.GET("/me", middleware.AuthRequired(), handlers.Me)
		auth.GET("/settings/public", handlers.PublicSettings)
	}

	// Characters (authenticated)
	chh := handlers.NewCharacterHandlers()
	chars := api.Group("/characters", middleware.AuthRequired(), middleware.BanCheck())
	{
		chars.GET("", handlers.ListCharacters)
		chars.GET("/dead", handlers.ListDeadCharacters)
		chars.GET("/skill-defaults", handlers.GetCharacterSkillDefaults)
		chars.POST("/roll", handlers.RollCharacterDraft)
		chars.POST("/finalize", handlers.FinalizeCharacterDraft)
		chars.POST("", handlers.CreateCharacter)
		chars.POST("/generate", chh.GenerateCharacter)
		chars.GET("/:id", handlers.GetCharacter)
		chars.PUT("/:id", handlers.UpdateCharacter)
		chars.DELETE("/:id", handlers.DeleteCharacter)
		chars.POST("/:id/revive", handlers.ReviveCharacter)
		chars.POST("/:id/sanatorium", handlers.SanatoriumHeal)
		chars.POST("/:id/study-tome", handlers.StudyTome)
		chars.POST("/:id/regenerate-appearance", chh.RegenerateAppearance)
		chars.POST("/:id/regenerate-backstory", chh.RegenerateBackstory)
		chars.POST("/:id/regenerate-traits", chh.RegenerateTraits)
		chars.POST("/:id/portrait", chh.GenerateCharacterPortrait)
		chars.DELETE("/:id/dead", handlers.DeleteDeadCharacter)
		chars.GET("/:id/inventory", handlers.GetCharacterInventory)
		chars.POST("/:id/inventory", handlers.AddCharacterInventoryItem)
		chars.PUT("/:id/inventory/equip", handlers.SetCharacterItemEquipped)
		chars.DELETE("/:id/inventory/*item", handlers.RemoveCharacterInventoryItem)
		chars.DELETE("/:id/social-relations/:name", handlers.RemoveCharacterSocialRelation)
		chars.DELETE("/:id/assets/:name", handlers.RemoveCharacterAsset)
		chars.DELETE("/:id/spells/:name", handlers.ForgetCharacterSpell)
	}

	// Warehouse (account-level, shared across characters)
	warehouse := api.Group("/warehouse", middleware.AuthRequired(), middleware.BanCheck())
	{
		warehouse.GET("", handlers.GetWarehouse)
		warehouse.POST("/deposit", handlers.DepositToWarehouse)
		warehouse.POST("/withdraw", handlers.WithdrawFromWarehouse)
		warehouse.DELETE("/items/*item", handlers.DiscardWarehouseItem)
	}

	// Scenarios
	scenarios := api.Group("/scenarios", middleware.AuthRequired())
	{
		scenarios.GET("", handlers.ListScenarios)
		scenarios.GET("/:id/module", handlers.GetScenarioModule)
		scenarios.GET("/:id", handlers.GetScenario)
		scenarios.GET("/template", handlers.DownloadScenarioTemplate)
		scenarios.POST("", middleware.AdminRequired(), handlers.CreateScenario)
		scenarios.GET("/generate/ws", middleware.AdminRequired(), handlers.GenerateScenarioWS)
		scenarios.GET("/compile-story/ws", middleware.AdminRequired(), handlers.CompileStoryWS)
		scenarios.POST("/upload", middleware.AdminRequired(), handlers.UploadScenario)
		scenarios.DELETE("/:id", middleware.AdminRequired(), handlers.DeleteScenario)
		scenarios.DELETE("", middleware.AdminRequired(), handlers.ClearScenarios)
	}

	// Sessions
	sh := handlers.NewSessionHandlers(agent.DefaultRunner{})
	sessions := api.Group("/sessions", middleware.AuthRequired(), middleware.BanCheck())
	{
		sessions.GET("", handlers.ListSessions)
		sessions.GET("/storytellers", handlers.ListStorytellers)
		sessions.GET("/my-history", handlers.ListMyHistorySessions)
		sessions.GET("/my-favorites", handlers.ListMyFavoriteSessions)
		sessions.POST("", handlers.CreateSession)
		sessions.GET("/:id", handlers.GetSession)
		sessions.POST("/:id/join", handlers.JoinSession)
		sessions.POST("/:id/leave", handlers.LeaveSession)
		sessions.GET("/:id/companion-cards", handlers.GetCompanionCards)
		sessions.POST("/:id/companion", handlers.AddCompanion)
		sessions.DELETE("/:id/companion", handlers.RemoveCompanion)
		sessions.POST("/:id/start", handlers.StartSession)
		sessions.POST("/:id/end", handlers.EndSession)
		sessions.POST("/:id/revive", middleware.AdminRequired(), handlers.ReviveSession)
		sessions.POST("/:id/favorite", handlers.FavoriteSession)
		sessions.DELETE("/:id/favorite", handlers.UnfavoriteSession)
		sessions.GET("/:id/messages", handlers.GetMessages)
		sessions.GET("/:id/ooc", handlers.GetOOCMessages)
		sessions.POST("/:id/ooc", handlers.PostOOCMessage)
		sessions.GET("/:id/handbook", handlers.GetSessionHandbook)
		sessions.POST("/:id/clues", handlers.CreateSessionClue)
		sessions.DELETE("/:id/clues/:clueId", handlers.DeleteSessionClue)
		sessions.POST("/:id/notes", handlers.CreateSessionNote)
		sessions.DELETE("/:id/notes/:noteId", handlers.DeleteSessionNote)
		sessions.GET("/:id/debrief", handlers.GetSessionDebrief)
		sessions.GET("/:id/chat-status", sh.GetChatStatus)
		sessions.POST("/:id/chat", sh.ChatStream)
		sessions.POST("/:id/kp-turn", sh.KPTurn)
		sessions.POST("/:id/kp-stop", sh.KPStop)
		sessions.GET("/:id/ws", sh.WS)
	}

	// Shop
	shop := api.Group("/shop", middleware.AuthRequired(), middleware.BanCheck())
	{
		shop.GET("/items", handlers.ListShopItems)
		shop.POST("/purchase", handlers.PurchaseItem)
		shop.GET("/transactions", handlers.GetMyTransactions)
	}
	// NOTE: 费率公开接口，无需鉴权，供前端页面初始化时读取
	api.GET("/shop/costs", handlers.GetShopCosts)

	// Auction house (player-to-player, fixed price)
	auction := api.Group("/auction", middleware.AuthRequired(), middleware.BanCheck())
	{
		auction.GET("/listings", handlers.ListAuctionListings)
		auction.GET("/mine", handlers.ListMyAuctionListings)
		auction.POST("/listings", handlers.CreateAuctionListing)
		auction.POST("/listings/:id/buy", handlers.BuyAuctionListing)
		auction.DELETE("/listings/:id", handlers.CancelAuctionListing)
	}

	// Announcements（首页公告，登录用户可读）
	api.GET("/announcements", middleware.AuthRequired(), middleware.BanCheck(), handlers.ListAnnouncements)

	// Admin
	admin := api.Group("/admin", middleware.AuthRequired(), middleware.AdminRequired())
	{
		admin.GET("/users", handlers.AdminListUsers)
		admin.GET("/users/:id/characters", handlers.AdminListUserCharacters)
		admin.GET("/companion-cards", handlers.AdminListCompanionCards)
		admin.POST("/companion-cards", handlers.AdminAddCompanionCard)
		admin.GET("/companion-cards/generate/ws", handlers.AdminGenerateCompanionCardsWS)
		admin.POST("/companion-cards/:id/return", handlers.AdminReturnCompanionCard)
		admin.GET("/storytellers", handlers.AdminListStorytellers)
		admin.POST("/storytellers", handlers.AdminCreateStoryteller)
		admin.PUT("/storytellers/:id", handlers.AdminUpdateStoryteller)
		admin.GET("/scenarios", handlers.AdminListScenarios)
		admin.GET("/scenarios/:id/generation-log", handlers.AdminGetScenarioGenerationLog)
		// Online modules (cnmods)
		admin.GET("/online-modules/browse", handlers.OnlineModuleBrowse)
		admin.GET("/online-modules/ws", handlers.OnlineModuleWS)
		admin.GET("/online-modules", handlers.OnlineModuleList)
		admin.POST("/online-modules/download", handlers.OnlineModuleDownload)
		admin.GET("/online-modules/:id", handlers.OnlineModuleGet)
		admin.GET("/online-modules/:id/documents/:docId", handlers.OnlineModuleDocument)
		admin.GET("/online-modules/:id/compile-log", handlers.OnlineModuleCompileLog)
		admin.POST("/online-modules/:id/archive", handlers.OnlineModuleUploadArchive)
		admin.POST("/online-modules/:id/license-override", handlers.OnlineModuleLicenseOverride)
		admin.POST("/online-modules/:id/compile", handlers.OnlineModuleCompile)
		admin.DELETE("/online-modules/:id", handlers.OnlineModuleDelete)
		admin.POST("/recharge", handlers.AdminRechargeCoins)
		admin.PUT("/users/:id/role", handlers.AdminSetRole)
		admin.GET("/recharges", handlers.AdminGetRechargeHistory)
		admin.POST("/shop/items", handlers.AdminCreateShopItem)
		admin.DELETE("/shop/items/:id", handlers.AdminDeleteShopItem)
		// LLM provider config
		admin.GET("/config/providers", handlers.AdminListProviders)
		admin.POST("/config/providers", handlers.AdminCreateProvider)
		admin.PUT("/config/providers/:id", handlers.AdminUpdateProvider)
		admin.DELETE("/config/providers/:id", handlers.AdminDeleteProvider)
		admin.POST("/config/providers/:id/ping", handlers.AdminPingProvider)
		// Agent config
		admin.GET("/config/agents", handlers.AdminListAgents)
		admin.PUT("/config/agents/:role", handlers.AdminUpdateAgent)
		// Site settings & invite codes
		admin.GET("/config/settings", handlers.AdminGetSiteSettings)
		admin.PUT("/config/settings/:key", handlers.AdminUpdateSiteSetting)
		admin.GET("/invite-codes", handlers.AdminListInviteCodes)
		admin.POST("/invite-codes", handlers.AdminCreateInviteCodes)
		admin.DELETE("/invite-codes/:id", handlers.AdminDeleteInviteCode)
		// Announcements
		admin.GET("/announcements", handlers.AdminListAnnouncements)
		admin.POST("/announcements", handlers.AdminCreateAnnouncement)
		admin.PUT("/announcements/:id", handlers.AdminUpdateAnnouncement)
		admin.DELETE("/announcements/:id", handlers.AdminDeleteAnnouncement)
		// Lawyer cache management
		admin.GET("/cache/stats", handlers.AdminGetCacheStats)
		admin.DELETE("/cache", handlers.AdminClearCache)
		admin.GET("/cache/keys", handlers.AdminListCacheKeys)
		admin.GET("/cache/entry", handlers.AdminGetCacheEntry)
		admin.DELETE("/cache/entry", handlers.AdminDeleteCacheEntry)
		// LLM latency stats
		admin.GET("/llm/stats", handlers.AdminGetLLMStats)
		admin.DELETE("/llm/stats", handlers.AdminResetLLMStats)
		// Ban management
		admin.PUT("/users/:id/ban", handlers.AdminBanUser)
		admin.PUT("/users/:id/unban", handlers.AdminUnbanUser)
		// Session management
		admin.POST("/sessions/end-all", handlers.AdminEndAllSessions)
		admin.GET("/sessions/:id/context", handlers.AdminGetSessionContext)
		admin.GET("/sessions/:id/classifier-logs", handlers.AdminListClassifierLogs)
		admin.GET("/messages/:id/direction", handlers.AdminGetMessageDirection)
	}

	// ─── Frontend (embedded) ─────────────────────────────────────────────────
	// NOTE: dist/app 由 frontend/ 的 Vite 构建生成（不入库）；all: 前缀保证只有 .gitkeep 时也能编译，此时页面返回 503 提示
	sub, err := fs.Sub(distFS, "dist/app")
	if err != nil {
		log.Error("failed to sub dist FS", "err", err)
		os.Exit(1)
	}
	r.NoRoute(frontendHandler(sub))

	addr := fmt.Sprintf("%s:%d", config.Global.Server.Host, config.Global.Server.Port)
	log.Info("llm-coc server starting", "addr", addr)
	srv := &http.Server{
		Addr:         addr,
		Handler:      r,
		ReadTimeout:  5 * time.Minute,  // header + body read
		WriteTimeout: 30 * time.Minute, // long AI generation won't be cut off
		IdleTimeout:  90 * time.Second,
	}
	signal.Ignore(syscall.SIGPIPE)

	// NOTE: 重启前正在等 AI 陪玩回应的房间，内存里的任务已经丢失，要重新触发一次。
	sh.ResumeCompanions()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGQUIT, syscall.SIGHUP)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
		log.Info("shutdown signal received")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			log.Error("server shutdown failed", "err", err)
		}
		// NOTE: 周期跑在后台 goroutine 里，Shutdown 不会等它们；要先取消并等它们落库尾部，再保存缓存和统计。
		// NOTE: 陪玩任务会往房间里提交回应、启动周期，必须先于周期被取消。
		handlers.StopAllCompanions()
		handlers.StopAllFloors()
		// NOTE: 线上模组任务同样跑在后台协程里：取消它们、等它们把状态写完，并断开管理员的推送连接。
		handlers.StopOnlineTasks(10 * time.Second)
		if stopStatsPersistence != nil {
			stopStatsPersistence()
		}
		stopLLMStatsPersistence()
		saveLawyerCache()
		if err := <-errCh; err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("server failed", "err", err)
			os.Exit(1)
		}
	case err := <-errCh:
		if stopStatsPersistence != nil {
			stopStatsPersistence()
		}
		stopLLMStatsPersistence()
		saveLawyerCache()
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("server failed", "err", err)
			os.Exit(1)
		}
	}
}
