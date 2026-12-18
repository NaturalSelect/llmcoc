package models

import (
	"strings"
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
		if p.Name != name || p.NSFW != (name == "午夜场") || !p.IsActive || p.SeedKey == nil || !strings.Contains(p.Description, "Erica ") || p.Personality == "" || p.Pacing == "" {
			t.Fatalf("invalid preset: %+v", p)
		}
		if utf8.RuneCountInString(p.Name) > 40 || utf8.RuneCountInString(p.Description) > 200 || utf8.RuneCountInString(p.Personality) > 2000 || utf8.RuneCountInString(p.Pacing) > 1000 {
			t.Fatalf("preset %q exceeds field limits", p.Name)
		}
	}
	p := presets[0]
	p.Description = "Eric 认真起来了。她废话极少、节奏紧绷，最爱看你在绝境里杀出一条血路；刚脱险喘口气，下一个倒计时就已经贴到脸上。"
	p.Name, p.IsActive, p.Personality = "新名字", false, "新性格"
	if err := db.Save(&p).Error; err != nil {
		t.Fatal(err)
	}
	const edited = "Eric 的自定义简介"
	if err := db.Model(&presets[1]).Update("description", edited).Error; err != nil {
		t.Fatal(err)
	}
	custom := StorytellerPreset{Name: "自建", Description: p.Description}
	if err := db.Create(&custom).Error; err != nil {
		t.Fatal(err)
	}
	if err := seedStorytellerPresets(); err != nil {
		t.Fatal(err)
	}
	var stored []StorytellerPreset
	if err := db.Order("id").Find(&stored).Error; err != nil || len(stored) != 5 || stored[0].Name != p.Name || stored[0].IsActive || stored[0].Personality != p.Personality {
		t.Fatalf("reseed: %v, %v", stored, err)
	}
	if stored[0].Description != presets[0].Description || stored[1].Description != edited || stored[4].Description != custom.Description {
		t.Fatalf("unexpected descriptions after rename: %q, %q, %q", stored[0].Description, stored[1].Description, stored[4].Description)
	}
}
