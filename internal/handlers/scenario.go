package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/llmcoc/server/internal/logging"
	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/agent"
	"github.com/llmcoc/server/internal/services/rulebook"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var scenarioLog = logging.For("scenario")

type ScenarioListResponse = PaginatedResponse[models.Scenario]

const maxRecommendedSkills = 6

// scenarioSkillAliases 把模组线索 skill_check 中常见的简写映射到规范 COC7 技能名，
// 仅用于开团前无剧透推荐技能标签，不暴露任何线索原文。
var scenarioSkillAliases = []struct {
	alias     string
	canonical string
}{
	{"图书馆", "图书馆使用"},
	{"汽车驾驶", "驾驶(汽车)"},
	{"领航", "领航(陆地)"},
	{"地质学", "科学(地质学)"},
	{"计算机", "计算机使用"},
	{"重型机械", "操作重型机械"},
	{"开锁", "锁匠"},
	{"交涉", "说服"},
	{"格斗", "斗殴"},
	{"枪械", "手枪"},
	{"射击", "手枪"},
	{"医疗", "医学"},
}

// extractRecommendedSkills 仅从线索的 skill_check 字段提取规范 COC7 技能名并按频次排序（最多 6 个），
// 不读取线索正文或来源，保证开团前绝对零剧透。
func extractRecommendedSkills(clues []models.ClueData) []string {
	if len(clues) == 0 {
		return nil
	}
	counts := make(map[string]int)
	for _, clue := range clues {
		text := strings.TrimSpace(clue.SkillCheck)
		if text == "" {
			continue
		}
		seen := make(map[string]struct{})
		for _, skill := range rulebook.AllSkills {
			if strings.Contains(text, skill) {
				seen[skill] = struct{}{}
			}
		}
		for _, pair := range scenarioSkillAliases {
			if strings.Contains(text, pair.alias) {
				seen[pair.canonical] = struct{}{}
			}
		}
		if strings.Contains(text, "驾驶") {
			if _, isBoat := seen["驾驶(船)"]; !isBoat {
				seen["驾驶(汽车)"] = struct{}{}
			}
		}
		for skill := range seen {
			counts[skill]++
		}
	}
	if len(counts) == 0 {
		return nil
	}
	skills := make([]string, 0, len(counts))
	for skill := range counts {
		skills = append(skills, skill)
	}
	sort.Slice(skills, func(i, j int) bool {
		if counts[skills[i]] != counts[skills[j]] {
			return counts[skills[i]] > counts[skills[j]]
		}
		return skills[i] < skills[j]
	})
	if len(skills) > maxRecommendedSkills {
		skills = skills[:maxRecommendedSkills]
	}
	return skills
}

func populateScenarioPreview(s *models.Scenario) {
	if s == nil {
		return
	}
	s.RecommendedSkills = extractRecommendedSkills(s.Content.Data.Clues)
}

// NOTE: 房间预加载的模组可能共享切片，裁剪只改响应副本。
func sanitizeScenarioPrivateFields(s *models.Scenario, isAdmin bool) {
	if s == nil || isAdmin {
		return
	}
	sc := &s.Content.Data
	sc.Handouts = slices.Clone(sc.Handouts)
	for i := range sc.Handouts {
		sc.Handouts[i].Secret = ""
	}
	if sc.HasProgression() {
		sc.ClearProgression()
	}
	s.Data.Data = publicScenarioData(s.Data.Data)
}

// NOTE: 原始 data 可能是扁平旧格式，也可能保留了解码后看不到的大小写变体。
func publicScenarioData(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var root map[string]any
	if err := dec.Decode(&root); err != nil {
		return json.RawMessage("{}")
	}
	stripScenarioPrivateKeys(root)
	buf, err := json.Marshal(root)
	if err != nil {
		return json.RawMessage("{}")
	}
	return json.RawMessage(buf)
}

func stripScenarioPrivateKeys(value any) {
	switch v := value.(type) {
	case map[string]any:
		for key, child := range v {
			if strings.EqualFold(key, "secret") || strings.EqualFold(key, "on_reveal") || strings.EqualFold(key, "on_enter") {
				delete(v, key)
				continue
			}
			stripScenarioPrivateKeys(child)
		}
	case []any:
		for _, child := range v {
			stripScenarioPrivateKeys(child)
		}
	}
}

func ListScenarios(c *gin.Context) {
	page, pageSize, ok := parseAdminPagination(c)
	if !ok {
		return
	}

	admin := isAdminUser(c, c.GetUint("user_id"))
	countQuery := models.DB.Model(&models.Scenario{}).Where("is_active = ?", true)
	listQuery := models.DB.Where("is_active = ?", true)
	if !admin {
		countQuery = countQuery.Where("admin_only = ?", false)
		listQuery = listQuery.Where("admin_only = ?", false)
	}

	var total int64
	if err := countQuery.Count(&total).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询剧本总数失败"})
		return
	}

	scenarios := make([]models.Scenario, 0)
	if err := listQuery.
		Order("created_at DESC, id DESC").
		Limit(pageSize).
		Offset((page - 1) * pageSize).
		Find(&scenarios).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询剧本列表失败"})
		return
	}
	for i := range scenarios {
		populateScenarioPreview(&scenarios[i])
		sanitizeScenarioPrivateFields(&scenarios[i], admin)
	}

	c.JSON(http.StatusOK, newPaginatedResponse(scenarios, page, pageSize, total))
}

func GetScenario(c *gin.Context) {
	id, _ := strconv.ParseUint(c.Param("id"), 10, 64)
	var scenario models.Scenario
	if err := models.DB.First(&scenario, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "剧本不存在"})
		return
	}
	populateScenarioPreview(&scenario)
	sanitizeScenarioPrivateFields(&scenario, isAdminUser(c, c.GetUint("user_id")))
	c.JSON(http.StatusOK, scenario)
}

// GetScenarioModule returns the raw module JSON payload for viewing/debugging.
func GetScenarioModule(c *gin.Context) {
	id, _ := strconv.ParseUint(c.Param("id"), 10, 64)
	var scenario models.Scenario
	if err := models.DB.First(&scenario, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "剧本不存在"})
		return
	}

	sanitizeScenarioPrivateFields(&scenario, isAdminUser(c, c.GetUint("user_id")))

	var module any
	if len(scenario.Data.Data) > 0 {
		if err := json.Unmarshal(scenario.Data.Data, &module); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "模组数据解析失败"})
			return
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"id":   scenario.ID,
		"name": scenario.Name,
		"data": module,
	})
}

// DeleteScenario soft-deletes a scenario by setting is_active = false.
func DeleteScenario(c *gin.Context) {
	id, _ := strconv.ParseUint(c.Param("id"), 10, 64)
	var scenario models.Scenario
	if err := models.DB.First(&scenario, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "剧本不存在"})
		return
	}
	if err := models.DB.Model(&scenario).Update("is_active", false).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "删除失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "已删除"})
}

// ClearScenarios soft-deletes all currently active scenarios by setting is_active = false.
// NOTE: 仅管理员可用的内置调试模组不在清空范围内，否则清空后调试房间要等重启才能恢复。
func ClearScenarios(c *gin.Context) {
	result := models.DB.Model(&models.Scenario{}).Where("is_active = ? AND admin_only = ?", true, false).Update("is_active", false)
	if result.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "清空失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "已清空", "count": result.RowsAffected})
}

type CreateScenarioReq struct {
	Name        string                  `json:"name"`
	Description string                  `json:"description"`
	Author      string                  `json:"author"`
	Tags        string                  `json:"tags"`
	MinPlayers  int                     `json:"min_players"`
	MaxPlayers  int                     `json:"max_players"`
	Difficulty  string                  `json:"difficulty"`
	Content     *models.ScenarioContent `json:"content"`
}

type GenerateScenarioReq struct {
	Name         string `json:"name"`
	Theme        string `json:"theme"`
	Era          string `json:"era"`
	Brief        string `json:"brief"`
	TargetLength string `json:"target_length"`
	Difficulty   string `json:"difficulty"`
	MinPlayers   int    `json:"min_players"`
	MaxPlayers   int    `json:"max_players"`
	// Count 为批量生成数量，留空或 <=1 视为单个生成，上限 maxScenarioGenCount。
	Count int `json:"count"`
}

// maxScenarioGenCount 是单次批量生成的数量上限；生成受全局串行锁限制，数量过大会导致单次请求长时间占用生成槽位。
const maxScenarioGenCount = 10

// CompileStoryReq 是管理员上传故事直接编译为模组的请求：管理员只提供故事全文（及可选名称），
// 跳过 Story Architect 生成阶段，神话锚点与奖励概念由 anchor_extract 阶段从文档内容自动识别，
// 模型只做 ETL（编译为结构化数据）。
type CompileStoryReq struct {
	StoryDocument string `json:"story_document" binding:"required"`
	Name          string `json:"name"`
}

// scenarioBatchResult 记录批量生成中单个子任务的结果，用于 batch_done 汇总事件。
type scenarioBatchResult struct {
	Index      int    `json:"index"`
	ScenarioID uint   `json:"scenario_id,omitempty"`
	Name       string `json:"name,omitempty"`
	Error      string `json:"error,omitempty"`
}

func decodeScenarioJSON(r io.Reader, dst any, strict bool) error {
	dec := json.NewDecoder(r)
	if strict {
		dec.DisallowUnknownFields()
	}
	if err := dec.Decode(dst); err != nil {
		var syntax *json.SyntaxError
		if errors.As(err, &syntax) {
			return fmt.Errorf("JSON 第 %d 字节格式无效: %w", syntax.Offset, err)
		}
		return fmt.Errorf("JSON 格式无效: %w", err)
	}
	if err := dec.Decode(new(json.RawMessage)); err != io.EOF {
		return errors.New("JSON 只能包含一个模组对象")
	}
	return nil
}

func validateScenarioName(name string) error {
	if name == "" || utf8.RuneCountInString(name) > 200 {
		return errors.New("name 须为 1 至 200 字的模组名")
	}
	return nil
}

func readScenarioInput(r io.Reader) (*models.Scenario, error) {
	var req CreateScenarioReq
	if err := decodeScenarioJSON(r, &req, false); err != nil {
		return nil, err
	}
	req.Name = strings.TrimSpace(req.Name)
	if err := validateScenarioName(req.Name); err != nil {
		return nil, err
	}
	if req.Content == nil {
		return nil, errors.New("content 必须是模组正文对象")
	}
	if req.MinPlayers <= 0 {
		req.MinPlayers = 1
	}
	if req.MaxPlayers <= 0 || req.MaxPlayers > 4 {
		req.MaxPlayers = 4
	}
	if req.Difficulty == "" {
		req.Difficulty = "normal"
	}

	return &models.Scenario{
		Name:        req.Name,
		Description: req.Description,
		Author:      req.Author,
		Tags:        req.Tags,
		MinPlayers:  req.MinPlayers,
		MaxPlayers:  req.MaxPlayers,
		Difficulty:  req.Difficulty,
		IsActive:    true,
		Content:     models.JSONField[models.ScenarioContent]{Data: *req.Content},
	}, nil
}

var (
	errInvalidScenario      = errors.New("模组配置无效")
	errScenarioNameConflict = errors.New("已存在同名模组")
)

// NOTE: 手工创建、上传和修订都按原始输入顺序校验，编码时线索才会重排。
func insertManualScenario(tx *gorm.DB, scenario *models.Scenario) error {
	if err := scenario.Content.Data.ValidateProgression(); err != nil {
		return fmt.Errorf("%w: %w", errInvalidScenario, err)
	}
	result := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "name"}},
		DoNothing: true,
	}).Create(scenario)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return errScenarioNameConflict
	}
	return nil
}

func respondScenarioWriteError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, errInvalidScenario):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
	case errors.Is(err, errScenarioNameConflict):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
	case errors.Is(err, gorm.ErrRecordNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "模组不存在"})
	default:
		scenarioLog.Error("save scenario failed", "err", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "保存模组失败"})
	}
}

func CreateScenario(c *gin.Context) {
	scenario, err := readScenarioInput(c.Request.Body)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := insertManualScenario(models.DB, scenario); err != nil {
		respondScenarioWriteError(c, err)
		return
	}
	c.JSON(http.StatusCreated, scenario)
}

func RandomSalt() string {
	const letters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	b := make([]byte, 16)
	for i := range b {
		b[i] = letters[rand.IntN(len(letters))]
	}
	return string(b)
}

// NOTE: scenarioGenEvent 是流水线推送给前端的事件，由 WebSocket 负责编码。
type scenarioGenEvent struct {
	name string
	data any
}

// NOTE: scenarioEmit 接收流水线事件；客户端已断开时实现也必须返回，否则后台任务会被卡住。
type scenarioEmit func(name string, data any)

// NOTE: runScenarioGeneration 同步跑完整批 AI 模组生成并落库，与传输方式无关，调用方负责放进后台协程。
func runScenarioGeneration(req GenerateScenarioReq, count int, emit scenarioEmit) {
	progress := func(stage, status, detail string) {
		emit("progress", gin.H{"stage": stage, "status": status, "detail": detail})
	}

	results := make([]scenarioBatchResult, 0, count)
	for i := 0; i < count; i++ {
		index := i + 1
		emit("batch_progress", gin.H{"current": index, "total": count})
		progress("queued", "start", "请求已受理，等待生成槽位（全局同时仅运行一路生成任务）")

		name := req.Name
		if name != "" && index > 1 {
			name = fmt.Sprintf("%s-%d", name, index)
		}

		gen, err := agent.RunScripterScenarioTeamWithProgress(context.Background(), agent.ScenarioCreationRequest{
			Name:         name,
			Theme:        req.Theme,
			Era:          req.Era,
			Brief:        req.Brief,
			TargetLength: req.TargetLength,
			Difficulty:   req.Difficulty,
			MinPlayers:   req.MinPlayers,
			MaxPlayers:   req.MaxPlayers,
			Salt:         RandomSalt(),
		}, progress)
		if err != nil {
			scenarioLog.Error("scenario generation failed", "index", index, "count", count, "err", err)
			msg := "模组生成失败: " + err.Error()
			emit("error", gin.H{"index": index, "message": msg})
			results = append(results, scenarioBatchResult{Index: index, Error: msg})
			continue
		}

		if gen.Draft.Name == "" {
			gen.Draft.Name = "AI模组-" + time.Now().Format("20060102150405")
			if index > 1 {
				gen.Draft.Name = fmt.Sprintf("%s-%d", gen.Draft.Name, index)
			}
		}

		scenario := models.Scenario{
			Name:        gen.Draft.Name,
			Description: gen.Draft.Description,
			Author:      gen.Draft.Author,
			Tags:        gen.Draft.Tags,
			MinPlayers:  gen.Draft.MinPlayers,
			MaxPlayers:  gen.Draft.MaxPlayers,
			Difficulty:  gen.Draft.Difficulty,
			Content:     models.JSONField[models.ScenarioContent]{Data: gen.Draft.Content},
			IsActive:    true,
		}

		if scenario.MinPlayers == 0 {
			scenario.MinPlayers = 1
		}
		if scenario.MaxPlayers == 0 {
			scenario.MaxPlayers = 4
		}
		if scenario.Difficulty == "" {
			scenario.Difficulty = "normal"
		}

		if err := models.DB.Create(&scenario).Error; err != nil {
			scenarioLog.Error("save generated scenario failed", "err", err)
			msg := "模组入库失败，请联系管理员查看服务端日志"
			emit("error", gin.H{"index": index, "message": msg})
			results = append(results, scenarioBatchResult{Index: index, Error: msg})
			continue
		}

		generationLog := models.ScenarioGenerationLog{
			ScenarioID:    scenario.ID,
			ScenarioName:  scenario.Name,
			LogText:       strings.TrimSpace(gen.GenerationLog),
			StoryDocument: strings.TrimSpace(gen.StoryDocument),
		}
		if generationLog.LogText == "" {
			generationLog.LogText = "本次 AI 生成未捕获到 LLM 对话记录。"
		}
		if err := models.DB.Create(&generationLog).Error; err != nil {
			scenarioLog.Error("save scenario generation log failed", "scenario_id", scenario.ID, "err", err)
		}

		emit("done", gin.H{"index": index, "scenario_id": scenario.ID, "name": scenario.Name})
		results = append(results, scenarioBatchResult{Index: index, ScenarioID: scenario.ID, Name: scenario.Name})
	}

	succeeded := 0
	for _, r := range results {
		if r.Error == "" {
			succeeded++
		}
	}
	emit("batch_done", gin.H{
		"total":     count,
		"succeeded": succeeded,
		"failed":    count - succeeded,
		"results":   results,
	})
}

// NOTE: compileStoryPipeline 是故事编译流水线的入口，测试里替换成假实现，避免真实调用 LLM。
var compileStoryPipeline = agent.RunCompileStoryWithProgress

// NOTE: compileStoryToScenario 同步跑完故事编译并入库（跳过 Story Architect，模型只做 ETL），与传输方式无关，调用方负责放进后台协程。
// NOTE: prepare 在入库前调用，可改写即将入库的模组；after 在入库成功之后调用，两者都可为 nil。返回的错误文案可以直接给管理员看。
func compileStoryToScenario(ctx context.Context, req agent.CompileStoryRequest, prepare func(*models.Scenario), after func(*models.Scenario), progress agent.ScripterProgressFunc) (*models.Scenario, error) {
	gen, err := compileStoryPipeline(ctx, req, progress)
	if err != nil {
		scenarioLog.Error("compile story upload failed", "err", err)
		return nil, fmt.Errorf("模组编译失败: %w", err)
	}

	if gen.Draft.Name == "" {
		gen.Draft.Name = "上传故事-" + time.Now().Format("20060102150405")
	}

	scenario := models.Scenario{
		Name:        gen.Draft.Name,
		Description: gen.Draft.Description,
		Author:      gen.Draft.Author,
		Tags:        gen.Draft.Tags,
		MinPlayers:  gen.Draft.MinPlayers,
		MaxPlayers:  gen.Draft.MaxPlayers,
		Difficulty:  gen.Draft.Difficulty,
		Content:     models.JSONField[models.ScenarioContent]{Data: gen.Draft.Content},
		IsActive:    true,
	}
	if scenario.MinPlayers == 0 {
		scenario.MinPlayers = 1
	}
	if scenario.MaxPlayers == 0 {
		scenario.MaxPlayers = 4
	}
	if scenario.Difficulty == "" {
		scenario.Difficulty = "normal"
	}
	if prepare != nil {
		prepare(&scenario)
	}

	if err := models.DB.Create(&scenario).Error; err != nil {
		scenarioLog.Error("save compiled scenario failed", "err", err)
		return nil, errors.New("模组入库失败，请联系管理员查看服务端日志")
	}

	generationLog := models.ScenarioGenerationLog{
		ScenarioID:    scenario.ID,
		ScenarioName:  scenario.Name,
		LogText:       strings.TrimSpace(gen.GenerationLog),
		StoryDocument: strings.TrimSpace(gen.StoryDocument),
	}
	if generationLog.LogText == "" {
		generationLog.LogText = "本次编译未捕获到 LLM 对话记录。"
	}
	if err := models.DB.Create(&generationLog).Error; err != nil {
		scenarioLog.Error("save scenario generation log failed", "scenario_id", scenario.ID, "err", err)
	}
	if after != nil {
		after(&scenario)
	}
	return &scenario, nil
}

// NOTE: runCompileStory 是上传故事编译的 WebSocket 用的事件包装：进度、失败和完成都转成事件推出去。
func runCompileStory(req agent.CompileStoryRequest, prepare func(*models.Scenario), after func(*models.Scenario), emit scenarioEmit) {
	progress := func(stage, status, detail string) {
		emit("progress", gin.H{"stage": stage, "status": status, "detail": detail})
	}
	scenario, err := compileStoryToScenario(context.Background(), req, prepare, after, progress)
	if err != nil {
		emit("error", gin.H{"index": 1, "message": err.Error()})
		return
	}
	emit("done", gin.H{"index": 1, "scenario_id": scenario.ID, "name": scenario.Name})
}

// UploadScenario imports a scenario JSON file into DB.
// form-data: file=<scenario.json>
func UploadScenario(c *gin.Context) {
	fh, err := c.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请上传 JSON 文件(字段名 file)"})
		return
	}

	f, err := fh.Open()
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "打开上传文件失败"})
		return
	}
	defer f.Close()

	scenario, err := readScenarioInput(f)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if scenario.MaxPlayers < scenario.MinPlayers {
		c.JSON(http.StatusBadRequest, gin.H{"error": "max_players 不能小于 min_players"})
		return
	}

	if err := insertManualScenario(models.DB, scenario); err != nil {
		respondScenarioWriteError(c, err)
		return
	}

	c.JSON(http.StatusCreated, gin.H{"message": "导入成功", "scenario": scenario})
}

// DownloadScenarioTemplate returns a JSON template for module creation/import.
func DownloadScenarioTemplate(c *gin.Context) {
	tmpl := CreateScenarioReq{
		Name:        "新模组名称",
		Description: "模组简介",
		Author:      "your-name",
		Tags:        "调查,神话,单晚",
		MinPlayers:  1,
		MaxPlayers:  4,
		Difficulty:  "normal",
		Content: &models.ScenarioContent{
			Setting:       "时代与地点背景",
			Intro:         "具体年月日+时刻，调查员在具体场所遇到的开场情境，把要达成的那件事自然写进叙事句子里",
			GameStartTime: "1924-09-03T18:00",
			Scenes: []models.SceneData{{
				ID:          "arrival",
				Name:        "抵达",
				Description: "调查员抵达并获得第一条线索",
				Triggers:    []string{"start"},
			}},
			NPCs: []models.NPCData{{
				Name:        "关键NPC",
				Description: "NPC描述",
				Attitude:    "谨慎",
				Stats:       map[string]int{"STR": 50, "CON": 50},
			}},
			Clues: []models.ClueData{
				{Summary: "可公开观察到的异常", Nature: "真实", Source: "抵达现场", SkillCheck: "侦查", OnSuccess: "确认异常真实存在", OnFailure: "延迟发现，但可从NPC处补线"},
				{Summary: "支持错误推断的表象证据", Nature: "误导", Source: "初步走访"},
			},
			Endings: []models.EndingData{
				{Name: "回归寂静", Trigger: "达成关键目标并安全撤离", Description: "威胁被封堵，城市恢复平静", SANReward: "恢复1d6"},
				{Name: "灾难降临", Trigger: "关键节点被触发且无人阻止", IsFailure: true, SANReward: "损失1d10"},
			},
			KeeperAppendix: &models.KeeperAppendix{
				CoreTruth:         "KP独有的内部真相：复述核心真相与mythos_anchor为何不可替换",
				AntagonistDossier: "施动者（邪教/施法者/神话生物）细化设定，不得压缩为一句话",
			},
		},
	}

	name := fmt.Sprintf("scenario_template_%s.json", time.Now().Format("20060102_150405"))
	c.Header("Content-Type", "application/json; charset=utf-8")
	c.Header("Content-Disposition", "attachment; filename="+name)
	c.JSON(http.StatusOK, tmpl)
}

// SeedScenarios loads scenario JSON files from the scenarios directory
func SeedScenarios(dir string) {
	var existing int64
	models.DB.Model(&models.Scenario{}).Where("admin_only = ?", false).Count(&existing)
	if existing > 0 {
		return
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}

		var obj map[string]json.RawMessage
		if err := json.Unmarshal(data, &obj); err != nil || obj == nil {
			continue
		}

		var name string
		if rawName, ok := obj["name"]; ok {
			_ = json.Unmarshal(rawName, &name)
			delete(obj, "name")
		}
		name = strings.TrimSpace(name)
		if name == "" {
			name = strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
		}

		payload, err := json.Marshal(obj)
		if err != nil {
			continue
		}

		scenario := models.Scenario{
			Name:     name,
			IsActive: true,
			Data:     models.JSONField[json.RawMessage]{Data: json.RawMessage(payload)},
		}
		if err := models.DB.Create(&scenario).Error; err != nil {
			scenarioLog.Error("seed scenario failed", "file", entry.Name(), "err", err)
		}
	}
}

// debugScenarioName 是内置空白调试模组的名称，名称唯一，用它识别该模组。
const debugScenarioName = "调试房间（空白模组）"

// SeedDebugScenario 确保内置的空白调试模组存在、处于启用状态且仅管理员可用。
// 与 SeedScenarios 不同，它每次启动都执行，所以必须排在 SeedScenarios 之后，否则后者会因库里已有模组而跳过导入。
func SeedDebugScenario() {
	var found []models.Scenario
	if err := models.DB.Where("name = ?", debugScenarioName).Limit(1).Find(&found).Error; err != nil {
		scenarioLog.Error("query debug scenario failed", "err", err)
		return
	}
	if len(found) == 0 {
		scenario := models.Scenario{
			Name:        debugScenarioName,
			Description: "仅管理员可创建和加入的空白模组，用于调试，不含任何剧情、场景、NPC 和线索。",
			IsActive:    true,
			AdminOnly:   true,
		}
		if err := models.DB.Create(&scenario).Error; err != nil {
			scenarioLog.Error("create debug scenario failed", "err", err)
		}
		return
	}
	if s := found[0]; !s.IsActive || !s.AdminOnly {
		if err := models.DB.Model(&s).Updates(map[string]any{"is_active": true, "admin_only": true}).Error; err != nil {
			scenarioLog.Error("restore debug scenario failed", "err", err)
		}
	}
}

// SeedShopItems initializes default shop items with basic equipment from COC rules
func SeedShopItems() {
	defaultItems := []models.ShopItem{
		// 卡槽相关
		{
			Name:        "卡槽扩展(+1)",
			Description: "增加1个人物卡卡槽",
			ItemType:    models.ItemTypeCardSlot,
			Price:       50,
			Value:       1,
			IsActive:    true,
		},
		{
			Name:        "卡槽扩展(+3)",
			Description: "增加3个人物卡卡槽",
			ItemType:    models.ItemTypeCardSlot,
			Price:       120,
			Value:       3,
			IsActive:    true,
		},

		// 基础装备
		{
			Name:        "手电筒",
			Description: "便携式手电筒,提供照明",
			ItemType:    models.ItemTypeEquipment,
			Price:       15,
			Value:       1,
			IsActive:    true,
		},
		{
			Name:        "指南针",
			Description: "航海级指南针,帮助导航",
			ItemType:    models.ItemTypeEquipment,
			Price:       20,
			Value:       1,
			IsActive:    true,
		},
		{
			Name:        "修理工具包",
			Description: "基础修理工具,用于维修各类机械设备",
			ItemType:    models.ItemTypeEquipment,
			Price:       25,
			Value:       1,
			IsActive:    true,
		},
		{
			Name:        "医疗急救包",
			Description: "应急医疗用品,可治疗1D4生命值伤害",
			ItemType:    models.ItemTypeEquipment,
			Price:       30,
			Value:       1,
			IsActive:    true,
		},
		{
			Name:        "安全绳(30米)",
			Description: "高强度安全绳,用于攀爬和牵引",
			ItemType:    models.ItemTypeEquipment,
			Price:       20,
			Value:       1,
			IsActive:    true,
		},
		{
			Name:        "锁匠工具",
			Description: "专业开锁工具,提高撬锁技能的成功率",
			ItemType:    models.ItemTypeEquipment,
			Price:       35,
			Value:       1,
			IsActive:    true,
		},
		{
			Name:        "夜视镜",
			Description: "军用级夜视镜,在黑暗中提供视野",
			ItemType:    models.ItemTypeEquipment,
			Price:       60,
			Value:       1,
			IsActive:    true,
		},
		{
			Name:        "化学防护服",
			Description: "危险物质防护装备",
			ItemType:    models.ItemTypeEquipment,
			Price:       75,
			Value:       1,
			IsActive:    true,
		},

		// 武器
		{
			Name:        "短刀",
			Description: "便携式匕首,近战武器",
			ItemType:    models.ItemTypeWeapon,
			Price:       20,
			Value:       1,
			IsActive:    true,
		},
		{
			Name:        "长剑",
			Description: "标准长剑,增加近战伤害",
			ItemType:    models.ItemTypeWeapon,
			Price:       30,
			Value:       1,
			IsActive:    true,
		},
		{
			Name:        "左轮手枪(.38)",
			Description: "6发弹匣左轮手枪,近程射击武器",
			ItemType:    models.ItemTypeWeapon,
			Price:       50,
			Value:       1,
			IsActive:    true,
		},
		{
			Name:        "半自动步枪",
			Description: "军用级步枪,远程射击武器",
			ItemType:    models.ItemTypeWeapon,
			Price:       100,
			Value:       1,
			IsActive:    true,
		},
		// 配件
		{
			Name:        "照相机",
			Description: "便携式照相机,用于记录证据",
			ItemType:    models.ItemTypeAccessory,
			Price:       40,
			Value:       1,
			IsActive:    true,
		},
		{
			Name:        "钢笔",
			Description: "精致钢笔,用于记录调查细节",
			ItemType:    models.ItemTypeAccessory,
			Price:       10,
			Value:       1,
			IsActive:    true,
		},
		{
			Name:        "笔记本",
			Description: "精装笔记本,用于记录调查细节",
			ItemType:    models.ItemTypeAccessory,
			Price:       10,
			Value:       1,
			IsActive:    true,
		},
		{
			Name:        "防毒面具",
			Description: "防毒防尘面具",
			ItemType:    models.ItemTypeAccessory,
			Price:       45,
			Value:       1,
			IsActive:    true,
		},
	}

	for _, item := range defaultItems {
		// 检查是否已存在
		var count int64
		models.DB.Model(&models.ShopItem{}).Where("name = ?", item.Name).Count(&count)
		if count > 0 {
			continue
		}
		models.DB.Create(&item)
	}
}
