package models

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func fileSize(t *testing.T, path string) int64 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Size()
}

// NOTE: 用与正式库相同的连接参数开文件库；读事务钉住快照时日志无法回绕，释放后检查点必须把文件截断到 0。
func TestCheckpointWAL_TruncatesWALOnceReadersAreGone(t *testing.T) {
	const bigRowBytes = 8 << 20
	dbPath := filepath.Join(t.TempDir(), "wal.db")
	db, err := gorm.Open(sqlite.Open(dbPath+sqliteParams), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })

	if err := db.Exec("CREATE TABLE blobs (id INTEGER PRIMARY KEY, b BLOB)").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO blobs (b) VALUES (x'00')").Error; err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	reader, err := sqlDB.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reader.ExecContext(ctx, "BEGIN"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := reader.QueryRowContext(ctx, "SELECT count(*) FROM blobs").Scan(&n); err != nil {
		t.Fatal(err)
	}

	if err := db.Exec("INSERT INTO blobs (b) VALUES (zeroblob(?))", bigRowBytes).Error; err != nil {
		t.Fatal(err)
	}
	if size := fileSize(t, dbPath+"-wal"); size < bigRowBytes {
		t.Fatalf("wal size = %d before checkpoint, want at least %d", size, bigRowBytes)
	}

	if _, err := reader.ExecContext(ctx, "ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}

	frames, blocked, err := checkpointWAL(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if blocked {
		t.Error("checkpoint reported blocked after the reader was released")
	}
	if frames == 0 {
		t.Error("frames = 0, want the backlog that was in the wal")
	}
	if size := fileSize(t, dbPath+"-wal"); size != 0 {
		t.Errorf("wal size = %d after checkpoint, want 0", size)
	}
}
