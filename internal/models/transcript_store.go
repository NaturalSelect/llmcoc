package models

import (
	"errors"

	"gorm.io/gorm"
)

// LoadTranscript 读出 (session_id, agent_key) 的头部记录，并把单元行按 seq 顺序填进 Data.Turns。
// found 只表示头部行是否存在；单元行不管头部在不在都会读出来，调用方要靠它们找出需要清掉的残留行。
func LoadTranscript(sessionID uint, agentKey string) (rec AgentTranscript, found bool, err error) {
	err = DB.Where("session_id = ? AND agent_key = ?", sessionID, agentKey).First(&rec).Error
	switch {
	case err == nil:
		found = true
	case errors.Is(err, gorm.ErrRecordNotFound):
		err = nil
	default:
		return AgentTranscript{}, false, err
	}

	var rows []AgentTranscriptTurn
	if err := DB.Where("session_id = ? AND agent_key = ?", sessionID, agentKey).Order("seq").Find(&rows).Error; err != nil {
		return AgentTranscript{}, false, err
	}
	turns := make([]TranscriptTurn, len(rows))
	for i, row := range rows {
		turns[i] = row.Turn.Data
	}
	rec.Data.Data.Turns = turns
	return rec, found, nil
}

// TranscriptTurnChanges 是一次落库要对单元行做的改动；Delete 里是 seq。
type TranscriptTurnChanges struct {
	Insert []TranscriptTurn
	Update []TranscriptTurn
	Delete []int
}

// SaveTranscript 在一个事务里写头部和单元行的改动。
// NOTE: 水位（WriterSeen / CompanionSeen）要和包含对应提醒的单元同时生效，所以头部和行必须同一事务，
// 任何一步失败整体回滚，头部不会领先于行。
func SaveTranscript(sessionID uint, agentKey string, version int, header TranscriptData, changes TranscriptTurnChanges) error {
	header.Turns = nil
	return DB.Transaction(func(tx *gorm.DB) error {
		err := tx.Where(AgentTranscript{SessionID: sessionID, AgentKey: agentKey}).
			Assign(AgentTranscript{Version: version, Data: JSONField[TranscriptData]{Data: header}}).
			FirstOrCreate(&AgentTranscript{}).Error
		if err != nil {
			return err
		}
		// NOTE: 先删再改再插：总结把前缀换成一个沿用第一个 seq 的单元，顺序反了会撞唯一键。
		if len(changes.Delete) > 0 {
			err := tx.Where("session_id = ? AND agent_key = ? AND seq IN ?", sessionID, agentKey, changes.Delete).
				Delete(&AgentTranscriptTurn{}).Error
			if err != nil {
				return err
			}
		}
		for _, turn := range changes.Update {
			err := tx.Model(&AgentTranscriptTurn{}).
				Where("session_id = ? AND agent_key = ? AND seq = ?", sessionID, agentKey, turn.Seq).
				Update("turn", JSONField[TranscriptTurn]{Data: turn}).Error
			if err != nil {
				return err
			}
		}
		if len(changes.Insert) == 0 {
			return nil
		}
		rows := make([]AgentTranscriptTurn, len(changes.Insert))
		for i, turn := range changes.Insert {
			rows[i] = newTranscriptTurnRow(sessionID, agentKey, turn)
		}
		return tx.CreateInBatches(rows, 50).Error
	})
}

func newTranscriptTurnRow(sessionID uint, agentKey string, turn TranscriptTurn) AgentTranscriptTurn {
	return AgentTranscriptTurn{SessionID: sessionID, AgentKey: agentKey, Seq: turn.Seq, Turn: JSONField[TranscriptTurn]{Data: turn}}
}
