// NOTE: transcript_backfill.go 在启动时把旧的「整份历史塞在 agent_transcripts.data」改写成一单元一行。
// 只处理 data 里还带非空 turns 的记录，可以重复执行；按 seq 合并而不是先清后写，因为回滚到旧二进制再升级回来时，
// 表里可能已有较早的行，旧二进制只会在头部写它自己接着 NextSeq 编号的新单元，并集才是完整历史。
// 单条失败只记日志，这条记录保持原样，下次启动重试。回填后旧二进制读到的 turns 为空，回滚会让进行中的房间忘掉历史。
package models

import (
	"gorm.io/gorm"

	"github.com/llmcoc/server/internal/logging"
)

// Go 编码出的非空 turns 一定以这个形式出现；正文里的引号会被转义成 \"，不会误中，
// 即使误中，解码后 turns 为空也会跳过。回填后头部写的是 "turns":null，不会再被选中。
const legacyTranscriptTurnsPattern = `%"turns":[{%`

func backfillTranscriptTurns() {
	log := logging.For("models")
	records, turns := 0, 0
	var batch []AgentTranscript
	err := DB.Model(&AgentTranscript{}).
		Where("data LIKE ?", legacyTranscriptTurnsPattern).
		FindInBatches(&batch, 10, func(_ *gorm.DB, _ int) error {
			for _, rec := range batch {
				n, err := backfillTranscriptRecord(rec)
				if err != nil {
					log.Warn("backfill transcript turns failed", "session", rec.SessionID, "agent_key", rec.AgentKey, "error", err)
					continue
				}
				if n > 0 {
					records++
					turns += n
				}
			}
			return nil
		}).Error
	if err != nil {
		log.Warn("backfill transcript turns query failed", "error", err)
	}
	if records > 0 {
		log.Info("transcript turns backfilled", "records", records, "turns", turns)
	}
}

func backfillTranscriptRecord(rec AgentTranscript) (int, error) {
	header := rec.Data.Data
	turns := header.Turns
	if len(turns) == 0 {
		return 0, nil
	}
	if renumberTurnSeqs(turns) {
		header.NextSeq = max(header.NextSeq, turns[len(turns)-1].Seq+1)
		logging.For("models").Warn("transcript turn seqs were not increasing, renumbered",
			"session", rec.SessionID, "agent_key", rec.AgentKey)
	}
	header.Turns = nil

	err := DB.Transaction(func(tx *gorm.DB) error {
		for _, turn := range turns {
			if err := upsertTranscriptTurn(tx, rec.SessionID, rec.AgentKey, turn); err != nil {
				return err
			}
		}
		// NOTE: 用 UpdateColumn 不刷新 updated_at，后台显示的最后活动时间不能被回填改掉。
		return tx.Model(&AgentTranscript{}).Where("id = ?", rec.ID).
			UpdateColumn("data", JSONField[TranscriptData]{Data: header}).Error
	})
	if err != nil {
		return 0, err
	}
	return len(turns), nil
}

// upsertTranscriptTurn 按 seq 覆盖或插入一行。
// NOTE: 不能用 Where(结构体).FirstOrCreate：gorm 会丢掉零值的 Seq 条件，seq 为 0 的单元会改写别的行。
func upsertTranscriptTurn(tx *gorm.DB, sessionID uint, agentKey string, turn TranscriptTurn) error {
	res := tx.Model(&AgentTranscriptTurn{}).
		Where("session_id = ? AND agent_key = ? AND seq = ?", sessionID, agentKey, turn.Seq).
		Update("turn", JSONField[TranscriptTurn]{Data: turn})
	if res.Error != nil || res.RowsAffected > 0 {
		return res.Error
	}
	row := newTranscriptTurnRow(sessionID, agentKey, turn)
	return tx.Create(&row).Error
}

// renumberTurnSeqs 让 seq 按数组顺序严格递增：seq 是单元行的排序键，不递增会打乱历史。
// 只重编不递增的那几个，返回是否改过。
func renumberTurnSeqs(turns []TranscriptTurn) bool {
	changed := false
	for i := 1; i < len(turns); i++ {
		if turns[i].Seq <= turns[i-1].Seq {
			turns[i].Seq = turns[i-1].Seq + 1
			changed = true
		}
	}
	return changed
}
