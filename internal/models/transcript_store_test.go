package models

import (
	"strings"
	"testing"
)

func openTranscriptTestDB(t *testing.T) {
	t.Helper()
	db := openSeedTestDB(t)
	if err := db.AutoMigrate(&AgentTranscript{}, &AgentTranscriptTurn{}); err != nil {
		t.Fatalf("auto-migrate: %v", err)
	}
}

func transcriptTurnWithFloor(seq, floor int) TranscriptTurn {
	return TranscriptTurn{Seq: seq, Floor: floor, Messages: []TranscriptMsg{{Role: "user", Content: "单元"}}}
}

func floorsOf(turns []TranscriptTurn) []int {
	out := make([]int, len(turns))
	for i, turn := range turns {
		out[i] = turn.Floor
	}
	return out
}

func seqsOf(turns []TranscriptTurn) []int {
	out := make([]int, len(turns))
	for i, turn := range turns {
		out[i] = turn.Seq
	}
	return out
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// NOTE: 单元按 seq 排序读回（含 seq 为 0 的单元），头部那一列里不再带历史。
func TestSaveLoadTranscript_RoundTripAndHeaderHoldsNoTurns(t *testing.T) {
	openTranscriptTestDB(t)

	header := TranscriptData{NextSeq: 3, NextFloor: 4, WriterSeen: 7, Stats: []TurnCacheStat{{Seq: 2, Calls: 1}}}
	changes := TranscriptTurnChanges{Insert: []TranscriptTurn{
		transcriptTurnWithFloor(2, 30), transcriptTurnWithFloor(0, 10), transcriptTurnWithFloor(1, 20),
	}}
	if err := SaveTranscript(5, "director", 1, header, changes); err != nil {
		t.Fatalf("save: %v", err)
	}

	rec, found, err := LoadTranscript(5, "director")
	if err != nil || !found {
		t.Fatalf("load: found=%v err=%v", found, err)
	}
	if got := seqsOf(rec.Data.Data.Turns); !equalInts(got, []int{0, 1, 2}) {
		t.Errorf("seqs = %v, want [0 1 2]", got)
	}
	if got := floorsOf(rec.Data.Data.Turns); !equalInts(got, []int{10, 20, 30}) {
		t.Errorf("floors = %v, want [10 20 30]", got)
	}
	data := rec.Data.Data
	if rec.Version != 1 || data.NextSeq != 3 || data.NextFloor != 4 || data.WriterSeen != 7 || len(data.Stats) != 1 {
		t.Errorf("header fields lost: version=%d %+v", rec.Version, data)
	}

	var raw string
	if err := DB.Raw("SELECT data FROM agent_transcripts WHERE session_id = 5").Scan(&raw).Error; err != nil {
		t.Fatal(err)
	}
	if strings.Contains(raw, `"turns":[{`) {
		t.Errorf("header column must not carry the turns: %s", raw)
	}
}

func TestSaveTranscript_AppliesDeleteUpdateAndInsert(t *testing.T) {
	openTranscriptTestDB(t)
	initial := TranscriptTurnChanges{Insert: []TranscriptTurn{
		transcriptTurnWithFloor(0, 10), transcriptTurnWithFloor(1, 20), transcriptTurnWithFloor(2, 30),
	}}
	if err := SaveTranscript(5, "director", 1, TranscriptData{NextSeq: 3}, initial); err != nil {
		t.Fatalf("initial save: %v", err)
	}

	// 总结的形态：第一个 seq 被改写成总结单元，其余被总结的行删掉，同时追加新单元。
	changes := TranscriptTurnChanges{
		Update: []TranscriptTurn{{Seq: 0, Kind: "summary", Floor: 0}},
		Delete: []int{1},
		Insert: []TranscriptTurn{transcriptTurnWithFloor(3, 40)},
	}
	if err := SaveTranscript(5, "director", 1, TranscriptData{NextSeq: 4}, changes); err != nil {
		t.Fatalf("second save: %v", err)
	}

	rec, _, err := LoadTranscript(5, "director")
	if err != nil {
		t.Fatal(err)
	}
	turns := rec.Data.Data.Turns
	if got := seqsOf(turns); !equalInts(got, []int{0, 2, 3}) {
		t.Fatalf("seqs = %v, want [0 2 3]", got)
	}
	if turns[0].Kind != "summary" || turns[1].Floor != 30 || turns[2].Floor != 40 {
		t.Errorf("turns = %+v", turns)
	}
	if rec.Data.Data.NextSeq != 4 {
		t.Errorf("NextSeq = %d, want 4", rec.Data.Data.NextSeq)
	}
}

// NOTE: 头部和行必须同一事务：行写失败时头部（水位）不能领先。
func TestSaveTranscript_RollsBackHeaderWhenRowsFail(t *testing.T) {
	openTranscriptTestDB(t)
	if err := SaveTranscript(5, "director", 1, TranscriptData{NextSeq: 1, WriterSeen: 3},
		TranscriptTurnChanges{Insert: []TranscriptTurn{transcriptTurnWithFloor(0, 10)}}); err != nil {
		t.Fatalf("initial save: %v", err)
	}

	err := SaveTranscript(5, "director", 1, TranscriptData{NextSeq: 9, WriterSeen: 99},
		TranscriptTurnChanges{Insert: []TranscriptTurn{transcriptTurnWithFloor(0, 99)}})
	if err == nil {
		t.Fatal("inserting an existing seq should violate the unique key")
	}

	rec, _, err := LoadTranscript(5, "director")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Data.Data.NextSeq != 1 || rec.Data.Data.WriterSeen != 3 {
		t.Errorf("header moved ahead of the rows after a failed save: %+v", rec.Data.Data)
	}
	if turns := rec.Data.Data.Turns; len(turns) != 1 || turns[0].Floor != 10 {
		t.Errorf("rows changed after a failed save: %+v", turns)
	}
}

func TestLoadTranscript_RowsWithoutHeaderAreStillReturned(t *testing.T) {
	openTranscriptTestDB(t)
	if err := DB.Create(&AgentTranscriptTurn{SessionID: 8, AgentKey: "director", Seq: 0,
		Turn: JSONField[TranscriptTurn]{Data: transcriptTurnWithFloor(0, 10)}}).Error; err != nil {
		t.Fatal(err)
	}

	rec, found, err := LoadTranscript(8, "director")
	if err != nil {
		t.Fatal(err)
	}
	if found {
		t.Error("found should only report the header row")
	}
	if len(rec.Data.Data.Turns) != 1 {
		t.Errorf("orphan rows must still be returned so the caller can clear them: %+v", rec.Data.Data.Turns)
	}

	if _, found, err := LoadTranscript(404, "director"); err != nil || found {
		t.Errorf("missing record: found=%v err=%v", found, err)
	}
}
