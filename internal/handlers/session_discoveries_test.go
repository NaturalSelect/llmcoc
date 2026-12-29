package handlers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/agent"
)

func TestPlayingRoomOmitsScenarioSecrets(t *testing.T) {
	room := models.GameSession{Status: models.SessionStatusPlaying}
	room.Scenario.Content.Data = models.ScenarioContent{
		Intro: "清晨的山路", Scenes: []models.SceneData{{ID: "gate", Name: "山坡与暗道"}},
		Clues:    []models.ClueData{{Summary: "凶手的戒指"}},
		Handouts: []models.ScenarioHandout{{Code: "HO1", PublicHook: "赶路的医生", Secret: "密令"}},
	}
	if err := room.Scenario.EncodeData(); err != nil {
		t.Fatal(err)
	}
	player := room
	prepareSessionPreview(&player, false)
	if len(player.Scenario.Data.Data) != 0 || len(player.Scenario.Content.Data.Scenes) != 0 || len(player.Scenario.Content.Data.Clues) != 0 {
		t.Fatal("房间快照不应附带场景原名、未发现线索或原始模组")
	}
	c := player.Scenario.Content.Data
	if c.Intro != "清晨的山路" || len(c.Handouts) != 1 || c.Handouts[0].PublicHook != "赶路的医生" || c.Handouts[0].Secret != "" {
		t.Fatal("公开预览或身份卡可见性错误")
	}
	prepareSessionPreview(&room, true)
	if len(room.Scenario.Content.Data.Scenes) != 1 || room.Scenario.Content.Data.Handouts[0].Secret != "密令" {
		t.Fatal("预览不应修改管理员的原始模组")
	}
}

func TestFloor_DiscoveriesAndEndingWaitForPublicScene(t *testing.T) {
	initTestDB(t)
	sid, alice, bob := seedTwoPlayerSession(t, "甲", "乙")
	old := models.SessionClue{SessionID: sid, Title: "印章", Content: "旧印泥"}
	models.DB.Create(&old)
	models.DB.Model(&models.SessionPlayer{}).Where("session_id = ?", sid).Updates(map[string]any{"location": "前厅", "llm_note": "守秘人私记"})

	ready, release := make(chan struct{}), make(chan struct{})
	runner := &fakeRunner{}
	committed, end := make(chan struct{}), make(chan struct{})
	var cardID uint
	runner.run = func(_ context.Context, g agent.GameContext) (agent.RunOutput, error) {
		for i := range g.Session.Players {
			p := &g.Session.Players[i]
			if p.UserID == bob {
				cardID = p.CharacterCardID
				p.Location = "暗室"
				models.DB.Model(p).Update("location", p.Location)
				p.CharacterCard.Inventory.Data = []models.Item{{Name: "铜盒", Count: 1}}
				p.CharacterCard.Stats.Data.SAN = 17
				p.CharacterCard.Stats.Data.HP = 2
				p.CharacterCard.DailySanLoss = 4
				p.CharacterCard.MadnessSymptom = "恐惧镜子"
				p.CharacterCard.WoundState = "major"
				models.DB.Save(&p.CharacterCard)
			}
		}
		models.DB.Model(&old).Updates(map[string]any{"content": "相同的印章", "source": "暗室"})
		models.DB.Create(&models.SessionClue{SessionID: sid, Title: "暗室入口", Content: "墙后"})
		models.DB.Create(&models.SessionClue{SessionID: sid, UserID: &alice, Title: "队员笔记"})
		models.DB.Create(&models.SessionNPC{SessionID: sid, Name: "看守者", Location: "暗室"})
		publish(t, g, agent.RoundOutputs{Floor: 1, Events: []models.GameEvent{
			{Type: "dice", Hidden: true}, {Type: "clue", Name: "印章", Detail: "相同的印章"},
			{Type: "dice", Character: "乙", Skill: "理智", Roll: 87, Result: "失败"}, {Type: "dice", Expr: "1D4", Roll: 4},
			{Type: "stat", Character: "乙", Field: "san"},
		}})
		publish(t, g, agent.RoundOutputs{Floor: 1, Events: []models.GameEvent{{Type: "location", Character: "乙", Location: "暗室"}}})
		publish(t, g, agent.RoundOutputs{Floor: 1, Items: []agent.Output{{Kind: agent.OutputKP, VisibleTo: []uint{alice}, Text: "甲的密讯"}}})
		publish(t, g, agent.RoundOutputs{Floor: 1, Events: []models.GameEvent{{Type: "item", Name: "铜盒"}}})
		g.SceneToken("墙后")
		models.DB.Model(&models.GameSession{}).Where("id = ?", sid).Update("status", models.SessionStatusEnded)
		models.DB.Model(&models.CharacterCard{}).Where("id = ?", cardID).Update("backstory", "结局后的经历")
		close(ready)
		<-release
		publish(t, g, agent.RoundOutputs{Floor: 1, Items: []agent.Output{{Kind: agent.OutputScene, Text: "暗室里的铜盒盖着同样的印章。"}}})
		close(committed)
		<-end
		publish(t, g, agent.RoundOutputs{Floor: 1, Items: []agent.Output{{Kind: agent.OutputKP, Text: "故事落幕。", Ended: true}}, Events: []models.GameEvent{{Type: "coins", Amount: 67}}})
		return agent.RunOutput{Ended: true, Messages: 3}, nil
	}
	h := NewSessionHandlers(runner)
	tap := tapRoom(t, sid)
	viewer := sessionTableRouter(bob, "mp_user2", "user")
	viewer.GET("/characters/:id", withAuth(bob, "mp_user2", "user"), GetCharacter)
	get := func(path string, code int) string {
		t.Helper()
		w := httptest.NewRecorder()
		viewer.ServeHTTP(w, jsonReq("GET", path, nil))
		if w.Code != code {
			t.Errorf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	base := "/sessions/" + itoa(sid)
	hub := hubFor(sid)
	since := hub.Seq()
	decodeChatAccepted(t, postKPTurn(hostRouter(t, h, sid), sid))
	<-ready
	tap.waitCount("message_new", 2)
	room, board := get(base, 200), get(base+"/handbook", 200)
	messages := get(base+"/messages", 200)
	card := get("/characters/"+itoa(cardID), 200)
	get(base+"/debrief", http.StatusBadRequest)
	if !strings.Contains(room, `"status":"playing"`) || !strings.Contains(room, "前厅") || !strings.Contains(board, "旧印泥") || !strings.Contains(board, "队员笔记") || strings.Contains(messages, `"kind":"event"`) {
		t.Error("等待正文时应保留上一版位置和线索，只显示队员笔记，不公开骰点或暗骰提示")
	}
	for _, pending := range []string{`"san":17`, `"hp":2,`, `"daily_san_loss":4`, `"wound_state":"major"`, "恐惧镜子", "1D4"} {
		if strings.Contains(room+board+card+messages, pending) {
			t.Errorf("定稿前泄露结算 %q", pending)
		}
	}
	for _, secret := range []string{"暗室", "铜盒", "看守者", "相同的印章", "守秘人私记", "甲的密讯", "故事落幕", "结局后的经历", `"type":"coins"`} {
		if strings.Contains(room+board+messages+card, secret) {
			t.Errorf("重连时提前公开 %q", secret)
		}
	}
	if inFlight := loadMessages(t, sid); len(inFlight) != 2 || inFlight[1].Status != models.MessageStatusPending || inFlight[1].Content != "" {
		t.Errorf("定稿前不能写入发现和结算：%+v", inFlight)
	}
	sub, replay, gap := hub.SubscribeFor(since, bob, false)
	hub.Unsubscribe(sub)
	var kinds []models.MessageKind
	for _, ev := range replay {
		if ev.Type == "message_new" {
			kinds = append(kinds, eventMessage(ev).Kind)
		}
	}
	if gap || !equalKinds(kinds, []models.MessageKind{models.MessageKindWriter}) {
		t.Errorf("另一位玩家的重连回放只能有正文占位：%v", kinds)
	}
	close(release)
	<-committed
	room, board = get(base, 200), get(base+"/handbook", 200)
	messages = get(base+"/messages", 200)
	card = get("/characters/"+itoa(cardID), 200)
	if !strings.Contains(room, `"san":17`) || !strings.Contains(card, `"hp":2,`) || !strings.Contains(card, "恐惧镜子") || !strings.Contains(messages, "1D4") {
		t.Error("定稿后人物卡与消息应公开理智、伤势和骰点")
	}
	if !strings.Contains(room, "暗室") || !strings.Contains(board, "相同的印章") || !strings.Contains(card, "铜盒") || !strings.Contains(messages, "暗室里的铜盒") {
		t.Error("场景提交后应立即公开这一拍的发现")
	}
	if !strings.Contains(room, `"status":"playing"`) || strings.Contains(messages, "甲的密讯") || strings.Contains(card, "结局后的经历") {
		t.Error("发布场景不能提前开放结局、复盘和其他玩家的密讯")
	}
	close(end)
	tap.waitCount("floor_end", 1)
	var order []string
	for _, e := range tap.got {
		switch e.Type {
		case "message_new":
			order = append(order, string(eventMessage(e).Kind))
		case "message_update":
			order = append(order, "done")
		case "session":
			if status, _ := sessionEventStatus(t, e); status == models.SessionStatusEnded {
				t.Error("周期尚未结束时不应广播结团")
			}
		}
	}
	if fmt.Sprint(order) != "[kp writer done event kp event]" {
		t.Fatalf("骰子、密讯、正文、发现、结束语与奖励顺序不正确：%v", order)
	}
	tap.next()
	if status, _ := sessionEventStatus(t, tap.got[len(tap.got)-1]); status != models.SessionStatusEnded {
		t.Error("周期结束后未通知结团")
	}
	records := loadMessages(t, sid)
	events := records[2].Meta.Data.Events
	if len(events) != 7 || !events[0].Hidden || events[1].Type != "clue" || events[2].Skill != "理智" || events[3].Expr != "1D4" || events[4].Field != "san" || events[5].Type != "location" || events[6].Type != "item" || records[4].Meta.Data.Events[0].Type != "coins" {
		t.Errorf("发现或结算重复、遗漏或乱序：%+v", events)
	}
	board = get(base+"/handbook", 200)
	card = get("/characters/"+itoa(cardID), 200)
	if !strings.Contains(card, "结局后的经历") || !strings.Contains(board, "相同的印章") || !strings.Contains(board, "暗室入口") || !strings.Contains(board, "看守者") || !strings.Contains(get(base, 200), "暗室") || !strings.Contains(card, "铜盒") {
		t.Error("结团后手册、位置和物品应展示最新值")
	}
}

func TestFloor_DiscoveriesFollowDirectAsk(t *testing.T) {
	initTestDB(t)
	sid, alice, bob := seedTwoPlayerSession(t, "甲", "乙")
	ask := &agent.AskResult{UserIDs: []uint{alice}, Names: []string{"甲"}, Question: "信封背面有半枚红印。"}
	runner := &fakeRunner{run: func(_ context.Context, g agent.GameContext) (agent.RunOutput, error) {
		publish(t, g, agent.RoundOutputs{Floor: 1, Events: []models.GameEvent{{Type: "dice", Skill: "侦查", Roll: 18}, {Type: "clue", Name: "红印"}}})
		publish(t, g, agent.RoundOutputs{Floor: 1, Items: []agent.Output{{Kind: agent.OutputAsk, Text: ask.Question, Ask: ask}}})
		return agent.RunOutput{Messages: 1, Ask: ask}, nil
	}}
	h := NewSessionHandlers(runner)
	tap := tapRoom(t, sid)
	decodeChatAccepted(t, postKPTurn(hostRouter(t, h, sid), sid))
	tap.waitCount("floor_end", 1)
	msgs := loadMessages(t, sid)
	if len(msgs) != 2 || msgs[0].Kind != models.MessageKindAsk || msgs[0].Content != ask.Question || msgs[1].Kind != models.MessageKindEvent || len(msgs[1].Meta.Data.Events) != 2 || msgs[1].Meta.Data.Events[0].Roll != 18 || msgs[1].Meta.Data.Events[1].Name != "红印" {
		t.Fatalf("应直接点名交代发现，再发线索，不补写正文：%+v", msgs)
	}
	if ids := getMessageIDs(t, h, bob, sid); len(ids) != 2 || ids[0] != msgs[0].ID || ids[1] != msgs[1].ID {
		t.Errorf("未点名玩家也应按顺序看到交接和记录：%v", ids)
	}
	if sp := loadSpotlight(t, sid); sp == nil || len(sp.UserIDs) != 1 || sp.UserIDs[0] != alice {
		t.Errorf("只有被点名的调查员能回应：%+v", sp)
	}
}

func TestFloor_EncounterAndClocksFollowPublicAction(t *testing.T) {
	initTestDB(t)
	sid, alice, _ := seedTwoPlayerSession(t, "甲", "乙")
	ask := &agent.AskResult{UserIDs: []uint{alice}, Names: []string{"甲"}, Question: "他拔出了刀。"}
	runner := &fakeRunner{run: func(_ context.Context, g agent.GameContext) (agent.RunOutput, error) {
		var state models.GameSession
		state.ID = sid
		state.ChaseState.Data = &models.ChaseState{Active: true, Round: 1}
		state.Clocks.Data = []models.SessionClock{{Name: "拦截", Current: 1, Max: 2, Visible: true}}
		if err := models.DB.Model(&state).Select("chase_state", "clocks").Updates(&state).Error; err != nil {
			t.Error(err)
		}
		publish(t, g, agent.RoundOutputs{Floor: 1, Events: []models.GameEvent{{Type: "chase"}, {Type: "clock"}}})
		if board := buildHandbook(state, alice, false); board.Chase != nil || len(board.Clocks) != 0 {
			t.Error("公开追逐前手册不应显示追逐和时钟")
		}
		publish(t, g, agent.RoundOutputs{Floor: 1, Items: []agent.Output{{Kind: agent.OutputKP, Text: "他沿河堤跑了起来。"}}})
		state.ChaseState.Data = nil
		state.CombatState.Data = &models.CombatState{Active: true, Round: 1}
		state.Clocks.Data[0].Current = 2
		if err := models.DB.Model(&state).Select("chase_state", "combat_state", "clocks").Updates(&state).Error; err != nil {
			t.Error(err)
		}
		publish(t, g, agent.RoundOutputs{Floor: 1, Events: []models.GameEvent{{Type: "chase"}, {Type: "clock"}, {Type: "combat"}}})
		if board := buildHandbook(state, alice, false); board.Chase == nil || board.Combat != nil || len(board.Clocks) != 1 || board.Clocks[0].Current != 1 {
			t.Error("交战前应仍显示上一拍的追逐和时钟")
		}
		publish(t, g, agent.RoundOutputs{Floor: 1, Items: []agent.Output{{Kind: agent.OutputAsk, Text: ask.Question, Ask: ask}}})
		if board := buildHandbook(state, alice, false); board.Chase != nil || board.Combat == nil || len(board.Clocks) != 1 || board.Clocks[0].Current != 2 {
			t.Error("交出发言权前应公开新战斗和时钟")
		}
		return agent.RunOutput{Messages: 2, Ask: ask}, nil
	}}
	tap := tapRoom(t, sid)
	decodeChatAccepted(t, postKPTurn(hostRouter(t, NewSessionHandlers(runner), sid), sid))
	tap.waitCount("floor_end", 1)
	var order []string
	for _, ev := range tap.got {
		switch ev.Type {
		case "message_new":
			order = append(order, string(eventMessage(ev).Kind))
		case "handbook_update", "encounter_update", "floor_end":
			order = append(order, ev.Type)
		}
	}
	if fmt.Sprint(order) != "[kp event handbook_update encounter_update ask event handbook_update encounter_update floor_end]" {
		t.Errorf("遭遇和手册刷新顺序错误：%v", order)
	}
}

func TestFloor_DiscoveriesAdvanceAcrossHostStop(t *testing.T) {
	initTestDB(t)
	sid, _, _ := seedTwoPlayerSession(t, "甲", "乙")
	nextReady, finish := make(chan struct{}), make(chan struct{})
	runner := &fakeRunner{}
	runner.run = func(_ context.Context, g agent.GameContext) (agent.RunOutput, error) {
		if g.KPFloor == agent.KPFloorOpening {
			models.DB.Create(&models.SessionClue{SessionID: sid, Title: "刻痕"})
			publish(t, g, agent.RoundOutputs{Floor: 1, Events: []models.GameEvent{{Type: "clue", Name: "刻痕"}}})
			g.SceneToken("门上有")
			return agent.RunOutput{Stop: agent.StopHostStop}, nil
		}
		models.DB.Create(&models.SessionClue{SessionID: sid, Title: "门后的人"})
		publish(t, g, agent.RoundOutputs{Floor: 2, Events: []models.GameEvent{{Type: "clue", Name: "门后的人"}}})
		close(nextReady)
		<-finish
		publish(t, g, agent.RoundOutputs{Floor: 2, Items: []agent.Output{{Kind: agent.OutputKP, Text: "门后站着一个人。"}}})
		return agent.RunOutput{Messages: 1}, nil
	}
	h := NewSessionHandlers(runner)
	tap := tapRoom(t, sid)
	router := hostRouter(t, h, sid)
	decodeChatAccepted(t, postKPTurn(router, sid))
	tap.waitCount("floor_end", 1)
	decodeChatAccepted(t, postKPTurn(router, sid))
	<-nextReady
	room := models.GameSession{ID: sid}
	var clues []models.SessionClue
	models.DB.Where("session_id = ?", sid).Order("id ASC").Find(&clues)
	if view := visibleSession(&room); view != nil {
		clues = view.visibleClues(clues)
	}
	if len(clues) != 1 || clues[0].Title != "刻痕" {
		t.Error("打断后只能看到已交付的旧周期发现，新周期的发现仍应隐藏")
	}
	close(finish)
	tap.waitCount("floor_end", 2)
	if visibleSession(&room) != nil {
		t.Error("周期结束后不应保留快照")
	}
}

func TestFloor_DiscoveriesSurviveInterruptedDelivery(t *testing.T) {
	for _, stop := range []agent.StopReason{agent.StopHostStop, agent.StopStall, agent.StopError} {
		t.Run(string(stop), func(t *testing.T) {
			initTestDB(t)
			sid, _, _ := seedTwoPlayerSession(t, "甲", "乙")
			runner := &fakeRunner{}
			runner.run = func(_ context.Context, g agent.GameContext) (agent.RunOutput, error) {
				publish(t, g, agent.RoundOutputs{Floor: 1, Events: []models.GameEvent{{Type: "clue", Name: "印章"}, {Type: "dice", Roll: 73}}})
				if len(loadMessages(t, sid)) != 0 {
					t.Error("尚未公开叙述就发出了线索")
				}
				if stop == agent.StopError {
					return agent.RunOutput{}, errors.New("director unavailable")
				}
				return agent.RunOutput{Stop: stop}, nil
			}
			tap := tapRoom(t, sid)
			decodeChatAccepted(t, postKPTurn(hostRouter(t, NewSessionHandlers(runner), sid), sid))
			tap.waitCount("floor_end", 1)
			msgs := loadMessages(t, sid)
			if len(msgs) != 1 || msgs[0].Kind != models.MessageKindEvent || len(msgs[0].Meta.Data.Events) != 2 || msgs[0].Meta.Data.Events[0].Name != "印章" || msgs[0].Meta.Data.Events[1].Roll != 73 {
				t.Fatalf("中断时应保留一次已登记的发现：%+v", msgs)
			}
			end := tap.ofType("floor_end")[0]
			if eventField(end, "messages") != 0 || eventField(end, "reason") != string(stop) {
				t.Error("单独的发现记录不应改变停滞或发言权判定")
			}
		})
	}
}
