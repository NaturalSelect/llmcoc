package models

import (
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"strings"
	"testing"

	"gorm.io/gorm"
)

func TestSourceNames(t *testing.T) {
	for _, name := range []string{"", ".", "..", "/a", `C:\a`, `\\server\a`, "目录/../../a", "a//b", "a/./b", "a/  /b", "a/%2F/b", "a/%2e%2e/b", "a/\nb", "file://a", "a\x00b", "a/", "\xff"} {
		if _, err := NormalizeSourcePath(name); err == nil {
			t.Errorf("不应接受路径 %q", name)
		}
	}
	if name, err := NormalizeSourcePath("图册\\cafe\u0301.png"); err != nil || name != "图册/café.png" {
		t.Fatalf("规范路径 = %q: %v", name, err)
	}
}

func TestSourceIsolation(t *testing.T) {
	db := openSeedTestDB(t)
	if err := db.AutoMigrate(&Scenario{}, &ScenarioSource{}, &ScenarioSourceFile{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("PRAGMA foreign_keys=ON").Error; err != nil {
		t.Fatal(err)
	}
	var img bytes.Buffer
	if err := png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	var firstID uint
	for _, name := range []string{"甲", "乙"} {
		s := Scenario{Name: name, SourceBacked: true, RecommendedSkills: []string{"侦查"}}
		s.Content.Data = ScenarioContent{Setting: "舞会", MythosCore: "私密", Scenes: []SceneData{{Name: "私密"}}}
		if err := db.Create(&s).Error; err != nil {
			t.Fatal(err)
		}
		var stored Scenario
		if err := db.First(&stored, s.ID).Error; err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(stored)
		if err != nil || !stored.SourceBacked || strings.Contains(string(raw), "私密") || len(stored.RecommendedSkills) != 1 || !strings.Contains(string(stored.Data.Data), "侦查") {
			t.Fatalf("开团信息或隐私隔离异常：%s %v", raw, err)
		}
		if _, err := OpenScenarioSource(db, s.ID); err == nil {
			t.Fatal("缺少原件时不应允许开团")
		}
		header := ScenarioSource{ScenarioID: s.ID, PrimaryPath: "正文.md"}
		files := []ScenarioSourceFile{{Path: "正文.md", Kind: "md", OriginalBytes: []byte("原件" + name), Text: "# 开场\n" + name}}
		if name == "乙" {
			files = append(files, ScenarioSourceFile{Path: "插图/地图.png", Kind: "png", Origin: "正文.md", OriginalBytes: img.Bytes()})
		} else {
			firstID = s.ID
		}
		if err := db.Transaction(func(tx *gorm.DB) error { return StoreScenarioSource(tx, header, files) }); err != nil {
			t.Fatal(err)
		}
		source, err := OpenScenarioSource(db, s.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range source.Files {
			if len(file.OriginalBytes) != 0 || file.Text != "" {
				t.Fatal("目录不应加载正文或原件")
			}
		}
		if text, err := source.Text("正文.md"); err != nil || text != "# 开场\n"+name {
			t.Fatalf("读取同名文件串版：%q %v", text, err)
		}
		if _, err := source.Image("正文.md"); !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Fatal("文本不能当图返回")
		}
		if name == "乙" {
			data, err := source.Image("插图/地图.png")
			if err != nil || !bytes.Equal(data, img.Bytes()) {
				t.Fatalf("未取回原图：%v", err)
			}
		}
	}
	first, err := OpenScenarioSource(db, firstID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.Image("插图/地图.png"); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal("不应读取另一版的图")
	}
	if err := db.Where("scenario_id = ?", firstID).Delete(&ScenarioSource{}).Error; err == nil {
		t.Fatal("文件外键应阻止直接删除来源")
	}
}

func TestSourceEndingSAN(t *testing.T) {
	for _, invalid := range []string{"", "1D4", "恢复+2", "-1D6或2", "+0D6", "-1D0", "+101", "+101D6", "-2D101", "+1D4+101", "-1D6-1", "+1D6+2D6"} {
		if _, err := ParseEndingSAN("离开", invalid); err == nil {
			t.Errorf("应拒绝 %q", invalid)
		}
	}
	for expr, want := range map[string]EndingSAN{"0": {"离开", 1, "0"}, "-1d6+1": {"离开", -1, "1D6+1"}, "+100D100+100": {"离开", 1, "100D100+100"}} {
		if got, err := ParseEndingSAN("离开", expr); err != nil || got != want {
			t.Errorf("%s 解析错误：%v %v", expr, got, err)
		}
	}
}
