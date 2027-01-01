package agent

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/llmcoc/server/internal/services/rulebook"
)

func testLawyerCacheHashes() LawyerCacheHashes {
	hashes := make(LawyerCacheHashes)
	for _, source := range rulebook.Catalog() {
		hashes[source.Path] = "hash:" + source.Path
	}
	return hashes
}

func TestLawyerCachePersistenceRequiresMatchingHashes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lawyer_cache.json")
	hashes := testLawyerCacheHashes()
	cache := NewLawyerCache(1024)
	cache.Set("射击检定", "使用手枪技能检定")
	cache.Set("伤害", "成功命中后掷伤害")

	if err := cache.SaveToFile(path, hashes); err != nil {
		t.Fatalf("SaveToFile failed: %v", err)
	}

	for _, source := range rulebook.Catalog() {
		t.Run(source.Path, func(t *testing.T) {
			changed := maps.Clone(hashes)
			changed[source.Path] = "changed-digest"
			mismatch := NewLawyerCache(1024)
			loaded, err := mismatch.LoadFromFile(path, changed)
			if err != nil {
				t.Fatalf("LoadFromFile with mismatched hash failed: %v", err)
			}
			if loaded {
				t.Fatal("LoadFromFile loaded cache despite mismatched hash")
			}
			if entries, _, _ := mismatch.Stats(); entries != 0 {
				t.Fatalf("mismatched cache should stay empty, got %d entries", entries)
			}
		})
	}

	matched := NewLawyerCache(1024)
	reordered := make(LawyerCacheHashes)
	catalog := rulebook.Catalog()
	for i := len(catalog) - 1; i >= 0; i-- {
		name := catalog[i].Path
		reordered[name] = hashes[name]
	}
	loaded, err := matched.LoadFromFile(path, reordered)
	if err != nil {
		t.Fatalf("LoadFromFile with matching hashes failed: %v", err)
	}
	if !loaded {
		t.Fatal("LoadFromFile did not load matching cache")
	}
	if got, ok := matched.Get("射击检定"); !ok || got != "使用手枪技能检定" {
		t.Fatalf("restored cache entry mismatch: ok=%v value=%q", ok, got)
	}
}

func TestLawyerCachePersistenceRejectsLegacyHashes(t *testing.T) {
	for name, fields := range map[string]string{
		"root field":   `"rulebook_hash":"rule-hash"`,
		"three fields": `"hashes":{"rulebook_hash":"rule-hash","spellbook_hash":"spell-hash","monsterbook_hash":"monster-hash"}`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "lawyer_cache.json")
			payload := `{` + fields + `,"entries":[{"key":"旧裁定","value":"不应加载"}]}`
			if err := os.WriteFile(path, []byte(payload), 0644); err != nil {
				t.Fatal(err)
			}
			cache := NewLawyerCache(1024)
			loaded, err := cache.LoadFromFile(path, testLawyerCacheHashes())
			if loaded || err != nil {
				t.Fatalf("legacy cache should be a cold miss, got loaded=%v err=%v", loaded, err)
			}
			if entries, _, _ := cache.Stats(); entries != 0 {
				t.Fatalf("legacy cache should stay empty, got %d entries", entries)
			}
		})
	}
}

func TestLawyerCachePersistenceRequiresExactCatalog(t *testing.T) {
	complete := testLawyerCacheHashes()
	const missing = "Additional Wiki Data.md"
	for name, modify := range map[string]func(LawyerCacheHashes){
		"missing": func(h LawyerCacheHashes) { delete(h, missing) },
		"empty":   func(h LawyerCacheHashes) { h[missing] = "" },
		"extra":   func(h LawyerCacheHashes) { h["stray.md"] = "stray-hash" },
		"substituted": func(h LawyerCacheHashes) {
			delete(h, missing)
			h["stray.md"] = "stray-hash"
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "lawyer_cache.json")
			invalid := maps.Clone(complete)
			modify(invalid)
			if invalid.matches(invalid) {
				t.Fatal("matching invalid maps must not make a valid cache")
			}
			cache := NewLawyerCache(1024)
			cache.Set("memory", "must be preserved")
			if err := cache.SaveToFile(path, complete); err != nil {
				t.Fatal(err)
			}
			if ok, err := cache.LoadFromFile(path, invalid); ok || err != nil {
				t.Fatalf("valid disk cache loaded with invalid corpus: ok=%v, err=%v", ok, err)
			}
			if err := cache.SaveToFile(path, invalid); err == nil {
				t.Fatal("save accepted invalid corpus")
			}
			restored := NewLawyerCache(1024)
			if ok, err := restored.LoadFromFile(path, complete); !ok || err != nil {
				t.Fatalf("rejected save should leave the disk cache intact: ok=%v, err=%v", ok, err)
			}

			data, err := json.Marshal(persistentLawyerCache{
				Hashes: invalid, Entries: []persistentRuling{{Key: "disk", Value: "not loadable"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, data, 0644); err != nil {
				t.Fatal(err)
			}
			if ok, err := cache.LoadFromFile(path, complete); ok || err != nil {
				t.Fatalf("invalid disk hashes must be a cold miss: ok=%v err=%v", ok, err)
			}
			if got, _ := cache.Get("memory"); got != "must be preserved" {
				t.Fatalf("cache miss replaced in-memory entry: %q", got)
			}
		})
	}
}

func TestLawyerCachePersistencePreservesRecentEntriesUnderCapacity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lawyer_cache.json")
	hashes := testLawyerCacheHashes()
	cache := NewLawyerCache(12)
	cache.Set("a", "1111")
	cache.Set("b", "2222")
	cache.Set("c", "3333")

	if err := cache.SaveToFile(path, hashes); err != nil {
		t.Fatalf("SaveToFile failed: %v", err)
	}

	restored := NewLawyerCache(12)
	loaded, err := restored.LoadFromFile(path, hashes)
	if err != nil {
		t.Fatalf("LoadFromFile failed: %v", err)
	}
	if !loaded {
		t.Fatal("LoadFromFile did not load matching cache")
	}
	if _, ok := restored.Get("a"); ok {
		t.Fatal("least recently used entry should have been evicted")
	}
	if got, ok := restored.Get("b"); !ok || got != "2222" {
		t.Fatalf("expected b to be restored, ok=%v value=%q", ok, got)
	}
	if got, ok := restored.Get("c"); !ok || got != "3333" {
		t.Fatalf("expected c to be restored, ok=%v value=%q", ok, got)
	}
}

func TestLawyerCacheGetEntryReturnsValueAndSize(t *testing.T) {
	cache := NewLawyerCache(1024)
	cache.Set("#手枪 #伤害", "手枪伤害为1D10。")

	entry, ok := cache.GetEntry("#手枪 #伤害")
	if !ok {
		t.Fatal("expected cache entry to exist")
	}
	if entry.Key != "#手枪 #伤害" || entry.Value != "手枪伤害为1D10。" {
		t.Fatalf("unexpected entry: %+v", entry)
	}
	if want := int64(len(entry.Key) + len(entry.Value)); entry.Size != want {
		t.Fatalf("size = %d, want %d", entry.Size, want)
	}
}
