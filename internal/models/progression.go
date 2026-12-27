package models

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

type ProgressionEffect struct {
	SetFlags []string `json:"set_flags,omitempty"`
	KPNote   string   `json:"kp_note,omitempty"`
}

type ClueRevealRule struct {
	ID string `json:"id"`
	ProgressionEffect
}

type SceneEnterRule struct {
	RequiresAll []string `json:"requires_all,omitempty"`
	ProgressionEffect
}

// NOTE: 拼错前置条件不能让原本上锁的场景变成无条件开放。
func (r *SceneEnterRule) UnmarshalJSON(raw []byte) error {
	type rule SceneEnterRule
	return decodeProgressionRule(raw, "on_enter", (*rule)(r))
}

func (r *ClueRevealRule) UnmarshalJSON(raw []byte) error {
	type rule ClueRevealRule
	return decodeProgressionRule(raw, "on_reveal", (*rule)(r))
}

func decodeProgressionRule(raw []byte, field string, dest any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dest); err != nil {
		return fmt.Errorf("%s: %w", field, err)
	}
	return nil
}

func (s SceneData) Clone() SceneData {
	s.Triggers = slices.Clone(s.Triggers)
	if s.OnEnter != nil {
		r := *s.OnEnter
		r.RequiresAll = slices.Clone(r.RequiresAll)
		r.SetFlags = slices.Clone(r.SetFlags)
		s.OnEnter = &r
	}
	return s
}

func (c ClueData) Clone() ClueData {
	if c.OnReveal != nil {
		r := *c.OnReveal
		r.SetFlags = slices.Clone(r.SetFlags)
		c.OnReveal = &r
	}
	return c
}

var progressionKey = regexp.MustCompile(`^[a-zA-Z0-9\p{Han}_.-]{1,64}$`)

func validateFlags(field string, flags []string) error {
	if len(flags) > 64 {
		return fmt.Errorf("%s 最多 64 个标记", field)
	}
	seen := make(map[string]bool, len(flags))
	for _, key := range flags {
		if !progressionKey.MatchString(key) {
			return fmt.Errorf("%s 标记 %q 无效，请使用 1 至 64 个汉字、英文字母、数字、点、下划线或短横线", field, key)
		}
		if seen[key] {
			return fmt.Errorf("%s 标记 %q 重复", field, key)
		}
		seen[key] = true
	}
	return nil
}

func (e ProgressionEffect) validate(hasRequirement bool) error {
	if !hasRequirement && len(e.SetFlags) == 0 && strings.TrimSpace(e.KPNote) == "" {
		return fmt.Errorf("规则不能为空")
	}
	if utf8.RuneCountInString(e.KPNote) > 1000 {
		return fmt.Errorf("kp_note 不得超过 1000 字")
	}
	return validateFlags("set_flags", e.SetFlags)
}

func (r ClueRevealRule) Validate() error {
	if !progressionKey.MatchString(r.ID) {
		return fmt.Errorf("id %q 无效，请使用 1 至 64 个汉字、英文字母、数字、点、下划线或短横线", r.ID)
	}
	return r.validate(false)
}

func (r SceneEnterRule) Validate() error {
	if err := validateFlags("requires_all", r.RequiresAll); err != nil {
		return err
	}
	return r.validate(len(r.RequiresAll) > 0)
}

func (c ScenarioContent) HasProgression() bool {
	return slices.ContainsFunc(c.Clues, func(clue ClueData) bool { return clue.OnReveal != nil }) ||
		slices.ContainsFunc(c.Scenes, func(scene SceneData) bool { return scene.OnEnter != nil })
}

func (c *ScenarioContent) ClearProgression() {
	// NOTE: 公开响应和 Writer 快照可能共享原模组的切片。
	c.Clues = slices.Clone(c.Clues)
	c.Scenes = slices.Clone(c.Scenes)
	for i := range c.Clues {
		c.Clues[i].OnReveal = nil
	}
	for i := range c.Scenes {
		c.Scenes[i].OnEnter = nil
	}
}

func ValidateSceneIDs(scenes []SceneData) error {
	ids := make(map[string]bool, len(scenes))
	for i, scene := range scenes {
		if scene.ID == "" || scene.ID != strings.TrimSpace(scene.ID) || utf8.RuneCountInString(scene.ID) > 200 || ids[scene.ID] {
			return fmt.Errorf("scenes[%d].id %q 无效或重复", i, scene.ID)
		}
		ids[scene.ID] = true
	}
	return nil
}

func (c ScenarioContent) ValidateProgression() error {
	if !c.HasProgression() {
		return nil
	}
	clueIDs := make(map[string]bool)
	sources := make(map[string]bool)
	var reachable []string
	for i, clue := range c.Clues {
		r := clue.OnReveal
		if r == nil {
			continue
		}
		if err := r.Validate(); err != nil {
			return fmt.Errorf("clues[%d].on_reveal: %w", i, err)
		}
		if clueIDs[r.ID] {
			return fmt.Errorf("clues[%d].on_reveal.id %q 重复", i, r.ID)
		}
		clueIDs[r.ID] = true
		for _, flag := range r.SetFlags {
			sources[flag] = true
		}
		reachable = append(reachable, r.SetFlags...)
	}
	if err := ValidateSceneIDs(c.Scenes); err != nil {
		return err
	}
	waiting := make(map[string][]int)
	missing := make([]int, len(c.Scenes))
	for i, scene := range c.Scenes {
		r := scene.OnEnter
		if r == nil {
			continue
		}
		if err := r.Validate(); err != nil {
			return fmt.Errorf("scenes[%d].on_enter: %w", i, err)
		}
		for _, flag := range r.SetFlags {
			sources[flag] = true
		}
		missing[i] = len(r.RequiresAll)
		for _, flag := range r.RequiresAll {
			waiting[flag] = append(waiting[flag], i)
		}
		if missing[i] == 0 {
			reachable = append(reachable, r.SetFlags...)
		}
	}
	for i, scene := range c.Scenes {
		if scene.OnEnter == nil {
			continue
		}
		for _, flag := range scene.OnEnter.RequiresAll {
			if !sources[flag] {
				return fmt.Errorf("scenes[%d].on_enter.requires_all 标记 %q 没有来源", i, flag)
			}
		}
	}
	// NOTE: 只从线索和无前置场景出发。同一标记有多个来源也只解除一次依赖。
	for len(reachable) > 0 {
		flag := reachable[0]
		reachable = reachable[1:]
		for _, i := range waiting[flag] {
			missing[i]--
			if missing[i] == 0 {
				reachable = append(reachable, c.Scenes[i].OnEnter.SetFlags...)
			}
		}
		delete(waiting, flag)
	}
	for i, count := range missing {
		if count > 0 {
			return fmt.Errorf("scenes[%d].on_enter.requires_all 存在无入口的循环依赖", i)
		}
	}
	return nil
}

// NOTE: 进度按队伍共享。Visited 的值为空表示正常进入，否则是 KP 确认的变通理由。
type SessionProgression struct {
	Revealed map[string]bool   `json:"revealed"`
	Visited  map[string]string `json:"visited"`
	Flags    map[string]bool   `json:"flags"`
}

func (p *SessionProgression) withEffect(effect ProgressionEffect) *SessionProgression {
	next := &SessionProgression{Revealed: map[string]bool{}, Visited: map[string]string{}, Flags: map[string]bool{}}
	if p != nil {
		maps.Copy(next.Revealed, p.Revealed)
		maps.Copy(next.Visited, p.Visited)
		maps.Copy(next.Flags, p.Flags)
	}
	for _, flag := range effect.SetFlags {
		next.Flags[flag] = true
	}
	return next
}

func (c ScenarioContent) ApplyClueReveal(p *SessionProgression, id string) (*SessionProgression, *ProgressionEffect, error) {
	if id == "" {
		return p, nil, nil
	}
	for _, clue := range c.Clues {
		r := clue.OnReveal
		if r == nil || r.ID != id {
			continue
		}
		if p != nil && p.Revealed[id] {
			return p, nil, nil
		}
		next := p.withEffect(r.ProgressionEffect)
		next.Revealed[id] = true
		return next, &r.ProgressionEffect, nil
	}
	return p, nil, fmt.Errorf("未知的 clue_id %q，请用 query_clues 核对", id)
}

func (c ScenarioContent) resolveScene(id, location string) (*SceneData, error) {
	var selected, matched *SceneData
	ambiguous := false
	for i := range c.Scenes {
		s := &c.Scenes[i]
		if id != "" && id == s.ID {
			selected = s
		}
		if location == s.ID || location == strings.TrimSpace(s.Name) {
			ambiguous = matched != nil
			matched = s
		}
	}
	if id != "" {
		if selected == nil {
			return nil, fmt.Errorf("未知的 scene_id %q", id)
		}
		// NOTE: 公开地标可以与含秘密的场景原名不同，但不能指向另一个已知场景。
		if matched != nil && location != selected.ID && location != strings.TrimSpace(selected.Name) {
			return nil, fmt.Errorf("scene_id %q 与 new_location 指向不同场景，请核对场景 ID 和公开地标", id)
		}
		return selected, nil
	}
	if ambiguous {
		return nil, fmt.Errorf("地点 %q 匹配多个场景，请指定 scene_id", location)
	}
	return matched, nil
}

func (c ScenarioContent) EnterScene(p *SessionProgression, id, location, reason string) (*SessionProgression, *ProgressionEffect, error) {
	if id == "" && !c.HasProgression() {
		return p, nil, nil
	}
	s, err := c.resolveScene(id, location)
	if err != nil || s == nil || s.OnEnter == nil {
		return p, nil, err
	}
	if p != nil {
		if _, visited := p.Visited[s.ID]; visited {
			return p, nil, nil
		}
	}
	var missing []string
	for _, flag := range s.OnEnter.RequiresAll {
		if p == nil || !p.Flags[flag] {
			missing = append(missing, flag)
		}
	}
	reason = strings.TrimSpace(reason)
	if len(missing) == 0 {
		reason = ""
	} else if reason == "" {
		return p, nil, fmt.Errorf("不能进入 %s，缺少标记：%s。仅在变通已成功时填写 override_reason", s.Name, strings.Join(missing, "、"))
	} else if utf8.RuneCountInString(reason) > 1000 {
		return p, nil, fmt.Errorf("override_reason 不得超过 1000 字")
	}
	next := p.withEffect(s.OnEnter.ProgressionEffect)
	next.Visited[s.ID] = reason
	return next, &s.OnEnter.ProgressionEffect, nil
}
