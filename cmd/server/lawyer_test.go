package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/llmcoc/server/internal/services/agent"
	"github.com/llmcoc/server/internal/services/rulebook"
)

func TestLoadLawyerBooks(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	for _, env := range []string{"RULEBOOK_PATH", "SPELLBOOK_PATH", "MONSTERBOOK_PATH"} {
		t.Setenv(env, "")
	}
	if err := os.Mkdir("rulebooks", 0755); err != nil {
		t.Fatal(err)
	}
	writeBook := func(t *testing.T, name, content string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	digest := func(content string) string {
		return fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
	}
	want := make(agent.LawyerCacheHashes)
	for _, source := range rulebook.Catalog() {
		content := "默认资料：" + source.Path + "\r\n"
		writeBook(t, filepath.Join("rulebooks", source.Filename), content)
		want[source.Path] = digest(content)
	}
	_, hashes, err := loadLawyerBooks()
	if err != nil || !maps.Equal(hashes, want) {
		t.Fatalf("hashes = %v, err = %v; want %v", hashes, err, want)
	}

	for _, tc := range []struct{ env, path, content string }{
		{"RULEBOOK_PATH", rulebook.RulebookPath, "检定\r\n战斗\r\n"},
		{"SPELLBOOK_PATH", rulebook.SpellbookPath, "法术"},
		{"MONSTERBOOK_PATH", rulebook.MonsterbookPath, "怪物\n"},
	} {
		t.Run(tc.env, func(t *testing.T) {
			t.Setenv(tc.env, writeBook(t, "override.txt", tc.content))
			_, changed, err := loadLawyerBooks()
			expected := maps.Clone(want)
			expected[tc.path] = digest(tc.content)
			if err != nil || !maps.Equal(changed, expected) {
				t.Fatalf("hashes = %v, err = %v; want %v", changed, err, expected)
			}
			t.Setenv(tc.env, writeBook(t, "relocated.txt", tc.content))
			_, relocated, err := loadLawyerBooks()
			if err != nil || !maps.Equal(relocated, changed) {
				t.Fatalf("moving the source changed its virtual identity: hashes = %v, err = %v", relocated, err)
			}
		})
	}

	cachePath := filepath.Join(dir, "lawyer_cache.json")
	t.Setenv("LAWYER_CACHE_PATH", cachePath)
	agent.SaveLawyerCache(hashes)
	fullCache, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatalf("complete corpus did not persist: %v", err)
	}
	checkPartial := func(t *testing.T, missing, surviving string) {
		t.Helper()
		books, partial, err := loadLawyerBooks()
		if err == nil || !strings.Contains(err.Error(), missing) || partial[missing] != "" || len(partial) != len(hashes)-1 {
			t.Fatalf("expected only %q to fail: hashes = %v, err = %v", missing, partial, err)
		}
		if text, _, err := books.ReadLines(surviving, 1, 1); err != nil || text != "默认资料："+surviving+"\n" {
			t.Fatalf("surviving mount %s = %q, %v", surviving, text, err)
		}
		agent.SaveLawyerCache(partial)
		if after, err := os.ReadFile(cachePath); err != nil || !bytes.Equal(after, fullCache) {
			t.Fatalf("partial corpus overwrote the complete cache: %v", err)
		}
	}
	for _, tc := range []struct{ name, path string }{
		{"missing override", filepath.Join(dir, "missing.txt")},
		{"line too long", writeBook(t, "long.txt", "法术\n"+strings.Repeat("x", 2<<20))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SPELLBOOK_PATH", tc.path)
			checkPartial(t, rulebook.SpellbookPath, "Additional Rules.md")
		})
	}
	t.Run("missing supplemental source", func(t *testing.T) {
		const missing = "Additional Wiki Data.md"
		if err := os.Remove(filepath.Join("rulebooks", missing)); err != nil {
			t.Fatal(err)
		}
		checkPartial(t, missing, rulebook.RulebookPath)
	})
}
