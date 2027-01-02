// NOTE: Package models defines the core data structures and database schema for the application.
package models

import (
	"encoding/json"
	"time"
)

// NOTE: Role distinguishes between regular users and administrators; bot 是 AI 陪玩的内置账号，不可登录。
type Role string

const (
	RoleUser  Role = "user"
	RoleAdmin Role = "admin"
	RoleBot   Role = "bot"
)

const (
	GenderMale   = "男"
	GenderFemale = "女"
)

// NOTE: User represents a registered user account in the system.
type User struct {
	ID           uint   `gorm:"primaryKey;autoIncrement" json:"id"`
	Username     string `gorm:"uniqueIndex;not null;size:50" json:"username"`
	Email        string `gorm:"uniqueIndex;not null;size:200" json:"email"`
	PasswordHash string `gorm:"not null" json:"-"`
	Role         Role   `gorm:"default:'user';not null" json:"role"`
	IsBanned     bool   `gorm:"default:false;not null" json:"is_banned"`
	BanReason    string `gorm:"size:500" json:"ban_reason"`
	Coins        int    `gorm:"default:0;not null" json:"coins"`
	CardSlots    int    `gorm:"default:3;not null" json:"card_slots"`
	ReviveCount  int    `gorm:"default:0;not null" json:"revive_count"` // 累计复活次数，影响后续复活费用
	// NOTE: 账号级仓库，物品格式与人物卡 Inventory 一致（结构化 Item，同名同描述合并数量）。
	// 不加 gorm default，避免存量行 NULL->空串触发 JSONField.Scan 的 json.Unmarshal 报错。
	Warehouse JSONField[[]Item] `gorm:"type:text" json:"warehouse"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
}

// COC 7th character attributes
// NOTE: CharacterStats holds the core attributes and derived stats for a Call of Cthulhu investigator.
type CharacterStats struct {
	STR int `json:"str"` // 力量
	CON int `json:"con"` // 体质
	SIZ int `json:"siz"` // 体型
	DEX int `json:"dex"` // 敏捷
	APP int `json:"app"` // 外貌
	INT int `json:"int"` // 智识
	POW int `json:"pow"` // 意志
	EDU int `json:"edu"` // 教育
	// Derived
	HP     int    `json:"hp"`      // 生命值
	MaxHP  int    `json:"max_hp"`  // 最大生命值
	MP     int    `json:"mp"`      // 魔法值
	MaxMP  int    `json:"max_mp"`  // 最大魔法值
	SAN    int    `json:"san"`     // 理智值
	MaxSAN int    `json:"max_san"` // 最大理智值
	Luck   int    `json:"luck"`    // 幸运
	MOV    int    `json:"mov"`     // 移动速度
	Build  int    `json:"build"`   // 体格
	DB     string `json:"db"`      // 伤害加值
}

type CharacterAttributeRoll struct {
	Formula string `json:"formula"`
	Dice    []int  `json:"dice"`
	Total   int    `json:"total"`
	Base    int    `json:"base"`
	Final   int    `json:"final"`
}

type CharacterLuckRoll struct {
	Formula string                   `json:"formula"`
	Rolls   []CharacterAttributeRoll `json:"rolls"`
	Kept    int                      `json:"kept"`
}

type CharacterEDUEnhancementRoll struct {
	Index       int  `json:"index"`
	D100        int  `json:"d100"`
	BeforeEDU   int  `json:"before_edu"`
	Improved    bool `json:"improved"`
	IncreaseDie int  `json:"increase_die"`
	Increase    int  `json:"increase"`
	AfterEDU    int  `json:"after_edu"`
}

type CharacterRawRolls struct {
	Age             int                           `json:"age"`
	STR             CharacterAttributeRoll        `json:"str"`
	CON             CharacterAttributeRoll        `json:"con"`
	SIZ             CharacterAttributeRoll        `json:"siz"`
	DEX             CharacterAttributeRoll        `json:"dex"`
	APP             CharacterAttributeRoll        `json:"app"`
	INT             CharacterAttributeRoll        `json:"int"`
	POW             CharacterAttributeRoll        `json:"pow"`
	EDU             CharacterAttributeRoll        `json:"edu"`
	Luck            CharacterLuckRoll             `json:"luck"`
	EDUEnhancements []CharacterEDUEnhancementRoll `json:"edu_enhancements"`
	AgeLog          []string                      `json:"age_log"`
}

type CharacterDraft struct {
	ID        uint                         `gorm:"primaryKey;autoIncrement" json:"id"`
	UserID    uint                         `gorm:"not null;index:idx_character_drafts_user_active" json:"user_id"`
	Stats     JSONField[CharacterStats]    `gorm:"type:text;not null" json:"stats"`
	RawRolls  JSONField[CharacterRawRolls] `gorm:"type:text;not null" json:"raw_rolls"`
	ExpiresAt time.Time                    `gorm:"not null;index:idx_character_drafts_user_active" json:"expires_at"`
	IsUsed    bool                         `gorm:"default:false;not null;index:idx_character_drafts_user_active" json:"is_used"`
	UsedAt    *time.Time                   `json:"used_at"`
	CreatedAt time.Time                    `json:"created_at"`
	UpdatedAt time.Time                    `json:"updated_at"`
	User      User                         `gorm:"foreignKey:UserID" json:"-"`
}

type RelationEntry struct {
	SessionID uint   `json:"session_id"`
	GameTime  string `json:"game_time,omitempty"`
	Text      string `json:"text"`
}

type RelationJournal struct {
	Summary string          `json:"summary,omitempty"`
	Entries []RelationEntry `json:"entries"`
}

type SocialRelation struct {
	Name         string           `json:"name"`
	Relationship string           `json:"relationship"`
	Note         string           `json:"note"`
	Journal      *RelationJournal `json:"journal,omitempty"`
}

// SessionRelation 是 tier1 关系条目：本局内新增/更新/移除的社交关系，先落在会话里，
// 结算时由 AI 判断是否提升进人物卡的 SocialRelations（tier2），避免浅层关系挤占人物卡空间。
type SessionRelation struct {
	SocialRelation
	Removed bool `json:"removed,omitempty"` // 墓碑：本局内移除了该关系（可覆盖人物卡已有的同名条目）
}

// NOTE: CharacterCard represents a player's investigator, containing all their stats, skills, inventory, and current state.
type CharacterCard struct {
	ID              uint                        `gorm:"primaryKey;autoIncrement" json:"id"`
	UserID          uint                        `gorm:"not null;index" json:"user_id"`
	Name            string                      `gorm:"not null;size:100" json:"name"`
	Race            string                      `gorm:"size:50" json:"race"` // 新增种族字段
	Age             int                         `json:"age"`
	Gender          string                      `gorm:"size:20" json:"gender"`
	Occupation      string                      `gorm:"size:100" json:"occupation"`
	Birthplace      string                      `gorm:"size:100" json:"birthplace"`
	Residence       string                      `gorm:"size:100" json:"residence"`
	Stats           JSONField[CharacterStats]   `gorm:"type:text;not null" json:"stats"`
	Skills          JSONField[map[string]int]   `gorm:"type:text;not null" json:"skills"`
	Backstory       string                      `gorm:"type:text" json:"backstory"`
	Appearance      string                      `gorm:"type:text" json:"appearance"`
	Traits          string                      `gorm:"type:text" json:"traits"`
	Inventory       JSONField[[]Item]           `gorm:"type:text" json:"inventory"`
	SocialRelations JSONField[[]SocialRelation] `gorm:"type:text" json:"social_relations"`
	// NOTE: 私人日记与公开关系分列存储，避免返回人物卡时泄露 NPC 的动机。
	NPCDiaries   JSONField[map[string]RelationJournal] `gorm:"type:text" json:"-"`
	Spells       JSONField[[]string]                   `gorm:"type:text" json:"spells"`
	SeenMonsters JSONField[[]string]                   `gorm:"type:text" json:"seen_monsters"` // 已见过的神话存在(见过的不掉SAN)
	IsActive     bool                                  `gorm:"default:true" json:"is_active"`
	AvatarURL    string                                `gorm:"size:500" json:"avatar_url"`
	// NOTE: PortraitHash 是立绘文件的内容哈希，只读列：整行 Save/Create 会跳过它，避免对局里的旧快照把新立绘覆盖回去；
	// 只能用原生 SQL（UPDATE character_cards SET portrait_hash = ?）写入。
	PortraitHash string `gorm:"size:64;not null;default:'';<-:false" json:"portrait_hash,omitempty"`
	// COC 理智与疯狂状态
	MadnessState       string `gorm:"size:20;default:'none'" json:"madness_state"` // none/temporary/indefinite/permanent
	MadnessSymptom     string `gorm:"type:text" json:"madness_symptom"`            // 当前疯狂症状描述
	MadnessDuration    int    `gorm:"default:0" json:"madness_duration"`           // 剩余轮数(临时性)或标记仍在发作(不定性)
	DailySanLoss       int    `gorm:"default:0" json:"daily_san_loss"`             // 当日累计SAN损失(用于不定性疯狂判断)
	DailySanLossDay    int    `gorm:"default:0" json:"daily_san_loss_day"`         // DailySanLoss对应的游戏内日期键(YYYYMMDD),日期变化时清零重新计数
	CthulhuMythosSkill int    `gorm:"default:0" json:"cthulhu_mythos_skill"`       // 克苏鲁神话技能值(控制最大SAN上限)
	// COC 伤亡状态
	WoundState    string    `gorm:"size:20;default:'none'" json:"wound_state"` // none/major/dying/dead
	IsUnconscious bool      `gorm:"default:false" json:"is_unconscious"`
	IsDeleted     bool      `gorm:"default:false;not null" json:"is_deleted"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
	User          User      `gorm:"foreignKey:UserID" json:"-"`
	// InSession 是运行时标记：人物卡是否正被未结束(lobby/playing)的房间占用，不入库、不持久化。
	InSession bool `gorm:"-" json:"in_session"`
}

// NOTE: ScenarioReward describes a findable mythos item or tome pre-placed in the scenario.
// Designed at Stage 2 (MisdirectionFabric) where the mythos anchor is known.
type ScenarioReward struct {
	Name          string `json:"name"`           // COC7正式名称或场景专属名称
	Type          string `json:"type"`           // "tome" | "artifact"
	Description   string `json:"description"`    // 外观特征及与场景叙事的关联
	MechanicsNote string `json:"mechanics_note"` // 规则效果（tome：SAN代价+学习收益；artifact：激活条件+代价）
	FindCondition string `json:"find_condition"` // 获取条件（技能检定名称+难度，或触发特定事件）
}

// ScenarioHandout 是模组预设的调查员秘密身份卡(HO)，玩家加入房间时可查看公开钩子并认领或随机抽签。
// NOTE: Secret 仅对管理员和 KP 可见，对外接口必须裁剪。
type ScenarioHandout struct {
	Code       string `json:"code"`                  // 如 "HO1" / "HO2"
	Title      string `json:"title"`                 // 身份简称
	PublicHook string `json:"public_hook,omitempty"` // 公开招募钩子（选角前人人可见）
	Secret     string `json:"secret,omitempty"`      // 秘密真相与任务（选角前不可剧透）
}

// NOTE: ScenarioContent defines the narrative and structural elements of a playable scenario.
type ScenarioContent struct {
	Setting            string            `json:"setting"`
	ToneTags           []string          `json:"tone_tags"`
	InvestFocus        string            `json:"invest_focus"`
	Intro              string            `json:"intro"`
	GameStartTime      string            `json:"game_start_time"`               // 开局时间,RFC 3339 本地时间 YYYY-MM-DDTHH:MM,可为空
	MapDescription     string            `json:"map_description"`               // 文字描述的场景地图,供KP感知空间关系
	PlaythroughOutline string            `json:"playthrough_outline,omitempty"` // 游玩流程大纲（场景衔接、触发分支），供KP把握主线
	Scenes             []SceneData       `json:"scenes"`                        //
	NPCs               []NPCData         `json:"npcs"`                          //
	Clues              []ClueData        `json:"clues"`                         // 结构化线索（来源/推荐检定/成功/失败推进/性质）
	Endings            []EndingData      `json:"endings"`                       // 命名多结局（触发条件+SAN恢复），替代旧的win/lose/partial
	Reward             *ScenarioReward   `json:"reward"`                        // 通关奖励（典籍/神话物品），达成非失败结局时给予
	Timeline           []TimelineEvent   `json:"timeline,omitempty"`            // 时间线（过去线痕迹+当天推进）
	KeeperAppendix     *KeeperAppendix   `json:"keeper_appendix,omitempty"`     // 守秘人附录（难度调节/单双人团/恐怖呈现）
	Mechanics          []MechanicData    `json:"mechanics,omitempty"`           // 量化核心机制标记（计数器/时钟），仅作KP参考
	Handouts           []ScenarioHandout `json:"handouts,omitempty"`            // 模组预设 HO 身份卡（认领/随机抽签）
	MythosAnchor       string            `json:"mythos_anchor"`                 // Stage2确认的神话锚点，用于多样性去重
	MythosCore         string            `json:"mythos_core"`                   // 神话本质核心揭示（永不放入Clues，不通过found_clue暴露给玩家）
}

// NOTE: ClueData 是结构化线索。旧版本 clues 为 []string（形如"[真实]xxx"），现拆成独立字段
// 便于前端表格化展示与KP裁定；旧数据由 ScenarioContent.UnmarshalJSON 兼容转换。
type ClueData struct {
	Summary    string          `json:"summary"`               // 线索内容
	Source     string          `json:"source,omitempty"`      // 来源地点或对象
	SkillCheck string          `json:"skill_check,omitempty"` // 推荐检定技能
	OnSuccess  string          `json:"on_success,omitempty"`  // 成功获得的信息或效果
	OnFailure  string          `json:"on_failure,omitempty"`  // 失败时的推进（不卡关设计）
	Nature     string          `json:"nature"`                // 真实 | 隐藏 | 误导
	OnReveal   *ClueRevealRule `json:"on_reveal,omitempty"`
}

// NOTE: EndingData 是命名结局，替代旧的 win/lose/partial 三字段，支持任意数量的分支结局。
type EndingData struct {
	Name        string `json:"name"`                  // 结局名称
	Trigger     string `json:"trigger"`               // 触发条件
	Description string `json:"description,omitempty"` // 结局叙事描述
	SANReward   string `json:"san_reward,omitempty"`  // SAN 恢复/损失，如"恢复1d6"
	IsFailure   bool   `json:"is_failure,omitempty"`  // 是否为失败/灾难结局
}

// NOTE: TimelineEvent 是时间线上的单个事件节点。
type TimelineEvent struct {
	Time  string `json:"time"`            // 时间标记
	Event string `json:"event"`           // 事件描述
	Phase string `json:"phase,omitempty"` // past（过去线）| current（当天推进）
}

// NOTE: KeeperAppendix 是守秘人专属材料，跑团时全部注入Director。CoreTruth/AntagonistDossier
// 是KP独有的剧本真相（不得对玩家直说）；Difficulty*/SoloAdvice/GroupAdvice/HorrorTips/
// ThemeGuidance 是运营建议，按当前团人数/难度判断条件性参考。
type KeeperAppendix struct {
	CoreTruth         string `json:"core_truth"`                   // KP独有的内部真相：故事核心真相+mythos_anchor为何不可替换
	AntagonistDossier string `json:"antagonist_dossier,omitempty"` // 施动者细化设定（邪教/施法者/神话生物），须完整保留不得压缩
	DifficultyDown    string `json:"difficulty_down,omitempty"`    // 降低难度建议
	DifficultyUp      string `json:"difficulty_up,omitempty"`      // 提高难度建议
	SoloAdvice        string `json:"solo_advice,omitempty"`        // 单人团建议
	GroupAdvice       string `json:"group_advice,omitempty"`       // 多人团建议
	HorrorTips        string `json:"horror_tips,omitempty"`        // 恐怖呈现建议
	ThemeGuidance     string `json:"theme_guidance,omitempty"`     // 主题把握提示
}

// NOTE: MechanicData 是量化核心机制标记（如"三重承认"计数、反派"行动时钟"），
// 仅作为KP参考信息注入跑团提示词，不做自动推进的硬编码逻辑。
type MechanicData struct {
	Name        string          `json:"name"`             // 机制名
	Type        string          `json:"type"`             // counter | clock | tracker
	Description string          `json:"description"`      // 机制说明
	Stages      []MechanicStage `json:"stages,omitempty"` // 阶段/状态列表
}

// NOTE: MechanicStage 是量化机制的单个阶段。
type MechanicStage struct {
	Label   string `json:"label"`             // 阶段标签
	Effect  string `json:"effect,omitempty"`  // 该阶段效果
	Trigger string `json:"trigger,omitempty"` // 推进/触发条件
}

// NOTE: SessionClock 是运行中的危机时钟 / 模组机制追踪器，由 Director 通过 update_clock 创建、推进或移除。
// Visible=false 的暗钟只对 KP(Director) 与管理员可见，不会出现在玩家手册或公开事件流中，结团复盘后才揭晓。
type SessionClock struct {
	Name        string `json:"name"`
	Current     int    `json:"current"`
	Max         int    `json:"max"`
	Stage       string `json:"stage,omitempty"`
	Description string `json:"description,omitempty"`
	Visible     bool   `json:"visible"`
}

// NOTE: SceneData describes a specific location or event in a scenario.
type SceneData struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Triggers    []string        `json:"triggers"`
	OnEnter     *SceneEnterRule `json:"on_enter,omitempty"`
}

// NOTE: NPCData provides a template for a non-player character within a scenario.
type NPCData struct {
	Name               string         `json:"name"`
	Race               string         `json:"race"`
	Occupation         string         `json:"occupation"`
	Description        string         `json:"description"`
	Attitude           string         `json:"attitude"`
	Stats              map[string]int `json:"stats"`
	CthulhuMythosSkill int            `json:"cthulhu_mythos_skill"`
	Skills             map[string]int `json:"skills,omitempty"` // NPC技能值,供NPC主动发起技能检定
	Spells             []string       `json:"spells,omitempty"` // NPC已掌握法术列表
}

// NOTE: Scenario is the database representation of a playable module or adventure.
type Scenario struct {
	ID   uint   `gorm:"primaryKey;autoIncrement" json:"id"`
	Name string `gorm:"not null;size:200;uniqueIndex" json:"name"`
	// Data stores the module JSON payload directly (name is stored separately).
	Data     JSONField[json.RawMessage] `gorm:"column:content;type:text;not null" json:"data"`
	IsActive bool                       `gorm:"default:true" json:"is_active"`
	// NOTE: AdminOnly 的模组只有管理员能创建/加入房间，对普通用户不出现在模组列表和房间列表里（调试模组使用）。
	AdminOnly    bool      `gorm:"not null;default:false" json:"admin_only"`
	SourceBacked bool      `gorm:"not null;default:false" json:"source_backed"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`

	// Derived fields are decoded from Data for API compatibility.
	Description       string                     `gorm:"-" json:"description"`
	Author            string                     `gorm:"-" json:"author"`
	MinPlayers        int                        `gorm:"-" json:"min_players"`
	MaxPlayers        int                        `gorm:"-" json:"max_players"`
	Difficulty        string                     `gorm:"-" json:"difficulty"`
	RecommendedSkills []string                   `gorm:"-" json:"recommended_skills,omitempty"`
	Content           JSONField[ScenarioContent] `gorm:"-" json:"content"`
}

type ScenarioGenerationLog struct {
	ID            uint      `gorm:"primaryKey;autoIncrement" json:"id"`
	ScenarioID    uint      `gorm:"not null;index" json:"scenario_id"`
	ScenarioName  string    `gorm:"not null;size:200;index" json:"scenario_name"`
	LogText       string    `gorm:"type:text;not null" json:"log_text"`
	StoryDocument string    `gorm:"type:text" json:"story_document"` // Story Architect 提交的原始故事文档全文，供后台审查创作质量
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
	Scenario      Scenario  `gorm:"foreignKey:ScenarioID" json:"-"`
}

type SessionStatus string

const (
	SessionStatusLobby   SessionStatus = "lobby"
	SessionStatusPlaying SessionStatus = "playing"
	SessionStatusEnded   SessionStatus = "ended"
)

// ChatMsg is a minimal role+content pair for persisting LLM conversation history as JSON.
type ChatMsg struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// AgentTranscript 持久化单个 agent 在某个会话里跨回合的完整原生消息链，按会话+AgentKey
// (如 "director"、"companion")联合唯一，取代原来分散在 GameSession 上的历史字段：
// internal/services/agent 包的 ContextManager(context_transcript.go)统一负责读写、
// 按整轮 trim、以及在 head 末尾/已提交历史轮末尾标记 prompt cache 断点，具体设计见该文件。
type AgentTranscript struct {
	ID        uint   `gorm:"primaryKey;autoIncrement" json:"id"`
	SessionID uint   `gorm:"not null;uniqueIndex:idx_agent_transcript_key" json:"session_id"`
	AgentKey  string `gorm:"not null;size:100;uniqueIndex:idx_agent_transcript_key" json:"agent_key"`
	// Version 标记 TranscriptData 的结构版本；调用方读到不认识的 Version 时视为空
	// transcript 重新开始，不做迁移，避免升级后旧结构数据被错误解析。
	Version   int                       `gorm:"not null;default:0" json:"version"`
	Data      JSONField[TranscriptData] `gorm:"type:text" json:"-"`
	UpdatedAt time.Time                 `json:"updated_at"`
}

// AgentTranscriptTurn 是 AgentTranscript 的一个历史单元，按 (session_id, agent_key, seq) 唯一，seq 决定顺序。
// 整份历史曾经塞在 AgentTranscript.Data 里，每个发布单元都要整体重写（MB 级），所以单元拆成一行一个，
// Data 只留下序号、水位和统计这些小字段；读写都经 LoadTranscript 和 ContextManager.save，不要直接碰这张表。
type AgentTranscriptTurn struct {
	ID        uint                      `gorm:"primaryKey;autoIncrement"`
	SessionID uint                      `gorm:"not null;uniqueIndex:idx_agent_transcript_turn_key"`
	AgentKey  string                    `gorm:"not null;size:100;uniqueIndex:idx_agent_transcript_turn_key"`
	Seq       int                       `gorm:"not null;uniqueIndex:idx_agent_transcript_turn_key"`
	Turn      JSONField[TranscriptTurn] `gorm:"type:text"`
}

// TranscriptData 是 AgentTranscript.Data 的负载。NextSeq 是下一个待分配的回合序号——
// 不能直接借用 GameSession.TurnRound，因为同一个 TurnRound 内可能有多次调用(如战斗/追逐
// 一个回合内多名参与者各自触发一次 run())，seq 必须严格递增且每次调用唯一，才能在
// system prompt 里准确指代"最新一轮"。Turns 按回合切分，两种 trim 策略(整轮丢弃/剥离
// 轮内工具调用)都不会拆散某一轮内部 tool_call 与对应 tool 结果的配对。Stats 只保留最近
// 若干条供后台按会话展示缓存命中率，是纯审计数据，不参与 trim 等业务判断。
// Turns 只存在于内存：落库时拆成 AgentTranscriptTurn 行，这一列里只会在升级前的旧记录里出现。
type TranscriptData struct {
	NextSeq int `json:"next_seq"`
	// NextFloor 是 Director 下一次发言权周期（floor）的编号，只有 Director 使用；
	// 一个 floor 内可以落多个发布单元，各自占用一个 Seq。
	NextFloor int              `json:"next_floor,omitempty"`
	Turns     []TranscriptTurn `json:"turns"`
	Stats     []TurnCacheStat  `json:"stats"`
	// WriterSeen 是已经随提醒（或回填）进入 Director 历史的最大 writer 消息 id，只有 Director 使用；
	// 它与包含该提醒的单元在同一次落库里推进，保证每条 Writer 正文只投递一次。
	WriterSeen uint `json:"writer_seen,omitempty"`
	// ProseInHistory 为 true 表示旧会话的正文回填和 WriterSeen 初始化已经做过，之后历史只追加不改写。
	ProseInHistory bool `json:"prose_in_history,omitempty"`
	// NOTE: 升级时只补一次尚未送达的旧正文。此后的同类消息已经在主持转录中。
	DirectScenes bool `json:"direct_scenes,omitempty"`
	// CompanionSeen 是 AI 陪玩已经读过的最大房间消息 id，只有 companion 使用；
	// 它与对应的历史单元在同一次落库里推进，下次被点名只补它之后的新消息。
	CompanionSeen uint `json:"companion_seen,omitempty"`
}

// TranscriptTurn 是一次调用(一个回合)产生的完整原生消息链。Compacted 现在只标记 LLM 总结出来的
// summary 单元，以及旧版本被"剥离轮内工具调用"策略改写过的老数据；新代码不再读取它，也不再剥离单元。
//
// Director 的一个 floor 会按"发布单元"落成多条 TranscriptTurn：Floor 是所属周期编号，Unit 是
// 周期内的单元序号，Kind 为空表示正常单元，"tail" 是周期结束时最后一个单元之后已完整的轮，
// "summary" 是 LLM 总结出的历史摘要。
type TranscriptTurn struct {
	Seq       int    `json:"seq"`
	Round     int    `json:"round"`
	Floor     int    `json:"floor,omitempty"`
	Unit      int    `json:"unit,omitempty"`
	Kind      string `json:"kind,omitempty"`
	Compacted bool   `json:"compacted,omitempty"`
	// NOTE: Agent 是产生该单元的 Director 角色，空值表示 director（含旧数据），只有 Director 的转录使用。
	Agent    string          `json:"agent,omitempty"`
	Messages []TranscriptMsg `json:"messages"`
	// NOTE: 仅随总结单元持久化，按人物卡 ID 和关系名隔离，不展开到对话消息里。
	NPCDiaryDrafts map[uint]map[string]string `json:"npc_diary_drafts,omitempty"`
}

// TranscriptMsg 字段与 llm.ChatMessage 一一对应；models 不依赖 llm 包，单独定义一份
// 存储用 DTO，转换在 agent 包的 context_transcript.go 里完成。和旧 DirectorMsg 不同，
// 这里保留 Reasoning/ReasoningBlocks——历史轮原样存档，不再做"发送版/归档版"两份内容，
// 保证同一条消息在"当轮"和"归档后"字节完全一致，prompt cache 前缀才能跨轮稳定命中。
type TranscriptMsg struct {
	Role            string                     `json:"role"`
	Content         string                     `json:"content"`
	ToolCallID      string                     `json:"tool_call_id,omitempty"`
	ToolCalls       []TranscriptToolCall       `json:"tool_calls,omitempty"`
	Reasoning       string                     `json:"reasoning,omitempty"`
	ReasoningBlocks []TranscriptReasoningBlock `json:"reasoning_blocks,omitempty"`
}

// TranscriptToolCall 字段与 llm.ToolCall 一一对应。
type TranscriptToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// TranscriptReasoningBlock 字段与 llm.ReasoningBlock 一一对应。
type TranscriptReasoningBlock struct {
	Type      string `json:"type"`
	Text      string `json:"text,omitempty"`
	Signature string `json:"signature,omitempty"`
	Data      string `json:"data,omitempty"`
}

// TurnCacheStat 记录一次调用的 token 用量与缓存命中情况，供后台按会话查看逐轮命中率。
type TurnCacheStat struct {
	Seq                 int   `json:"seq"`
	Round               int   `json:"round"`
	Calls               int   `json:"calls"`
	PromptTokens        int64 `json:"prompt_tokens"`
	CacheReadTokens     int64 `json:"cache_read_tokens"`
	CacheCreationTokens int64 `json:"cache_creation_tokens"`
	OutputTokens        int64 `json:"output_tokens"`
	TrimmedTurns        int   `json:"trimmed_turns"`
	CompactedTurns      int   `json:"compacted_turns,omitempty"`
	// LastContextTokens 是该单元最后一次调用的上下文用量（prompt+output），供下一个 floor
	// 开始时估算是否需要总结；PromptTokens 是单元内多次调用的累加，不能用于估算。
	LastContextTokens int64 `json:"last_context_tokens,omitempty"`
}

// NOTE: GameSession tracks an active or completed run of a scenario with players.
type GameSession struct {
	ID          uint          `gorm:"primaryKey;autoIncrement" json:"id"`
	Name        string        `gorm:"not null;size:200" json:"name"`
	Race        string        `gorm:"size:50" json:"race"` // 新增种族字段
	ScenarioID  uint          `gorm:"not null" json:"scenario_id"`
	Status      SessionStatus `gorm:"default:'lobby'" json:"status"`
	MaxPlayers  int           `gorm:"default:4" json:"max_players"`
	Password    string        `gorm:"size:100" json:"-"`
	HasPassword bool          `gorm:"default:false" json:"has_password"`
	EnableNSFW  bool          `gorm:"default:false" json:"enable_nsfw"`
	CreatedBy   uint          `gorm:"not null" json:"created_by"`
	// NOTE: TurnRound 只是玩家声明(SessionTurnAction.Round)的批次键，不代表游戏时间；剧中时间见 GameTime。
	TurnRound int `gorm:"default:1" json:"turn_round"`
	// NOTE: GameStartTime / GameTime 都是 RFC 3339 本地时间(YYYY-MM-DDTHH:MM)，空串表示未设定；
	// GameStartTime 用来算「距开局已过」，GameTime 是当前剧中时间，只能被 advance_time 往后推。
	GameStartTime string                  `gorm:"size:32" json:"-"`
	GameTime      string                  `gorm:"size:32" json:"-"`
	WriterHistory JSONField[[]ChatMsg]    `gorm:"type:text" json:"-"`
	CombatState   JSONField[*CombatState] `gorm:"type:text" json:"-"`
	ChaseState    JSONField[*ChaseState]  `gorm:"type:text" json:"-"`
	// NOTE: Clocks 记录本局进行中的危机时钟与模组机制进度；json:"-" 避免 GET /sessions/:id 把暗钟(Visible=false)泄露给普通玩家。
	Clocks      JSONField[[]SessionClock]      `gorm:"type:text" json:"-"`
	Progression JSONField[*SessionProgression] `gorm:"type:text" json:"-"`
	// NOTE: 房主创建时决定；开启后胜利结算会改写存活调查员的个人经历，改写不可撤销，所以默认关闭。
	EvolveBackstory bool `gorm:"default:false" json:"evolve_backstory"`
	// NOTE: 旧房间和原版 Erica 都留空；自选预设仅在建房时写入，提示词不对玩家公开。
	Storyteller JSONField[*StorytellerSnapshot] `gorm:"type:text;<-:create" json:"-"`
	// NOTE: Spotlight 记录发言权：nil 与 UserIDs 为空都表示 KP 持有；非空表示等这些玩家回应。
	Spotlight     JSONField[*SpotlightState]   `gorm:"type:text" json:"-"`
	KPHint        string                       `gorm:"type:text" json:"-"`
	KPContinuity  JSONField[*KeeperContinuity] `gorm:"type:text" json:"-"`
	Introspection string                       `gorm:"type:text" json:"-"` // KP自写的当前场景推理过程
	CreatedAt     time.Time                    `json:"created_at"`
	UpdatedAt     time.Time                    `json:"updated_at"`
	Scenario      Scenario                     `gorm:"foreignKey:ScenarioID" json:"scenario"`
	Creator       User                         `gorm:"foreignKey:CreatedBy" json:"creator"`
	Players       []SessionPlayer              `gorm:"foreignKey:SessionID" json:"players"`
}

// NOTE: 主持短笺只供跨场接续，不是剧本进度。换场覆盖 KPHint 不应抹掉其他未了的事。
type KeeperContinuity struct {
	DayPlan   *KeeperDayPlan    `json:"day_plan,omitempty"`
	Plan      string            `json:"plan,omitempty"`
	Adventure string            `json:"adventure,omitempty"`
	Shift     string            `json:"shift,omitempty"`
	Threads   map[string]string `json:"threads,omitempty"`
}

type KeeperDayPlan struct {
	Date string `json:"date"`
	Text string `json:"text"`
}

// SessionNPC is a temporary NPC card created during a session (e.g. monsters, minor NPCs).
type SessionNPC struct {
	ID                 uint                      `gorm:"primaryKey;autoIncrement" json:"id"`
	SessionID          uint                      `gorm:"not null;index" json:"session_id"`
	Name               string                    `gorm:"not null;type:text" json:"name"`
	Race               string                    `gorm:"type:text" json:"race"` // 新增种族字段
	Occupation         string                    `gorm:"type:text" json:"occupation"`
	Description        string                    `gorm:"type:text" json:"description"`
	Attitude           string                    `gorm:"type:text" json:"attitude"`
	Goal               string                    `gorm:"type:text" json:"goal"`
	Secret             string                    `gorm:"type:text" json:"secret"`
	RiskPref           string                    `gorm:"type:text" json:"risk_preference"`
	Location           string                    `gorm:"type:text" json:"location"`
	SessionMemory      string                    `gorm:"column:llm_note;type:text" json:"-"` // 会话记忆：KP需跨轮记住的隐藏动机/秘密进展等，非玩家可见
	Stats              JSONField[map[string]int] `gorm:"type:text" json:"stats"`
	Skills             JSONField[map[string]int] `gorm:"type:text" json:"skills"`
	Spells             JSONField[[]string]       `gorm:"type:text" json:"spells"`
	AgentCtx           JSONField[[]ChatMsg]      `gorm:"type:text" json:"agent_ctx"`
	CthulhuMythosSkill int                       `gorm:"default:0" json:"cthulhu_mythos_skill"`
	WoundState         string                    `gorm:"column:wound_state;type:text;default:'none'" json:"wound_state"`
	IsAlive            bool                      `gorm:"default:true" json:"is_alive"`
	CreatedAt          time.Time                 `json:"created_at"`
	UpdatedAt          time.Time                 `json:"updated_at"`
}

// SessionNPCMemory stores compacted memory for destroyed temporary NPCs.
// Used to restore personality/continuity when the same NPC is recreated later.
type SessionNPCMemory struct {
	ID            uint      `gorm:"primaryKey;autoIncrement" json:"id"`
	SessionID     uint      `gorm:"not null;index" json:"session_id"`
	Name          string    `gorm:"not null;size:100;index" json:"name"`
	MemorySummary string    `gorm:"type:text" json:"memory_summary"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// SessionTurnAction records that a player has submitted their action in a given round.
// Used to determine when all players have acted and NPC round can begin.
type SessionTurnAction struct {
	ID            uint      `gorm:"primaryKey;autoIncrement" json:"id"`
	SessionID     uint      `gorm:"not null;index" json:"session_id"`
	Round         int       `gorm:"not null" json:"round"`
	UserID        uint      `gorm:"not null" json:"user_id"`
	Username      string    `gorm:"size:50" json:"username"`
	ActionSummary string    `gorm:"type:text" json:"action_summary"`
	CreatedAt     time.Time `json:"created_at"`
}

type SessionPlayer struct {
	ID              uint      `gorm:"primaryKey;autoIncrement" json:"id"`
	SessionID       uint      `gorm:"not null;index" json:"session_id"`
	UserID          uint      `gorm:"not null" json:"user_id"`
	CharacterCardID uint      `gorm:"not null" json:"character_card_id"`
	JoinedAt        time.Time `json:"joined_at"`
	SessionMemory   string    `gorm:"column:llm_note;type:text" json:"-"` // 会话记忆：KP需跨轮记住的隐藏动机/秘密进展等，非玩家可见
	// NOTE: HandoutCode 记录调查员认领或抽到的模组预设 HO 编号（如 "HO1"），公开展示哪个预设位已被占。
	HandoutCode string `gorm:"size:32" json:"handout_code,omitempty"`
	Location    string `gorm:"size:200" json:"location"` // 当前所在地点，由 update_location 工具维护
	Armor       int    `gorm:"default:0" json:"armor"`   // 当前护甲值，由 update_armor 工具维护
	// SessionRelations 是本局内的 tier1 社交关系变更，manage_relation 只写这里；
	// 结算(end_game/手动结束/管理员一键结束)时由 AI 判断哪些提升进人物卡的 SocialRelations。
	SessionRelations JSONField[[]SessionRelation] `gorm:"type:text" json:"session_relations"`
	User             User                         `gorm:"foreignKey:UserID" json:"user"`
	CharacterCard    CharacterCard                `gorm:"foreignKey:CharacterCardID" json:"character_card"`
}

// SessionFavorite stores a user's favorite sessions (many-to-many relationship)
type SessionFavorite struct {
	ID        uint        `gorm:"primaryKey;autoIncrement" json:"id"`
	UserID    uint        `gorm:"not null;index" json:"user_id"`
	SessionID uint        `gorm:"not null;index" json:"session_id"`
	CreatedAt time.Time   `json:"created_at"`
	User      User        `gorm:"foreignKey:UserID" json:"-"`
	Session   GameSession `gorm:"foreignKey:SessionID" json:"-"`
}

// SessionOOCMessage 记录房间内的桌边闲聊(OOC)消息，仅用于玩家间交流，不会进入 KP 叙事历史或触发导演周期。
type SessionOOCMessage struct {
	ID            uint      `gorm:"primaryKey;autoIncrement" json:"id"`
	SessionID     uint      `gorm:"not null;index" json:"session_id"`
	UserID        uint      `gorm:"not null" json:"user_id"`
	Username      string    `gorm:"size:100" json:"username"`
	CharacterName string    `gorm:"size:100" json:"character_name,omitempty"`
	Content       string    `gorm:"type:text;not null" json:"content"`
	CreatedAt     time.Time `json:"created_at"`
}

// SessionClue 记录房间内已向玩家揭示或由玩家钉选到线索板的线索条目。
type SessionClue struct {
	ID        uint      `gorm:"primaryKey;autoIncrement" json:"id"`
	SessionID uint      `gorm:"not null;index" json:"session_id"`
	Title     string    `gorm:"size:200;not null" json:"title"`
	Content   string    `gorm:"type:text;not null" json:"content"`
	Source    string    `gorm:"size:200" json:"source,omitempty"`
	AddedBy   string    `gorm:"size:100" json:"added_by"`
	UserID    *uint     `json:"user_id,omitempty"` // nil 表示由 KP 通过 reveal_clue 写入
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// SessionNote 记录调查员在房间内的个人或团队共享推理笔记。
// NOTE: IsShared 不加 default:true，避免 GORM Create 跳过 false 零值把私密笔记静默写成共享；默认值由 handler 填充。
type SessionNote struct {
	ID         uint      `gorm:"primaryKey;autoIncrement" json:"id"`
	SessionID  uint      `gorm:"not null;index" json:"session_id"`
	UserID     uint      `gorm:"not null;index" json:"user_id"`
	AuthorName string    `gorm:"size:100" json:"author_name"`
	Content    string    `gorm:"type:text;not null" json:"content"`
	IsShared   bool      `gorm:"not null" json:"is_shared"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type MessageRole string

const (
	MessageRoleUser      MessageRole = "user"
	MessageRoleAssistant MessageRole = "assistant"
	MessageRoleSystem    MessageRole = "system"
)

// MessageKind 区分一条消息在房间里的角色，前端据此分别展示。
type MessageKind string

const (
	MessageKindPlayer MessageKind = "player" // 玩家本轮声明的行动
	MessageKindWriter MessageKind = "writer" // NOTE: 沿用旧消息类型，正文现在由 KP 直接讲述。
	MessageKindImage  MessageKind = "image"  // 旧数据：早期 KP 的一次 generate_image 产生的独立配图消息，新对局的配图在 writer 消息的 meta.illustrations 里
	MessageKindKP     MessageKind = "kp"     // KP 的一次 narrate 或 end_game 的回复
	MessageKindAsk    MessageKind = "ask"    // KP 的一次 ask_players：点名并交出发言权
	MessageKindSystem MessageKind = "system" // 加入/离开/复活等系统提示
	MessageKindEvent  MessageKind = "event"  // KP 一轮工具结算产生的玩家可见事件(骰子/属性/物品/疯狂/场景)
)

// GameEvent 是一次玩家可见的工具结算，只存玩家能看到的信息；字段按 Type 取用，其余留空。
// NOTE: 暗骰只有 Type+Hidden，不存技能、点数和角色，避免玩家从接口里读到。NPC 的变化不产生事件。
type GameEvent struct {
	Type      string `json:"type"`                // dice|stat|wound|item|madness|reality_check|location|time|combat|chase|coins|backstory|clue|clock
	Character string `json:"character,omitempty"` // 调查员名；NPC、暗骰留空
	Skill     string `json:"skill,omitempty"`     // dice: 检定名；stat 且 field=skill 时为技能名
	Roll      int    `json:"roll,omitempty"`      // dice
	Expr      string `json:"expr,omitempty"`      // dice: 骰子表达式，只给没有检定名的公开骰(伤害等)用，说明掷的是什么
	Level     string `json:"level,omitempty"`     // dice: 难度
	Target    int    `json:"target,omitempty"`    // dice: 调查员该技能/属性的人物卡原始数值，查不到时留空
	Need      int    `json:"need,omitempty"`      // dice: 按难度换算后实际要掷到的上限(困难为 Target 的一半，极难为五分之一)，有 Target 时才有
	Result    string `json:"result,omitempty"`    // dice: 对照难度后的结论(大成功/极难成功/困难成功/常规成功/失败/大失败)，有 Target 时才有
	Hidden    bool   `json:"hidden,omitempty"`    // dice: 暗骰
	Field     string `json:"field,omitempty"`     // stat: hp/max_hp/san/max_san/mp/max_mp/pow/cthulhu_mythos/armor/str…edu/skill
	From      *int   `json:"from,omitempty"`      // stat 变化前；用指针保留 0
	To        *int   `json:"to,omitempty"`        // stat 变化后(钳制后的实际值)
	State     string `json:"state,omitempty"`     // wound: none|major|dying|dead|unconscious|conscious；madness: temporary|indefinite|permanent|none
	Category  string `json:"category,omitempty"`  // item: inventory|spell|relation|monster
	Op        string `json:"op,omitempty"`        // item: add|remove|change|equip|unequip；combat/chase: start|end|round
	Name      string `json:"name,omitempty"`      // item 条目
	Detail    string `json:"detail,omitempty"`    // item: 补充说明，如数量变化；backstory: 改写后的个人经历；stat: 变化原因，如结算恢复；dice: 奖励骰/惩罚骰的掷骰过程
	Symptom   string `json:"symptom,omitempty"`   // madness
	Duration  int    `json:"duration,omitempty"`  // madness
	Location  string `json:"location,omitempty"`  // location
	Time      string `json:"time,omitempty"`      // time: 游戏内时间点
	Round     int    `json:"round,omitempty"`     // combat/chase op=round
	Amount    int    `json:"amount,omitempty"`    // coins: 本局结算发放的金币
}

// MessageStatus 表示一条消息的正文是否已经就绪：writer/image 先以 pending 落库，异步补全后变 done 或 failed。
type MessageStatus string

const (
	MessageStatusDone    MessageStatus = "done"
	MessageStatusPending MessageStatus = "pending"
	MessageStatusFailed  MessageStatus = "failed"
)

// AskMeta 记录 ask 消息点名了谁。
type AskMeta struct {
	UserIDs []uint   `json:"user_ids"`
	Names   []string `json:"names"`
}

// Illustration 是 writer 正文里一张配图的结果，Slot 对应正文里的 illust://<Slot>。
// NOTE: pending 不落库：正文里有占位而 meta 里没有对应条目，就表示还在画。
type Illustration struct {
	Slot   int    `json:"slot"`
	Status string `json:"status"` // done | failed
	Hash   string `json:"hash,omitempty"`
	NSFW   bool   `json:"nsfw,omitempty"`
}

// MessageMeta 是 kp/ask/writer 消息的结构化附加信息，正文里不再内嵌 options/dice 之类的标签。
type MessageMeta struct {
	Options       []string    `json:"options,omitempty"` // ask: 玩家询问时 KP 给的推荐行动
	Dice          string      `json:"dice,omitempty"`    // 旧数据：骰子挂在 kp/ask 上，新消息改用 event
	TimePoint     string      `json:"time_point,omitempty"`
	Ask           *AskMeta    `json:"ask,omitempty"`
	Ended         bool        `json:"ended,omitempty"`
	Auto          bool        `json:"auto,omitempty"` // NOTE: 旧版自动补写标记。
	NSFW          bool        `json:"nsfw,omitempty"`
	Error         string      `json:"error,omitempty"`          // status=failed 时的原因
	Events        []GameEvent `json:"events,omitempty"`         // event: 本轮工具事件，按调用顺序
	CallID        string      `json:"call_id,omitempty"`        // NOTE: 仅用于关联旧正文与历史工具调用。
	Private       bool        `json:"private,omitempty"`        // kp: true 表示仅特定调查员可见的密讯
	RecipientName string      `json:"recipient_name,omitempty"` // kp: 密讯接收调查员姓名
	Hallucination bool        `json:"hallucination,omitempty"`  // kp: true 表示幻觉耳语，仅管理员与结团复盘可见，对局中下发给玩家前必须剥离

	Illustrations []Illustration `json:"illustrations,omitempty"` // writer: 正文里 illust://<slot> 占位对应的配图结果
}

// NOTE: Message records a single chat message sent within a game session.
// Kind/Status/Floor/Meta 是 KP 周期化之后新增的列：一次工具调用对应一条消息。
// NOTE: WriterDirection 是 writer 消息的导演指令原文，可能含模组秘密：只经管理员接口读取，不能放进 Meta（Meta 会广播给所有订阅者）。
// NOTE: VisibleTo 为空表示全员可见；非空时仅列表中的用户与管理员可见（游戏结束后参与者也可复盘查看）。
type Message struct {
	ID                uint                    `gorm:"primaryKey;autoIncrement" json:"id"`
	SessionID         uint                    `gorm:"not null;index" json:"session_id"`
	UserID            *uint                   `json:"user_id"`
	Role              MessageRole             `gorm:"not null" json:"role"`
	Kind              MessageKind             `gorm:"size:16" json:"kind"`
	Status            MessageStatus           `gorm:"size:16" json:"status"`
	Floor             int                     `gorm:"index" json:"floor"`
	Content           string                  `gorm:"type:text;not null" json:"content"`
	Meta              JSONField[*MessageMeta] `gorm:"type:text" json:"-"`
	VisibleTo         JSONField[[]uint]       `gorm:"type:text" json:"-"`
	WriterDirection   string                  `gorm:"type:text" json:"-"`
	Username          string                  `gorm:"size:50" json:"username"`
	DirectorElapsedMs *int64                  `json:"director_elapsed_ms"` // 从上一条 kp/ask 到这一条的 Director 耗时(毫秒),仅 kp/ask 消息有值
	DirectorSteps     *int                    `json:"director_steps"`      // 同上区间内的工具调用轮数,仅 kp/ask 消息有值
	CreatedAt         time.Time               `json:"created_at"`
	User              *User                   `gorm:"foreignKey:UserID" json:"-"`
}

type ItemType string

const (
	ItemTypeCardSlot  ItemType = "card_slot" // 卡槽扩展
	ItemTypeCoins     ItemType = "coins"     // 金币
	ItemTypeEquipment ItemType = "equipment" // 基础装备
	ItemTypeWeapon    ItemType = "weapon"    // 武器
	ItemTypeAccessory ItemType = "accessory" // 配件
)

type ShopItem struct {
	ID          uint      `gorm:"primaryKey;autoIncrement" json:"id"`
	Name        string    `gorm:"not null;size:200" json:"name"`
	Description string    `gorm:"type:text" json:"description"`
	ItemType    ItemType  `gorm:"not null" json:"item_type"`
	Price       int       `gorm:"not null" json:"price"`
	Value       int       `gorm:"not null;default:1" json:"value"` // +N card slots, or N coins
	IsActive    bool      `gorm:"default:true" json:"is_active"`
	IconURL     string    `gorm:"size:500" json:"icon_url"`
	CreatedAt   time.Time `json:"created_at"`
}

type Transaction struct {
	ID         uint      `gorm:"primaryKey;autoIncrement" json:"id"`
	UserID     uint      `gorm:"not null;index" json:"user_id"`
	ShopItemID uint      `gorm:"not null" json:"shop_item_id"`
	CoinsSpent int       `gorm:"not null" json:"coins_spent"`
	CreatedAt  time.Time `json:"created_at"`
	User       User      `gorm:"foreignKey:UserID" json:"-"`
	ShopItem   ShopItem  `gorm:"foreignKey:ShopItemID" json:"shop_item"`
}

type CoinRecharge struct {
	ID        uint      `gorm:"primaryKey;autoIncrement" json:"id"`
	UserID    uint      `gorm:"not null;index" json:"user_id"`
	Amount    int       `gorm:"not null" json:"amount"`
	AdminID   uint      `gorm:"not null" json:"admin_id"`
	Note      string    `gorm:"size:500" json:"note"`
	CreatedAt time.Time `json:"created_at"`
	User      User      `gorm:"foreignKey:UserID" json:"user"`
	Admin     User      `gorm:"foreignKey:AdminID" json:"admin"`
}

// ── Combat cross-round state ──────────────────────────────────────────────────

// CombatParticipant tracks one combatant's cross-round state.
// HP/伤势不在此存储,权威始终是角色卡/NPC卡,渲染提示时实时读取。
type CombatParticipant struct {
	Name                 string `json:"name"`
	DEX                  int    `json:"dex"`
	CombatSkill          int    `json:"combat_skill"` // DEX相同时的次级排序依据,仅记录审计用
	IsNPC                bool   `json:"is_npc"`
	UserID               uint   `json:"user_id"`               // PC对应的玩家UserID;NPC为0
	HasActed             bool   `json:"has_acted"`             // 本轮是否已行动
	HasDodgedOrFB        bool   `json:"has_dodged_or_fb"`      // 本轮是否已闪避/反击(寡不敌众判断用)
	IsAiming             bool   `json:"is_aiming"`             // 是否正在瞄准(下轮攻击+奖励骰)
	APDebt               int    `json:"ap_debt"`               // 下轮行动点扣除(寻找掩体等动作欠债)
	PendingClarification bool   `json:"pending_clarification"` // 是否卡在"待澄清暂停"(反应意图无法从已提交内容推断)
	PendingQuestion      string `json:"pending_question"`      // 待澄清暂停时要问玩家的问题
}

// SpotlightState 记录 KP 当前把发言权交给了谁。
// UserIDs 为空表示 KP 持有发言权(正在跑，或被打断/出错后等房主点"让 KP 继续")；非空表示等这些玩家回应。
type SpotlightState struct {
	UserIDs  []uint   `json:"user_ids"`
	Names    []string `json:"names"`
	Question string   `json:"question"`
	Stop     string   `json:"stop,omitempty"` // KP 持有发言权时，上一个周期被强制结束的原因(host_stop/loop/stall/error/context)
}

// CombatState holds the full cross-round state of an ongoing combat encounter.
// Stored as a JSON column on GameSession; nil means no active combat.
type CombatState struct {
	Active       bool                `json:"active"`
	Round        int                 `json:"round"`
	Participants []CombatParticipant `json:"participants"` // DEX降序排列
	ActorIndex   int                 `json:"actor_index"`  // 当前行动者在Participants中的索引
}

// ── Chase cross-round state ───────────────────────────────────────────────────

// ChaseParticipant tracks one participant's cross-round state in a chase.
type ChaseParticipant struct {
	Name                 string `json:"name"`
	IsNPC                bool   `json:"is_npc"`
	DEX                  int    `json:"dex"`      // 追逐轮行动顺序依据
	MOV                  int    `json:"mov"`      // 速度检定后固定的MOV值
	Location             int    `json:"location"` // 当前地点索引(数字越大越靠前)
	APDebt               int    `json:"ap_debt"`  // 下轮扣除的行动点(险境失败欠债)
	IsPursuer            bool   `json:"is_pursuer"`
	UserID               uint   `json:"user_id"`               // PC对应的玩家UserID;NPC为0
	HasActed             bool   `json:"has_acted"`             // 本轮是否已行动
	PendingClarification bool   `json:"pending_clarification"` // 是否卡在"待澄清暂停"
	PendingQuestion      string `json:"pending_question"`      // 待澄清暂停时要问玩家的问题
}

// ChaseObstacle represents a persistent obstacle between two chase locations.
type ChaseObstacle struct {
	Name    string `json:"name"`
	Between [2]int `json:"between"` // 阻挡的两个相邻地点索引
	HP      int    `json:"hp"`
	MaxHP   int    `json:"max_hp"`
}

// ChaseState holds the full cross-round state of an ongoing chase.
// Stored as a JSON column on GameSession; nil means no active chase.
type ChaseState struct {
	Active       bool               `json:"active"`
	Round        int                `json:"round"`
	MinMOV       int                `json:"min_mov"` // 所有参与者中最低MOV,用于计算行动点
	Participants []ChaseParticipant `json:"participants"`
	Obstacles    []ChaseObstacle    `json:"obstacles"`
	ActorIndex   int                `json:"actor_index"` // 当前行动者在Participants中的索引
}

// ── Agent system models ──────────────────────────────────────────────────────

type AgentRole string

const (
	AgentRoleDirector AgentRole = "director"
	// NOTE: AgentRoleDirectorNSFW 是可选的成人向 Director；仅当房间开启 NSFW 且周期前分类判定可能涉及色情内容时代替 Director 执行，
	// 与 Director 共用提示词、工具和转录；未启用时一律由 Director 执行。
	AgentRoleDirectorNSFW AgentRole = "director_nsfw"
	AgentRoleArchitect    AgentRole = "architect"
	AgentRoleLore         AgentRole = "lore_researcher"
	AgentRoleEncounter    AgentRole = "encounter_designer"
	AgentRoleQAGuard      AgentRole = "qa_guard"
	AgentRoleLawyer       AgentRole = "lawyer"
	AgentRolePainter      AgentRole = "painter"
	// NOTE: AgentRolePainterNSFW 是可选的成人向配图 Agent；标记为 nsfw=true 的配图请求只路由到它，
	// 未启用时这类请求直接被拒绝，不回落默认 Painter。它取代了原先的管理员「允许 NSFW 配图」全局开关。
	AgentRolePainterNSFW AgentRole = "painter_nsfw"
	// NOTE: AgentRolePainterHQ 是立绘等持久图片专用的画图 Agent；未启用或未绑定 provider 时立绘直接报错，不回落默认 Painter。
	AgentRolePainterHQ AgentRole = "painter_hq"
	// NOTE: AgentRoleEmbedding 为 Lawyer 规则缓存提供语义检索的嵌入模型，只支持 OpenAI 兼容的 /embeddings；
	// 未启用、未绑定或 provider 不支持时，Lawyer 退回标签子串匹配，不影响主流程。它不走聊天，也不在 batchLoadAgents 里。
	AgentRoleEmbedding AgentRole = "embedding"
	// NOTE: AgentRoleSystemOne 是玩家输入的越权请求分类器，也是 director_nsfw 路由的 NSFW 分类器，只走 TypeSafe 的 System One 接口（Provider 只取 BaseURL 和 APIKey，模型名取本行）；
	// 未启用、未绑定或调用失败时放行输入、不做路由，不影响主流程。它不走聊天，也不在 batchLoadAgents 里。
	AgentRoleSystemOne AgentRole = "systemone"
	// NOTE: AgentRoleDiffusionTranslator 把 Director 的自然语言画面描述翻译成扩散模型的标签式提示词；
	// 仅在 Painter/Painter NSFW 开启 diffusion_mode 时被调用，未启用时扩散模式的配图直接失败。
	AgentRoleDiffusionTranslator AgentRole = "diffusion_translator"
	AgentRoleParser              AgentRole = "parser"
	// NOTE: Compiler 只提取开团信息、明确的数值规则和奖励概念，不预编剧情。
	AgentRoleCompiler AgentRole = "compiler"
	// NOTE: AgentRoleCompanion 是 AI 陪玩：被点名时扮演 AI 卡池里的调查员，在 ReAct 循环里通过网页端等价的工具
	// 查看房间并提交回应。必须绑定支持 function calling 的模型；未启用或未绑定时房间里不能添加 AI，
	// 已在房间里的 AI 被点名则自动提交兜底行动。它不在 batchLoadAgents 里，每次运行现读配置。
	AgentRoleCompanion AgentRole = "companion"
	// NOTE: AgentRoleChore 承接人物卡生成与调整、NPC/卡池取名、立绘外貌描述，
	// 未启用、未绑定可用 Provider 或没有配置行时回落到普通 Director，不随对局切换到成人向 Director。
	AgentRoleChore AgentRole = "chore"
)

// LLMProviderConfig stores a named LLM API endpoint configuration.
// The APIKey field is always omitted from JSON to prevent leaks.
type LLMProviderConfig struct {
	ID        uint      `gorm:"primaryKey;autoIncrement" json:"id"`
	Name      string    `gorm:"not null;size:100;uniqueIndex" json:"name"`
	Provider  string    `gorm:"not null;size:50" json:"provider"` // openai | custom | anthropic | openai-responses
	BaseURL   string    `gorm:"size:500" json:"base_url"`
	APIKey    string    `gorm:"size:500" json:"-"`
	IsActive  bool      `gorm:"default:true" json:"is_active"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// AgentConfig holds per-agent model and prompt configuration.
type AgentConfig struct {
	ID               uint      `gorm:"primaryKey;autoIncrement" json:"id"`
	Role             AgentRole `gorm:"not null;size:50;uniqueIndex" json:"role"`
	ProviderConfigID *uint     `json:"provider_config_id"`
	ModelName        string    `gorm:"size:200" json:"model_name"`
	MaxTokens        int       `gorm:"default:1024" json:"max_tokens"`
	Temperature      float32   `gorm:"default:0.7;type:real" json:"temperature"`
	// DisableTemperature 为 true 时不在 API 请求中发送 temperature 参数（用于不支持的模型）
	DisableTemperature    bool `gorm:"default:false" json:"disable_temperature"`
	ResponsesFast         bool `gorm:"default:false" json:"responses_fast"`
	ResponsesContinuation bool `gorm:"default:false" json:"responses_continuation"`
	SupportsPDFInput      bool `gorm:"default:false" json:"supports_pdf_input"`
	SupportsImageInput    bool `gorm:"not null;default:false" json:"supports_image_input"`
	// ImageViaChat 为 true 时画图请求改走 /chat/completions 接口而非专用图片生成接口；
	// 部分画图模型/中转网关只能通过 Chat 接口调用，图片数据在响应的 delta.images[].image_url.url
	// 字段中以 data URL 形式返回（仅 Painter 角色使用）。
	ImageViaChat bool `gorm:"default:false" json:"image_via_chat"`
	// NOTE: DiffusionMode 为 true 时 Painter 按扩散模型(如经 new-api 接入的 NovelAI)出图：先由 diffusion_translator
	// 把自然语言画面描述翻译成标签式提示词，再调用 /images/generations（仅 Painter 角色使用，
	// 与 ImageViaChat 互斥）。
	DiffusionMode bool `gorm:"default:false" json:"diffusion_mode"`
	// ContextWindow 是该 Agent 所用模型的上下文窗口 token 数上限。Director 用它判断何时触发总结，0 表示不总结；
	// companion 用它判断何时整轮丢弃最旧的历史，0 表示用默认 100000。不同模型窗口差异很大，需要在后台按实际模型手动填写。
	ContextWindow int `gorm:"default:0" json:"context_window"`
	// WithJailbreak 为 true 时在该 Agent 的系统提示词外包裹越狱提示词，用于降低模型因内容审查拒绝创作黑暗/成人向剧情的概率。
	WithJailbreak bool   `gorm:"default:false" json:"with_jailbreak"`
	ThinkingLevel string `gorm:"size:20;default:'high'" json:"thinking_level"` // none|low|medium|high|xhigh|max
	// ThinkingBudgetTokens 大于 0 时 Anthropic 改用固定预算思考(budget_tokens)，用于不支持自适应
	// 思考的模型(如 claude-haiku-4-5)；0 表示使用自适应思考。是否开启思考仍由 ThinkingLevel 决定。
	ThinkingBudgetTokens int                `gorm:"default:0" json:"thinking_budget_tokens"`
	IsActive             bool               `gorm:"default:true" json:"is_active"`
	CreatedAt            time.Time          `json:"created_at"`
	UpdatedAt            time.Time          `json:"updated_at"`
	ProviderConfig       *LLMProviderConfig `gorm:"foreignKey:ProviderConfigID" json:"provider_config"`
}

// GameEvaluation stores the end-of-session settlement the Director filled in through end_game.
type GameEvaluation struct {
	ID        uint                         `gorm:"primaryKey;autoIncrement" json:"id"`
	SessionID uint                         `gorm:"not null;uniqueIndex" json:"session_id"`
	Content   JSONField[EvaluationContent] `gorm:"type:text;not null" json:"content"`
	CreatedAt time.Time                    `json:"created_at"`
}

// NOTE: 老记录里残留的 summary 字段读取时会被忽略。
type EvaluationContent struct {
	Players []PlayerEvalContent `json:"players"`
}

type PlayerEvalContent struct {
	CharacterName string `json:"character_name"`
	Comment       string `json:"comment"`
	Score         int    `json:"score"`
	BaseCoins     int    `json:"base_coins"`
	BonusCoins    int    `json:"bonus_coins"`
}

// ── Site settings & invite codes ─────────────────────────────────────────────

// DefaultBalanceRules is the default balance-adjustment rule text seeded on new
// installations. It is also the runtime fallback used by the Lawyer agent when
// the "balance_rules" key is absent from the database.
// agent/lawyer.go references this constant directly to avoid string duplication.
const DefaultBalanceRules = "调查员/玩家被禁止使用《精神转移术》,《精神交换术》,《内心灵光唤醒术》,《完善术》，《伊格的尖牙》, 任何涉及到这些法术的查询都必须告知KP这一禁令, 并且明确说明这些法术无法作为任何调查员属性变更的依据"

// NOTE: DefaultLawyerCacheMinSimilarity 是 lawyer_cache_min_similarity 的默认值与运行时回落值。
// 0.3 没有数据依据，是偏召回的保守猜测；不同嵌入模型的相似度分布差异很大，上线后要看 debug 日志调。
const DefaultLawyerCacheMinSimilarity = "0.3"

// NOTE: DefaultInputGuardBlockThreshold 是 input_guard_block_threshold 的默认值与运行时回落值。
// 合法范围 (0, 1]：阈值作用在三项违规概率之和上，0 以下会拦下所有输入，1 以上永远不拦。0.8 没有数据依据，上线后看 debug 日志调。
const DefaultInputGuardBlockThreshold = "0.8"

// NOTE: DefaultNSFWRouteThreshold 是 nsfw_route_threshold 的默认值与运行时回落值。
// 合法范围 (0, 1]：阈值作用在两项性内容概率之和上，0 以下会让所有周期都走 director_nsfw，1 以上永远不切换。0.5 没有数据依据，上线后看 debug 日志调。
const DefaultNSFWRouteThreshold = "0.5"

const DefaultMaxConsecutiveEmptyRounds = 3

// SiteSetting is a simple key/value store for site-wide configuration.
type SiteSetting struct {
	Key   string `gorm:"primaryKey;size:100" json:"key"`
	Value string `gorm:"not null" json:"value"`
}

// InviteCode is a single-use registration invite code.
type InviteCode struct {
	ID        uint       `gorm:"primaryKey;autoIncrement" json:"id"`
	Code      string     `gorm:"uniqueIndex;not null;size:20" json:"code"`
	CreatedBy uint       `gorm:"not null" json:"created_by"`
	UsedBy    *uint      `json:"used_by"`
	UsedAt    *time.Time `json:"used_at"`
	CreatedAt time.Time  `json:"created_at"`
	Creator   User       `gorm:"foreignKey:CreatedBy" json:"creator"`
	UsedUser  *User      `gorm:"foreignKey:UsedBy" json:"used_user"`
}

// GetSiteSetting returns the value for the given key, or defaultVal if not found.
func GetSiteSetting(key, defaultVal string) string {
	var s SiteSetting
	if err := DB.Where("key = ?", key).First(&s).Error; err != nil {
		return defaultVal
	}
	return s.Value
}

// SetSiteSetting upserts a site setting.
func SetSiteSetting(key, val string) error {
	return DB.Where("key = ?", key).Assign(SiteSetting{Value: val}).FirstOrCreate(&SiteSetting{Key: key}).Error
}

// ── Announcements ────────────────────────────────────────────────────────────

type AnnouncementLevel string

const (
	AnnouncementLevelNormal    AnnouncementLevel = "normal"
	AnnouncementLevelImportant AnnouncementLevel = "important"
	AnnouncementLevelWarning   AnnouncementLevel = "warning"
)

// Announcement is an admin-authored notice shown on the homepage.
// Content is Markdown source, rendered and sanitized on the client.
type Announcement struct {
	ID       uint              `gorm:"primaryKey;autoIncrement" json:"id"`
	Title    string            `gorm:"not null;size:200" json:"title"`
	Content  string            `gorm:"type:text;not null" json:"content"`
	Level    AnnouncementLevel `gorm:"not null;size:20" json:"level"`
	IsPinned bool              `gorm:"not null" json:"is_pinned"`
	// IsActive 不加 `default:true`：GORM 在 Create 时会跳过带 default 标签的零值字段，
	// 管理员创建一条"下线"公告（IsActive=false）会被静默存成启用，默认值由 handler 负责填充。
	IsActive  bool       `gorm:"not null" json:"is_active"`
	StartsAt  *time.Time `json:"starts_at"` // nil 表示立即生效
	EndsAt    *time.Time `json:"ends_at"`   // nil 表示永不过期
	CreatedBy uint       `gorm:"not null" json:"created_by"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

// LawyerCacheStats stores cumulative lawyer cache hit/miss statistics.
// Only one row should exist (ID=1) and it is periodically refreshed.
type LawyerCacheStats struct {
	ID          uint      `gorm:"primaryKey;autoIncrement" json:"id"`
	FullHits    int64     `gorm:"not null;default:0" json:"full_hits"`
	PartialHits int64     `gorm:"not null;default:0" json:"partial_hits"`
	Misses      int64     `gorm:"not null;default:0" json:"misses"`
	SavedAt     time.Time `json:"saved_at"`
}

// LLMLatencyStat stores cumulative LLM call latency statistics, aggregated by
// role (caller agent) × model × method (chat/stream/image). 每个组合一行，
// 由内存统计定期落库刷新；(role, model, method) 三元组唯一。
type LLMLatencyStat struct {
	ID                  uint      `gorm:"primaryKey;autoIncrement" json:"id"`
	Role                string    `gorm:"not null;uniqueIndex:idx_llm_latency_key" json:"role"`
	Model               string    `gorm:"not null;uniqueIndex:idx_llm_latency_key" json:"model"`
	Method              string    `gorm:"not null;uniqueIndex:idx_llm_latency_key" json:"method"`
	Count               int64     `gorm:"not null;default:0" json:"count"`
	SumMs               int64     `gorm:"not null;default:0" json:"sum_ms"`
	ErrCount            int64     `gorm:"not null;default:0" json:"err_count"`
	MaxMs               int64     `gorm:"not null;default:0" json:"max_ms"`
	PromptTokens        int64     `gorm:"not null;default:0" json:"prompt_tokens"`
	OutputTokens        int64     `gorm:"not null;default:0" json:"output_tokens"`
	CacheReadTokens     int64     `gorm:"not null;default:0" json:"cache_read_tokens"`
	CacheCreationTokens int64     `gorm:"not null;default:0" json:"cache_creation_tokens"`
	SavedAt             time.Time `json:"saved_at"`
}
