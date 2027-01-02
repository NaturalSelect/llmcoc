package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/llmcoc/server/internal/logging"
	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/agent"
	"gorm.io/gorm"
)

var adminLog = logging.For("admin")

const (
	adminScenarioDefaultPage     = 1
	adminScenarioDefaultPageSize = 20
	adminScenarioMaxPageSize     = 100
)

type AdminScenarioListResponse = PaginatedResponse[models.Scenario]

type AdminScenarioGenerationLogResponse struct {
	ScenarioID    uint      `json:"scenario_id"`
	ScenarioName  string    `json:"scenario_name"`
	HasLog        bool      `json:"has_log"`
	LogText       string    `json:"log_text"`
	HasStory      bool      `json:"has_story"`
	StoryDocument string    `json:"story_document"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

func parseAdminPagination(c *gin.Context) (int, int, bool) {
	page, ok := parsePositiveIntQuery(c, "page", adminScenarioDefaultPage)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "page must be a positive integer"})
		return 0, 0, false
	}

	pageSize, ok := parsePositiveIntQuery(c, "page_size", adminScenarioDefaultPageSize)
	if !ok || pageSize > adminScenarioMaxPageSize {
		c.JSON(http.StatusBadRequest, gin.H{"error": "page_size must be a positive integer no greater than 100"})
		return 0, 0, false
	}

	return page, pageSize, true
}

func parsePositiveIntQuery(c *gin.Context, key string, fallback int) (int, bool) {
	raw := c.Query(key)
	if raw == "" {
		return fallback, true
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 1 {
		return 0, false
	}
	return value, true
}

func AdminListScenarios(c *gin.Context) {
	page, pageSize, ok := parseAdminPagination(c)
	if !ok {
		return
	}

	var total int64
	if err := models.DB.Model(&models.Scenario{}).Where("is_active = ?", true).Count(&total).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询模组总数失败"})
		return
	}

	scenarios := make([]models.Scenario, 0)
	if err := models.DB.Where("is_active = ?", true).
		Order("created_at DESC, id DESC").
		Limit(pageSize).
		Offset((page - 1) * pageSize).
		Find(&scenarios).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询模组列表失败"})
		return
	}

	c.JSON(http.StatusOK, newPaginatedResponse(scenarios, page, pageSize, total))
}

type scenarioRevisionReq struct {
	Name      string                   `json:"name"`
	Scenes    []models.SceneData       `json:"scenes"`
	ClueRules []*models.ClueRevealRule `json:"clue_rules"`
}

func (req *scenarioRevisionReq) validate() error {
	req.Name = strings.TrimSpace(req.Name)
	if err := validateScenarioName(req.Name); err != nil {
		return err
	}
	if req.Scenes == nil {
		return errors.New("scenes 必须是数组，无场景请传 []")
	}
	if req.ClueRules == nil {
		return errors.New("clue_rules 必须是数组，线索无规则请填 null，没线索请传 []")
	}
	// NOTE: 旧版无规则模组不校验场景 ID，修订时即使移除全部规则也要校验。
	if err := models.ValidateSceneIDs(req.Scenes); err != nil {
		return err
	}
	for i, scene := range req.Scenes {
		if strings.TrimSpace(scene.Name) == "" {
			return fmt.Errorf("scenes[%d].name 不能为空", i)
		}
	}
	return nil
}

func AdminCreateScenarioRevision(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 63)
	if err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "模组 id 无效"})
		return
	}
	var req scenarioRevisionReq
	if err := decodeScenarioJSON(c.Request.Body, &req, true); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := req.validate(); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	var revision models.Scenario
	sourceConflict := errors.New("原文模组不支持结构化修订，请以新名称重新导入原件")
	err = models.DB.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		var source models.Scenario
		if err := tx.First(&source, id).Error; err != nil {
			return err
		}
		if source.SourceBacked {
			return sourceConflict
		}
		// NOTE: AfterFind 已按性质稳定排序；不能按原始 Data 的顺序挂规则。
		content := source.Content.Data
		if len(req.ClueRules) != len(content.Clues) {
			return fmt.Errorf("%w: clue_rules 应与原模组的 %d 条线索一一对应", errInvalidScenario, len(content.Clues))
		}
		content.Scenes = req.Scenes
		content.Clues = slices.Clone(content.Clues)
		for i, rule := range req.ClueRules {
			content.Clues[i].OnReveal = rule
		}
		revision = models.Scenario{
			Name:        req.Name,
			IsActive:    true,
			AdminOnly:   source.AdminOnly,
			Description: source.Description,
			Author:      source.Author,
			MinPlayers:  source.MinPlayers,
			MaxPlayers:  source.MaxPlayers,
			Difficulty:  source.Difficulty,
			Content:     models.JSONField[models.ScenarioContent]{Data: content},
		}
		if err := insertManualScenario(tx, &revision); err != nil {
			return err
		}
		return copyScenarioStory(tx, source.ID, &revision)
	})
	if errors.Is(err, sourceConflict) {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	if err != nil {
		respondScenarioWriteError(c, err)
		return
	}
	c.JSON(http.StatusCreated, revision)
}

func copyScenarioStory(tx *gorm.DB, sourceID uint, revision *models.Scenario) error {
	story, err := models.LoadScenarioStory(tx, sourceID)
	if err != nil || strings.TrimSpace(story) == "" {
		return err
	}
	return tx.Create(&models.ScenarioGenerationLog{
		ScenarioID:    revision.ID,
		ScenarioName:  revision.Name,
		StoryDocument: story,
		LogText:       fmt.Sprintf("管理员手工修订，沿用模组 #%d 的故事原文，未调用 LLM。", sourceID),
	}).Error
}

func AdminGetScenarioGenerationLog(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "模组ID无效"})
		return
	}

	var scenario models.Scenario
	if err := models.DB.First(&scenario, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "模组不存在"})
		return
	}

	var generationLog models.ScenarioGenerationLog
	err = models.DB.Where("scenario_id = ?", scenario.ID).Order("created_at DESC, id DESC").First(&generationLog).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(http.StatusOK, AdminScenarioGenerationLogResponse{
			ScenarioID:   scenario.ID,
			ScenarioName: scenario.Name,
			HasLog:       false,
		})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询生成记录失败"})
		return
	}

	if scenario.SourceBacked {
		source, err := models.OpenScenarioSource(models.DB, scenario.ID)
		if err == nil {
			generationLog.StoryDocument, err = source.Text(source.Header.PrimaryPath)
		}
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "读取模组主文档失败"})
			return
		}
		c.Header("Cache-Control", "no-store")
	}
	c.JSON(http.StatusOK, AdminScenarioGenerationLogResponse{
		ScenarioID:    scenario.ID,
		ScenarioName:  generationLog.ScenarioName,
		HasLog:        strings.TrimSpace(generationLog.LogText) != "",
		LogText:       generationLog.LogText,
		HasStory:      strings.TrimSpace(generationLog.StoryDocument) != "",
		StoryDocument: generationLog.StoryDocument,
		CreatedAt:     generationLog.CreatedAt,
		UpdatedAt:     generationLog.UpdatedAt,
	})
}

func AdminListUsers(c *gin.Context) {
	page, pageSize, ok := parseAdminPagination(c)
	if !ok {
		return
	}

	var total int64
	if err := models.DB.Model(&models.User{}).Count(&total).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询用户总数失败"})
		return
	}

	users := make([]models.User, 0)
	if err := models.DB.Order("created_at DESC").
		Limit(pageSize).
		Offset((page - 1) * pageSize).
		Find(&users).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询用户列表失败"})
		return
	}

	c.JSON(http.StatusOK, newPaginatedResponse(users, page, pageSize, total))
}

// AdminListUserCharacters 返回指定用户名下所有仍激活的角色卡，供管理员在后台选卡后操作（如添加物品）。
func AdminListUserCharacters(c *gin.Context) {
	id, _ := strconv.ParseUint(c.Param("id"), 10, 64)

	var user models.User
	if err := models.DB.First(&user, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "用户不存在"})
		return
	}

	page, pageSize, ok := parseAdminPagination(c)
	if !ok {
		return
	}

	var total int64
	if err := models.DB.Model(&models.CharacterCard{}).
		Where("user_id = ? AND is_active = ?", id, true).
		Count(&total).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询角色卡总数失败"})
		return
	}

	cards := make([]models.CharacterCard, 0)
	if err := models.DB.Where("user_id = ? AND is_active = ?", id, true).
		Order("created_at DESC").
		Limit(pageSize).
		Offset((page - 1) * pageSize).
		Find(&cards).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询角色卡列表失败"})
		return
	}
	for i := range cards {
		hotFixChar(&cards[i])
	}
	c.JSON(http.StatusOK, newPaginatedResponse(cards, page, pageSize, total))
}

// NOTE: AdminRechargeCoins handles POST /admin/recharge.
// Allows administrators to add coins to a user's account manually.
func AdminRechargeCoins(c *gin.Context) {
	adminID := c.GetUint("user_id")

	var req struct {
		UserID uint   `json:"user_id" binding:"required"`
		Amount int    `json:"amount" binding:"required,min=1"`
		Note   string `json:"note"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	adminLog.Info("recharge", "admin_id", adminID, "target_user", req.UserID, "amount", req.Amount)

	var user models.User
	if err := models.DB.First(&user, req.UserID).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "用户不存在"})
		return
	}

	tx := models.DB.Begin()
	if err := tx.Model(&user).Update("coins", user.Coins+req.Amount).Error; err != nil {
		tx.Rollback()
		c.JSON(http.StatusInternalServerError, gin.H{"error": "充值失败"})
		return
	}

	recharge := models.CoinRecharge{
		UserID:  req.UserID,
		Amount:  req.Amount,
		AdminID: adminID,
		Note:    req.Note,
	}
	if err := tx.Create(&recharge).Error; err != nil {
		tx.Rollback()
		c.JSON(http.StatusInternalServerError, gin.H{"error": "记录充值失败"})
		return
	}
	tx.Commit()

	models.DB.First(&user, req.UserID)
	adminLog.Info("recharge ok", "admin_id", adminID, "target_user", req.UserID, "amount", req.Amount, "new_coins", user.Coins)
	c.JSON(http.StatusOK, gin.H{
		"message": "充值成功",
		"user":    user,
	})
}

func AdminSetRole(c *gin.Context) {
	adminID := c.GetUint("user_id")
	id, _ := strconv.ParseUint(c.Param("id"), 10, 64)
	var req struct {
		Role string `json:"role" binding:"required,oneof=user admin"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	adminLog.Info("set role", "admin_id", adminID, "target_user", id, "new_role", req.Role)

	var user models.User
	if err := models.DB.First(&user, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "用户不存在"})
		return
	}
	if user.Role == models.RoleBot {
		c.JSON(http.StatusBadRequest, gin.H{"error": "AI 陪玩账号的角色不能修改"})
		return
	}
	models.DB.Model(&user).Update("role", req.Role)
	adminLog.Info("set role ok", "user_id", id, "role", req.Role)
	c.JSON(http.StatusOK, gin.H{"message": "角色已更新", "user": user})
}

func AdminGetRechargeHistory(c *gin.Context) {
	page, pageSize, ok := parseAdminPagination(c)
	if !ok {
		return
	}

	var total int64
	if err := models.DB.Model(&models.CoinRecharge{}).Count(&total).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询充值记录总数失败"})
		return
	}

	records := make([]models.CoinRecharge, 0)
	if err := models.DB.Preload("User").Preload("Admin").
		Order("created_at DESC").
		Limit(pageSize).
		Offset((page - 1) * pageSize).
		Find(&records).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询充值记录失败"})
		return
	}

	c.JSON(http.StatusOK, newPaginatedResponse(records, page, pageSize, total))
}

func AdminCreateShopItem(c *gin.Context) {
	var item models.ShopItem
	if err := c.ShouldBindJSON(&item); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	adminLog.Info("create shop item", "name", item.Name, "price", item.Price, "type", item.ItemType)
	if err := models.DB.Create(&item).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "创建商品失败"})
		return
	}
	adminLog.Info("create shop item ok", "item_id", item.ID)
	c.JSON(http.StatusCreated, item)
}

func AdminDeleteShopItem(c *gin.Context) {
	id, _ := strconv.ParseUint(c.Param("id"), 10, 64)
	var item models.ShopItem
	if err := models.DB.First(&item, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "商品不存在"})
		return
	}
	if err := models.DB.Model(&item).Update("is_active", false).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "删除商品失败"})
		return
	}
	adminLog.Info("delete shop item ok", "item_id", item.ID)
	c.JSON(http.StatusOK, gin.H{"message": "商品已删除"})
}

// AdminGetCacheStats handles GET /admin/cache/stats.
// Returns lawyer cache hit/miss statistics and current size.
func AdminGetCacheStats(c *gin.Context) {
	stats := agent.GetLawyerCacheStats()
	c.JSON(http.StatusOK, stats)
}

// AdminClearCache handles DELETE /admin/cache.
// Clears all lawyer cache entries and resets hit/miss counters.
func AdminClearCache(c *gin.Context) {
	adminID := c.GetUint("user_id")
	agent.ClearLawyerCacheAll()
	adminLog.Info("clear lawyer cache", "admin_id", adminID)
	c.JSON(http.StatusOK, gin.H{"message": "缓存已清空"})
}

// AdminListCacheKeys handles GET /admin/cache/keys.
// Returns paginated cache keys for admin browsing.
// Query params: page (default 1), page_size (default 20, max 100).
func AdminListCacheKeys(c *gin.Context) {
	page, ok := parsePositiveIntQuery(c, "page", 1)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "page must be a positive integer"})
		return
	}
	pageSize, ok := parsePositiveIntQuery(c, "page_size", 20)
	if !ok || pageSize > 100 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "page_size must be a positive integer no greater than 100"})
		return
	}
	result := agent.ListLawyerCacheKeysPaginated(page, pageSize)
	c.JSON(http.StatusOK, result)
}

// NOTE: AdminGetCacheEntry 处理 GET /admin/cache/entry，返回单条规则缓存详情。
func AdminGetCacheEntry(c *gin.Context) {
	key := c.Query("key")
	if key == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少 key 参数"})
		return
	}
	entry, ok := agent.GetLawyerCacheEntry(key)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "缓存条目不存在"})
		return
	}
	c.JSON(http.StatusOK, entry)
}

// AdminDeleteCacheEntry handles DELETE /admin/cache/entry.
// Deletes a single cache entry by key (passed as query param).
func AdminDeleteCacheEntry(c *gin.Context) {
	adminID := c.GetUint("user_id")
	key := c.Query("key")
	if key == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少 key 参数"})
		return
	}
	deleted := agent.DeleteLawyerCacheEntry(key)
	if !deleted {
		c.JSON(http.StatusNotFound, gin.H{"error": "缓存条目不存在"})
		return
	}
	adminLog.Info("delete cache entry", "admin_id", adminID, "key", key)
	c.JSON(http.StatusOK, gin.H{"message": "缓存条目已删除", "key": key})
}

// AdminBanUser handles PUT /admin/users/:id/ban.
func AdminBanUser(c *gin.Context) {
	adminID := c.GetUint("user_id")
	id, _ := strconv.ParseUint(c.Param("id"), 10, 64)
	var req struct {
		Reason string `json:"reason"`
	}
	c.ShouldBindJSON(&req)

	var user models.User
	if err := models.DB.First(&user, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "用户不存在"})
		return
	}
	if user.Role == models.RoleAdmin {
		c.JSON(http.StatusForbidden, gin.H{"error": "不能封禁管理员"})
		return
	}
	if user.Role == models.RoleBot {
		c.JSON(http.StatusBadRequest, gin.H{"error": "不能封禁 AI 陪玩账号"})
		return
	}
	if err := models.DB.Model(&user).Updates(map[string]any{"is_banned": true, "ban_reason": req.Reason}).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "封号失败"})
		return
	}
	adminLog.Info("ban user", "admin_id", adminID, "target_user", id, "reason", req.Reason)
	c.JSON(http.StatusOK, gin.H{"message": "已封号", "user_id": id})
}

// AdminUnbanUser handles PUT /admin/users/:id/unban.
func AdminUnbanUser(c *gin.Context) {
	adminID := c.GetUint("user_id")
	id, _ := strconv.ParseUint(c.Param("id"), 10, 64)

	var user models.User
	if err := models.DB.First(&user, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "用户不存在"})
		return
	}
	if err := models.DB.Model(&user).Updates(map[string]any{"is_banned": false, "ban_reason": ""}).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "解封失败"})
		return
	}
	adminLog.Info("unban user", "admin_id", adminID, "target_user", id)
	c.JSON(http.StatusOK, gin.H{"message": "已解封", "user_id": id})
}
