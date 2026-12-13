package main

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"

	"github.com/llmcoc/server/internal/models"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"
)

// NOTE: 只让 SQLite 打开停服后的副本，在私有目录重建共享内存并恢复已提交的 WAL。
func openSnapshot(path, dest string) (*gorm.DB, error) {
	main, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if main.Size() == 0 {
		return nil, errors.New("SQLite 主库为空")
	}
	for _, suffix := range []string{"", "-wal", "-journal"} {
		if err := copyFile(path+suffix, dest+suffix); err != nil {
			if suffix != "" && errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("复制 SQLite 文件失败: %w", err)
		}
	}
	u := url.URL{Scheme: "file", Path: dest, RawQuery: "mode=rw&_foreign_keys=on"}
	db, err := gorm.Open(sqlite.Open(u.String()), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		return nil, errors.New("无法打开 SQLite 副本")
	}
	pool, _ := db.DB()
	pool.SetMaxOpenConns(1)
	return db, nil
}

func copyFile(src, dest string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	stat, err := in.Stat()
	if err != nil {
		return err
	}
	if !stat.Mode().IsRegular() {
		return errors.New("预期普通数据库文件")
	}
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, in)
	closeErr := out.Close()
	if err != nil {
		return err
	}
	if n != stat.Size() {
		return errors.New("文件大小已变化，请先停止旧站写入")
	}
	return closeErr
}

type sourceTable struct {
	*schema.Schema
	count     int64
	highWater int64
}

func prepareSource(db *gorm.DB) ([]sourceTable, error) {
	var status string
	if err := db.Raw("PRAGMA integrity_check").Row().Scan(&status); err != nil || status != "ok" {
		return nil, errors.New("SQLite 完整性检查失败，请检查主库及 WAL 备份")
	}
	for _, model := range []any{&models.User{}, &models.CharacterCard{}, &models.Scenario{}, &models.GameSession{}, &models.Message{}} {
		if !db.Migrator().HasColumn(model, "ID") {
			return nil, fmt.Errorf("缺少核心表或主键 %T，不是可迁移的旧站库", model)
		}
	}
	var tables []sourceTable
	for _, model := range models.SchemaModels() {
		stmt := &gorm.Statement{DB: db}
		if err := stmt.Parse(model); err != nil {
			return nil, err
		}
		table := sourceTable{Schema: stmt.Schema}
		if db.Migrator().HasTable(model) {
			if err := db.Table(table.Table).Count(&table.count).Error; err != nil {
				return nil, fmt.Errorf("无法读取 %s 行数", table.Table)
			}
		}
		// NOTE: AutoMigrate 可能重建 SQLite 表，必须事先保留已删除行的自增水位。
		if err := db.Raw("SELECT coalesce(max(seq), 0) FROM sqlite_sequence WHERE name = ?", table.Table).Row().Scan(&table.highWater); err != nil {
			return nil, fmt.Errorf("无法读取 %s 自增水位", table.Table)
		}
		tables = append(tables, table)
	}
	if err := models.PrepareSchema(db); err != nil {
		return nil, fmt.Errorf("SQLite 副本结构升级失败: %w", err)
	}
	var violations int64
	if err := db.Raw("SELECT count(*) FROM pragma_foreign_key_check").Row().Scan(&violations); err != nil || violations != 0 {
		return nil, errors.New("SQLite 副本外键检查失败")
	}
	return tables, nil
}
