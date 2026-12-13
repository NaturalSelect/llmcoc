package models

import (
	"path/filepath"
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestBackfillAndSave_LegacySQLite(t *testing.T) {
	const sqliteParams = "?_journal_mode=WAL&_foreign_keys=on&_txlock=immediate&_busy_timeout=30000"
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "transcript.db")+sqliteParams), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	prev := DB
	DB = db
	t.Cleanup(func() {
		DB = prev
		_ = sqlDB.Close()
	})
	if err := db.AutoMigrate(&AgentTranscript{}, &AgentTranscriptTurn{}); err != nil {
		t.Fatal(err)
	}

	for session := uint(1); session <= 12; session++ {
		createLegacyTranscript(t, session, "director", TranscriptData{
			NextSeq: 2, Turns: []TranscriptTurn{transcriptTurnWithFloor(0, 10), transcriptTurnWithFloor(1, 20)},
		})
	}
	backfillTranscriptTurns()

	for session := uint(1); session <= 12; session++ {
		if err := SaveTranscript(session, "director", 1, TranscriptData{NextSeq: 3},
			TranscriptTurnChanges{Insert: []TranscriptTurn{transcriptTurnWithFloor(2, 30)}}); err != nil {
			t.Fatalf("session %d save after backfill: %v", session, err)
		}
		rec, _, err := LoadTranscript(session, "director")
		if err != nil {
			t.Fatal(err)
		}
		if got := floorsOf(rec.Data.Data.Turns); !equalInts(got, []int{10, 20, 30}) {
			t.Fatalf("session %d floors = %v, want [10 20 30]", session, got)
		}
	}
}

func createLegacyTranscript(t *testing.T, sessionID uint, agentKey string, data TranscriptData) {
	t.Helper()
	if err := DB.Create(&AgentTranscript{
		SessionID: sessionID, AgentKey: agentKey, Version: 1,
		Data: JSONField[TranscriptData]{Data: data},
	}).Error; err != nil {
		t.Fatalf("create legacy transcript: %v", err)
	}
}

func transcriptRowCount(t *testing.T, sessionID uint, agentKey string) int64 {
	t.Helper()
	var n int64
	if err := DB.Model(&AgentTranscriptTurn{}).Where("session_id = ? AND agent_key = ?", sessionID, agentKey).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

func TestBackfillTranscriptTurns_SplitsLegacyBlobIntoRows(t *testing.T) {
	openTranscriptTestDB(t)
	createLegacyTranscript(t, 5, "director", TranscriptData{
		NextSeq: 3, NextFloor: 4, WriterSeen: 7, ProseInHistory: true,
		Turns: []TranscriptTurn{transcriptTurnWithFloor(0, 10), transcriptTurnWithFloor(1, 20), transcriptTurnWithFloor(2, 30)},
		Stats: []TurnCacheStat{{Seq: 2, Calls: 1, PromptTokens: 100}},
	})

	backfillTranscriptTurns()

	rec, found, err := LoadTranscript(5, "director")
	if err != nil || !found {
		t.Fatalf("load: found=%v err=%v", found, err)
	}
	data := rec.Data.Data
	if got := floorsOf(data.Turns); !equalInts(got, []int{10, 20, 30}) {
		t.Errorf("floors = %v, want [10 20 30]", got)
	}
	if rec.Version != 1 || data.NextSeq != 3 || data.NextFloor != 4 || data.WriterSeen != 7 || !data.ProseInHistory ||
		len(data.Stats) != 1 || data.Stats[0].PromptTokens != 100 {
		t.Errorf("header fields changed by the backfill: version=%d %+v", rec.Version, data)
	}
	var stale int64
	DB.Model(&AgentTranscript{}).Where("data LIKE ?", legacyTranscriptTurnsPattern).Count(&stale)
	if stale != 0 {
		t.Error("the header still carries turns, the next startup would pick it up again")
	}
}

// NOTE: 第二次执行不能再写任何东西：回填后改动一行，再跑一遍它必须原样保留。
func TestBackfillTranscriptTurns_IsRepeatable(t *testing.T) {
	openTranscriptTestDB(t)
	createLegacyTranscript(t, 5, "director", TranscriptData{
		NextSeq: 2, Turns: []TranscriptTurn{transcriptTurnWithFloor(0, 10), transcriptTurnWithFloor(1, 20)},
	})
	backfillTranscriptTurns()

	if err := SaveTranscript(5, "director", 1, TranscriptData{NextSeq: 2},
		TranscriptTurnChanges{Update: []TranscriptTurn{transcriptTurnWithFloor(1, 99)}}); err != nil {
		t.Fatal(err)
	}
	backfillTranscriptTurns()

	rec, _, err := LoadTranscript(5, "director")
	if err != nil {
		t.Fatal(err)
	}
	if got := floorsOf(rec.Data.Data.Turns); !equalInts(got, []int{10, 99}) {
		t.Errorf("floors after the second backfill = %v, want [10 99]", got)
	}
}

// NOTE: 回滚到旧二进制再升级回来：表里已有较早的行，头部带着旧二进制写下的新单元，结果是并集，已有的行不动。
func TestBackfillTranscriptTurns_MergesWithExistingRows(t *testing.T) {
	openTranscriptTestDB(t)
	for seq := 0; seq <= 2; seq++ {
		if err := DB.Create(&AgentTranscriptTurn{SessionID: 5, AgentKey: "director", Seq: seq,
			Turn: JSONField[TranscriptTurn]{Data: transcriptTurnWithFloor(seq, 100+seq)}}).Error; err != nil {
			t.Fatal(err)
		}
	}
	createLegacyTranscript(t, 5, "director", TranscriptData{
		NextSeq: 5, Turns: []TranscriptTurn{transcriptTurnWithFloor(3, 203), transcriptTurnWithFloor(4, 204)},
	})

	backfillTranscriptTurns()

	rec, _, err := LoadTranscript(5, "director")
	if err != nil {
		t.Fatal(err)
	}
	if got := floorsOf(rec.Data.Data.Turns); !equalInts(got, []int{100, 101, 102, 203, 204}) {
		t.Errorf("floors = %v, want [100 101 102 203 204]", got)
	}
}

// NOTE: gorm 的结构体条件会丢掉零值，按结构体查 seq 为 0 的单元会匹配到同一会话里别的行，所以回填用字符串条件。
func TestBackfillTranscriptTurns_SeqZeroDoesNotOverwriteOtherRows(t *testing.T) {
	openTranscriptTestDB(t)
	if err := DB.Create(&AgentTranscriptTurn{SessionID: 5, AgentKey: "director", Seq: 5,
		Turn: JSONField[TranscriptTurn]{Data: transcriptTurnWithFloor(5, 500)}}).Error; err != nil {
		t.Fatal(err)
	}
	createLegacyTranscript(t, 5, "director", TranscriptData{NextSeq: 1, Turns: []TranscriptTurn{transcriptTurnWithFloor(0, 10)}})

	backfillTranscriptTurns()

	rec, _, err := LoadTranscript(5, "director")
	if err != nil {
		t.Fatal(err)
	}
	if got := seqsOf(rec.Data.Data.Turns); !equalInts(got, []int{0, 5}) {
		t.Fatalf("seqs = %v, want [0 5]", got)
	}
	if got := floorsOf(rec.Data.Data.Turns); !equalInts(got, []int{10, 500}) {
		t.Errorf("floors = %v, want [10 500]", got)
	}
}

// NOTE: seq 是单元行的排序键，不递增会打乱历史；只重编不递增的那几个，顺序保持数组顺序。
func TestBackfillTranscriptTurns_RenumbersNonIncreasingSeqs(t *testing.T) {
	openTranscriptTestDB(t)
	createLegacyTranscript(t, 5, "director", TranscriptData{
		NextSeq: 3, Turns: []TranscriptTurn{transcriptTurnWithFloor(0, 1), transcriptTurnWithFloor(2, 2), transcriptTurnWithFloor(2, 3)},
	})

	backfillTranscriptTurns()

	rec, _, err := LoadTranscript(5, "director")
	if err != nil {
		t.Fatal(err)
	}
	if got := seqsOf(rec.Data.Data.Turns); !equalInts(got, []int{0, 2, 3}) {
		t.Errorf("seqs = %v, want [0 2 3]", got)
	}
	if got := floorsOf(rec.Data.Data.Turns); !equalInts(got, []int{1, 2, 3}) {
		t.Errorf("floors = %v, want the original order [1 2 3]", got)
	}
	if rec.Data.Data.NextSeq < 4 {
		t.Errorf("NextSeq = %d, must be past the last renumbered seq", rec.Data.Data.NextSeq)
	}
}

func TestBackfillTranscriptTurns_LeavesRecordsWithoutTurnsAlone(t *testing.T) {
	openTranscriptTestDB(t)
	createLegacyTranscript(t, 5, "writer", TranscriptData{NextSeq: 4, WriterSeen: 2})

	backfillTranscriptTurns()

	rec, found, err := LoadTranscript(5, "writer")
	if err != nil || !found {
		t.Fatalf("load: found=%v err=%v", found, err)
	}
	if rec.Data.Data.NextSeq != 4 || rec.Data.Data.WriterSeen != 2 || transcriptRowCount(t, 5, "writer") != 0 {
		t.Errorf("a header without turns must stay as it is: %+v", rec.Data.Data)
	}
}
