package handlers

import (
	"slices"
	"sync"
	"sync/atomic"

	"github.com/llmcoc/server/internal/models"
)

// NOTE: 工具先提交进度，出站队列可能还在写前一拍。刷新和重连只能看到已经讲过的发现。
type tableDiscoveries struct {
	players map[uint]playerDiscoveries
	clues   map[uint]models.SessionClue
	npcs    []models.SessionNPC
}

type playerDiscoveries struct {
	cardID           uint
	location         string
	sessionRelations []models.SessionRelation
	backstory        string
	socialRelations  []models.SocialRelation
	inventory        []models.Item
	seenMonsters     []string
	spells           []string
}

func captureDiscoveries(session models.GameSession) *tableDiscoveries {
	view := &tableDiscoveries{players: make(map[uint]playerDiscoveries), clues: make(map[uint]models.SessionClue)}
	for _, p := range session.Players {
		card := &p.CharacterCard
		view.players[p.UserID] = playerDiscoveries{
			cardID: p.CharacterCardID, location: p.Location, backstory: card.Backstory,
			sessionRelations: slices.Clone(p.SessionRelations.Data),
			socialRelations:  slices.Clone(card.SocialRelations.Data),
			inventory:        slices.Clone(card.Inventory.Data),
			seenMonsters:     slices.Clone(card.SeenMonsters.Data),
			spells:           slices.Clone(card.Spells.Data),
		}
	}
	var clues []models.SessionClue
	models.DB.Where("session_id = ? AND user_id IS NULL", session.ID).Find(&clues)
	for _, c := range clues {
		view.clues[c.ID] = c
	}
	models.DB.Select("name", "occupation", "location", "is_alive").Where("session_id = ?", session.ID).Order("id ASC").Find(&view.npcs)
	return view
}

// NOTE: 强制打断时队列仍会继续，旧周期不能清掉新周期接手的快照。
var publicTables sync.Map // sessionID -> *activeFloor

func (af *activeFloor) holdDiscoveries(session models.GameSession) {
	if prev, ok := publicTables.Load(session.ID); ok {
		// NOTE: 同一出站队列共享可见进度，旧周期尚未送达的正文也能按顺序推进新周期的视图。
		af.visible = prev.(*activeFloor).visible
	} else {
		af.visible = new(atomic.Pointer[tableDiscoveries])
		af.visible.Store(captureDiscoveries(session))
	}
	publicTables.Store(session.ID, af)
}

func (h *SessionHandlers) releaseDiscoveries(af *activeFloor) {
	if done := outboxDone(af.sessionID); done != nil {
		select {
		case <-done:
		default:
			h.enqueueOutbox(af.sessionID, outboxTask{after: func() {
				if publicTables.CompareAndDelete(af.sessionID, af) {
					publishCardsChanged(af.sessionID)
				}
			}})
			return
		}
	}
	publicTables.CompareAndDelete(af.sessionID, af)
}

func visibleSession(session *models.GameSession) *tableDiscoveries {
	v, ok := publicTables.Load(session.ID)
	if !ok {
		return nil
	}
	view := v.(*activeFloor).visible.Load()
	if session.Status == models.SessionStatusEnded {
		session.Status = models.SessionStatusPlaying
	}
	for i := range session.Players {
		p := &session.Players[i]
		prior := view.players[p.UserID]
		p.Location = prior.location
		p.SessionRelations.Data = prior.sessionRelations
		prior.applyToCard(&p.CharacterCard)
	}
	return view
}

func (prior playerDiscoveries) applyToCard(card *models.CharacterCard) {
	card.Backstory = prior.backstory
	card.Inventory.Data = prior.inventory
	card.SeenMonsters.Data = prior.seenMonsters
	card.Spells.Data = prior.spells
	card.SocialRelations.Data = prior.socialRelations
}

// NOTE: 游戏页打开人物卡会单独取最新数据，不能绕过同一张卡的出站顺序。
func visibleCard(card *models.CharacterCard) {
	publicTables.Range(func(_, value any) bool {
		view := value.(*activeFloor).visible.Load()
		prior, ok := view.players[card.UserID]
		if !ok || prior.cardID != card.ID {
			return true
		}
		prior.applyToCard(card)
		return false
	})
}

func (view *tableDiscoveries) visibleClues(clues []models.SessionClue) []models.SessionClue {
	visible := clues[:0]
	for _, c := range clues {
		if c.UserID != nil {
			visible = append(visible, c)
		} else if prior, ok := view.clues[c.ID]; ok {
			visible = append(visible, prior)
		}
	}
	return visible
}

// NOTE: 记录类工具可以比第一次公开叙述早几轮。密讯不能让全桌提前收到发现。
func (af *activeFloor) deferDiscoveries(events []models.GameEvent, ending bool) []models.GameEvent {
	var before []models.GameEvent
	for _, ev := range events {
		if ending || ev.Type == "clue" || ev.Type == "location" || ev.Type == "item" {
			af.discoveries = append(af.discoveries, ev)
		} else {
			before = append(before, ev)
		}
	}
	return before
}
