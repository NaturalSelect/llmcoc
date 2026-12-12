package handlers

import (
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/llmcoc/server/internal/models"
	"gorm.io/gorm"
)

func effectiveSessionNSFW(requested bool) bool {
	return requested && models.GetSiteSetting("allow_nsfw", "true") == "true"
}

func availableStorytellers(enableNSFW bool) *gorm.DB {
	q := models.DB.Model(&models.StorytellerPreset{}).Where("is_active = ?", true)
	if !enableNSFW {
		q = q.Where("nsfw = ?", false)
	}
	return q
}

func ListStorytellers(c *gin.Context) {
	var options []struct {
		ID          uint   `json:"id"`
		Name        string `json:"name"`
		Description string `json:"description"`
		NSFW        bool   `json:"nsfw"`
	}
	enableNSFW := effectiveSessionNSFW(c.Query("enable_nsfw") == "true")
	if err := availableStorytellers(enableNSFW).Order("id ASC").Find(&options).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询 Story Teller 预设失败"})
		return
	}
	c.JSON(http.StatusOK, options)
}

func AdminListStorytellers(c *gin.Context) {
	page, pageSize, ok := parseAdminPagination(c)
	if !ok {
		return
	}
	var total int64
	var presets []models.StorytellerPreset
	if err := models.DB.Model(&models.StorytellerPreset{}).Count(&total).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询预设总数失败"})
		return
	}
	if err := models.DB.Order("id DESC").Limit(pageSize).Offset((page - 1) * pageSize).Find(&presets).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询预设列表失败"})
		return
	}
	c.JSON(http.StatusOK, newPaginatedResponse(presets, page, pageSize, total))
}

type storytellerRequest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Personality string `json:"personality"`
	Pacing      string `json:"pacing"`
	NSFW        bool   `json:"nsfw"`
	IsActive    *bool  `json:"is_active"`
}

func bindStoryteller(c *gin.Context) (models.StorytellerPreset, bool) {
	var req storytellerRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return models.StorytellerPreset{}, false
	}
	for _, field := range []struct {
		label string
		text  *string
		limit int
	}{
		{"名称", &req.Name, 40}, {"公开简介", &req.Description, 200},
		{"性格", &req.Personality, 2000}, {"主持节奏", &req.Pacing, 1000},
	} {
		*field.text = strings.TrimSpace(*field.text)
		if *field.text == "" || utf8.RuneCountInString(*field.text) > field.limit {
			c.JSON(http.StatusBadRequest, gin.H{"error": field.label + "不能为空或超过" + strconv.Itoa(field.limit) + "字"})
			return models.StorytellerPreset{}, false
		}
	}
	return models.StorytellerPreset{
		Name: req.Name, Description: req.Description, Personality: req.Personality, Pacing: req.Pacing,
		NSFW: req.NSFW, IsActive: req.IsActive == nil || *req.IsActive,
	}, true
}

func AdminCreateStoryteller(c *gin.Context) {
	preset, ok := bindStoryteller(c)
	if !ok {
		return
	}
	if err := models.DB.Create(&preset).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "创建预设失败"})
		return
	}
	c.JSON(http.StatusCreated, preset)
}

func AdminUpdateStoryteller(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 63)
	if err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的预设 ID"})
		return
	}
	preset, ok := bindStoryteller(c)
	if !ok {
		return
	}
	preset.ID = uint(id)
	result := models.DB.Model(&preset).Select("*").Updates(&preset)
	if result.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "更新预设失败"})
		return
	}
	if result.RowsAffected == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "预设不存在"})
		return
	}
	c.JSON(http.StatusOK, preset)
}
