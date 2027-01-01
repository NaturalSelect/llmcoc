package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/llmcoc/server/internal/services/agent"
	"github.com/llmcoc/server/internal/services/rulebook"
)

func TestLoadLawyerBooks(t *testing.T) {
	dir := t.TempDir()
	writeBook := func(name, content string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}

	// NOTE: 混用换行格式和无末尾换行的文件，确保缓存哈希取自原始字节。
	const rules, spells, monsters = "检定\r\n战斗\r\n", "法术", "怪物\n"
	t.Setenv("RULEBOOK_PATH", writeBook("rules.txt", rules))
	t.Setenv("SPELLBOOK_PATH", writeBook("spells.txt", spells))
	t.Setenv("MONSTERBOOK_PATH", writeBook("monsters.txt", monsters))

	_, hashes, err := loadLawyerBooks()
	if err != nil {
		t.Fatal(err)
	}
	want := agent.LawyerCacheHashes{
		RulebookHash:    fmt.Sprintf("%x", sha256.Sum256([]byte(rules))),
		SpellbookHash:   fmt.Sprintf("%x", sha256.Sum256([]byte(spells))),
		MonsterbookHash: fmt.Sprintf("%x", sha256.Sum256([]byte(monsters))),
	}
	if hashes != want {
		t.Fatalf("hashes = %+v, want %+v", hashes, want)
	}

	for _, tc := range []struct{ name, path string }{
		{"missing", filepath.Join(dir, "missing.txt")},
		{"line too long", writeBook("long.txt", "法术\n"+strings.Repeat("x", 2<<20))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SPELLBOOK_PATH", tc.path)
			books, hashes, err := loadLawyerBooks()
			if err == nil || hashes.SpellbookHash != "" {
				t.Fatalf("incomplete spellbook must disable persistence: hash = %q, err = %v", hashes.SpellbookHash, err)
			}
			for path, firstLine := range map[string]string{
				rulebook.RulebookPath:    "检定\n",
				rulebook.MonsterbookPath: monsters,
			} {
				text, _, err := books.ReadLines(path, 1, 1)
				if err != nil || text != firstLine {
					t.Errorf("ReadLines(%q) = %q, %v; want %q, nil", path, text, err, firstLine)
				}
			}
		})
	}
}
