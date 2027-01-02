package agent

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/llm"
)

func TestSourceGuidePrivacy(t *testing.T) {
	g := GameContext{Session: models.GameSession{Scenario: models.Scenario{Name: "雾港", SourceBacked: true}}}
	g.Session.Scenario.Content.Data.PlaythroughOutline = "不应展示大纲"
	source := &models.StorySource{Header: models.ScenarioSource{PrimaryPath: `私藏".md`, Excerpt: "私藏</excerpt><debug>"}}
	source.Header.EndingSAN.Data = []models.EndingSAN{{Name: "私藏结局", Sign: -1, Expression: "1D4"}}
	source.Header.Reward.Data = &models.ScenarioReward{Name: "私藏物品", Type: "tome"}
	file := models.ScenarioSourceFile{Path: source.Header.PrimaryPath, LineCount: 42}
	file.Headings.Data = []models.SourceHeading{{Line: 12, Title: "私藏章节"}}
	source.Files = []models.ScenarioSourceFile{file}
	head := buildKPHead(g, "主持", source)
	if len(head) != 3 || !reflect.DeepEqual(head, buildKPHead(g, "主持", source)) {
		t.Fatal("目录应稳定出现在第三条消息中")
	}
	guide := head[2].Content
	for _, want := range []string{"12: 私藏章节", "私藏结局", "-1D4", "私藏物品", "私藏&quot;.md", "&lt;debug&gt;"} {
		if !strings.Contains(guide, want) {
			t.Errorf("目录缺少 %q：%s", want, guide)
		}
	}
	if strings.Contains(guide, "不应展示大纲") || strings.Contains(guide, "<debug>") || strings.Contains(guide, "<endings>") {
		t.Fatal("原文目录不应含预设走法或未转义原文")
	}
	for _, tool := range []ToolCallType{ToolReadStory, ToolReadStoryImage, ToolListStoryFiles, ToolGrepStory} {
		t.Run(string(tool), func(t *testing.T) {
			lookup := ckCall("查", string(tool), `{"path":"私藏图片"}`)
			begin := ckCall("开场", "begin_scene", `{"direction":"私藏指令"}`)
			private := "私藏回执"
			outcome := toolOutcome{result: private}
			if tool == ToolReadStoryImage {
				outcome.reject = private
			}
			history := []llm.ChatMessage{
				ckAssistant(lookup), ckTool(lookup.ID, renderDirectorToolResult(lookup, outcome)),
				ckAssistant(begin), ckTool(begin.ID, renderDirectorToolResult(begin, toolOutcome{result: "已开启"})),
				{Role: "assistant", Content: "<scene>公开的潮声</scene>", Reasoning: "私藏推理", ReasoningBlocks: []llm.ReasoningBlock{{Text: private}}},
			}
			turns := []models.TranscriptTurn{{Messages: llmMsgsToTranscript(history)}}
			archive := directorArchive{prefix: append(head, history...)}
			archive.prefix[4].Files = []llm.FileInput{{Data: []byte(private)}}
			for _, msgs := range [][]llm.ChatMessage{directorSummaryFormat.messages(&ContextManager{head: head}, turns), archive.forSettlement().prefix} {
				assertValidToolSequence(t, llmMsgsToTranscript(msgs))
				b, err := json.Marshal(msgs)
				if err != nil || strings.Contains(string(b), "私藏") || !strings.Contains(string(b), "公开的潮声") || len(msgs[4].Files) > 0 || isToolRejected(msgs[4].Content) != (outcome.reject != "") {
					t.Fatalf("摘要或结算副本未隔离资料，或丢失正文与回执状态：%s %v", b, err)
				}
			}
			if archive.prefix[3].ToolCalls[0].Arguments != lookup.Arguments || len(archive.prefix[4].Files) != 1 || !strings.Contains(head[2].Content, "私藏") {
				t.Fatal("归档不能改写正在使用的原文和历史")
			}
			later := []llm.ChatMessage{{Role: "user", Content: directorSummaryFormat.wrap(turns, "已经发生的事")}, {Role: "assistant", Reasoning: private}}
			redactKeeperContext(later)
			if later[1].Reasoning != "" {
				t.Fatal("查阅原文的记录被压缩后仍应剔除后续推理")
			}
		})
	}
}

func TestSourceSANSettlement(t *testing.T) {
	initEndSessionTestDB(t)
	uid := newEndSessionUser(t, "settlement")
	for i, tc := range []struct {
		name string
		sign int
		expr string
		want int
	}{{"私藏失败", -1, "7", 43}, {"私藏零值", 1, "0", 50}, {"私藏成功", 1, "80", 90}} {
		card := newEndSessionCard(t, strings.TrimPrefix(tc.name, "私藏"), models.CharacterStats{MaxHP: 10, HP: 10, MaxSAN: 90, SAN: 50, POW: 50, Luck: 99}, nil)
		session := makeTestSession(uint(701+i), uid, *card)
		session.Scenario.SourceBacked = true
		var ended bool
		var outbox []Output
		actx := newEndGameActionContext(session.ID, session.Players, &ended, &outbox)
		actx.GCtx.Session.Scenario.SourceBacked = true
		actx.source = &models.StorySource{}
		actx.source.Header.EndingSAN.Data = []models.EndingSAN{{Name: tc.name, Sign: tc.sign, Expression: tc.expr}}
		if rule, reject := actx.endingSAN(ToolCall{EndSummary: tc.name}); reject != "" || rule.Expression != "" {
			t.Fatal("不得从总结猜测奖惩")
		}
		call := ToolCall{Win: new(false), EndingName: "+99", Settlement: []PlayerSettlement{{CharacterName: card.Name, Score: new(50)}}}
		res := endGameAction{}.Execute(call, actx)
		if !isToolRejected(res[0].Result) || ended || len(outbox) > 0 || actx.GCtx.Session.Status != models.SessionStatusPlaying {
			t.Fatal("非法奖惩须在所有副作用前拒绝")
		}
		rule, reason := actx.endingSAN(ToolCall{EndingName: tc.name})
		if reason != "" || rule.Name != "" || rule.Expression != tc.expr {
			t.Fatalf("结算规则错误：%+v %s", rule, reason)
		}
		events, err := settleSession(t.Context(), session, nil, false, nil, rule, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range events {
			if strings.Contains(event.Detail, "私藏") {
				t.Fatal("事件泄露奖惩名")
			}
		}
		var saved models.CharacterCard
		if err := models.DB.First(&saved, card.ID).Error; err != nil || saved.Stats.Data.SAN != tc.want {
			t.Fatalf("理智结算为 %d，期望 %d：%v", saved.Stats.Data.SAN, tc.want, err)
		}
	}
}

func TestSourceOnlyCreatesNewNPCsAndExplicitClocks(t *testing.T) {
	initAgentTestDB(t)
	actx := eventTestActx(nil)
	actx.GCtx.Session.Scenario.SourceBacked = true
	for _, wound := range []string{"major", "dead"} {
		npc := models.SessionNPC{SessionID: actx.GCtx.Session.ID, Name: wound, WoundState: wound}
		npc.Stats.Data = map[string]int{"HP": 1}
		if err := models.DB.Create(&npc).Error; err != nil {
			t.Fatal(err)
		}
		res := createNPCAction{}.Execute(ToolCall{CharCard: &NPCCard{Name: wound, Stats: map[string]int{"HP": 10}}}, actx)
		if !isToolRejected(res[0].Result) {
			t.Fatal("重建已有 NPC 不能重置伤势")
		}
		var after models.SessionNPC
		if err := models.DB.First(&after, npc.ID).Error; err != nil || after.WoundState != wound || after.Stats.Data["HP"] != 1 {
			t.Fatal("伤势被改写")
		}
	}
	clock := ToolCall{ClockName: "守夜", ClockMax: 4}
	if result := (updateClockAction{}).Execute(clock, actx); !isToolRejected(result[0].Result) || len(actx.GCtx.Session.Clocks.Data) > 0 {
		t.Fatal("未声明可见性不应默认公开")
	}
	clock.ClockVisible = new(false)
	result := updateClockAction{}.Execute(clock, actx)
	if len(result[0].Events) != 0 || len(actx.GCtx.Session.Clocks.Data) != 1 || actx.GCtx.Session.Clocks.Data[0].Visible {
		t.Fatal("私有时钟不应产生公开事件")
	}
}
