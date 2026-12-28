package handlers

import (
	"slices"

	"github.com/llmcoc/server/internal/models"
)

// NOTE: 工具可能在公开叙述前就提交进度。刷新和重连只能看到已经讲过的发现。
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

func visibleSession(session *models.GameSession) *tableDiscoveries {
	af := getActiveFloor(session.ID)
	if af == nil {
		return nil
	}
	view := af.visible.Load()
	if view == nil {
		return nil
	}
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

// NOTE: 游戏页单独读取人物卡时，也不能提前看到尚未公开的发现。
func visibleCard(card *models.CharacterCard) {
	activeFloors.mu.Lock()
	defer activeFloors.mu.Unlock()
	for _, af := range activeFloors.m {
		view := af.visible.Load()
		if view == nil {
			continue
		}
		if prior, ok := view.players[card.UserID]; ok && prior.cardID == card.ID {
			prior.applyToCard(card)
			return
		}
	}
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
