package models

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"gorm.io/gorm"
)

// ScenarioPayload is the JSON value stored in Scenario.Data.
type ScenarioPayload struct {
	Description       string          `json:"description"`
	Author            string          `json:"author"`
	MinPlayers        int             `json:"min_players"`
	MaxPlayers        int             `json:"max_players"`
	Difficulty        string          `json:"difficulty"`
	Content           ScenarioContent `json:"content"`
	RecommendedSkills []string        `json:"recommended_skills,omitempty"`
}

func normalizeScenarioDefaults(p *ScenarioPayload) {
	if p.MinPlayers <= 0 {
		p.MinPlayers = 1
	}
	if p.MaxPlayers <= 0 {
		p.MaxPlayers = 4
	}
	if strings.TrimSpace(p.Difficulty) == "" {
		p.Difficulty = "normal"
	}
	// 简介与背景设定已合并为 content.setting；顶层 description 仅在为空时
	// 回填为 setting，作为 API/前端的兼容投影，旧数据中已有的 description 原样保留。
	if strings.TrimSpace(p.Description) == "" {
		p.Description = p.Content.Setting
	}
	sortCluesByNature(p.Content.Clues)
}

// sortCluesByNature 按性质稳定排序线索：真实→隐藏→误导→其他，保证展示顺序一致。
func sortCluesByNature(clues []ClueData) {
	sort.SliceStable(clues, func(i, j int) bool {
		return clueNatureOrder(clues[i].Nature) < clueNatureOrder(clues[j].Nature)
	})
}

func clueNatureOrder(nature string) int {
	switch nature {
	case "真实":
		return 0
	case "隐藏":
		return 1
	case "误导":
		return 2
	default:
		return 3
	}
}

func hasScenarioContent(c ScenarioContent) bool {
	if strings.TrimSpace(c.Setting) != "" ||
		strings.TrimSpace(c.Intro) != "" ||
		len(c.Endings) > 0 {
		return true
	}
	return len(c.Scenes) > 0 || len(c.NPCs) > 0 || len(c.Clues) > 0 || c.GameStartTime != ""
}

// UnmarshalJSON 兼容旧模组 JSON：
//  1. clues 旧格式为 []string（形如"[真实]xxx"），转成 []ClueData；
//  2. 旧的 win_condition/lose_condition/partial_wins 自动迁移为 Endings；
//  3. 旧的 game_start_slot(0-47，每槽30分钟)用 setting 里的年月日拼成 game_start_time。
//
// 新格式（clues 为对象数组、endings 为数组）直接解析；旧字段不再序列化输出。
func (c *ScenarioContent) UnmarshalJSON(data []byte) error {
	type alias ScenarioContent // 避免递归调用本方法
	aux := &struct {
		*alias
		Clues         json.RawMessage `json:"clues"`
		WinCondition  string          `json:"win_condition"`
		LoseCondition string          `json:"lose_condition"`
		PartialWins   []string        `json:"partial_wins"`
		GameStartSlot *int            `json:"game_start_slot"`
	}{alias: (*alias)(c)}
	if err := json.Unmarshal(data, aux); err != nil {
		return err
	}
	if len(aux.Clues) > 0 {
		clues, err := decodeCluesCompat(aux.Clues)
		if err != nil {
			return fmt.Errorf("clues: %w", err)
		}
		c.Clues = clues
	}
	// 旧结局字段迁移：仅在新 endings 缺省时回填，避免覆盖新数据
	if len(c.Endings) == 0 {
		c.Endings = legacyEndings(aux.WinCondition, aux.LoseCondition, aux.PartialWins)
	}
	// 旧开局槽位迁移：仅在新字段缺省时回填；setting 里没有日期就保持为空，不编造日期。
	if c.GameStartTime == "" && aux.GameStartSlot != nil {
		c.GameStartTime = LegacyGameStartTime(c.Setting, *aux.GameStartSlot)
	}
	return nil
}

// decodeCluesCompat 先按新结构 []ClueData 解析，失败再退回旧 []string 逐条转换。
func decodeCluesCompat(raw json.RawMessage) ([]ClueData, error) {
	var structured []ClueData
	decodeErr := json.Unmarshal(raw, &structured)
	if decodeErr == nil {
		return structured, nil
	}
	var legacy []string
	if err := json.Unmarshal(raw, &legacy); err != nil {
		return nil, decodeErr
	}
	out := make([]ClueData, 0, len(legacy))
	for _, s := range legacy {
		out = append(out, legacyClue(s))
	}
	return out, nil
}

// legacyClue 把旧的"[性质]内容"字符串拆为 ClueData；无前缀时性质默认"真实"。
func legacyClue(s string) ClueData {
	trimmed := strings.TrimSpace(s)
	for _, nature := range []string{"真实", "隐藏", "误导"} {
		prefix := "[" + nature + "]"
		if strings.HasPrefix(trimmed, prefix) {
			return ClueData{Summary: strings.TrimSpace(strings.TrimPrefix(trimmed, prefix)), Nature: nature}
		}
	}
	return ClueData{Summary: trimmed, Nature: "真实"}
}

// legacyEndings 把旧的 win/lose/partial 三字段组装为命名结局列表。
func legacyEndings(win, lose string, partials []string) []EndingData {
	var endings []EndingData
	if strings.TrimSpace(win) != "" {
		endings = append(endings, EndingData{Name: "胜利", Trigger: win})
	}
	if strings.TrimSpace(lose) != "" {
		endings = append(endings, EndingData{Name: "失败", Trigger: lose, IsFailure: true})
	}
	for i, p := range partials {
		if strings.TrimSpace(p) == "" {
			continue
		}
		endings = append(endings, EndingData{Name: fmt.Sprintf("部分胜利%d", i+1), Trigger: p})
	}
	return endings
}

// DecodeData populates compatibility fields from stored JSON payload.
func (s *Scenario) DecodeData() error {
	var payload ScenarioPayload
	raw := strings.TrimSpace(string(s.Data.Data))
	if raw != "" {
		stored := struct {
			*ScenarioPayload
			LegacyTags json.RawMessage `json:"tags"`
		}{ScenarioPayload: &payload}
		if err := json.Unmarshal(s.Data.Data, &stored); err != nil {
			return err
		}
		if len(stored.LegacyTags) != 0 {
			// NOTE: API 也返回原始 data，读取旧模组时只移除废弃字段，其余内容保持原样。
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(s.Data.Data, &fields); err != nil {
				return err
			}
			for key := range fields {
				if strings.EqualFold(key, "tags") {
					delete(fields, key)
				}
			}
			clean, err := json.Marshal(fields)
			if err != nil {
				return err
			}
			s.Data.Data = clean
		}
		// NOTE: 只有顶层是旧正文时才回退，不能把包装内的解码错误当成空模组。
		if !hasScenarioContent(payload.Content) {
			var legacyContent ScenarioContent
			if err := json.Unmarshal(s.Data.Data, &legacyContent); err != nil {
				return err
			}
			if hasScenarioContent(legacyContent) {
				payload.Content = legacyContent
			}
		}
	}

	normalizeScenarioDefaults(&payload)
	s.Description = payload.Description
	s.Author = payload.Author
	s.MinPlayers = payload.MinPlayers
	s.MaxPlayers = payload.MaxPlayers
	s.Difficulty = payload.Difficulty
	s.Content = JSONField[ScenarioContent]{Data: payload.Content}
	if s.SourceBacked {
		s.RecommendedSkills = payload.RecommendedSkills
		return s.EncodeData()
	}
	return nil
}

// EncodeData builds Data from compatibility fields.
func (s *Scenario) EncodeData() error {
	payload := ScenarioPayload{
		Description: s.Description,
		Author:      s.Author,
		MinPlayers:  s.MinPlayers,
		MaxPlayers:  s.MaxPlayers,
		Difficulty:  s.Difficulty,
		Content:     s.Content.Data,
	}
	if s.SourceBacked {
		// NOTE: 来源版只公开开团信息，不能把原文、奖励或主持规则带入任一种序列化视图。
		payload.Content = ScenarioContent{Setting: payload.Content.Setting, GameStartTime: payload.Content.GameStartTime}
		payload.RecommendedSkills = s.RecommendedSkills
		s.Content.Data = payload.Content
	}
	normalizeScenarioDefaults(&payload)
	buf, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	s.Data = JSONField[json.RawMessage]{Data: json.RawMessage(buf)}
	// Keep normalized values visible to API response.
	s.MinPlayers = payload.MinPlayers
	s.MaxPlayers = payload.MaxPlayers
	s.Difficulty = payload.Difficulty
	return nil
}

func (s *Scenario) BeforeSave(tx *gorm.DB) error {
	if len(s.Data.Data) != 0 {
		return s.DecodeData()
	}
	if strings.TrimSpace(s.Name) == "" {
		return nil
	}
	return s.EncodeData()
}

func (s *Scenario) BeforeCreate(tx *gorm.DB) error {
	return s.Content.Data.ValidateProgression()
}

func (s *Scenario) AfterFind(tx *gorm.DB) error {
	return s.DecodeData()
}

// NOTE: 主持和另存都只取最新记录的原文，原文为空时不回退到旧稿。
func LoadScenarioStory(db *gorm.DB, scenarioID uint) (string, error) {
	var record ScenarioGenerationLog
	err := db.Select("story_document").Where("scenario_id = ?", scenarioID).
		Order("id DESC").Limit(1).Find(&record).Error
	return record.StoryDocument, err
}
