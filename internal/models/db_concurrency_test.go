package models

import (
	"sync"
	"testing"

	"github.com/llmcoc/server/internal/pgtest"
	"gorm.io/gorm"
)

func TestPostgresConcurrentReadThenWriteTransactions(t *testing.T) {
	db := pgtest.Open(t)

	if err := db.Exec("CREATE TABLE counters (id INTEGER PRIMARY KEY, n INTEGER NOT NULL)").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO counters (id, n) VALUES (1, 0)").Error; err != nil {
		t.Fatal(err)
	}

	const workers, rounds = 16, 20
	var wg sync.WaitGroup
	errs := make(chan error, workers*rounds)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range rounds {
				// NOTE: 先读后写再存绝对值，和仓库、商城等处理器的写法一致。
				errs <- db.Transaction(func(tx *gorm.DB) error {
					var n int
					if err := tx.Raw("SELECT n FROM counters WHERE id = 1 FOR UPDATE").Scan(&n).Error; err != nil {
						return err
					}
					return tx.Exec("UPDATE counters SET n = ? WHERE id = 1", n+1).Error
				})
			}
		}()
	}
	wg.Wait()
	close(errs)

	failed := 0
	for err := range errs {
		if err != nil {
			failed++
			if failed == 1 {
				t.Errorf("first failure: %v", err)
			}
		}
	}
	if failed > 0 {
		t.Errorf("%d of %d transactions failed", failed, workers*rounds)
	}

	var n int
	if err := db.Raw("SELECT n FROM counters WHERE id = 1").Scan(&n).Error; err != nil {
		t.Fatal(err)
	}
	if n != workers*rounds {
		t.Errorf("counter = %d, want %d", n, workers*rounds)
	}
}
