package models

import (
	"encoding/json"
	"strings"
	"testing"
)

func keyScenario() ScenarioContent {
	return ScenarioContent{
		Clues: []ClueData{{Summary: "黄铜钥匙", Nature: "隐藏", OnReveal: &ClueRevealRule{ID: "brass_key", ProgressionEffect: ProgressionEffect{SetFlags: []string{"key_found"}}}}, {Summary: "便条", Nature: "真实"}},
		Scenes: []SceneData{
			{ID: "altar", Name: "祭坛", OnEnter: &SceneEnterRule{RequiresAll: []string{"key_found", "ritual"}}},
			{ID: "cellar", Name: "地窖", OnEnter: &SceneEnterRule{RequiresAll: []string{"key_found"}, ProgressionEffect: ProgressionEffect{SetFlags: []string{"ritual"}, KPNote: "仪式开始"}}},
		},
	}
}

func TestProgressionCompatibility(t *testing.T) {
	var s Scenario
	s.Data.Data = json.RawMessage(`{"clues":["[隐藏]旧线索"],"scenes":[{"triggers":["不推断"]}]}`)
	if err := s.DecodeData(); err != nil || s.Content.Data.HasProgression() || s.Content.Data.ValidateProgression() != nil {
		t.Fatalf("旧模组: %+v %v", s, err)
	}
	for _, raw := range []string{
		`{"clues":[{"on_reveal":"wrong"}]}`,
		`{"content":{"clues":[{"on_reveal":{"set_flags":"wrong"}}]}}`,
		`{"content":{"scenes":[{"on_enter":{"requires_any":[],"kp_note":"错"}}]}}`,
	} {
		s.Data.Data = json.RawMessage(raw)
		if err := s.DecodeData(); err == nil {
			t.Errorf("解码吞掉了非法规则: %s", raw)
		}
	}
	s.Content.Data = keyScenario()
	if err := s.EncodeData(); err != nil {
		t.Fatal(err)
	}
	if err := s.DecodeData(); err != nil {
		t.Fatal(err)
	}
	clues := s.Content.Data.Clues
	if clues[0].OnReveal != nil || clues[1].OnReveal.ID != "brass_key" || clues[1].Summary != "黄铜钥匙" {
		t.Fatalf("线索排序后规则错位: %+v", clues)
	}
}

func TestScenarioCreationValidatesProgression(t *testing.T) {
	db := openSeedTestDB(t)
	if err := db.AutoMigrate(&Scenario{}); err != nil {
		t.Fatal(err)
	}
	bad := keyScenario()
	bad.Clues = nil
	for _, raw := range []bool{false, true} {
		s := Scenario{Name: "缺少钥匙"}
		s.Content.Data = bad
		if raw {
			if err := s.EncodeData(); err != nil {
				t.Fatal(err)
			}
			s.Content.Data = ScenarioContent{}
		}
		if err := db.Create(&s).Error; err == nil || !strings.Contains(err.Error(), "key_found") {
			t.Fatalf("未在创建时拦截非法规则: %v", err)
		}
	}
	var count int64
	if err := db.Model(&Scenario{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("非法模组不应入库: %d %v", count, err)
	}
}

func TestValidateProgression(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*ScenarioContent)
		want string
	}{
		{"逆序依赖", func(*ScenarioContent) {}, ""},
		{"无来源", func(c *ScenarioContent) { c.Clues = nil }, "没有来源"},
		{"无入口", func(c *ScenarioContent) { c.Scenes[1].OnEnter.RequiresAll = []string{"ritual"} }, "循环"},
		{"有入口的循环", func(c *ScenarioContent) { c.Scenes[1].OnEnter.SetFlags = []string{"key_found", "ritual"} }, ""},
		{"多个来源不能抵消其他前置", func(c *ScenarioContent) {
			c.Clues[1].OnReveal = &ClueRevealRule{ID: "另一个", ProgressionEffect: ProgressionEffect{SetFlags: []string{"key_found"}}}
			c.Scenes[1].OnEnter.RequiresAll = []string{"ritual"}
		}, "循环"},
		{"重复线索", func(c *ScenarioContent) { c.Clues[1].OnReveal = c.Clues[0].OnReveal }, "id"},
		{"重复场景", func(c *ScenarioContent) { c.Scenes[1].ID = c.Scenes[0].ID }, "id"},
		{"非法标记", func(c *ScenarioContent) { c.Clues[0].OnReveal.SetFlags[0] = "<key>" }, "set_flags"},
		{"重复前置", func(c *ScenarioContent) { c.Scenes[0].OnEnter.RequiresAll[1] = "key_found" }, "requires_all"},
		{"过长备注", func(c *ScenarioContent) { c.Scenes[0].OnEnter.KPNote = strings.Repeat("字", 1001) }, "kp_note"},
		{"空规则", func(c *ScenarioContent) { c.Clues[0].OnReveal.SetFlags = nil }, "不能为空"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := keyScenario()
			tc.edit(&c)
			err := c.ValidateProgression()
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
		})
	}
}

func TestProgressionFirstVisit(t *testing.T) {
	c := keyScenario()
	if p, _, err := c.EnterScene(nil, "", "地窖", "  "); err == nil || p != nil {
		t.Fatal("空理由或省略 ID 不能绕过前置")
	}
	first, effect, err := c.ApplyClueReveal(nil, "brass_key")
	if err != nil || effect == nil || !first.Flags["key_found"] {
		t.Fatalf("未解锁: %+v %v", first, err)
	}
	if p, e, err := c.ApplyClueReveal(first, "brass_key"); p != first || e != nil || err != nil {
		t.Fatal("重复揭示不应重放效果")
	}
	second, effect, err := c.EnterScene(first, "cellar", "地窖", "")
	if err != nil || effect.KPNote != "仪式开始" || !second.Flags["ritual"] || first.Flags["ritual"] || len(first.Visited) != 0 {
		t.Fatalf("首访或旧进度有误: %+v %+v %v", first, second, err)
	}
	if _, _, err := c.EnterScene(second, "", "祭坛", ""); err != nil {
		t.Fatal(err)
	}
	other, _, err := c.EnterScene(nil, "", "cellar", "破门检定成功")
	if err != nil || other.Visited["cellar"] != "破门检定成功" || other.Flags["key_found"] || !other.Flags["ritual"] {
		t.Fatalf("变通不得补齐标记: %+v %v", other, err)
	}
	if p, e, err := c.EnterScene(other, "", "地窖", ""); p != other || e != nil || err != nil {
		t.Fatal("同伴重访不应被阻拦或重复触发")
	}
	if p, _, err := c.EnterScene(other, "", "祭坛", ""); err == nil || p != other {
		t.Fatal("变通只对该场景有效")
	}
	if _, _, err := c.EnterScene(other, "cellar", "祭坛", ""); err == nil {
		t.Fatal("场景 ID 和地点冲突未拒绝")
	}
	c.Scenes[0].Name = "地窖"
	if _, _, err := c.EnterScene(nil, "", "地窖", ""); err == nil {
		t.Fatal("同名场景必须指定 ID")
	}
	if _, _, err := c.EnterScene(nil, "", "路边", ""); err != nil {
		t.Fatal(err)
	}
}
