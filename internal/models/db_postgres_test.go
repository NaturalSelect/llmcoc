package models

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/llmcoc/server/internal/pgtest"
	"gorm.io/gorm"
)

func TestOpenPostgresRequiresDSNAndRedactsErrors(t *testing.T) {
	for _, dsn := range []string{"", "postgres://user:private-password@%"} {
		if _, err := OpenPostgres(dsn); err == nil || strings.Contains(err.Error(), "private-password") {
			t.Fatal("expected a redacted configuration error")
		}
	}
}

func TestPostgresStartup(t *testing.T) {
	db := pgtest.Open(t)
	path := filepath.Join(t.TempDir(), "llmcoc.db")
	if err := os.WriteFile(path, []byte("old database"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := initSchema(db, path); err == nil || !strings.Contains(err.Error(), "migrate") || db.Migrator().HasTable(&User{}) {
		t.Fatalf("created empty site with old database present: %v", err)
	}
	if err := initSchema(db, path+".missing"); err != nil {
		t.Fatal(err)
	}
	for _, model := range SchemaModels() {
		var count int64
		if err := db.Model(model).Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("%T: count=%d err=%v", model, count, err)
		}
	}
	prev := DB
	DB = db
	t.Cleanup(func() { DB = prev })
	seedDefaultData()
	if CompanionUserID() == 0 || GetSiteSetting("initial_coins", "") == "" {
		t.Fatal("initialization did not seed defaults")
	}
	if err := db.Model(&AgentConfig{}).Where("role = ?", AgentRoleDirector).Update("with_jailbreak", false).Error; err != nil {
		t.Fatal(err)
	}
	if err := initSchema(db, path); err != nil {
		t.Fatal(err)
	}
	seedDefaultData()
	var director AgentConfig
	if err := db.Where("role = ?", AgentRoleDirector).First(&director).Error; err != nil || director.WithJailbreak {
		t.Fatalf("restart overwrote director config: %v", err)
	}
}

func TestPostgresSchemaLock(t *testing.T) {
	db := pgtest.Open(t)
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := LockSchema(tx); err != nil {
			return err
		}
		if err := db.Transaction(LockSchema); err == nil {
			t.Error("concurrent schema lock succeeded")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Transaction(LockSchema); err != nil {
		t.Fatal(err)
	}
}
