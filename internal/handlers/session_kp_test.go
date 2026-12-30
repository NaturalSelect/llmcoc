package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/agent"
)

func publish(t *testing.T, gctx agent.GameContext, ro agent.RoundOutputs) {
	t.Helper()
	ro.Snapshot = gctx
	if err := gctx.Publish(ro); err != nil {
		t.Errorf("Publish: %v", err)
	}
}

func hostRouter(t *testing.T, h *SessionHandlers, sessionID uint) *gin.Engine {
	t.Helper()
	return makeTestRouter(h, sessionCreator(t, sessionID), "creator_mp")
}

// ── session start ────────────────────────────────────────────────────────────

func TestStartSession_WritesEmptySpotlightAndNoMessage(t *testing.T) {
	initTestDB(t)
	sessID, ownerID := setupLobbySession(t)
	cardID := seedCard(t, ownerID, "Card")
	models.DB.Create(&models.SessionPlayer{SessionID: sessID, UserID: ownerID, CharacterCardID: cardID})

	w := httptest.NewRecorder()
	sessionCRUDRouter(ownerID, "owner", "user").ServeHTTP(w, jsonReq("POST", "/sessions/"+itoa(sessID)+"/start", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}

	if sp := loadSpotlight(t, sessID); sp == nil || len(sp.UserIDs) != 0 || sp.Stop != "" {
		t.Errorf("spotlight = %+v, want empty (KP holds the floor)", sp)
	}
	if msgs := loadMessages(t, sessID); len(msgs) != 0 {
		t.Fatalf("start must not write any message, got %+v", msgs)
	}
}

// ── nextSpotlight ────────────────────────────────────────────────────────────

func TestNextSpotlight(t *testing.T) {
	t.Run("点名后交给被点名的人", func(t *testing.T) {
		next := nextSpotlight(agent.RunOutput{Ask: &agent.AskResult{UserIDs: []uint{3}, Names: []string{"丙"}, Question: "q"}})
		if len(next.UserIDs) != 1 || next.UserIDs[0] != 3 || next.Question != "q" || next.Stop != "" {
			t.Errorf("got %+v", next)
		}
	})
	t.Run("被强制结束时 KP 持有并记录原因", func(t *testing.T) {
		for _, stop := range []agent.StopReason{agent.StopHostStop, agent.StopLoop, agent.StopStall, agent.StopError, agent.StopContext} {
			next := nextSpotlight(agent.RunOutput{Stop: stop})
			if len(next.UserIDs) != 0 || next.Stop != string(stop) {
				t.Errorf("stop %q: got %+v", stop, next)
			}
		}
	})
	t.Run("既没点名也没有 Stop 时 KP 持有", func(t *testing.T) {
		if next := nextSpotlight(agent.RunOutput{}); len(next.UserIDs) != 0 || next.Stop != "" {
			t.Errorf("got %+v", next)
		}
	})
	t.Run("点名优先于 Stop", func(t *testing.T) {
		next := nextSpotlight(agent.RunOutput{Stop: agent.StopLoop, Ask: &agent.AskResult{UserIDs: []uint{1}}})
		if len(next.UserIDs) != 1 || next.Stop != "" {
			t.Errorf("got %+v", next)
		}
	})
}

// ── KPTurn ───────────────────────────────────────────────────────────────────

func TestKPTurn_OpeningWithNullSpotlight(t *testing.T) {
	initTestDB(t)
	sessionID, _, _ := seedTwoPlayerSession(t, "爱丽丝", "鲍勃") // Spotlight 为 NULL：按 KP 持有处理

	runner := &fakeRunner{run: askRun("q", []uint{1}, []string{"爱丽丝"})}
	h := NewSessionHandlers(runner)
	tap := tapRoom(t, sessionID)

	w := postKPTurn(hostRouter(t, h, sessionID), sessionID)
	if body := decodeChatAccepted(t, w); !body.FloorStarted {
		t.Fatalf("body: %s", w.Body.String())
	}
	tap.waitCount("floor_end", 1)

	got := runner.runCalls()[0]
	if got.KPFloor != agent.KPFloorOpening || len(got.PendingActions) != 0 {
		t.Errorf("opening context: floor=%q pending=%v", got.KPFloor, got.PendingActions)
	}
	if reason := eventField(tap.ofType("floor_start")[0], "reason"); reason != agent.KPFloorOpening {
		t.Errorf("floor_start reason = %v", reason)
	}
}

func TestKPTurn_HostContinueSkipsUnresponsiveAndKeepsSubmitted(t *testing.T) {
	initTestDB(t)
	sessionID, user1ID, user2ID := seedTwoPlayerSession(t, "爱丽丝", "鲍勃")
	setSpotlight(t, sessionID, &models.SpotlightState{
		UserIDs: []uint{user1ID, user2ID}, Names: []string{"爱丽丝", "鲍勃"}, Question: "你们怎么办？", Stop: "loop",
	})
	uid := user1ID
	models.DB.Create(&models.Message{SessionID: sessionID, UserID: &uid, Role: models.MessageRoleUser, Kind: models.MessageKindPlayer, Content: "早先的行动", Username: "爱丽丝"})
	models.DB.Create(&models.SessionTurnAction{SessionID: sessionID, Round: 1, UserID: user1ID, Username: "爱丽丝", ActionSummary: "我推门"})

	runner := &fakeRunner{run: askRun("你看到什么？", []uint{user1ID}, []string{"爱丽丝"})}
	h := NewSessionHandlers(runner)
	tap := tapRoom(t, sessionID)

	decodeChatAccepted(t, postKPTurn(hostRouter(t, h, sessionID), sessionID))
	tap.waitCount("floor_end", 1)

	got := runner.runCalls()[0]
	if got.KPFloor != agent.KPFloorHostContinue || got.LastStop != agent.StopLoop {
		t.Errorf("floor=%q lastStop=%q, want host_continue/loop", got.KPFloor, got.LastStop)
	}
	if len(got.SkippedNames) != 1 || got.SkippedNames[0] != "鲍勃" {
		t.Errorf("SkippedNames = %v, want [鲍勃]", got.SkippedNames)
	}
	if len(got.PendingActions) != 1 || got.PendingActions[0].Content != "我推门" {
		t.Errorf("PendingActions = %+v", got.PendingActions)
	}
	if n := countMessages(sessionID, models.MessageRoleUser); n != 2 {
		t.Errorf("user messages = %d, want the earlier one plus the submitted declaration", n)
	}
}

func TestKPTurn_OnlyHostOrAdmin(t *testing.T) {
	initTestDB(t)
	sessionID, user1ID, _ := seedTwoPlayerSession(t, "爱丽丝", "鲍勃")
	runner := &fakeRunner{}
	h := NewSessionHandlers(runner)

	if w := postKPTurn(makeTestRouter(h, user1ID, "mp_user1"), sessionID); w.Code != http.StatusForbidden {
		t.Fatalf("non-host player got %d, want 403", w.Code)
	}
	if len(runner.runCalls()) != 0 {
		t.Fatal("a rejected request must not start a floor")
	}

	adminID := seedUser(t, "root", models.RoleAdmin, 0, 3)
	runner.run = askRun("q", []uint{user1ID}, []string{"爱丽丝"})
	tap := tapRoom(t, sessionID)
	if w := postKPTurn(roomRouter(h, adminID, "root", "admin"), sessionID); w.Code != http.StatusAccepted {
		t.Fatalf("admin got %d: %s", w.Code, w.Body.String())
	}
	tap.waitCount("floor_end", 1)
}

func TestKPTurn_Rejections(t *testing.T) {
	initTestDB(t)
	sessionID, _, _ := seedTwoPlayerSession(t, "爱丽丝", "鲍勃")
	h := NewSessionHandlers(&fakeRunner{})
	r := hostRouter(t, h, sessionID)

	if w := postKPTurn(r, 9999); w.Code != http.StatusNotFound {
		t.Errorf("missing room got %d, want 404", w.Code)
	}
	if !beginSessionProcessing(sessionID) {
		t.Fatal("beginSessionProcessing failed")
	}
	if w := postKPTurn(r, sessionID); w.Code != http.StatusConflict {
		t.Errorf("while processing got %d, want 409", w.Code)
	}
	finishSessionProcessing(sessionID)

	models.DB.Model(&models.GameSession{}).Where("id = ?", sessionID).Update("status", models.SessionStatusLobby)
	if w := postKPTurn(r, sessionID); w.Code != http.StatusBadRequest {
		t.Errorf("lobby room got %d, want 400", w.Code)
	}
}

// ── floor: multi-round publishing ────────────────────────────────────────────

func TestFloor_KPDebugUpdateIsAdminOnly(t *testing.T) {
	initTestDB(t)
	sid, host := seedPlayingSession(t)
	hub := hubFor(sid)
	admin, _, _ := hub.SubscribeFor(0, 9, true)
	player, _, _ := hub.SubscribeFor(0, host, false)
	defer hub.Unsubscribe(admin)
	defer hub.Unsubscribe(player)
	h := NewSessionHandlers(&fakeRunner{run: func(_ context.Context, g agent.GameContext) (agent.RunOutput, error) {
		g.OnKeeperStateChange()
		return agent.RunOutput{}, nil
	}})
	before := hub.Seq()
	h.runOneFloor(t.Context(), &activeFloor{sessionID: sid}, kpSegment{})
	if len(player.ch) != 0 || len(admin.ch) != 1 || hub.Seq() != before {
		t.Fatal("调试更新只应通知管理员，不能占用房间消息序号")
	}
	if ev := <-admin.ch; ev.Type != "kp_debug_update" || ev.Seq != 0 || ev.Data != nil {
		t.Fatalf("只允许发送不带短笺的临时通知：%+v", ev)
	}
}

func TestFloor_PublishesToolEventsAfterPublicReply(t *testing.T) {
	initTestDB(t)
	sessionID, user1ID, _ := seedTwoPlayerSession(t, "爱丽丝", "鲍勃")

	from, to := 10, 7
	roundEvents := []models.GameEvent{
		{Type: "dice", Character: "爱丽丝", Skill: "侦查", Roll: 45, Level: "困难"},
		{Type: "dice", Hidden: true},
	}
	statEvents := []models.GameEvent{{Type: "stat", Character: "爱丽丝", Field: "hp", From: &from, To: &to}}
	runner := &fakeRunner{}
	runner.run = func(_ context.Context, gctx agent.GameContext) (agent.RunOutput, error) {
		publish(t, gctx, agent.RoundOutputs{Floor: 1, Round: 1, Events: statEvents})
		if len(loadMessages(t, sessionID)) != 0 {
			t.Error("只结算属性的轮次不能提前公开结果")
		}
		publish(t, gctx, agent.RoundOutputs{Floor: 1, Round: 2, Events: roundEvents, Items: []agent.Output{
			{Kind: agent.OutputKP, Text: "你发现了脚印。"},
		}})
		return agent.RunOutput{Messages: 1, Ask: &agent.AskResult{UserIDs: []uint{user1ID}, Names: []string{"爱丽丝"}, Question: "怎么办？"}}, nil
	}
	tap := tapRoom(t, sessionID)

	decodeChatAccepted(t, postKPTurn(hostRouter(t, NewSessionHandlers(runner), sessionID), sessionID))
	tap.waitCount("floor_end", 1)
	tap.waitCount("session", 2)

	got := fmt.Sprint(tap.persistentTypes())
	want := "[spotlight floor_start message_new message_new session spotlight floor_end session]"
	if got != want {
		t.Fatalf("events = %s, want %s", got, want)
	}

	msgs := loadMessages(t, sessionID)
	wantKinds := []models.MessageKind{models.MessageKindKP, models.MessageKindEvent}
	if !equalKinds(messageKinds(msgs), wantKinds) {
		t.Fatalf("stored kinds = %v, want %v", messageKinds(msgs), wantKinds)
	}
	for i, ev := range tap.ofType("message_new") {
		if eventMessage(ev).ID != msgs[i].ID {
			t.Error("广播与回放的顺序不一致")
		}
	}
	m := msgs[1]
	if m.Role != models.MessageRoleAssistant || m.Status != models.MessageStatusDone || m.Floor != 1 || m.Content != "" {
		t.Errorf("event message %d = role %s status %s floor %d content %q", m.ID, m.Role, m.Status, m.Floor, m.Content)
	}
	if meta := m.Meta.Data; meta == nil || len(meta.Events) != 3 || *meta.Events[0].From != 10 || *meta.Events[0].To != 7 || meta.Events[1].Roll != 45 || meta.Events[2] != (models.GameEvent{Type: "dice", Hidden: true}) {
		t.Errorf("属性、公开骰和暗骰应按工具顺序一起发布：%+v", meta)
	}
}

func TestRoundEventMessage_SkipsRoundsWithoutEvents(t *testing.T) {
	if _, ok := roundEventMessage(1, agent.RoundOutputs{Items: []agent.Output{{Kind: agent.OutputKP, Text: "x"}}}); ok {
		t.Fatal("round without events produced an event message")
	}
	if eventsTouchCards([]models.GameEvent{{Type: "dice"}, {Type: "time"}}) {
		t.Error("dice/time events should not refresh cards")
	}
	if !eventsTouchCards([]models.GameEvent{{Type: "dice"}, {Type: "item"}}) {
		t.Error("item event should refresh cards")
	}
}

func TestFloor_PlayerRelayKeepsSpotlightOnReconnect(t *testing.T) {
	initTestDB(t)
	sid, alice, bob := seedTwoPlayerSession(t, "爱丽丝", "鲍勃")
	setSpotlight(t, sid, &models.SpotlightState{UserIDs: []uint{alice}, Names: []string{"爱丽丝"}, Question: "钟还在走。"})
	ask := &agent.AskResult{UserIDs: []uint{bob}, Names: []string{"鲍勃"}}
	h := NewSessionHandlers(&fakeRunner{run: func(_ context.Context, g agent.GameContext) (agent.RunOutput, error) {
		publish(t, g, agent.RoundOutputs{Floor: 1, Items: []agent.Output{{Kind: agent.OutputAsk, Ask: ask}}})
		return agent.RunOutput{Messages: 1, Ask: ask}, nil
	}})
	tap := tapRoom(t, sid)
	r := makeTestRouter(h, alice, "mp_user1")
	decodeChatAccepted(t, postChat(r, sid, "「鲍勃，你听见几声？」"))
	tap.waitCount("floor_end", 1)
	msgs := loadMessages(t, sid)
	if len(msgs) != 2 || msgs[0].Kind != models.MessageKindPlayer || msgs[1].Kind != models.MessageKindAsk || msgs[1].Content != "" {
		t.Fatalf("同伴接话应保留空点名记录：%+v", msgs)
	}
	if meta := msgs[1].Meta.Data; meta == nil || meta.Ask == nil || len(meta.Ask.UserIDs) != 1 || meta.Ask.UserIDs[0] != bob || len(meta.Options) != 0 {
		t.Fatalf("接话对象或选项错误：%+v", meta)
	}
	status := getChatStatus(t, makeTestRouter(h, bob, "mp_user2"), sid)
	if status.Phase != "awaiting_me" || !status.Spotlight.AskedMe || status.Spotlight.Question != "" {
		t.Fatalf("重连后仍应等待鲍勃接话：%+v", status)
	}
	if w := postChat(r, sid, "我又说了一句"); w.Code != http.StatusForbidden {
		t.Fatalf("原发言者不应继续提交：%d", w.Code)
	}
}

func TestFloor_PublishesRoundsAsSeparateMessages(t *testing.T) {
	initTestDB(t)
	sessionID, user1ID, _ := seedTwoPlayerSession(t, "爱丽丝", "鲍勃")

	runner := &fakeRunner{}
	runner.run = func(_ context.Context, gctx agent.GameContext) (agent.RunOutput, error) {
		gctx.SceneToken("走廊")
		publish(t, gctx, agent.RoundOutputs{Floor: 1, Items: []agent.Output{{Kind: agent.OutputScene, Text: "**走廊**空无一人。", NSFW: true}}})
		publish(t, gctx, agent.RoundOutputs{Floor: 1, Round: 2, Steps: 2, ElapsedMs: 1200, Items: []agent.Output{
			{Kind: agent.OutputKP, Text: "你站在走廊里。", TimePoint: "1924-09-03T08:00"},
		}})
		gctx.SceneToken("")
		gctx.SceneReset()
		publish(t, gctx, agent.RoundOutputs{Floor: 1, Items: []agent.Output{{Kind: agent.OutputScene, Text: "门后有响动。"}}})
		publish(t, gctx, agent.RoundOutputs{Floor: 1, Round: 3, Steps: 1, ElapsedMs: 10, Items: []agent.Output{
			{Kind: agent.OutputAsk, Text: "你要开门吗？", Options: []string{"我推开门"}, Ask: &agent.AskResult{UserIDs: []uint{user1ID}, Names: []string{"爱丽丝"}, Question: "你要开门吗？"}},
		}})
		return agent.RunOutput{Messages: 4, Ask: &agent.AskResult{UserIDs: []uint{user1ID}, Names: []string{"爱丽丝"}, Question: "你要开门吗？"}}, nil
	}
	h := NewSessionHandlers(runner)
	tap := tapRoom(t, sessionID)

	decodeChatAccepted(t, postKPTurn(hostRouter(t, h, sessionID), sessionID))
	tap.waitCount("floor_end", 1)
	if len(tap.ofType("message_update")) != 1 || len(tap.ofType("writer_reset")) != 0 {
		t.Fatalf("无增量的场景只发一次定稿：%v", tap.types())
	}

	var news []models.MessageKind
	for _, ev := range tap.ofType("message_new") {
		news = append(news, eventMessage(ev).Kind)
	}
	wantKinds := []models.MessageKind{models.MessageKindWriter, models.MessageKindKP, models.MessageKindWriter, models.MessageKindAsk}
	if !equalKinds(news, wantKinds) {
		t.Fatalf("message_new kinds = %v, want %v", news, wantKinds)
	}

	msgs := loadMessages(t, sessionID)
	if !equalKinds(messageKinds(msgs), wantKinds) {
		t.Fatalf("stored kinds = %v, want %v", messageKinds(msgs), wantKinds)
	}
	for _, m := range msgs {
		if m.Floor != 1 || m.Status != models.MessageStatusDone || m.Role != models.MessageRoleAssistant {
			t.Errorf("message %d: floor=%d status=%s role=%s", m.ID, m.Floor, m.Status, m.Role)
		}
	}
	update := tap.ofType("message_update")[0].Data.(messageUpdateEvent)
	if update.ID != msgs[0].ID || update.Status != models.MessageStatusDone || !update.NSFW || update.Content == nil || *update.Content != "**走廊**空无一人。" || msgs[0].Content != *update.Content {
		t.Errorf("流式正文应由定稿覆盖：%+v / %+v", msgs[0], update)
	}
	if direct := eventMessage(tap.ofType("message_new")[2]); direct.ID != msgs[2].ID || direct.Status != models.MessageStatusDone || direct.Content != "门后有响动。" || direct.Content != msgs[2].Content {
		t.Errorf("未流式传输的正文：%+v", direct)
	}
	if msgs[1].Content != "你站在走廊里。" || strings.Contains(msgs[1].Content, "KP:") {
		t.Errorf("kp content = %q, want the plain reply", msgs[1].Content)
	}
	if meta := msgs[1].Meta.Data; meta == nil || meta.Dice != "" || meta.TimePoint != "1924-09-03T08:00" || len(meta.Options) != 0 {
		t.Errorf("kp meta = %+v", meta)
	}
	if meta := msgs[0].Meta.Data; meta == nil || !meta.NSFW || meta.CallID != "" {
		t.Errorf("定稿应保留 NSFW 标记，不再带工具调用 ID：%+v", meta)
	}
	if meta := msgs[2].Meta.Data; meta == nil || meta.NSFW || meta.CallID != "" {
		t.Errorf("second writer meta = %+v, want sfw without call id", meta)
	}
	if msgs[0].WriterDirection != "" || msgs[1].WriterDirection != "" || msgs[2].WriterDirection != "" {
		t.Errorf("writer directions = %q, %q, %q", msgs[0].WriterDirection, msgs[1].WriterDirection, msgs[2].WriterDirection)
	}
	if meta := msgs[3].Meta.Data; meta == nil || meta.Ask == nil || len(meta.Ask.UserIDs) != 1 || meta.Ask.Names[0] != "爱丽丝" ||
		len(meta.Options) != 1 || meta.Options[0] != "我推开门" {
		t.Errorf("ask meta = %+v", meta)
	}
	if msgs[1].DirectorSteps == nil || *msgs[1].DirectorSteps != 2 || *msgs[1].DirectorElapsedMs != 1200 {
		t.Errorf("kp director metrics = %v/%v", msgs[1].DirectorSteps, msgs[1].DirectorElapsedMs)
	}
	if msgs[3].DirectorSteps == nil || *msgs[3].DirectorSteps != 1 {
		t.Errorf("ask director steps = %v", msgs[3].DirectorSteps)
	}
	if msgs[0].DirectorSteps != nil {
		t.Error("writer messages must not carry director metrics")
	}

	sp := loadSpotlight(t, sessionID)
	if sp == nil || len(sp.UserIDs) != 1 || sp.UserIDs[0] != user1ID {
		t.Errorf("spotlight = %+v", sp)
	}
	if got := eventField(tap.ofType("floor_end")[0], "messages"); got != 4 {
		t.Errorf("floor_end messages = %v, want 4", got)
	}
}

func equalKinds(a, b []models.MessageKind) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// getMessageIDs 以玩家身份请求 GET /messages，返回快照里的消息 id。
func getMessageIDs(t *testing.T, h *SessionHandlers, userID, sessionID uint) []uint {
	t.Helper()
	w := httptest.NewRecorder()
	roomRouter(h, userID, "tester", "user").ServeHTTP(w, jsonReq(http.MethodGet, "/sessions/"+itoa(sessionID)+"/messages", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET messages = %d: %s", w.Code, w.Body.String())
	}
	var got []struct {
		ID uint `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode messages: %v", err)
	}
	ids := make([]uint, 0, len(got))
	for _, m := range got {
		ids = append(ids, m.ID)
	}
	return ids
}

func TestFloor_StreamRetryCatchUpAndOrderedHandoff(t *testing.T) {
	initTestDB(t)
	sessionID, user1ID, _ := seedTwoPlayerSession(t, "爱丽丝", "鲍勃")

	retry, finish := make(chan struct{}), make(chan struct{})
	runner := &fakeRunner{}
	ask := &agent.AskResult{UserIDs: []uint{user1ID}, Names: []string{"爱丽丝"}}
	runner.run = func(_ context.Context, gctx agent.GameContext) (agent.RunOutput, error) {
		gctx.SceneToken("这一段将被重试替换")
		<-retry
		gctx.SceneReset()
		gctx.SceneToken("𠮷")
		<-finish
		gctx.SceneToken("推门。")
		publish(t, gctx, agent.RoundOutputs{Floor: 1, Items: []agent.Output{{Kind: agent.OutputScene, Text: "𠮷推门。"}}})
		gctx.SceneToken("门后")
		publish(t, gctx, agent.RoundOutputs{Floor: 1, Items: []agent.Output{{Kind: agent.OutputScene, Text: "门后一片漆黑。"}}})
		publish(t, gctx, agent.RoundOutputs{Floor: 1, Items: []agent.Output{{Kind: agent.OutputAsk, Text: "你要开门吗？", Ask: ask}}})
		return agent.RunOutput{Messages: 3, Ask: ask}, nil
	}
	h := NewSessionHandlers(runner)
	tap := tapRoom(t, sessionID)

	decodeChatAccepted(t, postKPTurn(hostRouter(t, h, sessionID), sessionID))
	tap.waitCount("writer_token", 1)
	pending := eventMessage(tap.ofType("message_new")[0])
	if pending.Kind != models.MessageKindWriter || pending.Status != models.MessageStatusPending || pending.Floor != 1 || pending.Content != "" {
		t.Errorf("首段增量应先广播空占位：%+v", pending)
	}
	if msgs := loadMessages(t, sessionID); len(msgs) != 1 || msgs[0].ID != pending.ID || msgs[0].Status != models.MessageStatusPending || msgs[0].Content != "" {
		t.Errorf("流式草稿不能写入历史：%+v", msgs)
	}
	if ids := getMessageIDs(t, h, user1ID, sessionID); len(ids) != 1 || ids[0] != pending.ID {
		t.Errorf("快照应只有当前占位：%v", ids)
	}
	if _, running := getSessionProcessing(sessionID); !running {
		t.Error("正文未完成时不能交出发言权")
	}
	close(retry)
	tap.waitCount("writer_token", 2)
	frames := writerCatchUp(sessionID)
	if len(frames) != 2 || frames[0].Type != "writer_reset" || frames[1].Data != (writerTokenEvent{MessageID: pending.ID, Text: "𠮷"}) {
		t.Errorf("重连要先丢弃旧稿，再补发新稿：%+v", frames)
	}
	close(finish)
	tap.waitCount("floor_end", 1)

	var order []string
	for _, ev := range tap.got {
		switch ev.Type {
		case "message_new":
			order = append(order, "new:"+string(eventMessage(ev).Kind))
		case "message_update", "spotlight", "floor_end":
			// NOTE: 周期开始时 startFloor 也会广播一次空发言权，只看第一条消息之后的。
			if len(order) > 0 {
				order = append(order, ev.Type)
			}
		}
	}
	if got, want := fmt.Sprint(order), "[new:writer message_update new:writer message_update new:ask spotlight floor_end]"; got != want {
		t.Errorf("event order = %s, want %s", got, want)
	}
	if ids := getMessageIDs(t, h, user1ID, sessionID); len(ids) != 3 {
		t.Errorf("snapshot after release = %v, want all three messages", ids)
	}
	msgs := loadMessages(t, sessionID)
	if len(msgs) != 3 || msgs[0].ID != pending.ID || msgs[0].Content != "𠮷推门。" || msgs[1].Content != "门后一片漆黑。" || len(writerCatchUp(sessionID)) != 0 {
		t.Fatalf("重试应复用占位，定稿后不再补发：%+v", msgs)
	}
	var stream []string
	for _, ev := range tap.got {
		switch ev.Type {
		case "writer_token":
			tok := ev.Data.(writerTokenEvent)
			if ev.Seq != 0 || tok.MessageID != msgs[0].ID && tok.MessageID != msgs[1].ID {
				t.Errorf("错误的临时增量：%+v", ev)
			}
			stream = append(stream, fmt.Sprintf("%d:%s", tok.Offset, tok.Text))
		case "writer_reset":
			if ev.Seq != 0 || ev.Data != (writerResetEvent{MessageID: pending.ID}) {
				t.Errorf("应清空本条消息的全部草稿：%+v", ev)
			}
			stream = append(stream, "reset")
		}
	}
	if got := fmt.Sprint(stream); got != "[0:这一段将被重试替换 reset 0:𠮷 2:推门。 0:门后]" {
		t.Errorf("重试与下一拍要从零开始，偏移应按 UTF-16 计算：%s", got)
	}
}

func TestFloor_HostStopClearsPendingScene(t *testing.T) {
	initTestDB(t)
	sessionID, user1ID, _ := seedTwoPlayerSession(t, "爱丽丝", "鲍勃")

	runner := &fakeRunner{}
	runner.run = func(ctx context.Context, gctx agent.GameContext) (agent.RunOutput, error) {
		gctx.SceneToken("未定稿的文字")
		<-ctx.Done()
		return agent.RunOutput{Stop: agent.StopHostStop}, context.Cause(ctx)
	}
	h := NewSessionHandlers(runner)
	tap := tapRoom(t, sessionID)

	decodeChatAccepted(t, postKPTurn(hostRouter(t, h, sessionID), sessionID))
	tap.waitCount("writer_token", 1)
	if w := postKPStop(hostRouter(t, h, sessionID), sessionID); w.Code != http.StatusAccepted {
		t.Fatalf("kp-stop = %d: %s", w.Code, w.Body.String())
	}
	tap.waitCount("floor_end", 1)

	msgs := loadMessages(t, sessionID)
	if len(msgs) != 1 || msgs[0].Status != models.MessageStatusFailed || msgs[0].Content != "" || len(writerCatchUp(sessionID)) != 0 {
		t.Fatalf("打断后不能留下半截正文或可补发的草稿：%+v", msgs)
	}
	if ids := getMessageIDs(t, h, user1ID, sessionID); len(ids) != 1 || ids[0] != msgs[0].ID {
		t.Errorf("重连应仍能看到失败的消息：%v", ids)
	}
	if got := fmt.Sprint(tap.persistentTypes()); got != "[spotlight floor_start message_new message_update spotlight floor_end]" {
		t.Fatalf("打断应先清空正文再释放发言权：%s", got)
	}
	update := tap.ofType("message_update")[0].Data.(messageUpdateEvent)
	if update.ID != msgs[0].ID || update.Status != models.MessageStatusFailed || update.Content == nil || *update.Content != "" || update.Error != writerFailedText {
		t.Errorf("失败帧必须显式覆盖旧稿：%+v", update)
	}
	if eventField(tap.ofType("floor_end")[0], "reason") != "host_stop" {
		t.Error("收尾不能覆盖打断原因")
	}
}

func TestFloor_SceneRollsBackWithFailedDiscovery(t *testing.T) {
	initTestDB(t)
	sid, _, _ := seedTwoPlayerSession(t, "甲", "乙")
	if err := models.DB.Exec(`CREATE TRIGGER reject_discovery BEFORE INSERT ON messages
		WHEN NEW.kind = 'event' BEGIN SELECT RAISE(ABORT, 'reject discovery'); END`).Error; err != nil {
		t.Fatal(err)
	}
	runner := &fakeRunner{run: func(_ context.Context, g agent.GameContext) (agent.RunOutput, error) {
		publish(t, g, agent.RoundOutputs{Floor: 1, Events: []models.GameEvent{{Type: "clue", Name: "印记"}, {Type: "dice", Roll: 32}}})
		g.SceneToken("草稿")
		err := g.Publish(agent.RoundOutputs{Floor: 1, Snapshot: g, Items: []agent.Output{{Kind: agent.OutputScene, Text: "定稿"}}})
		if err == nil {
			t.Error("事件落库失败应让整轮发布失败")
		}
		if msgs := loadMessages(t, sid); len(msgs) != 1 || msgs[0].Status != models.MessageStatusPending || msgs[0].Content != "" {
			t.Errorf("同一拍的定稿没有回滚：%+v", msgs)
		}
		if dropErr := models.DB.Exec("DROP TRIGGER reject_discovery").Error; dropErr != nil {
			t.Error(dropErr)
		}
		return agent.RunOutput{}, err
	}}
	tap := tapRoom(t, sid)
	decodeChatAccepted(t, postKPTurn(hostRouter(t, NewSessionHandlers(runner), sid), sid))
	tap.waitCount("floor_end", 1)
	msgs := loadMessages(t, sid)
	if len(msgs) != 2 || msgs[0].Status != models.MessageStatusFailed || msgs[1].Kind != models.MessageKindEvent || len(msgs[1].Meta.Data.Events) != 2 || msgs[1].Meta.Data.Events[0].Name != "印记" || msgs[1].Meta.Data.Events[1].Roll != 32 {
		t.Errorf("发布失败后应清空草稿并补发发现：%+v", msgs)
	}
	if updates := tap.ofType("message_update"); len(updates) != 1 || updates[0].Data.(messageUpdateEvent).Status != models.MessageStatusFailed {
		t.Errorf("不得广播已回滚的定稿：%v", updates)
	}
}

// NOTE: 旧版 Writer 和新场景共用占位格式，重启后都无法续写。
func TestFailOrphanWriters_MarksOnlyPendingWritersFailed(t *testing.T) {
	initTestDB(t)
	sessionID, _ := seedPlayingSession(t)
	pending := models.Message{SessionID: sessionID, Role: models.MessageRoleAssistant, Kind: models.MessageKindWriter, Status: models.MessageStatusPending, Floor: 1, Username: "KP"}
	finished := models.Message{SessionID: sessionID, Role: models.MessageRoleAssistant, Kind: models.MessageKindWriter, Status: models.MessageStatusDone, Floor: 1, Content: "正文", Username: "KP"}
	pending.Content, pending.WriterDirection = "旧稿", "历史指令"
	if err := models.DB.Create(&pending).Error; err != nil {
		t.Fatal(err)
	}
	if err := models.DB.Create(&finished).Error; err != nil {
		t.Fatal(err)
	}

	FailOrphanWriters()

	var gotPending, gotDone models.Message
	models.DB.First(&gotPending, pending.ID)
	models.DB.First(&gotDone, finished.ID)
	if gotPending.Status != models.MessageStatusFailed || gotPending.Content != "" || gotPending.WriterDirection != "历史指令" || gotPending.Meta.Data == nil || gotPending.Meta.Data.Error != writerFailedText {
		t.Errorf("pending writer after cleanup = %+v meta=%+v", gotPending, gotPending.Meta.Data)
	}
	if gotDone.Status != models.MessageStatusDone || gotDone.Content != "正文" {
		t.Errorf("finished writer must be untouched, got %+v", gotDone)
	}
}

func TestFloor_SceneErrorFailsDraftBeforeDiscoveries(t *testing.T) {
	initTestDB(t)
	sessionID, _, _ := seedTwoPlayerSession(t, "爱丽丝", "鲍勃")
	runner := &fakeRunner{}
	runner.run = func(_ context.Context, gctx agent.GameContext) (agent.RunOutput, error) {
		publish(t, gctx, agent.RoundOutputs{Floor: 1, Events: []models.GameEvent{{Type: "clue", Name: "铜锁"}}})
		gctx.SceneToken("锁孔里")
		return agent.RunOutput{}, errors.New("director unavailable")
	}
	tap := tapRoom(t, sessionID)

	decodeChatAccepted(t, postKPTurn(hostRouter(t, NewSessionHandlers(runner), sessionID), sessionID))
	tap.waitCount("message_update", 1)
	tap.waitCount("floor_end", 1)

	msgs := loadMessages(t, sessionID)
	if len(msgs) != 2 || msgs[1].Kind != models.MessageKindEvent || msgs[1].Meta.Data.Events[0].Name != "铜锁" {
		t.Fatalf("正文生成失败也不能丢失已登记的发现：%+v", msgs)
	}
	m := msgs[0]
	if m.Status != models.MessageStatusFailed || m.Content != "" || m.Meta.Data == nil || m.Meta.Data.Error != writerFailedText {
		t.Fatalf("failed writer message = %+v meta=%+v", m, m.Meta.Data)
	}
	update := tap.ofType("message_update")[0].Data.(messageUpdateEvent)
	if update.Status != models.MessageStatusFailed || update.Error != writerFailedText || update.Content == nil || *update.Content != "" {
		t.Errorf("message_update = %+v", update)
	}
	if tap.ofType("message_update")[0].Seq >= tap.ofType("message_new")[1].Seq || eventField(tap.ofType("floor_end")[0], "reason") != "error" {
		t.Errorf("应先清空草稿，再交付发现并报告错误：%v", tap.types())
	}
}

func TestFloor_PublishErrorEndsFloorWithError(t *testing.T) {
	initTestDB(t)
	sessionID, _, _ := seedTwoPlayerSession(t, "爱丽丝", "鲍勃")
	var publishErr error
	runner := &fakeRunner{}
	runner.run = func(_ context.Context, gctx agent.GameContext) (agent.RunOutput, error) {
		if err := models.DB.Migrator().DropTable(&models.Message{}); err != nil {
			t.Errorf("drop table: %v", err)
		}
		publishErr = gctx.Publish(agent.RoundOutputs{Floor: 1, Snapshot: gctx, Items: []agent.Output{{Kind: agent.OutputKP, Text: "无法落库"}}})
		return agent.RunOutput{Stop: agent.StopError}, publishErr
	}
	tap := tapRoom(t, sessionID)

	decodeChatAccepted(t, postKPTurn(hostRouter(t, NewSessionHandlers(runner), sessionID), sessionID))
	tap.waitCount("floor_end", 1)

	if publishErr == nil {
		t.Fatal("Publish must report the save failure to the Director")
	}
	if len(tap.ofType("message_new")) != 0 {
		t.Error("nothing may be broadcast when the save failed")
	}
	if sp := loadSpotlight(t, sessionID); sp == nil || sp.Stop != "error" || len(sp.UserIDs) != 0 {
		t.Errorf("spotlight = %+v", sp)
	}
}

func TestFloor_EndedRoomKeepsSpotlight(t *testing.T) {
	initTestDB(t)
	sessionID, _, _ := seedTwoPlayerSession(t, "爱丽丝", "鲍勃")
	setSpotlight(t, sessionID, &models.SpotlightState{})
	runner := &fakeRunner{}
	runner.run = func(_ context.Context, gctx agent.GameContext) (agent.RunOutput, error) {
		publish(t, gctx, agent.RoundOutputs{Floor: 1, Items: []agent.Output{{Kind: agent.OutputKP, Text: "全剧终。", Ended: true}}})
		models.DB.Model(&models.GameSession{}).Where("id = ?", sessionID).Update("status", models.SessionStatusEnded)
		return agent.RunOutput{Messages: 1, Ended: true}, nil
	}
	tap := tapRoom(t, sessionID)

	decodeChatAccepted(t, postKPTurn(hostRouter(t, NewSessionHandlers(runner), sessionID), sessionID))
	tap.waitCount("floor_end", 1)

	if reason := eventField(tap.ofType("floor_end")[0], "reason"); reason != "end_game" {
		t.Errorf("floor_end reason = %v", reason)
	}
	if len(tap.ofType("spotlight")) != 1 {
		t.Errorf("an ended room must not get a new spotlight event, got %d", len(tap.ofType("spotlight")))
	}
	if meta := loadMessages(t, sessionID)[0].Meta.Data; meta == nil || !meta.Ended {
		t.Errorf("end message meta = %+v", meta)
	}
}

// ── floor: stop, resume, shutdown ────────────────────────────────────────────

func TestKPStop_InterruptsFloorAndKPHolds(t *testing.T) {
	initTestDB(t)
	sessionID, user1ID, _ := seedTwoPlayerSession(t, "爱丽丝", "鲍勃")
	started := make(chan struct{})
	runner := &fakeRunner{}
	runner.run = func(ctx context.Context, gctx agent.GameContext) (agent.RunOutput, error) {
		if gctx.KPFloor != agent.KPFloorOpening {
			return agent.RunOutput{Ask: &agent.AskResult{UserIDs: []uint{user1ID}, Names: []string{"爱丽丝"}}}, nil
		}
		publish(t, gctx, agent.RoundOutputs{Floor: 1, Items: []agent.Output{{Kind: agent.OutputKP, Text: "先说一句。"}}})
		close(started)
		<-ctx.Done()
		if !errors.Is(context.Cause(ctx), agent.ErrHostStop) {
			t.Errorf("cancel cause = %v, want ErrHostStop", context.Cause(ctx))
		}
		return agent.RunOutput{Messages: 1, Stop: agent.StopHostStop}, nil
	}
	h := NewSessionHandlers(runner)
	host := hostRouter(t, h, sessionID)
	tap := tapRoom(t, sessionID)

	decodeChatAccepted(t, postKPTurn(host, sessionID))
	<-started

	if w := postKPStop(makeTestRouter(h, user1ID, "mp_user1"), sessionID); w.Code != http.StatusForbidden {
		t.Fatalf("player kp-stop got %d, want 403", w.Code)
	}
	running := getChatStatus(t, host, sessionID)
	if !running.CanKPStop || running.CanKPContinue || running.Floor == nil || running.Floor.Beats != 1 {
		t.Errorf("host status while running = %+v floor=%+v", running, running.Floor)
	}

	if w := postKPStop(host, sessionID); w.Code != http.StatusAccepted {
		t.Fatalf("kp-stop got %d: %s", w.Code, w.Body.String())
	}
	tap.waitCount("floor_end", 1)

	if reason := eventField(tap.ofType("floor_end")[0], "reason"); reason != "host_stop" {
		t.Errorf("floor_end reason = %v", reason)
	}
	sp := loadSpotlight(t, sessionID)
	if sp == nil || len(sp.UserIDs) != 0 || sp.Stop != "host_stop" {
		t.Fatalf("spotlight = %+v, want KP holding with stop=host_stop", sp)
	}
	if n := len(loadMessages(t, sessionID)); n != 1 {
		t.Errorf("already published messages must survive the interrupt, got %d", n)
	}
	if _, active := activeFloors.m[sessionID]; active {
		t.Error("the floor must be unregistered after it ends")
	}
	if w := postKPStop(host, sessionID); w.Code != http.StatusConflict {
		t.Errorf("kp-stop with no floor got %d, want 409", w.Code)
	}
	if w := postKPStop(host, 9999); w.Code != http.StatusNotFound {
		t.Errorf("kp-stop on a missing room got %d, want 404", w.Code)
	}

	paused := getChatStatus(t, host, sessionID)
	if paused.Phase != "kp_floor" || paused.Spotlight.Stop != "host_stop" || !paused.CanKPContinue {
		t.Errorf("paused status = %+v", paused)
	}
	decodeChatAccepted(t, postKPTurn(host, sessionID))
	tap.waitCount("floor_end", 2)
	if got := runner.runCalls()[1]; got.KPFloor != agent.KPFloorHostContinue || got.LastStop != agent.StopHostStop {
		t.Errorf("continue after stop: floor=%q lastStop=%q", got.KPFloor, got.LastStop)
	}
}

func TestFloor_ContextFullResumesWithNewFloor(t *testing.T) {
	initTestDB(t)
	sessionID, user1ID, _ := seedTwoPlayerSession(t, "爱丽丝", "鲍勃")
	runner := &fakeRunner{}
	runner.run = func(_ context.Context, gctx agent.GameContext) (agent.RunOutput, error) {
		if gctx.KPFloor == agent.KPFloorResume {
			publish(t, gctx, agent.RoundOutputs{Floor: 2, Items: []agent.Output{{Kind: agent.OutputKP, Text: "续写。"}}})
			return agent.RunOutput{Messages: 1, Ask: &agent.AskResult{UserIDs: []uint{user1ID}, Names: []string{"爱丽丝"}}}, nil
		}
		publish(t, gctx, agent.RoundOutputs{Floor: 1, Items: []agent.Output{{Kind: agent.OutputKP, Text: "开场。"}}})
		publish(t, gctx, agent.RoundOutputs{Floor: 1, Events: []models.GameEvent{{Type: "dice", Roll: 65}}})
		return agent.RunOutput{Messages: 1, Stop: agent.StopContext}, nil
	}
	tap := tapRoom(t, sessionID)

	decodeChatAccepted(t, postKPTurn(hostRouter(t, NewSessionHandlers(runner), sessionID), sessionID))
	tap.waitCount("floor_end", 2)

	if msgs := loadMessages(t, sessionID); len(msgs) != 3 || msgs[1].Content != "续写。" || msgs[2].Kind != models.MessageKindEvent || msgs[2].Meta.Data.Events[0].Roll != 65 {
		t.Errorf("续跑前的骰点应等到续写后才发布一次：%+v", msgs)
	}
	if runs := runner.runCalls(); len(runs) != 2 || runs[1].KPFloor != agent.KPFloorResume {
		t.Fatalf("runs = %d, second floor = %q", len(runs), runs[len(runs)-1].KPFloor)
	}
	var reasons, ends []any
	for _, ev := range tap.ofType("floor_start") {
		reasons = append(reasons, eventField(ev, "reason"))
	}
	for _, ev := range tap.ofType("floor_end") {
		ends = append(ends, eventField(ev, "reason"))
	}
	if len(reasons) != 2 || reasons[0] != agent.KPFloorOpening || reasons[1] != agent.KPFloorResume {
		t.Errorf("floor_start reasons = %v", reasons)
	}
	if len(ends) != 2 || ends[0] != "context" || ends[1] != "ask" {
		t.Errorf("floor_end reasons = %v", ends)
	}
	if len(tap.ofType("spotlight")) != 2 {
		t.Errorf("only the first start and the final ask may change the spotlight, got %d events", len(tap.ofType("spotlight")))
	}
	if sp := loadSpotlight(t, sessionID); sp == nil || len(sp.UserIDs) != 1 || sp.Stop != "" {
		t.Errorf("final spotlight = %+v", sp)
	}
}

func TestFloor_ResumeThatMakesNoProgressDoesNotLoop(t *testing.T) {
	initTestDB(t)
	sessionID, _, _ := seedTwoPlayerSession(t, "爱丽丝", "鲍勃")
	runner := &fakeRunner{run: func(context.Context, agent.GameContext) (agent.RunOutput, error) {
		return agent.RunOutput{Stop: agent.StopContext}, nil
	}}
	tap := tapRoom(t, sessionID)

	decodeChatAccepted(t, postKPTurn(hostRouter(t, NewSessionHandlers(runner), sessionID), sessionID))
	tap.waitCount("floor_end", 2)

	if n := len(runner.runCalls()); n != 2 {
		t.Fatalf("Run called %d times, want the opening plus exactly one resume", n)
	}
	if sp := loadSpotlight(t, sessionID); sp == nil || sp.Stop != "context" || len(sp.UserIDs) != 0 {
		t.Errorf("spotlight = %+v, want KP holding with stop=context", sp)
	}
}

func TestStopAllFloors_CancelsAndWaitsForFloors(t *testing.T) {
	initTestDB(t)
	sessionID, _, _ := seedTwoPlayerSession(t, "爱丽丝", "鲍勃")
	started := make(chan struct{})
	var cause error
	runner := &fakeRunner{}
	runner.run = func(ctx context.Context, _ agent.GameContext) (agent.RunOutput, error) {
		close(started)
		<-ctx.Done()
		cause = context.Cause(ctx)
		return agent.RunOutput{Stop: agent.StopError}, errors.New("cancelled")
	}
	tap := tapRoom(t, sessionID)

	decodeChatAccepted(t, postKPTurn(hostRouter(t, NewSessionHandlers(runner), sessionID), sessionID))
	<-started

	done := make(chan struct{})
	go func() {
		StopAllFloors()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("StopAllFloors did not return")
	}

	if !errors.Is(cause, errServerShutdown) {
		t.Errorf("cancel cause = %v, want errServerShutdown", cause)
	}
	if sp := loadSpotlight(t, sessionID); sp == nil || sp.Stop != "error" {
		t.Errorf("spotlight = %+v, want stop=error", sp)
	}
	tap.waitCount("floor_end", 1)
	if _, running := getSessionProcessing(sessionID); running {
		t.Error("processing must be released")
	}
}

// ── message responses ────────────────────────────────────────────────────────

func TestGetMessages_ReturnsKindStatusFloorAndMeta(t *testing.T) {
	initTestDB(t)
	sessionID, userID := seedPlayingSession(t)
	models.DB.Create(&models.Message{
		SessionID: sessionID, Role: models.MessageRoleAssistant, Kind: models.MessageKindKP, Status: models.MessageStatusDone,
		Floor: 3, Content: "门开了。", Username: "KP",
		Meta: models.JSONField[*models.MessageMeta]{Data: &models.MessageMeta{Options: []string{"进去"}, Dice: "侦查 成功"}},
	})
	models.DB.Create(&models.Message{
		SessionID: sessionID, Role: models.MessageRoleAssistant, Kind: models.MessageKindWriter, Status: models.MessageStatusPending,
		Floor: 3, Content: "", Username: "KP", WriterDirection: "秘密指令",
	})

	w := httptest.NewRecorder()
	roomRouter(NewSessionHandlers(nil), userID, "tester", "user").ServeHTTP(w, jsonReq(http.MethodGet, "/sessions/"+itoa(sessionID)+"/messages", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	if strings.Contains(w.Body.String(), "秘密指令") {
		t.Errorf("messages response leaks the writer direction: %s", w.Body.String())
	}
	var got []struct {
		Kind    string `json:"kind"`
		Status  string `json:"status"`
		Floor   int    `json:"floor"`
		Content string `json:"content"`
		Meta    *struct {
			Options []string `json:"options"`
			Dice    string   `json:"dice"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v\n%s", err, w.Body.String())
	}
	if len(got) != 2 {
		t.Fatalf("got %d messages", len(got))
	}
	if got[0].Kind != "kp" || got[0].Status != "done" || got[0].Floor != 3 || got[0].Meta == nil ||
		got[0].Meta.Dice != "侦查 成功" || len(got[0].Meta.Options) != 1 {
		t.Errorf("kp message = %+v", got[0])
	}
	if got[1].Kind != "writer" || got[1].Status != "pending" || got[1].Meta != nil {
		t.Errorf("pending writer message = %+v", got[1])
	}
}
