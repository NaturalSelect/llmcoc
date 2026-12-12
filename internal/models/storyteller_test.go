package models

import (
	"testing"
	"unicode/utf8"
)

func TestSeedStorytellerPresets(t *testing.T) {
	db := openSeedTestDB(t)
	if err := db.AutoMigrate(&StorytellerPreset{}); err != nil {
		t.Fatal(err)
	}
	if err := seedStorytellerPresets(); err != nil {
		t.Fatal(err)
	}
	var presets []StorytellerPreset
	if err := db.Order("id").Find(&presets).Error; err != nil || len(presets) != 4 {
		t.Fatalf("presets: %v, %v", presets, err)
	}
	for i, name := range []string{"步步紧逼", "炉边慢谈", "即兴翻牌", "午夜场"} {
		p := presets[i]
		if p.Name != name || p.NSFW != (name == "午夜场") || !p.IsActive || p.SeedKey == nil || p.Description == "" || p.Personality == "" || p.Pacing == "" {
			t.Fatalf("invalid preset: %+v", p)
		}
		if utf8.RuneCountInString(p.Name) > 40 || utf8.RuneCountInString(p.Description) > 200 || utf8.RuneCountInString(p.Personality) > 2000 || utf8.RuneCountInString(p.Pacing) > 1000 {
			t.Fatalf("preset %q exceeds field limits", p.Name)
		}
	}
	p := presets[0]
	p.Name, p.IsActive, p.Personality = "新名字", false, "新性格"
	if err := db.Save(&p).Error; err != nil {
		t.Fatal(err)
	}
	if err := seedStorytellerPresets(); err != nil {
		t.Fatal(err)
	}
	if err := db.Order("id").Find(&presets).Error; err != nil || len(presets) != 4 || presets[0].Name != p.Name || presets[0].IsActive || presets[0].Personality != p.Personality {
		t.Fatalf("reseed: %v, %v", presets, err)
	}
}
