package agent

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
)

func archiveFake(responses ...string) *sequentialFakeProvider {
	fake := &sequentialFakeProvider{}
	for _, text := range responses {
		fake.toolResponses = append(fake.toolResponses, llm.ToolChatResult{Content: text})
	}
	return fake
}

func testArchive(prov *sequentialFakeProvider) *directorArchive {
	return &directorArchive{handle: agentHandle{provider: prov}, tools: directorTools(), cacheKey: "7:director", prefix: cm0Head()}
}

func TestSettlementWritesSeparateRelationJournals(t *testing.T) {
	initEndSessionTestDB(t)
	if err := models.DB.AutoMigrate(&models.SessionNPC{}); err != nil {
		t.Fatal(err)
	}
	uid := newEndSessionUser(t, "alice")
	card := newEndSessionCard(t, "艾米", models.CharacterStats{HP: 8, MaxHP: 10}, nil)
	card.SocialRelations.Data = []models.SocialRelation{sr("海伦", "旧友", "尚欠人情"), sr("老李", "同事", ""), sr("张三", "线人", "未出场")}
	card.NPCDiaries.Data = map[string]models.RelationJournal{"海伦": {Summary: "怀疑她"}, "老李": {Summary: "旧日记"}}
	session := makeTestSession(31, uid, *card)
	session.GameTime = "1925-04-03T05:06"
	session.Players[0].SessionRelations.Data = []models.SessionRelation{
		{SocialRelation: sr("老李", "", ""), Removed: true},
		{SocialRelation: sr("罗伊", "盟友", "共同冒险")},
		{SocialRelation: sr("小贩", "路人", "")},
	}
	if err := models.DB.Create(&models.SessionNPC{SessionID: session.ID, Name: "海伦", Secret: "藏了信件", SessionMemory: "认出了印章"}).Error; err != nil {
		t.Fatal(err)
	}
	fake := archiveFake(
		`{"records":[{"id":1,"note":"人情已还","entry":"我救下了海伦"},{"id":3,"entry":"罗伊答应帮我"},{"id":1,"entry":"重复"},{"id":99,"entry":"编造"},{"id":4,"entry":"  "}]}`,
		`{"records":[{"id":1,"entry":"我仍不信她","note":"绝不能公开"},{"id":3,"entry":"我愿意帮她"},{"id":2,"entry":"错配"}]}`)
	setDirectorFakeHandle(t, session.ID, fake, 0)
	messages := []models.Message{
		{Kind: models.MessageKindWriter, Content: "艾米救下海伦，罗伊答应帮忙", WriterDirection: "隐藏指令"},
		{Kind: models.MessageKindKP, Content: "私下交谈", VisibleTo: models.JSONField[[]uint]{Data: []uint{uid}}},
		{Role: models.MessageRoleSystem, Content: "系统消息"},
		{Kind: models.MessageKindKP, Content: "幻觉耳语", Meta: models.JSONField[*models.MessageMeta]{Data: &models.MessageMeta{Hallucination: true}}},
		{Kind: models.MessageKindWriter, Status: models.MessageStatusPending, Content: "未公开"},
	}
	events, err := RunEndSession(t.Context(), session, messages, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(fake.recordedMessages) != 2 {
		t.Fatalf("应分别编写公开经历与私人日记：%d", len(fake.recordedMessages))
	}
	assertArchivePrefix(t, fake, 0, fake.recordedMessages[1][:len(fake.recordedMessages[1])-1])
	public, _ := json.Marshal(fake.recordedMessages[0][3:])
	private, _ := json.Marshal(fake.recordedMessages[1][3:])
	for _, hidden := range []string{"藏了信件", "怀疑她", "认出了印章", "老李", "私下交谈", "隐藏指令", "系统消息", "未公开", "幻觉耳语"} {
		if strings.Contains(string(public), hidden) {
			t.Errorf("公开请求含不应发送的资料：%s", hidden)
		}
	}
	if !strings.Contains(string(public), messages[0].Content) || !strings.Contains(string(private), "藏了信件") || !strings.Contains(string(private), "怀疑她") || !strings.Contains(string(private), "认出了印章") || strings.Contains(string(private), "小贩") {
		t.Fatalf("请求材料错误：%s / %s", public, private)
	}
	var saved models.CharacterCard
	if err := models.DB.First(&saved, card.ID).Error; err != nil {
		t.Fatal(err)
	}
	rels := saved.SocialRelations.Data
	if len(rels) != 3 || rels[0].Note != "人情已还" || rels[1].Name != "张三" || rels[1].Journal != nil || rels[2].Name != "罗伊" || rels[2].Note != "共同冒险" {
		t.Fatalf("更新、移除或新关系筛选错误：%+v", rels)
	}
	want := models.RelationEntry{SessionID: 31, GameTime: session.GameTime, Text: "我救下了海伦"}
	if rels[0].Journal == nil || !slices.Equal(rels[0].Journal.Entries, []models.RelationEntry{want}) || rels[2].Journal.Entries[0].Text != "罗伊答应帮我" {
		t.Fatalf("公开经历错误：%+v", rels)
	}
	diaries := saved.NPCDiaries.Data
	if len(diaries) != 2 || diaries["海伦"].Summary != "怀疑她" || diaries["海伦"].Entries[0].Text != "我仍不信她" || diaries["罗伊"].Entries[0].Text != "我愿意帮她" {
		t.Fatalf("私人日记错误：%+v", diaries)
	}
	visible, _ := json.Marshal([]any{saved, events})
	for _, hidden := range []string{"我仍不信她", "怀疑她", "绝不能公开", "我愿意帮她"} {
		if strings.Contains(string(visible), hidden) {
			t.Fatalf("公开响应泄露：%s", hidden)
		}
	}
}

func TestRelationSubjectsSkipDeadBotAndAlreadyRecorded(t *testing.T) {
	card := models.CharacterCard{Name: "艾米"}
	card.Stats.Data.HP = 5
	card.SocialRelations.Data = []models.SocialRelation{{Name: "海伦", Journal: &models.RelationJournal{Entries: []models.RelationEntry{{SessionID: 31}}}}, {Name: "罗伊"}}
	session := makeTestSession(31, 1, card)
	dead := card
	dead.WoundState = "dead"
	session.Players = append(session.Players, models.SessionPlayer{UserID: 2, CharacterCard: dead}, models.SessionPlayer{UserID: 3, CharacterCard: card})
	got := relationSubjects(session, 3)
	if len(got) != 1 || got[0].Name != "罗伊" || got[0].New {
		t.Fatalf("候选过滤错误：%+v", got)
	}
}

func TestRelationUpdatesPrivateFailureKeepsPublicAndPreviousDiary(t *testing.T) {
	initEndSessionTestDB(t)
	if err := models.DB.AutoMigrate(&models.SessionNPC{}); err != nil {
		t.Fatal(err)
	}
	card := models.CharacterCard{ID: 7, Name: "艾米"}
	card.Stats.Data.HP = 8
	card.SocialRelations.Data = []models.SocialRelation{sr("海伦", "旧友", "原备注")}
	card.NPCDiaries.Data = map[string]models.RelationJournal{"海伦": {Summary: "旧日记"}}
	session := makeTestSession(5, 1, card)
	fake := archiveFake(`{"records":[{"id":1,"entry":"共同经历"}]}`, `invalid`)
	updates := prepareRelationUpdates(t.Context(), testArchive(fake), session, relationSubjects(session, 0))
	applyRelationUpdates(&session.Players[0], updates[card.ID])
	got := session.Players[0].CharacterCard
	r := got.SocialRelations.Data[0]
	if r.Note != "原备注" || r.Journal == nil || r.Journal.Entries[0].Text != "共同经历" || got.NPCDiaries.Data["海伦"].Summary != "旧日记" {
		t.Fatalf("私人请求失败不应影响公开经历或旧日记：%+v", got)
	}
}

func TestRelationJournalUsesSiteLimits(t *testing.T) {
	initSiteSettingTestDB(t)
	if err := models.DB.AutoMigrate(&models.SessionNPC{}); err != nil {
		t.Fatal(err)
	}
	limits := models.RelationJournalLimits{
		EntryLimit: 2, KeepRecent: 1,
		Note:    models.JournalTextLimit{Target: 1, Max: 2},
		Entry:   models.JournalTextLimit{Target: 3, Max: 4},
		Summary: models.JournalTextLimit{Target: 5, Max: 6},
		Draft:   models.JournalTextLimit{Target: 7, Max: 8},
	}
	card := models.CharacterCard{ID: 7, Name: "甲"}
	card.Stats.Data.HP = 5
	old := models.RelationJournal{Entries: []models.RelationEntry{{SessionID: 1, Text: "早期"}, {SessionID: 2, Text: "后来"}}}
	card.SocialRelations.Data = []models.SocialRelation{{Name: "海伦", Journal: &old}, {Name: "乙"}}
	card.NPCDiaries.Data = map[string]models.RelationJournal{"海伦": old}
	session := makeTestSession(3, 1, card)
	fake := archiveFake(
		`{"records":[{"card_id":7,"npc_name":"海伦","entry":"一二三四五六七八"},{"card_id":7,"npc_name":"乙","entry":"一二三四五六七八九"}]}`,
		`{"records":[{"id":1,"note":"超长了","entry":"新的经历"},{"id":2,"entry":"这条过长了"}]}`,
		`{"records":[{"id":1,"entry":"新的私记"}]}`,
		`{"summary":"一二三四五六"}`, `{"summary":"一二三四五六七"}`,
	)
	a := testArchive(fake)
	a.players = session.Players
	if err := models.SetSiteSetting(models.RelationJournalLimitsKey, limits.SettingValue()); err != nil {
		t.Fatal(err)
	}
	a.extractDiaries(t.Context(), a.prefix)
	if drafts := a.drafts[7]; len(drafts) != 1 || drafts["海伦"] != "一二三四五六七八" {
		t.Fatalf("草稿未使用配置的字符上限：%v", drafts)
	}
	updates := prepareRelationUpdates(t.Context(), a, session, relationSubjects(session, 0))[7]
	u := updates["海伦"]
	if len(updates) != 1 || u.Note != "" || u.Journal == nil || u.Journal.Summary != "一二三四五六" || len(u.Journal.Entries) != 1 || u.Journal.Entries[0].Text != "新的经历" {
		t.Fatalf("公开关系未按阈值过滤或压缩：%+v", updates)
	}
	if u.Diary == nil || u.Diary.Summary != "" || len(u.Diary.Entries) != 3 || u.Diary.Entries[2].Text != "新的私记" {
		t.Fatalf("私记摘要超长应保留全部原文：%+v", u.Diary)
	}
	for i, prompt := range []string{fmt.Sprintf(extractDiaryPrompt, 7), fmt.Sprintf(relationJournalPrompt, 1, 3), fmt.Sprintf(npcDiaryPrompt, 3), fmt.Sprintf(journalCompactPrompt, 5), fmt.Sprintf(journalCompactPrompt, 5)} {
		assertArchivePrefix(t, fake, i, a.prefix)
		if !strings.Contains(fake.recordedMessages[i][len(a.prefix)].Content, prompt) {
			t.Fatalf("请求 %d 的末尾指令没有使用目标字数", i)
		}
	}
}

func TestRelationJournalCompaction(t *testing.T) {
	fake := archiveFake(`{"summary":"新摘要"}`, `{"summary":" "}`, `invalid`)
	w := relationWriter{testArchive(fake), &models.GameSession{}, models.DefaultRelationJournalLimits()}
	journal := &models.RelationJournal{Summary: "旧摘要"}
	for i := 1; i <= w.limits.EntryLimit; i++ {
		w.session.ID = uint(i)
		journal = w.appendEntry(t.Context(), journal, fmt.Sprintf("往事%d", i))
	}
	if len(fake.recordedMessages) != 0 {
		t.Fatal("未超过阈值不应压缩")
	}
	w.session.ID++
	got := w.appendEntry(t.Context(), journal, "新经历")
	if got.Summary != "新摘要" || len(got.Entries) != w.limits.KeepRecent || got.Entries[0].Text != "往事7" || got.Entries[1].Text != "往事8" || got.Entries[2].Text != "新经历" {
		t.Fatalf("未保留最近原文：%+v", got)
	}
	assertArchivePrefix(t, fake, 0, w.prefix)
	input := fake.recordedMessages[0][1].Content
	if !strings.Contains(input, "旧摘要") || !strings.Contains(input, "往事6") || strings.Contains(input, "往事7") || strings.Contains(input, "新经历") {
		t.Fatalf("压缩范围错误：%s", input)
	}
	for range 2 {
		got = w.appendEntry(t.Context(), journal, "新经历")
		if got.Summary != "旧摘要" || len(got.Entries) != w.limits.EntryLimit+1 || !slices.Equal(got.Entries[:w.limits.EntryLimit], journal.Entries) || got.Entries[w.limits.EntryLimit].Text != "新经历" {
			t.Fatalf("压缩失败丢失了原文：%+v", got)
		}
	}
}
