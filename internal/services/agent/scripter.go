// NOTE: 故事成稿是主持依据；生成与上传共用开团设置提取，不再转写剧情。
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"strings"
	"sync"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
	"github.com/llmcoc/server/internal/services/rulebook"
)

// ---------------------------------------------------------------------------
// Public API types
// ---------------------------------------------------------------------------

type ScenarioCreationRequest struct {
	Name         string `json:"name"`
	Theme        string `json:"theme"`
	Era          string `json:"era"`
	Difficulty   string `json:"difficulty"`
	MinPlayers   int    `json:"min_players"`
	MaxPlayers   int    `json:"max_players"`
	TargetLength string `json:"target_length"`
	Brief        string `json:"brief"`
	Salt         string `json:"salt"`
}

type ScenarioCreationOutput struct {
	Draft             ScenarioDraft          `json:"draft"`
	IronyCore         *IronyCore             `json:"irony_core"`
	Iterations        int                    `json:"iterations"`
	GenerationLog     string                 `json:"generation_log"`
	StoryDocument     string                 `json:"story_document"`
	RecommendedSkills []string               `json:"recommended_skills,omitempty"`
	EndingSAN         []models.EndingSAN     `json:"-"`
	Reward            *models.ScenarioReward `json:"-"`
	GeneratedAnchor   string                 `json:"-"`
}

type ScenarioDraft struct {
	Name        string                 `json:"name"`
	Description string                 `json:"description"`
	Author      string                 `json:"author"`
	MinPlayers  int                    `json:"min_players"`
	MaxPlayers  int                    `json:"max_players"`
	Difficulty  string                 `json:"difficulty"`
	Content     models.ScenarioContent `json:"content"`
}

// ---------------------------------------------------------------------------
// Constants
// ---------------------------------------------------------------------------

const defaultScripterAuthor = "agent-team"

var scriptEra = []string{
	"1920s", "modern",
}

func defaultScripterEra() string {
	return scriptEra[rand.IntN(len(scriptEra))]
}

var scripterDifficulties = []string{
	"easy", "normal", "hard",
}

func randomScripterDifficulty() string {
	return scripterDifficulties[rand.IntN(len(scripterDifficulties))]
}

var scripterLengths = []string{
	"short", "mid", "long",
}

func randomScripterLength() string {
	return scripterLengths[rand.IntN(len(scripterLengths))]
}

const scriptSessionId = math.MaxInt64

var scripterCounter int
var scripterCounterMu sync.Mutex
var scripterRunMu sync.Mutex

// ---------------------------------------------------------------------------
// Entry point
// ---------------------------------------------------------------------------

// NOTE: 阶段进度可被持久化或转发，不携带原文、私有设置或模型响应。
type ScripterProgressFunc func(stage, status, detail string)

func RunScripterScenarioTeam(ctx context.Context, req ScenarioCreationRequest) (ScenarioCreationOutput, error) {
	return RunScripterScenarioTeamWithProgress(ctx, req, nil)
}

func RunScripterScenarioTeamWithProgress(ctx context.Context, req ScenarioCreationRequest, progress ScripterProgressFunc) (ScenarioCreationOutput, error) {
	scripterRunMu.Lock()
	defer scripterRunMu.Unlock()

	room, err := newScripterRoom(req)
	if err != nil {
		return ScenarioCreationOutput{}, err
	}
	ctx = room.start(ctx, progress)
	return room.Run(ctx)
}

func (room *scripterRoom) start(ctx context.Context, progress ScripterProgressFunc) context.Context {
	room.progressFn = progress
	scripterCounterMu.Lock()
	sessionID := fmt.Sprintf("%v", scriptSessionId-int64(scripterCounter))
	scripterCounter++
	scripterCounterMu.Unlock()
	room.sessionID = sessionID
	room.generationLog = newScripterGenerationLog(sessionID)
	ctx = context.WithValue(ctx, "session", sessionID)
	return contextWithScripterGenerationLog(ctx, room.generationLog)
}

// ---------------------------------------------------------------------------
// scripterRoom
// ---------------------------------------------------------------------------

type scripterRoom struct {
	architect agentHandle
	qa        agentHandle
	lawyer    agentHandle
	// NOTE: 沿用原有角色配置，仅提取开团设置；未配置时回落到故事作者。
	compiler        agentHandle
	sessionID       string
	req             ScenarioCreationRequest
	titleSamples    []string
	mythosBlacklist []string
	// usedNPCNames 记录本次生成任务中已通过 generate_npc_name 工具发放的姓名（小写归一化后的 key），
	// 用于避免同一份剧本内 NPC 重名；仅在内存中存在，不落库，不跨生成任务共享。
	usedNPCNames  map[string]bool
	generationLog *scripterGenerationLog
	progressFn    ScripterProgressFunc
}

func (r *scripterRoom) emitProgress(stage, status, detail string) {
	if r.progressFn == nil {
		return
	}
	r.progressFn(stage, status, detail)
}

func (r *scripterRoom) architectModelName() string {
	if r.architect.config != nil {
		if modelName := strings.TrimSpace(r.architect.config.ModelName); modelName != "" {
			return modelName
		}
	}
	return defaultScripterAuthor
}

func sessionIDFromContextValue(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	value := ctx.Value("session")
	if value == nil {
		return ""
	}
	if sessionID, ok := value.(string); ok {
		return sessionID
	}
	return fmt.Sprintf("%v", value)
}

func scripterSessionID(ctx context.Context, room *scripterRoom) string {
	if room.sessionID != "" {
		return room.sessionID
	}
	return sessionIDFromContextValue(ctx)
}

func newScripterRoom(req ScenarioCreationRequest) (*scripterRoom, error) {
	req = normalizeScenarioCreationRequest(req)
	if err := validateSetupPlayers(req.MinPlayers, req.MaxPlayers, req.Difficulty); err != nil {
		return nil, err
	}
	if req.Name != "" && !validSetupText(req.Name, 200) {
		return nil, fmt.Errorf("模组名称须为 1–200 字的单行文本")
	}
	architect, err := loadSingleAgent(models.AgentRoleArchitect)
	if err != nil {
		return nil, err
	}
	qa, err := loadSingleAgent(models.AgentRoleQAGuard)
	if err != nil {
		return nil, err
	}
	lawyer, err := loadSingleAgent(models.AgentRoleLawyer)
	if err != nil {
		return nil, err
	}
	compiler, _ := loadSingleAgent(models.AgentRoleCompiler)
	return &scripterRoom{
		architect: architect, qa: qa, lawyer: lawyer, compiler: compiler,
		req: req,
	}, nil
}

func normalizeScenarioCreationRequest(req ScenarioCreationRequest) ScenarioCreationRequest {
	if req.MinPlayers <= 0 {
		req.MinPlayers = 1
	}
	if req.MaxPlayers <= 0 {
		req.MaxPlayers = 4
	}
	if req.MaxPlayers < req.MinPlayers {
		req.MaxPlayers = req.MinPlayers
	}
	if strings.TrimSpace(req.Difficulty) == "" {
		req.Difficulty = "normal"
	} else {
		req.Difficulty = strings.TrimSpace(req.Difficulty)
		// NOTE: "random" 是前端提供的占位值，实际生成前需落地为具体档位，避免非法值流入下游 prompt 与落库。
		if strings.EqualFold(req.Difficulty, "random") {
			req.Difficulty = randomScripterDifficulty()
		}
	}
	if strings.TrimSpace(req.TargetLength) == "" {
		req.TargetLength = "short"
	} else {
		req.TargetLength = strings.ToLower(strings.TrimSpace(req.TargetLength))
		// NOTE: "random" 是前端提供的占位值，实际生成前需落地为具体档位，避免非法值流入下游 prompt 与落库。
		if req.TargetLength == "random" {
			req.TargetLength = randomScripterLength()
		}
		if req.TargetLength != "short" && req.TargetLength != "mid" && req.TargetLength != "long" {
			req.TargetLength = "short"
		}
	}
	// 三档统一按剧情内可游玩时间跨度标注：short 1-3天、mid 3-7天、long 7-30天。
	switch req.TargetLength {
	case "short":
		req.TargetLength = "剧本时间长度: 1-3d"
	case "mid":
		req.TargetLength = "剧本时间长度: 3-7d"
	case "long":
		req.TargetLength = "剧本时间长度: 7-30d"
	}
	if strings.TrimSpace(req.Era) == "" {
		req.Era = defaultScripterEra()
	} else {
		req.Era = strings.TrimSpace(req.Era)
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Theme = strings.TrimSpace(req.Theme)
	req.Brief = strings.TrimSpace(req.Brief)
	req.Salt = strings.TrimSpace(req.Salt)
	return req
}

func (r *scripterRoom) prepareContext() {
	r.titleSamples = loadScenarioTitleSamples(80, r.sessionID)
	r.mythosBlacklist = loadRecentMythosAnchors(100, r.sessionID)
	r.usedNPCNames = make(map[string]bool)
	alog.Debug("scripter context prepared", "session", r.sessionID, "title_samples", len(r.titleSamples), "mythos_blacklist", len(r.mythosBlacklist))
}

// NOTE: 只对生成稿执行创作与审查。上传路径直接从开团设置开始。
func (r *scripterRoom) Run(ctx context.Context) (ScenarioCreationOutput, error) {
	if r.sessionID == "" {
		r.sessionID = sessionIDFromContextValue(ctx)
	}
	sessionID := r.sessionID
	if r.generationLog == nil {
		r.generationLog = newScripterGenerationLog(sessionID)
		ctx = contextWithScripterGenerationLog(ctx, r.generationLog)
	}
	r.prepareContext()
	if ctx.Err() != nil {
		return ScenarioCreationOutput{}, ctx.Err()
	}
	alog.Info("scripter generation start", "session", sessionID)

	alog.Debug("scripter stage start", "session", sessionID, "stage", "constraints")
	r.emitProgress("constraints", "start", "构建多样性约束…")
	constraints := r.buildConstraints()
	alog.Debug("scripter stage done", "session", sessionID, "stage", "constraints")
	r.emitProgress("constraints", "done", "多样性约束就绪")

	alog.Debug("scripter stage start", "session", sessionID, "stage", "story")
	r.emitProgress("story", "start", "创作故事文档（多轮工具调用，耗时较长）…")
	story, storyConv, err := generateStoryDocument(ctx, r, constraints)
	if err != nil {
		alog.Error("scripter stage failed", "session", sessionID, "stage", "story")
		r.emitProgress("story", "error", "故事文档生成失败")
		if ctx.Err() != nil {
			return ScenarioCreationOutput{}, ctx.Err()
		}
		return ScenarioCreationOutput{}, fmt.Errorf("故事文档生成失败，请检查故事作者的模型和工具调用配置")
	}
	alog.Debug("scripter stage done", "session", sessionID, "stage", "story", "doc_len", len([]rune(story.Document)))
	r.emitProgress("story", "done", fmt.Sprintf("故事文档完成：%d字", len([]rune(story.Document))))

	iterations := 1

	// NOTE: 只修复故事成稿，最多两轮。
	for round := 1; round <= 2; round++ {
		issues := validateStoryDocument(story)
		if len(issues) == 0 {
			break
		}
		alog.Warn("scripter repair issues found", "session", sessionID, "stage", "story_repair", "round", round, "count", len(issues))
		r.emitProgress("story_repair", "start", fmt.Sprintf("故事文档结构修复第 %d 轮：发现 %d 个问题", round, len(issues)))
		repaired, repairErr := repairStoryDocument(ctx, r, storyConv, constraints, story, issues)
		if repairErr != nil {
			alog.Warn("scripter repair failed", "session", sessionID, "stage", "story_repair", "round", round)
			r.emitProgress("story_repair", "error", fmt.Sprintf("故事文档修复第 %d 轮失败（保留当前文档）", round))
			break
		}
		story = repaired
		iterations++
		alog.Debug("scripter repair done", "session", sessionID, "stage", "story_repair", "round", round, "doc_len", len([]rune(story.Document)))
		r.emitProgress("story_repair", "done", fmt.Sprintf("故事文档结构修复第 %d 轮完成", round))
	}

	// NOTE: 人写化与逻辑修复各最多三轮，失败不丢弃上一版成稿。
	alog.Debug("scripter stage start", "session", sessionID, "stage", "qa_humanize")
	r.emitProgress("qa_humanize", "start", "人写化审查…")
	for round := 1; round <= 3; round++ {
		qaIssues := runStoryQAReview(ctx, r, story.Document)
		if len(qaIssues) == 0 {
			break
		}
		alog.Warn("scripter repair issues found", "session", sessionID, "stage", "qa_humanize", "round", round, "count", len(qaIssues))
		r.emitProgress("qa_humanize", "start", fmt.Sprintf("人写化审查第 %d 轮：发现 %d 个问题，执行修复", round, len(qaIssues)))
		repaired, repairErr := repairStoryDocument(ctx, r, storyConv, constraints, story, qaIssues)
		if repairErr != nil {
			alog.Warn("scripter repair failed", "session", sessionID, "stage", "qa_humanize", "round", round)
			r.emitProgress("qa_humanize", "error", fmt.Sprintf("人写化修复第 %d 轮失败（保留当前文档）", round))
			break
		}
		story = repaired
		iterations++
		alog.Debug("scripter repair done", "session", sessionID, "stage", "qa_humanize", "round", round, "doc_len", len([]rune(story.Document)))
		r.emitProgress("qa_humanize", "done", fmt.Sprintf("人写化修复第 %d 轮完成", round))
	}
	alog.Debug("scripter stage done", "session", sessionID, "stage", "qa_humanize")
	r.emitProgress("qa_humanize", "done", "人写化审查完成")

	// NOTE: 人写化审查只审文字，另由 QA 独立检查故事本身能否成立。
	alog.Debug("scripter stage start", "session", sessionID, "stage", "story_logic_review")
	r.emitProgress("story_logic_review", "start", "QA 故事逻辑审查…")
	for round := 1; round <= 3; round++ {
		logicIssues := runStoryLogicReview(ctx, r, story.Document)
		if len(logicIssues) == 0 {
			break
		}
		alog.Warn("scripter repair issues found", "session", sessionID, "stage", "story_logic_review", "round", round, "count", len(logicIssues))
		r.emitProgress("story_logic_review", "start", fmt.Sprintf("故事逻辑审查第 %d 轮：发现 %d 个问题，执行修复", round, len(logicIssues)))
		repaired, repairErr := repairStoryDocument(ctx, r, storyConv, constraints, story, logicIssues)
		if repairErr != nil {
			alog.Warn("scripter repair failed", "session", sessionID, "stage", "story_logic_review", "round", round)
			r.emitProgress("story_logic_review", "error", fmt.Sprintf("故事逻辑修复第 %d 轮失败（保留当前文档）", round))
			break
		}
		story = repaired
		iterations++
		alog.Debug("scripter repair done", "session", sessionID, "stage", "story_logic_review", "round", round, "doc_len", len([]rune(story.Document)))
		r.emitProgress("story_logic_review", "done", fmt.Sprintf("故事逻辑修复第 %d 轮完成", round))
	}
	alog.Debug("scripter stage done", "session", sessionID, "stage", "story_logic_review")
	r.emitProgress("story_logic_review", "done", "故事逻辑审查完成")

	out, err := r.setupScenario(ctx, story)
	if err != nil {
		return ScenarioCreationOutput{}, err
	}
	out.Iterations += iterations
	out.GeneratedAnchor = story.MythosAnchor
	return out, nil
}

// ---------------------------------------------------------------------------
// Constraints generation
// ---------------------------------------------------------------------------

type ScripterConstraints struct {
	Era           string   `json:"era"`
	Theme         string   `json:"theme"`
	TargetLength  string   `json:"target_length"`
	PlayerRange   string   `json:"player_range"`
	Difficulty    string   `json:"difficulty"`
	ToneTags      []string `json:"tone_tags"`
	NarrativeSeed string   `json:"narrative_seed"`
}

func (r *scripterRoom) buildConstraints() ScripterConstraints {

	// NOTE: tone_tags 组合改为纯随机挑选，不再让 AI 从围池内判断"最契合"——时代/主题等输入
	// 在多次生成间几乎不变，这类判断任务会收敛到少数刻板组合，反而削弱多样性；契合题材交给
	// 下游 Story Architect 在拿到约束后体现。
	toneTags := toneTagsForDiversity(r.req)

	// NOTE: narrative_seed 与 tone_tags 同理需要真随机——同一批 era/theme/difficulty 输入下
	// 多次生成也要能抽到不同的构思切入角度，避免每次都从最容易想到的套路起步。
	narrativeSeed := randomNarrativeSeed()

	return ScripterConstraints{
		Era:           r.req.Era,
		Theme:         firstNonEmpty(r.req.Theme, ""),
		TargetLength:  r.req.TargetLength,
		PlayerRange:   fmt.Sprintf("%d-%d", r.req.MinPlayers, r.req.MaxPlayers),
		Difficulty:    r.req.Difficulty,
		ToneTags:      toneTags,
		NarrativeSeed: narrativeSeed,
	}
}

func toneTagsForDiversity(req ScenarioCreationRequest) []string {
	tags := make([]string, 0, 4)
	addTag := func(tag string) {
		tag = strings.TrimSpace(tag)
		if tag == "" {
			return
		}
		for _, existing := range tags {
			if existing == tag {
				return
			}
		}
		if len(tags) < 4 {
			tags = append(tags, tag)
		}
	}

	// NOTE: 按剧本难度映射威胁规模标签；难度取代原horror_mode成为tone_tags的主要来源之一。
	switch strings.ToLower(strings.TrimSpace(req.Difficulty)) {
	case "easy":
		addTag("intimate-scale")
		addTag("slow-burn")
	case "hard":
		addTag("large-scale-threat")
		addTag("cosmic-dread")
	default: // normal
		addTag("escalating-dread")
	}

	era := strings.ToLower(strings.TrimSpace(req.Era))
	if strings.Contains(era, "1920") || strings.Contains(era, "1950") {
		addTag("noir")
	}
	theme := strings.ToLower(strings.TrimSpace(req.Theme + " " + req.Brief))
	switch {
	case strings.Contains(theme, "民俗") || strings.Contains(theme, "传说") || strings.Contains(theme, "folk") || strings.Contains(theme, "legend"):
		addTag("folk-horror")
	case strings.Contains(theme, "家族") || strings.Contains(theme, "宅") || strings.Contains(theme, "gothic") || strings.Contains(theme, "family"):
		addTag("gothic")
	case strings.Contains(theme, "身份") || strings.Contains(theme, "替换") || strings.Contains(theme, "identity"):
		addTag("paranoia")
	case strings.Contains(theme, "仪式") || strings.Contains(theme, "ritual"):
		addTag("ritualistic")
	}

	for _, fallback := range []string{"slow-burn", "investigative", "coc-dread"} {
		if len(tags) >= 2 {
			break
		}
		addTag(fallback)
	}
	return tags
}

// scenarioNarrativeSeeds 取材自COC7守秘人规则书"创作模组"一节列出的构思起点，用于随机给
// Story Architect 一个切入角度参考。只影响立意角度，不预设具体地点、人物或神话元素——这些
// 仍由 Architect 在写作时自行决定；参见 diversityConstraintsBlock 中 narrative_seed 的
// 非强制措辞。
var scenarioNarrativeSeeds = []string{
	"以具体的时空切片为起点：选一个真实存在过的年代、地点与当时的人群风潮作为背景土壤，从中生长出剧情，而不是先想好情节再找一个背景去套",
	"以一桩悬而未决的怪事为起点：找一桩本身就缺乏常规解释的怪异事件（而非性质已经明确的普通案件）作为核心，让调查员一步步去解释它",
	"以历史的平行演变为起点：选一个真实的历史转折点，假设当时发生了某种神话力量介入，历史会如何被悄悄改写",
	"以某个神话存在的主题为起点：先选定一种神话生物或概念承载的主题（如吞噬、腐化、疯狂、寒冷），再围绕这个主题搭建剧情，而不是先有剧情再找怪物往里填",
	"以一个人类组织为起点：设计一个有自己教义、架构与目的的邪教或秘密团体作为调查员能实际交手的对手，神话力量退到幕后",
	"以绝境求生为起点：把调查员直接扔进一个必须靠自己想办法活下去的险境，调查退居其次，行动与抉择优先",
	"以孤立无援为起点：设计一个调查员因地理位置或自身处境而联系不到外界救援的局面，逼他们只能自己解决",
	"以改写一个经典文本为起点：取一部你熟悉的恐怖故事，抽走它的具体设定，替换成完全不同的时代、地点与神话元素，只保留骨架",
	"以一幕抓人的开场画面为起点：先想清楚调查员第一眼看到的那个反常画面是什么样子，再倒推是什么样的因果链会让这一幕发生",
	"以一个令人脊背发凉的反转为起点（谨慎使用）：先确定一个到结尾才会揭晓的震撼真相，再回过头设计前期的调查如何一步步逼近它又不过早暴露它",
	"以调查员自身的背景为起点：让某位调查员的过去、牵挂或秘密直接成为卷入事件的原因，剧情因人物而生，而不是人物为剧情服务",
	"以真相的层层剥开为起点：把核心秘密设计成可以一层层深入的结构，调查员每解开一层就会撞见一个更深的问题，而不是一次性揭晓全部真相",
}

// randomNarrativeSeed 从 scenarioNarrativeSeeds 中随机抽取一条，每次生成独立随机。
func randomNarrativeSeed() string {
	return scenarioNarrativeSeeds[rand.IntN(len(scenarioNarrativeSeeds))]
}

// ---------------------------------------------------------------------------
// Length / difficulty specs (injected into prompts)
// ---------------------------------------------------------------------------

func difficultySpec(difficulty string) string {
	var scale, pacing string
	switch strings.ToLower(strings.TrimSpace(difficulty)) {
	case "easy":
		scale = "【威胁规模】\n" +
			"- 幕后主体只有一个，且限于以下三类之一：规则书中属于\"独立种族（下级）\"或\"仆从种族（下级）\"的神话生物；没有跨地域组织的人类邪教小团体（至多一处据点、十余人）；单独行动的人类巫师或术士\n" +
			"- 不得出现旧日支配者本体或其直接注意力，也不得出现上级神话生物。这类存在至多以传闻、典籍记载或远方阴影的形式被提及，不在本剧本的时间线内行动"
		pacing = "【调查节奏】\n" +
			"- 局势推进缓慢，调查员有充足的时间反应，晚一步也来得及\n" +
			"- 多数发现是能直接查证的真实观察；会把人带偏的解释至多一处，稍加追问就能察觉不对\n" +
			"- 想让人开口或让局面松动，通常谈一次、过一个基础检定或翻一份公开记录就够，不需要付出代价\n" +
			"- 当地人对调查员多为中立到谨慎，好好说话能说得通\n" +
			"- 调查员可以走到最接近神话真相的地方，不必被迫付出理智代价"
	case "hard":
		scale = "【威胁规模】\n" +
			"- 幕后是一场已经超出单一地点的危机，从以下三类中选一类作为主干：\n" +
			"  · 大型邪教：有层级、经费、多个据点与社会掩护的组织，能动用世俗力量（警方、报社、议员、商会）对抗调查员\n" +
			"  · 旧日苏醒：某位旧日支配者或古神正从沉睡或封印中苏醒，苏醒进程在剧本时间线内实际推进；调查员的行动只能延缓、转移或改变它的代价，不可能\"消灭\"它\n" +
			"  · 旧日的间接干涉：某位旧日支配者通过眷属、代理人、梦境、赐福或它在现实中的投影施加影响，本体不亲自登场\n" +
			"- 上级神话生物、施法者与邪教高层在这一档中作为爪牙或中层出现是合适的，但它们不是最终答案"
		pacing = "【调查节奏】\n" +
			"- 局势推进很快，能插手的窗口很窄，错过一次就产生无法挽回的后果\n" +
			"- 表面上能直接查证的东西很少：多数关键信息要靠几处发现拼起来才看得懂；会把人带偏的解释有两到三处，且与真相高度相似，推翻它们需要真正的推理\n" +
			"- 想让局面松动几乎都要付出代价：对抗检定、道德上的取舍，或者暴露自己在查什么\n" +
			"- 当地人多数敌对或有意隐瞒，说服他们要付出实质代价\n" +
			"- 接近神话真相必然伴随显著的理智损失或人际代价"
	default: // normal
		scale = "【威胁规模】\n" +
			"- 幕后主体为以下两类之一：一只规则书中属于\"独立种族（上级）\"或\"仆从种族（上级）\"的神话生物；或多只下级神话生物——同一种群成群行动，或不同种群之间存在协作、寄生或竞争关系\n" +
			"- 人类邪教或巫师可以作为它的代理人、供养者或看守者出现，但不是威胁的根源\n" +
			"- 旧日支配者仍不直接介入，至多是这一主体所侍奉或所畏惧的背景存在"
		pacing = "【调查节奏】\n" +
			"- 局势按天推进，有几个明确的插手窗口，错过就要多绕一段路\n" +
			"- 发现有真有假：能直接查证的略多，需要拼起来才看得懂的次之，会把人带偏的有一到两处，其错误解释听上去相当合理\n" +
			"- 有些门一推就开，有些要过检定或先换到别的东西才推得开\n" +
			"- 当地人态度混杂，有人肯说，有人回避\n" +
			"- 想接近神话真相得主动去查，并且要付出一些代价"
	}
	return scale + "\n" + pacing + "\n" +
		"- 威胁主体的神话位阶（下级/上级/眷属/旧日支配者）必须通过 ask_lawyer 向规则书核验，不得凭印象判断；禁止自行发明规则书中不存在的神名、种族名或能力"
}

// 地点与人物的数量不随剧本长度分档：与"篇幅"一项同一原则，数量由剧情实际需要决定，不为凑数硬写。
const (
	scenePlacementSpec = "- 地点：几处由剧情实际需要决定，不设数量指标——每一处都得是调查员真的会走到、且在那里能拿到东西或撞上事的地方；不要为凑数硬写一笔带过的过场地点，也不要把本该分开的两处并成一处"
	castPlacementSpec  = "- 人物：几位由剧情实际需要决定，不设数量指标——每一位有名有姓的人都要有自己的立场和正在做的事；不要为凑数硬写只出场一次的功能性路人，也不要把几个人的作用压到同一个人身上"
)

func lengthSpec(targetLength string) string {
	switch strings.ToLower(strings.TrimSpace(targetLength)) {
	case "long", "剧本时间长度: 7-30d":
		return scenePlacementSpec + "\n" +
			"- 发现：10-12处调查员能亲自拿到手的具体东西（一份文件、一句证词、一处痕迹、一个检定结果）\n" +
			castPlacementSpec + "\n" +
			"- 收场：4-8种，每种都有名字，其中至少一种是失败或灾难\n" +
			"- 篇幅：约7000-12000字。事件时间线给出5-12个带具体日期的节点；给守密人的运营建议尽量写全；若剧情需要持续追踪某个进度，也写清它怎么走"
	case "mid", "剧本时间长度: 3-7d":
		return scenePlacementSpec + "\n" +
			"- 发现：7-10处调查员能亲自拿到手的具体东西（一份文件、一句证词、一处痕迹、一个检定结果）\n" +
			castPlacementSpec + "\n" +
			"- 收场：3-5种，每种都有名字，其中至少一种是失败或灾难\n" +
			"- 篇幅：约4000-7000字。事件时间线建议给出3-6个带具体日期的节点；给守密人的运营建议、可追踪的进度机制按素材需要提供，可以省略"
	default:
		return scenePlacementSpec + "\n" +
			"- 发现：5-7处调查员能亲自拿到手的具体东西（一份文件、一句证词、一处痕迹、一个检定结果）\n" +
			castPlacementSpec + "\n" +
			"- 收场：至少2种，每种都有名字，其中至少一种是失败或灾难\n" +
			"- 篇幅：约2500-4000字。事件时间线、给守密人的运营建议、可追踪的进度机制都属于可选，篇幅有限时略去，不要为凑数硬写"
	}
}

// ---------------------------------------------------------------------------
// JSON repair helpers
// ---------------------------------------------------------------------------

// RepairJSON is exported for use by other subsystems.
func RepairJSON(ctx context.Context, rawJSON string, parseErr error, schemaExample string) (string, error) {
	findFirst := strings.Index(rawJSON, "```")
	if findFirst != -1 {
		rawJSON = rawJSON[findFirst:]
		if strings.HasPrefix(rawJSON, "```json") {
			rawJSON = strings.TrimPrefix(rawJSON, "```json")
			rawJSON = strings.TrimSuffix(rawJSON, "```")
			return strings.TrimSpace(rawJSON), nil
		}
		if strings.HasPrefix(rawJSON, "```") {
			rawJSON = strings.TrimPrefix(rawJSON, "```")
			rawJSON = strings.TrimSuffix(rawJSON, "```")
			return strings.TrimSpace(rawJSON), nil
		}
	}
	isArray := strings.HasPrefix(strings.TrimSpace(schemaExample), "[") && strings.HasSuffix(strings.TrimSpace(schemaExample), "]")
	if isArray {
		fixed := false
		trimmed := strings.TrimSpace(rawJSON)
		if !strings.HasPrefix(trimmed, "[") {
			trimmed = "[" + trimmed
			fixed = true
		}
		if !strings.HasSuffix(trimmed, "]") {
			trimmed = trimmed + "]"
			fixed = true
		}
		if fixed && json.Valid([]byte(trimmed)) {
			return trimmed, nil
		}
	}
	parserAgent, err := loadSingleAgent(models.AgentRoleParser)
	if err != nil {
		return "", fmt.Errorf("parser agent 未配置: %w", err)
	}
	return repairJSONWith(ctx, parserAgent, rawJSON, parseErr, schemaExample)
}

func repairJSONWith(ctx context.Context, parser agentHandle, rawJSON string, parseErr error, schemaExample string) (string, error) {
	if parser.provider == nil {
		return "", fmt.Errorf("parser provider unavailable")
	}
	sessionID := sessionIDFromContextValue(ctx)
	msgs := []llm.ChatMessage{
		{Role: "system", Content: parser.systemPrompt("你是 JSON 修复工具。用户会给你一段有问题的 JSON 和错误信息,你需要修复它使其匹配目标格式。仅输出修正后的合法 JSON,不要有任何其他文字。\n想清楚再修改，例子是给你看的不是让你无脑套用。")},
	}
	const maxAttempts = 200
	currentErr := parseErr
	raw := rawJSON
	loggedCount := 0 // msgs 中已经写入生成日志的前缀长度，避免每次尝试都把完整历史重复写入（O(N²)）
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		fixPrompt := fmt.Sprintf(
			"以下 JSON 无法解析为目标结构。\n\n"+
				"【解析错误】\n%s\n\n"+
				"【原始 JSON】\n%s\n\n"+
				"【目标格式示例】\n%s\n\n"+
				"请修复并输出完整的合法 JSON。\n想清楚再修改，例子是给你看的不是让你无脑套用。\n如果有数组，禁止改变元素的个数\n"+
				"注意: 仅输出修正后的 JSON,不要有任何其他文字。",
			currentErr.Error(), raw, schemaExample)
		msgs = append(msgs, llm.ChatMessage{Role: "user", Content: fixPrompt})
		fixed, chatErr := parser.provider.Chat(ctx, parser.cacheKey(sessionIDFromContextValue(ctx)), msgs)
		if chatErr != nil {
			return "", fmt.Errorf("parser 调用失败: %w", chatErr)
		}
		recordScripterLLMExchange(ctx, fmt.Sprintf("parser_repair_attempt_%d", attempt), len(msgs)-loggedCount, 0)
		if strings.HasPrefix(fixed, "```json") {
			fixed = strings.TrimPrefix(fixed, "```json")
			fixed = strings.TrimSuffix(fixed, "```")
		}
		stripped := fixed
		if json.Valid([]byte(stripped)) {
			alog.Debug("parser json repair succeeded", "session", sessionID, "attempt", attempt, "method", "direct")
			return stripped, nil
		}
		if s := strings.Index(stripped, "{"); s >= 0 {
			if e := strings.LastIndex(stripped, "}"); e > s {
				candidate := stripped[s : e+1]
				if json.Valid([]byte(candidate)) {
					alog.Debug("parser json repair succeeded", "session", sessionID, "attempt", attempt, "method", "brace_extract")
					return candidate, nil
				}
			}
		}
		if s := strings.Index(stripped, "["); s >= 0 {
			if e := strings.LastIndex(stripped, "]"); e > s {
				candidate := stripped[s : e+1]
				if json.Valid([]byte(candidate)) {
					alog.Debug("parser json repair succeeded", "session", sessionID, "attempt", attempt, "method", "bracket_extract")
					return candidate, nil
				}
			}
		}
		currentErr = fmt.Errorf("修复后的 JSON 仍然无效")
		raw = fixed
		msgs = append(msgs, llm.ChatMessage{Role: "assistant", Content: fixed})
		loggedCount = len(msgs)
		alog.Warn("parser json repair attempt still invalid", "session", sessionID, "attempt", attempt)
	}
	return "", fmt.Errorf("parser 修复失败(%d次尝试)", maxAttempts)
}

// grepRulebook searches the rulebook for exact keyword matches.
func grepRulebook(keyword string) string {
	hits := rulebook.GrepRuleBook(keyword)
	if len(hits) == 0 {
		return ""
	}
	const maxLen = 20
	var sb strings.Builder
	for i, h := range hits {
		s := h.Text
		if len([]rune(s)) > maxLen {
			s = string([]rune(s)[:maxLen]) + "..."
		}
		sb.WriteString(fmt.Sprintf("[%v] Hit Line: %v Content: %v\n", i+1, h.LineNum, s))
	}
	return strings.TrimSpace(sb.String())
}

// ---------------------------------------------------------------------------
// DB helpers
// ---------------------------------------------------------------------------

func loadScenarioTitleSamples(sampleSize int, sessionIDs ...string) []string {
	sessionID := ""
	if len(sessionIDs) > 0 {
		sessionID = sessionIDs[0]
	}
	if sampleSize <= 0 || models.DB == nil {
		return nil
	}
	var scenarios []models.Scenario
	if err := models.DB.Select("name").Where("is_active = ?", true).Order("created_at DESC").Limit(sampleSize).Find(&scenarios).Error; err != nil {
		alog.Warn("scripter load scenario titles failed", "session", sessionID)
		return nil
	}
	titles := make([]string, 0, len(scenarios))
	seen := map[string]bool{}
	for _, scenario := range scenarios {
		title := normalizeScenarioTitle(scenario.Name)
		if title == "" || seen[title] {
			continue
		}
		seen[title] = true
		titles = append(titles, title)
	}
	return titles
}

func loadRecentMythosAnchors(limit int, sessionIDs ...string) []string {
	sessionID := ""
	if len(sessionIDs) > 0 {
		sessionID = sessionIDs[0]
	}
	if limit <= 0 || models.DB == nil {
		return nil
	}
	var scenarios []models.Scenario
	if err := models.DB.Select("id", "source_backed", "content").Where("is_active = ?", true).Order("created_at DESC, id DESC").Limit(limit * 2).Find(&scenarios).Error; err != nil {
		alog.Warn("scripter load recent mythos anchors failed", "session", sessionID)
		return nil
	}
	// NOTE: 新模组只从私有表批量读取锚点，不加载原件、节选或结算规则。
	var ids []uint
	for _, scenario := range scenarios {
		if scenario.SourceBacked {
			ids = append(ids, scenario.ID)
		}
	}
	generated := make(map[uint]string, len(ids))
	if len(ids) > 0 {
		var sources []models.ScenarioSource
		if err := models.DB.Select("scenario_id", "generated_anchor").Where("scenario_id IN ?", ids).Find(&sources).Error; err != nil {
			alog.Warn("scripter load source anchors failed", "session", sessionID)
		}
		for _, source := range sources {
			generated[source.ScenarioID] = source.GeneratedAnchor
		}
	}
	seen := map[string]bool{}
	anchors := make([]string, 0, limit)
	for _, scenario := range scenarios {
		anchor := generated[scenario.ID]
		if !scenario.SourceBacked {
			anchor = scenario.Content.Data.MythosAnchor
		}
		anchor = strings.TrimSpace(anchor)
		if anchor == "" || seen[anchor] {
			continue
		}
		seen[anchor] = true
		anchors = append(anchors, anchor)
		if len(anchors) >= limit {
			break
		}
	}
	return anchors
}

// ---------------------------------------------------------------------------
// Format helpers
// ---------------------------------------------------------------------------

// scenarioRequestBlock 把生成请求渲染成自然语言，取代直接
// json.Marshal(ScenarioCreationRequest/ScripterConstraints) 塞进用户消息的做法——
// 故事阶段的模型被要求只输出散文而不是JSON，输入端也不该是结构化JSON。
// difficulty/target_length 已由 difficultySpec/lengthSpec 展开，
// tone_tags 已由 diversityConstraintsBlock 展开，这里不重复；具体事件发生地不再由
// 上游预先决定，交给 Story Architect 在写作时自行构思。
func scenarioRequestBlock(req ScenarioCreationRequest) string {
	var sb strings.Builder
	sb.WriteString("<scenario_request>\n")
	sb.WriteString(fmt.Sprintf("剧本名称: %s\n", firstNonEmpty(req.Name, "(未指定，由你根据故事内容拟定)")))
	sb.WriteString(fmt.Sprintf("主题: %s\n", firstNonEmpty(req.Theme, "(未指定，自行发挥)")))
	sb.WriteString(fmt.Sprintf("时代: %s\n", req.Era))
	sb.WriteString(fmt.Sprintf("玩家人数: %d-%d人\n", req.MinPlayers, req.MaxPlayers))
	sb.WriteString(fmt.Sprintf("生成批次标识（无实际含义，仅用于避免多份生成结果雷同）: %s\n", req.Salt))
	sb.WriteString("</scenario_request>\n")
	sb.WriteString("<brief>\n")
	sb.WriteString(firstNonEmpty(req.Brief, "(用户未填写具体创作需求，自行构思)"))
	sb.WriteString("\n</brief>")
	return sb.String()
}

func formatMythosBlacklist(anchors []string) string {
	if len(anchors) == 0 {
		return "(无)"
	}
	return "- " + strings.Join(anchors, "\n- ")
}

func formatScenarioTitleBlacklist(names []string) string {
	if len(names) == 0 {
		return "(无)"
	}
	return "- " + strings.Join(names, "\n- ")
}

func normalizeScenarioTitle(name string) string {
	name = strings.TrimSpace(name)
	name = strings.Trim(name, " `\"'，。；;：:（）()【】[]《》")
	return strings.TrimSpace(name)
}

// ---------------------------------------------------------------------------
// Logging helpers
// ---------------------------------------------------------------------------

func logStagePrompt(tag string, sessionID string, msgs []llm.ChatMessage) {
	alog.Debug("scripter stage prompt", "tag", tag, "session", sessionID, "messages", len(msgs))
}

// ---------------------------------------------------------------------------
// Utility
// ---------------------------------------------------------------------------

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func truncateRunes(s string, maxLen int) string {
	if maxLen <= 0 {
		return ""
	}
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= maxLen {
		return string(runes)
	}
	return string(runes[:maxLen]) + "..."
}
