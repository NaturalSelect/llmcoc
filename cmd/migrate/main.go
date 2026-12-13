package main

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/llmcoc/server/internal/config"
	"github.com/llmcoc/server/internal/models"
	"gorm.io/gorm"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
	log.Print("全部表已核验，PostgreSQL 事务已提交")
}

func run() error {
	if err := config.Load(); err != nil {
		return errors.New("无法加载配置，请检查 CONFIG_PATH")
	}
	db, err := models.OpenPostgres(config.Global.Database.DSN)
	if err != nil {
		return err
	}
	pool, _ := db.DB()
	defer pool.Close()
	return migrate(config.Global.Database.Path, db)
}

func migrate(path string, target *gorm.DB) error {
	dir, err := os.MkdirTemp("", "llmcoc-migrate-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	source, err := openSnapshot(path, filepath.Join(dir, "source.db"))
	if err != nil {
		return err
	}
	pool, _ := source.DB()
	defer pool.Close()
	tables, err := prepareSource(source)
	if err != nil {
		return err
	}
	return target.Transaction(func(tx *gorm.DB) error {
		if err := models.LockSchema(tx); err != nil {
			return err
		}
		for _, table := range tables {
			if tx.Migrator().HasTable(table.Table) {
				return fmt.Errorf("目标已存在业务表 %s，拒绝覆盖，请使用空库", table.Table)
			}
		}
		if err := models.PrepareSchema(tx); err != nil {
			return fmt.Errorf("PostgreSQL 建表失败: %w", err)
		}
		for _, table := range tables {
			if err := table.copyTo(source, tx); err != nil {
				return fmt.Errorf("%s: %w", table.Table, err)
			}
			log.Printf("%s: 已核验 %d 行", table.Table, table.count)
		}
		return nil
	})
}
