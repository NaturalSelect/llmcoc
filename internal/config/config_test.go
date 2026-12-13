package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDatabaseConfig(t *testing.T) {
	prev := Global
	t.Cleanup(func() { Global = prev })
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("database:\n  dsn: from-yaml\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIG_PATH", path)
	t.Setenv("DATABASE_URL", "")
	if err := Load(); err != nil || Global.Database.DSN != "from-yaml" || Global.Database.Path != "data/llmcoc.db" {
		t.Fatalf("database config: %v", err)
	}
	t.Setenv("DATABASE_URL", "from-env")
	if err := Load(); err != nil || Global.Database.DSN != "from-env" || Global.Database.Path != "data/llmcoc.db" {
		t.Fatalf("database override: %v", err)
	}
}
