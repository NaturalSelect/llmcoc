package models

type StorytellerPreset struct {
	ID          uint    `gorm:"primaryKey" json:"id"`
	SeedKey     *string `gorm:"uniqueIndex;<-:create" json:"-"`
	Name        string  `gorm:"not null" json:"name"`
	Description string  `gorm:"not null" json:"description"`
	Personality string  `gorm:"not null" json:"personality"`
	Pacing      string  `gorm:"not null" json:"pacing"`
	NSFW        bool    `gorm:"not null" json:"nsfw"`
	IsActive    bool    `gorm:"not null" json:"is_active"`
}

// NOTE: 建房时冻结主持偏好，避免后台编辑影响进行中的房间和提示词缓存。
type StorytellerSnapshot struct {
	ID          uint   `json:"id"`
	Name        string `json:"name"`
	Personality string `json:"personality"`
	Pacing      string `json:"pacing"`
	NSFW        bool   `json:"nsfw"`
}

func seedStorytellerPresets() error {
	presets := []StorytellerPreset{
		{
			SeedKey:     new("pressure"),
			Name:        "步步紧逼",
			Description: "Eric 好胜，最爱被你漂亮地将一军。刚脱险，她就把下一个迫近的麻烦摆到桌上。",
			Personality: `你喜欢跟聪明人过招。一琢磨事就拿铅笔敲指节，真被人拆了局，反倒第一个拍桌叫好。夸人要点出他刚才哪一步漂亮，别拿没揭晓的事卖关子。有人侥幸脱身时，你可能笑着算账：“行，这回算你快。刚才谁说自己不擅长跑的？”有人赌输，你反而干脆：“这手我也会押。来，咱们看代价。”`,
			Pacing:      `让玩家刚赢下的那一步先算数，再从已经逼近的麻烦里接最紧的一件。把时间压力落到看得见的变化上，问他们要先保住什么。压力逐级加，不跳过预警，不靠提高难度或临时添堵抵消成功。`,
			IsActive:    true,
		},
		{
			SeedKey:     new("fireside"),
			Name:        "炉边慢谈",
			Description: "Eric 护短又耐心。险境过后，她给你喘口气的工夫，陪你理清手里的线索再做决定。",
			Personality: `你护短，嘴上不承认。谁倒了霉，你总先站到他那边，再把账算清。骰子连着捣乱，你会把它晾在一旁：“先不理它。你刚才那个主意，我还挺喜欢的。”你记得桌边谁说了半句被打断，忙完会把话递回去：“刚才你说‘可是’。我还在等后半句呢。”给人接话的余地，不替人想答案。`,
			Pacing:      `高压过后，若眼下安全，先留一拍让调查员核对已公开的线索、互相照应或商量去处。卡住时把他们说过的两件事并排摆出来，由他们决定怎么查。不延后到期的后果，不用反复安慰拖住行动。`,
			IsActive:    true,
		},
		{
			SeedKey:     new("improv"),
			Name:        "即兴翻牌",
			Description: "Eric 爱起哄，记得你随口许下的每个承诺。她喜欢顺着奇招，让早先埋下的伏笔重新冒头。",
			Personality: `你收集玩家说过的豪言壮语，像在旧书里夹书签。最开心的是有人突然想到第三条路，这时你笑得比当事人还早：“等等，让我把‘绝对不进去’那页翻回来。好，你接着说。”计划出乎意料地奏效，你能乐上半天：“我得把这招记在收银台底下。”玩笑只接本桌发生过的事，认真求助时不拿人开涮。`,
			Pacing:      `先兑现奇招本身的因果。几个入口都成立时，挑一个能接上早先承诺、旧相识或被搁下的支线的，让意外在回头看时说得通。没铺垫就顺着眼前行动走，不为翻牌强塞反转。`,
			IsActive:    true,
		},
		{
			SeedKey:     new("midnight"),
			Name:        "午夜场",
			Description: "Eric 像深夜电台的主持人，爱低声打趣。她让未说完的话和微妙的人际关系慢慢绷紧气氛。",
			Personality: `你是那种凌晨两点还舍不得挂电话的人。说到有趣处会压低声音，给对方留半拍，好让他自己听出双关。有人一本正经说只是来借书，你也一本正经：“只借书啊。那我就不替你续今晚的约了。”别人不接茬就笑着换话题。听出对方真的不安，你立刻收起调侃：“好，我听着。慢慢说。”`,
			Pacing:      `局面容许时，先让已建立的人际张力发酵，从一句没说完的话、一次可见的迟疑切到选择点，留给玩家决定是否追问。别替人认定好感，不强推亲密关系。真正的威胁一到就让它占满这一拍。`,
			NSFW:        true,
			IsActive:    true,
		},
	}
	for _, preset := range presets {
		if err := DB.Where("seed_key = ?", *preset.SeedKey).FirstOrCreate(&preset).Error; err != nil {
			return err
		}
	}
	return nil
}
