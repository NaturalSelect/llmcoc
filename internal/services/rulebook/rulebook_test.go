package rulebook

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLoadFSUsesOnlyCatalogDefaults(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	writeDefaultBooks(t, dir)
	writeTestFile(t, filepath.Join(dir, sourceDir, "other.md"), "stray")
	writeTestFile(t, filepath.Join(dir, RulebookPath), "legacy root copy")

	catalog := Catalog()
	catalog[0] = Source{Path: "other.md", Filename: "other.md", Description: "stray"}
	books, err := LoadFS(SourcePaths{})
	if err != nil {
		t.Fatal(err)
	}
	want := []FileInfo{
		{"Additional Rules.md", 1},
		{"Additional Wiki Data.md", 1},
		{RulebookPath, 1},
		{MonsterbookPath, 1},
		{SpellbookPath, 1},
		{"Call of Cthulhu Keeper Deck - Curious Characters Cards.md", 1},
		{"Call of Cthulhu Keeper Deck - Phobia Cards.md", 1},
		{"Call of Cthulhu Keeper Deck - Unfortunate Events Cards.md", 1},
		{"Call of Cthulhu Keeper Deck - Weapon Cards.md", 1},
		{"Cthulhu Through the Ages 1.0 (1).md", 1},
	}
	if got := books.ListFiles(); !slices.Equal(got, want) {
		t.Fatalf("files = %v, want %v", got, want)
	}
	for _, file := range want {
		content := "共同关键词 " + file.Path
		if got, _, err := books.ReadLines(file.Path, 1, 1); err != nil || got != content+"\n" {
			t.Errorf("ReadLines(%q) = %q, %v; want %q", file.Path, got, err, content+"\n")
		}
		if got, want := books.Hash(file.Path), fmt.Sprintf("%x", sha256.Sum256([]byte(content))); got != want {
			t.Errorf("hash(%q) = %q, want %q", file.Path, got, want)
		}
	}
	for _, path := range []string{"other.md", filepath.Join(sourceDir, RulebookPath), filepath.Join(dir, RulebookPath)} {
		if _, err := books.Grep(path, "共同关键词"); err == nil || books.Hash(path) != "" {
			t.Errorf("unregistered path %q was mounted", path)
		}
	}
}

func TestLoadFSUsesStableVirtualPaths(t *testing.T) {
	original := "# 规则\r\n旧规则"
	paths := writeBookFiles(t, original, "# 法术\n血肉防护术 消耗MP\n结束\n", "# 怪物\n拜亚基\n护甲 2点\n结束\n")
	books, err := LoadFS(paths)
	if err != nil {
		t.Fatal(err)
	}
	if got := books.ListFiles(); len(got) != len(Catalog()) {
		t.Fatalf("incomplete mounts: %v", got)
	}
	for _, test := range []struct {
		path, keyword, line, content string
		lastLine                     int
	}{
		{RulebookPath, "旧规则", "旧规则", "旧规则\n", 2},
		{SpellbookPath, "血肉防护术", "血肉防护术 消耗MP", "血肉防护术 消耗MP\n结束\n", 3},
		{MonsterbookPath, "拜亚基", "拜亚基", "拜亚基\n护甲 2点\n", 3},
	} {
		hits, err := books.Grep(test.path, test.keyword)
		if want := []GrepResult{{2, test.line}}; err != nil || !slices.Equal(hits, want) {
			t.Fatalf("grep %s = %v, %v; want %v", test.path, hits, err, want)
		}
		content, last, err := books.ReadLines(test.path, 2, 3)
		if err != nil || content != test.content || last != test.lastLine {
			t.Fatalf("read %s = %q through %d, %v", test.path, content, last, err)
		}
	}
	if got, want := books.Hash(RulebookPath), fmt.Sprintf("%x", sha256.Sum256([]byte(original))); got != want {
		t.Fatalf("raw file hash = %s, want %s", got, want)
	}

	writeTestFile(t, paths.Rulebook, "# 修订\n新规则\n")
	updated, err := LoadFS(paths)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(paths.Rulebook); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		books FS
		want  string
	}{{books, "旧规则\n"}, {updated, "新规则\n"}} {
		text, last, err := test.books.ReadLines(RulebookPath, 2, 100)
		if err != nil || text != test.want || last != 2 {
			t.Fatalf("read snapshot = %q through %d, %v; want %q through 2", text, last, err, test.want)
		}
	}
}

func TestLoadFSKeepsMountsFromSuccessfulScans(t *testing.T) {
	for _, failure := range []string{"missing", "long line"} {
		t.Run(failure, func(t *testing.T) {
			paths := writeBookFiles(t, "规则", "法术", "怪物")
			if failure == "missing" {
				paths.Rulebook += ".missing"
			} else {
				writeTestFile(t, paths.Rulebook, "有效首行\n"+strings.Repeat("a", 1024*1024)+"\n")
			}
			books, err := LoadFS(paths)
			if err == nil || !strings.Contains(err.Error(), RulebookPath) {
				t.Fatalf("load error = %v, want failed mount %s", err, RulebookPath)
			}
			if got := books.ListFiles(); len(got) != len(Catalog())-1 {
				t.Fatalf("expected only one failed mount, got %v", got)
			}
			if books.Hash(RulebookPath) != "" {
				t.Fatal("failed mount published a hash")
			}
			if hits, err := books.Grep(RulebookPath, "有效首行"); err == nil || len(hits) != 0 {
				t.Fatalf("failed mount returned hits %v, error %v", hits, err)
			}
			if text, _, err := books.ReadLines(SpellbookPath, 1, 1); err != nil || text != "法术\n" {
				t.Fatalf("read surviving mount = %q, %v", text, err)
			}
		})
	}
}

func TestFSRejectsUnregisteredPathsAndInvalidRanges(t *testing.T) {
	paths := writeBookFiles(t, "规则\n另一行", "", "怪物")
	books, err := LoadFS(paths)
	if err != nil {
		t.Fatal(err)
	}
	if files := books.ListFiles(); !slices.Contains(files, FileInfo{SpellbookPath, 0}) || books.Hash(SpellbookPath) == "" {
		t.Fatalf("empty file was not mounted with a digest: %v", files)
	}
	if hits, err := books.Grep(SpellbookPath, "规则"); err != nil || len(hits) != 0 {
		t.Fatalf("grep empty file = %v, %v", hits, err)
	}
	for _, path := range []string{"", "*", "../" + RulebookPath, "/" + RulebookPath, "./" + RulebookPath, `.\` + RulebookPath, paths.Rulebook, "other.md"} {
		if _, err := books.Grep(path, "规则"); err == nil || strings.Contains(err.Error(), paths.Rulebook) {
			t.Errorf("grep invalid path %q returned error %v", path, err)
		}
		if _, _, err := books.ReadLines(path, 1, 1); err == nil || strings.Contains(err.Error(), paths.Rulebook) {
			t.Errorf("read invalid path %q returned error %v", path, err)
		}
	}
	for _, lines := range [][2]int{{-1, 2}, {0, 1}, {1, 0}, {2, 1}, {3, 4}} {
		if _, _, err := books.ReadLines(RulebookPath, lines[0], lines[1]); err == nil {
			t.Errorf("read invalid range %v succeeded", lines)
		}
	}
	if _, _, err := books.ReadLines(SpellbookPath, 1, 1); err == nil {
		t.Error("read an empty file succeeded")
	}
	var empty FS
	if files := empty.ListFiles(); len(files) != 0 {
		t.Fatalf("zero value files = %v", files)
	}
	if _, err := empty.Grep(RulebookPath, "规则"); err == nil {
		t.Error("grep with no mounted files succeeded")
	}
}

func TestGrepSupportsRegexpAndLiteralKeyword(t *testing.T) {
	paths := writeBookFiles(t, "", "# 法术\n血肉防护术 消耗MP\n拜亚基召唤术\n理智 损失 检定\n包含 a[ 字面量\n结束\n", "")
	books, err := LoadFS(paths)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		keyword string
		want    []GrepResult
	}{
		{"血肉防护术", []GrepResult{{2, "血肉防护术 消耗MP"}}},
		{"血肉.*术", []GrepResult{{2, "血肉防护术 消耗MP"}}},
		{"血肉防护术|拜亚基", []GrepResult{{2, "血肉防护术 消耗MP"}, {3, "拜亚基召唤术"}}},
		{"理智 .* 检定", []GrepResult{{4, "理智 损失 检定"}}},
		{"a[", []GrepResult{{5, "包含 a[ 字面量"}}},
		{"", nil},
		{"   ", nil},
	} {
		hits, err := books.Grep(SpellbookPath, test.keyword)
		if err != nil || !slices.Equal(hits, test.want) {
			t.Errorf("grep %q = %v, %v; want %v", test.keyword, hits, err, test.want)
		}
	}
}

func TestGrepRuleBookOnlySearchesMainRulebook(t *testing.T) {
	previous := DefaultFS
	t.Cleanup(func() { DefaultFS = previous })
	paths := writeBookFiles(t, "共同关键词 规则", "共同关键词 法术", "共同关键词 怪物")
	books, err := LoadFS(paths)
	if err != nil {
		t.Fatal(err)
	}
	DefaultFS = books
	if hits, want := GrepRuleBook("共同关键词"), []GrepResult{{1, "共同关键词 规则"}}; !slices.Equal(hits, want) {
		t.Fatalf("grep main book = %v, want %v", hits, want)
	}

	paths.Rulebook += ".missing"
	books, err = LoadFS(paths)
	if err == nil {
		t.Fatal("expected main rulebook loading error")
	}
	DefaultFS = books
	if hits := GrepRuleBook("共同关键词"); len(hits) != 0 {
		t.Fatalf("missing rulebook returned hits from other books: %v", hits)
	}
}

func writeBookFiles(t *testing.T, rules, spells, monsters string) SourcePaths {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	writeDefaultBooks(t, dir)
	paths := SourcePaths{
		Rulebook:    filepath.Join(dir, "rules.txt"),
		Spellbook:   filepath.Join(dir, "spells.txt"),
		Monsterbook: filepath.Join(dir, "monsters.txt"),
	}
	writeTestFile(t, paths.Rulebook, rules)
	writeTestFile(t, paths.Spellbook, spells)
	writeTestFile(t, paths.Monsterbook, monsters)
	return paths
}

func writeDefaultBooks(t *testing.T, dir string) {
	t.Helper()
	booksDir := filepath.Join(dir, sourceDir)
	if err := os.Mkdir(booksDir, 0755); err != nil {
		t.Fatal(err)
	}
	for _, source := range Catalog() {
		writeTestFile(t, filepath.Join(booksDir, source.Filename), "共同关键词 "+source.Path)
	}
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("write test file failed: %v", err)
	}
}
