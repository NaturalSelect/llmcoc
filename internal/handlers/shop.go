package handlers

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/llmcoc/server/internal/logging"
	"github.com/llmcoc/server/internal/models"
	"gorm.io/gorm"
)

var shopLog = logging.For("shop")

// NOTE: siteSettingInt 读取 SiteSetting 并解析为 int，解析失败或空值时返回 fallback。
func siteSettingInt(key string, fallback int) int {
	s := models.GetSiteSetting(key, "")
	if s == "" {
		return fallback
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return fallback
	}
	return v
}

// NOTE: 只公开玩家界面需要的费率和限制，不返回全部站点设置。
func GetShopCosts(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"initial_coins":              siteSettingInt("initial_coins", 600),
		"initial_card_slots":         siteSettingInt("initial_card_slots", 3),
		"regenerate_appearance_cost": siteSettingInt("regenerate_appearance_cost", 100),
		"regenerate_backstory_cost":  siteSettingInt("regenerate_backstory_cost", 100),
		"regenerate_traits_cost":     siteSettingInt("regenerate_traits_cost", 100),
		"regenerate_portrait_cost":   siteSettingInt("regenerate_portrait_cost", 100),
		"revive_base_cost":           siteSettingInt("revive_base_cost", 2000),
		"end_session_cost":           siteSettingInt("end_session_cost", 200),
		"sanatorium_cost":            siteSettingInt("sanatorium_cost", 50),

		models.RegenGuidanceMaxCharsKey: models.LoadRegenGuidanceLimit(),
	})
}

func ListShopItems(c *gin.Context) {
	page, pageSize, ok := parseAdminPagination(c)
	if !ok {
		return
	}

	var total int64
	if err := models.DB.Model(&models.ShopItem{}).
		Where("is_active = ?", true).
		Count(&total).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询商品总数失败"})
		return
	}

	items := make([]models.ShopItem, 0)
	if err := models.DB.Where("is_active = ?", true).
		Order("price ASC").
		Limit(pageSize).
		Offset((page - 1) * pageSize).
		Find(&items).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询商品列表失败"})
		return
	}

	c.JSON(http.StatusOK, newPaginatedResponse(items, page, pageSize, total))
}

func PurchaseItem(c *gin.Context) {
	userID := c.GetUint("user_id")

	var req struct {
		ItemID          uint  `json:"item_id" binding:"required"`
		CharacterCardID *uint `json:"character_card_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	shopLog.Debug("purchase request", "user_id", userID, "item_id", req.ItemID)

	var item models.ShopItem
	if err := models.DB.First(&item, req.ItemID).Error; err != nil || !item.IsActive {
		c.JSON(http.StatusNotFound, gin.H{"error": "商品不存在"})
		return
	}

	// Deduct coins and apply item effect in a transaction
	tx := models.DB.Begin()
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	var user models.User
	if err := forUpdate(tx).First(&user, userID).Error; err != nil {
		tx.Rollback()
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询用户失败"})
		return
	}

	var updatedCard *models.CharacterCard

	debit := tx.Model(&models.User{}).
		Where("id = ? AND coins >= ?", userID, item.Price).
		Update("coins", gorm.Expr("coins - ?", item.Price))
	if debit.Error != nil {
		tx.Rollback()
		c.JSON(http.StatusInternalServerError, gin.H{"error": "扣除金币失败"})
		return
	}
	if debit.RowsAffected == 0 {
		tx.Rollback()
		c.JSON(http.StatusPaymentRequired, gin.H{
			"error":   "金币不足",
			"need":    item.Price,
			"current": user.Coins,
		})
		return
	}

	switch item.ItemType {
	case models.ItemTypeCardSlot:
		if err := tx.Model(&models.User{}).Where("id = ?", userID).
			Update("card_slots", gorm.Expr("card_slots + ?", item.Value)).Error; err != nil {
			tx.Rollback()
			c.JSON(http.StatusInternalServerError, gin.H{"error": "增加槽位失败"})
			return
		}

	case models.ItemTypeCoins:
		if err := tx.Model(&models.User{}).Where("id = ?", userID).
			Update("coins", gorm.Expr("coins + ?", item.Value)).Error; err != nil {
			tx.Rollback()
			c.JSON(http.StatusInternalServerError, gin.H{"error": "增加金币失败"})
			return
		}

	case models.ItemTypeEquipment, models.ItemTypeWeapon, models.ItemTypeAccessory:
		if req.CharacterCardID == nil || *req.CharacterCardID == 0 {
			tx.Rollback()
			c.JSON(http.StatusBadRequest, gin.H{"error": "该商品需要指定人物卡"})
			return
		}

		// NOTE: 与仓库存取保持相同锁序，先账户后人物卡。
		var card models.CharacterCard
		if err := forUpdate(tx).Where("id = ? AND user_id = ? AND is_active = ?", *req.CharacterCardID, userID, true).First(&card).Error; err != nil {
			tx.Rollback()
			c.JSON(http.StatusBadRequest, gin.H{"error": "人物卡不存在或无权使用"})
			return
		}

		card.Inventory = models.JSONField[[]models.Item]{Data: models.AddItem(card.Inventory.Data, models.Item{
			Name:  item.Name,
			Desc:  item.Description,
			Count: 1,
			Type:  item.ItemType,
		})}
		if err := tx.Save(&card).Error; err != nil {
			tx.Rollback()
			c.JSON(http.StatusInternalServerError, gin.H{"error": "更新人物卡物品栏失败"})
			return
		}
		updatedCard = &card
	}

	transaction := models.Transaction{
		UserID:     userID,
		ShopItemID: item.ID,
		CoinsSpent: item.Price,
	}
	if err := tx.Create(&transaction).Error; err != nil {
		tx.Rollback()
		c.JSON(http.StatusInternalServerError, gin.H{"error": "记录交易失败"})
		return
	}

	if err := tx.Commit().Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "提交交易失败"})
		return
	}

	// Reload user
	models.DB.First(&user, userID)
	shopLog.Info("purchase ok", "user_id", userID, "item_id", req.ItemID, "coins_left", user.Coins)
	resp := gin.H{
		"message":    "购买成功",
		"coins":      user.Coins,
		"card_slots": user.CardSlots,
		"item":       item,
	}
	if updatedCard != nil {
		resp["character_card"] = updatedCard
	}
	c.JSON(http.StatusOK, resp)
}

func GetMyTransactions(c *gin.Context) {
	page, pageSize, ok := parseAdminPagination(c)
	if !ok {
		return
	}
	userID := c.GetUint("user_id")

	var total int64
	if err := models.DB.Model(&models.Transaction{}).
		Where("user_id = ?", userID).
		Count(&total).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询交易记录总数失败"})
		return
	}

	transactions := make([]models.Transaction, 0)
	if err := models.DB.Where("user_id = ?", userID).
		Preload("ShopItem").
		Order("created_at DESC").
		Limit(pageSize).
		Offset((page - 1) * pageSize).
		Find(&transactions).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询交易记录失败"})
		return
	}

	c.JSON(http.StatusOK, newPaginatedResponse(transactions, page, pageSize, total))
}
