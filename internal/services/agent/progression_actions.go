package agent

import (
	"errors"
	"strings"

	"github.com/llmcoc/server/internal/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func requireProgressionWrite(result *gorm.DB) error {
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// NOTE: 以锁内重读的首访记录为准，公开事实和进度必须同时提交，提交前不改 Director 快照。
func commitProgression(session *models.GameSession,
	apply func(*models.SessionProgression) (*models.SessionProgression, *models.ProgressionEffect, error),
	write func(*gorm.DB) error,
) (*models.ProgressionEffect, error) {
	var next *models.SessionProgression
	var effect *models.ProgressionEffect
	var rejected error
	err := models.DB.Transaction(func(tx *gorm.DB) error {
		var room models.GameSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "progression").First(&room, session.ID).Error; err != nil {
			return err
		}
		next, effect, rejected = apply(room.Progression.Data)
		if rejected != nil {
			return rejected
		}
		if err := write(tx); err != nil {
			return err
		}
		if next == room.Progression.Data {
			return nil
		}
		room.Progression.Data = next
		return requireProgressionWrite(tx.Model(&room).UpdateColumn("progression", room.Progression))
	})
	if rejected != nil {
		return nil, rejected
	}
	if err != nil {
		alog.Error("模组进度写入失败", "session", session.ID, "error", err)
		return nil, errors.New("登记失败，本次变更未确认，请重试")
	}
	session.Progression.Data = next
	return effect, nil
}

func recordKPClue(session *models.GameSession, clueID string, clue models.SessionClue) (*models.ProgressionEffect, error) {
	return commitProgression(session, func(p *models.SessionProgression) (*models.SessionProgression, *models.ProgressionEffect, error) {
		return session.Scenario.Content.Data.ApplyClueReveal(p, strings.TrimSpace(clueID))
	}, func(tx *gorm.DB) error {
		// NOTE: 同名的玩家笔记既不是已揭示的事实，也不能被 KP 覆盖。
		var existing models.SessionClue
		err := tx.Where("session_id = ? AND title = ? AND user_id IS NULL", session.ID, clue.Title).First(&existing).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return requireProgressionWrite(tx.Create(&clue))
		}
		if err != nil {
			return err
		}
		updates := map[string]any{"content": clue.Content}
		if clue.Source != "" {
			updates["source"] = clue.Source
		}
		return requireProgressionWrite(tx.Model(&existing).Updates(updates))
	})
}

func validatePublicLocation(session *models.GameSession, location string) error {
	for _, scene := range session.Scenario.Content.Data.Scenes {
		if location != "" && location == scene.ID && location != strings.TrimSpace(scene.Name) {
			return errors.New("new_location 会向全队显示，请填写已知地标，不能使用内部场景 ID")
		}
	}
	return nil
}

func moveInvestigator(session *models.GameSession, player *models.SessionPlayer, call ToolCall) (*models.ProgressionEffect, error) {
	location := strings.TrimSpace(call.NewLocation)
	if location == "" {
		return nil, errors.New("new_location 不能为空")
	}
	if err := validatePublicLocation(session, location); err != nil {
		return nil, err
	}
	effect, err := commitProgression(session, func(p *models.SessionProgression) (*models.SessionProgression, *models.ProgressionEffect, error) {
		return session.Scenario.Content.Data.EnterScene(p, strings.TrimSpace(call.SceneID), location, call.OverrideReason)
	}, func(tx *gorm.DB) error {
		return requireProgressionWrite(tx.Model(&models.SessionPlayer{}).Where("id = ? AND session_id = ?", player.ID, session.ID).Update("location", location))
	})
	if err == nil {
		player.Location = location
	}
	return effect, err
}
