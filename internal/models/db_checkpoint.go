package models

// NOTE: 定时 WAL 检查点。自动检查点只做 PASSIVE，不会让日志从头复用，也不会截断文件；
// 写入持续不断或有读者重叠时，日志会一直往后追加（线上曾涨到 14.8 GiB）。

import (
	"context"
	"time"

	"github.com/llmcoc/server/internal/logging"
	"gorm.io/gorm"
)

var checkpointLog = logging.For("wal-checkpoint")

// StartWALCheckpoint 启动时先做一次，之后每 interval 做一次，ctx 取消时退出。
func StartWALCheckpoint(ctx context.Context, interval time.Duration) {
	db := DB
	go func() {
		run := func() {
			backlog, blocked, err := checkpointWAL(ctx, db)
			switch {
			case err != nil:
				checkpointLog.Error("wal checkpoint failed", "err", err)
			case blocked:
				// NOTE: TRUNCATE 等不到读者退出，日志这一轮没能回绕；反复出现说明有长时间占着读事务的连接。
				checkpointLog.Warn("wal checkpoint blocked by readers", "frames", backlog)
			default:
				checkpointLog.Debug("wal truncated", "frames", backlog)
			}
		}
		run()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				run()
			}
		}
	}()
}

// checkpointWAL 先 PASSIVE 把积压写回主库（不挡写入），再 TRUNCATE 让日志从头复用并截断文件。
// 返回 PASSIVE 时日志里的帧数，以及 TRUNCATE 是否被读者挡住。
func checkpointWAL(ctx context.Context, db *gorm.DB) (frames int, blocked bool, err error) {
	if _, frames, _, err = walCheckpointPragma(ctx, db, "PASSIVE"); err != nil {
		return 0, false, err
	}
	busy, _, _, err := walCheckpointPragma(ctx, db, "TRUNCATE")
	return frames, busy != 0, err
}

func walCheckpointPragma(ctx context.Context, db *gorm.DB, mode string) (busy, frames, checkpointed int, err error) {
	err = db.WithContext(ctx).Raw("PRAGMA wal_checkpoint(" + mode + ")").Row().Scan(&busy, &frames, &checkpointed)
	return busy, frames, checkpointed, err
}
