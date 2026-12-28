package handlers

// NOTE: 配图不阻塞周期。测试退出前要等到 floor_end 和所有 illustration 事件，避免后台任务继续碰测试库。

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"

	"github.com/llmcoc/server/internal/models"
	"github.com/llmcoc/server/internal/services/agent"
	"github.com/llmcoc/server/internal/services/imagestore"
)

func illustrationRunner(t *testing.T, user1ID uint, painter func(context.Context, agent.GameContext, agent.ImagePromptRequest) (string, error)) *fakeRunner {
	t.Helper()
	runner := &fakeRunner{painter: painter}
	runner.run = func(_ context.Context, gctx agent.GameContext) (agent.RunOutput, error) {
		gctx.SceneToken("他推开门。")
		publish(t, gctx, agent.RoundOutputs{Floor: 1, Items: []agent.Output{{
			Kind: agent.OutputScene, Text: "他推开门。\n\n![书房](illust://1)",
			Illustrations: []agent.ImagePromptRequest{{Prompt: "书房", Aspect: "landscape"}},
		}}})
		return agent.RunOutput{Messages: 1, Ask: &agent.AskResult{UserIDs: []uint{user1ID}, Names: []string{"爱丽丝"}}}, nil
	}
	return runner
}

func storedIllustrations(t *testing.T, sessionID uint) []models.Illustration {
	t.Helper()
	m := loadMessages(t, sessionID)[0]
	if m.Meta.Data == nil {
		return nil
	}
	return m.Meta.Data.Illustrations
}

func TestFloor_IllustrationArrivesAfterSceneFinished(t *testing.T) {
	initTestDB(t)
	t.Cleanup(imagestore.SetDefaultDir(t.TempDir()))
	sessionID, user1ID, _ := seedTwoPlayerSession(t, "爱丽丝", "鲍勃")

	releasePainter := make(chan struct{})
	runner := illustrationRunner(t, user1ID, func(_ context.Context, _ agent.GameContext, req agent.ImagePromptRequest) (string, error) {
		if req.Prompt != "书房" || req.Aspect != "landscape" {
			t.Errorf("配图参数不一致：%+v", req)
		}
		if m := loadMessages(t, sessionID)[0]; m.Status != models.MessageStatusDone {
			t.Errorf("定稿提交之前不能启动配图：%+v", m)
		}
		<-releasePainter
		return testPNGDataURL, nil
	})
	tap := tapRoom(t, sessionID)

	decodeChatAccepted(t, postKPTurn(hostRouter(t, NewSessionHandlers(runner), sessionID), sessionID))
	tap.waitCount("message_update", 1)
	tap.waitCount("floor_end", 1)

	m := loadMessages(t, sessionID)[0]
	if m.Status != models.MessageStatusDone || m.Content != "他推开门。\n\n![书房](illust://1)" {
		t.Errorf("writer message = %+v", m)
	}
	if got := storedIllustrations(t, sessionID); len(got) != 0 {
		t.Errorf("a picture still being drawn must not be stored, got %+v", got)
	}
	if len(tap.ofType("illustration")) != 0 {
		t.Error("illustration event arrived before the picture was drawn")
	}

	close(releasePainter)
	tap.waitCount("illustration", 1)

	ev := tap.ofType("illustration")[0]
	if ev.Seq == 0 {
		t.Error("illustration must be a durable event so reconnecting clients can replay it")
	}
	data := ev.Data.(illustrationEvent)
	if data.MessageID != m.ID || data.Slot != 1 || data.Status != illustrationDone || !imagestore.ValidHash(data.Hash) {
		t.Errorf("illustration event = %+v", data)
	}
	got := storedIllustrations(t, sessionID)
	if len(got) != 1 || got[0] != (models.Illustration{Slot: 1, Status: illustrationDone, Hash: data.Hash}) {
		t.Errorf("stored illustrations = %+v", got)
	}
	if after := loadMessages(t, sessionID)[0]; after.Status != models.MessageStatusDone || after.Content != m.Content {
		t.Errorf("settling the illustration must not change the writer text: %+v", after)
	}
}

func TestFloor_SceneIllustrationsUseSnapshotAndKeepSlotsAcrossStop(t *testing.T) {
	initTestDB(t)
	t.Cleanup(imagestore.SetDefaultDir(t.TempDir()))
	sid, _, _ := seedTwoPlayerSession(t, "甲", "乙")
	releaseFirst := make(chan struct{})
	runner := &fakeRunner{}
	runner.run = func(ctx context.Context, g agent.GameContext) (agent.RunOutput, error) {
		// NOTE: 没有增量的场景也要按定稿中的占位顺序出图。
		if err := g.Publish(agent.RoundOutputs{
			Floor: 1, Snapshot: agent.GameContext{Session: g.Session, UserName: "本拍快照"},
			Items: []agent.Output{{
				Kind: agent.OutputScene, Text: "![前厅](illust://1)\n\n![暗室](illust://2)", NSFW: true,
				Illustrations: []agent.ImagePromptRequest{{Prompt: "前厅"}, {Prompt: "暗室", NSFW: true}},
			}},
		}); err != nil {
			return agent.RunOutput{}, err
		}
		<-ctx.Done()
		return agent.RunOutput{Messages: 1, Stop: agent.StopHostStop}, nil
	}
	runner.painter = func(ctx context.Context, snapshot agent.GameContext, req agent.ImagePromptRequest) (string, error) {
		if snapshot.Session.ID != sid || snapshot.UserName != "本拍快照" {
			t.Error("配图应使用本拍的 Snapshot")
		}
		if req.Prompt == "前厅" {
			<-releaseFirst
			return testPNGDataURL, ctx.Err()
		}
		if req.Prompt != "暗室" || !req.NSFW {
			t.Errorf("第二张图的参数不正确：%+v", req)
		}
		return "", errors.New("painter down")
	}
	tap := tapRoom(t, sid)
	host := hostRouter(t, NewSessionHandlers(runner), sid)
	decodeChatAccepted(t, postKPTurn(host, sid))
	tap.waitCount("illustration", 1)
	if w := postKPStop(host, sid); w.Code != http.StatusAccepted {
		t.Errorf("打断失败：%d", w.Code)
	}
	tap.waitCount("floor_end", 1)
	close(releaseFirst)
	tap.waitCount("illustration", 2)
	m := loadMessages(t, sid)[0]
	frames := tap.ofType("illustration")
	second, first := frames[0].Data.(illustrationEvent), frames[1].Data.(illustrationEvent)
	if first.MessageID != m.ID || first.Slot != 1 || first.Status != illustrationDone || first.NSFW || !imagestore.ValidHash(first.Hash) {
		t.Errorf("第一张图不应被打断：%+v", first)
	}
	if second.MessageID != m.ID || second.Slot != 2 || second.Status != illustrationFailed || !second.NSFW || second.Hash != "" {
		t.Errorf("第二张图先完成也应保留原编号和标记：%+v", second)
	}
	if m.Meta.Data == nil || !m.Meta.Data.NSFW || len(m.Meta.Data.Illustrations) != 2 {
		t.Fatalf("配图结果不应覆盖正文元数据：%+v", m.Meta.Data)
	}
	for _, ill := range m.Meta.Data.Illustrations {
		if ill.NSFW != (ill.Slot == 2) {
			t.Errorf("配图标记应依照各自的请求：%+v", ill)
		}
	}
}

func TestFloor_IllustrationFailureIsRecorded(t *testing.T) {
	initTestDB(t)
	t.Cleanup(imagestore.SetDefaultDir(t.TempDir()))
	sessionID, user1ID, _ := seedTwoPlayerSession(t, "爱丽丝", "鲍勃")

	runner := illustrationRunner(t, user1ID, func(context.Context, agent.GameContext, agent.ImagePromptRequest) (string, error) {
		return "", errors.New("painter down")
	})
	tap := tapRoom(t, sessionID)

	decodeChatAccepted(t, postKPTurn(hostRouter(t, NewSessionHandlers(runner), sessionID), sessionID))
	tap.waitCount("illustration", 1)
	tap.waitCount("message_update", 1)
	tap.waitCount("floor_end", 1)

	data := tap.ofType("illustration")[0].Data.(illustrationEvent)
	if data.Status != illustrationFailed || data.Hash != "" || data.Slot != 1 {
		t.Errorf("illustration event = %+v", data)
	}
	if got := storedIllustrations(t, sessionID); len(got) != 1 || got[0].Status != illustrationFailed || got[0].Hash != "" {
		t.Errorf("stored illustrations = %+v", got)
	}
}

func TestSettleMessage_ConcurrentIllustrationsAreAllKept(t *testing.T) {
	initTestDB(t)
	sessionID, _, _ := seedTwoPlayerSession(t, "爱丽丝", "鲍勃")
	msg := models.Message{SessionID: sessionID, Role: models.MessageRoleAssistant, Kind: models.MessageKindWriter, Status: models.MessageStatusDone}
	if err := models.DB.Create(&msg).Error; err != nil {
		t.Fatalf("create message: %v", err)
	}

	const n = 8
	var wg sync.WaitGroup
	for slot := 1; slot <= n; slot++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ill := models.Illustration{Slot: slot, Status: illustrationDone, Hash: fmt.Sprintf("%064d", slot)}
			if _, err := settleMessage(msg.ID, func(m *models.Message) { setIllustration(m, ill) }); err != nil {
				t.Errorf("settle slot %d: %v", slot, err)
			}
		}()
	}
	wg.Wait()

	var got models.Message
	if err := models.DB.First(&got, msg.ID).Error; err != nil {
		t.Fatalf("load message: %v", err)
	}
	if got.Meta.Data == nil || len(got.Meta.Data.Illustrations) != n {
		t.Fatalf("illustrations = %+v, want all %d slots kept", got.Meta.Data, n)
	}
}

func TestSetIllustration_ReplacesSameSlot(t *testing.T) {
	var m models.Message
	setIllustration(&m, models.Illustration{Slot: 1, Status: illustrationFailed})
	setIllustration(&m, models.Illustration{Slot: 1, Status: illustrationDone, Hash: "h"})
	if got := m.Meta.Data.Illustrations; len(got) != 1 || got[0].Status != illustrationDone || got[0].Hash != "h" {
		t.Errorf("illustrations = %+v", got)
	}
}
