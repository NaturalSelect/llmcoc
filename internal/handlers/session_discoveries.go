package handlers

import (
	"maps"
	"slices"

	"github.com/llmcoc/server/internal/models"
)

// NOTE: 工具立即写库，刷新与重连只展示上次公开叙述时的状态。
type tableDiscoveries struct {
	players map[uint]playerDiscoveries
	clues   map[uint]models.SessionClue
	npcs    []models.SessionNPC
	combat  *models.CombatState
	chase   *models.ChaseState
	clocks  []models.SessionClock
}

type playerDiscoveries struct {
	cardID           uint
	location         string
	armor            int
	stats            models.CharacterStats
	skills           map[string]int
	mythos           int
	wound            string
	unconscious      bool
	madness          string
	symptom          string
	duration         int
	sanLoss          int
	sanLossDay       int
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
			cardID: p.CharacterCardID, location: p.Location, armor: p.Armor, backstory: card.Backstory,
			stats: card.Stats.Data, skills: maps.Clone(card.Skills.Data), mythos: card.CthulhuMythosSkill,
			wound: card.WoundState, unconscious: card.IsUnconscious,
			madness: card.MadnessState, symptom: card.MadnessSymptom, duration: card.MadnessDuration,
			sanLoss: card.DailySanLoss, sanLossDay: card.DailySanLossDay,
			sessionRelations: slices.Clone(p.SessionRelations.Data),
			socialRelations:  slices.Clone(card.SocialRelations.Data),
			inventory:        slices.Clone(card.Inventory.Data),
			seenMonsters:     slices.Clone(card.SeenMonsters.Data),
			spells:           slices.Clone(card.Spells.Data),
		}
	}
	// NOTE: 战斗和追逐由主持循环单独持有，开始或结束时房间原指针不一定更新。
	var state models.GameSession
	models.DB.Select("combat_state", "chase_state", "clocks").First(&state, session.ID)
	view.combat, view.chase, view.clocks = state.CombatState.Data, state.ChaseState.Data, state.Clocks.Data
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
	session.CombatState.Data = view.combat
	session.ChaseState.Data = view.chase
	session.Clocks.Data = view.clocks
	for i := range session.Players {
		p := &session.Players[i]
		prior := view.players[p.UserID]
		p.Location = prior.location
		p.Armor = prior.armor
		p.SessionRelations.Data = prior.sessionRelations
		prior.applyToCard(&p.CharacterCard)
	}
	return view
}

func (prior playerDiscoveries) applyToCard(card *models.CharacterCard) {
	card.Stats.Data = prior.stats
	card.Skills.Data = prior.skills
	card.CthulhuMythosSkill = prior.mythos
	card.WoundState = prior.wound
	card.IsUnconscious = prior.unconscious
	card.MadnessState = prior.madness
	card.MadnessSymptom = prior.symptom
	card.MadnessDuration = prior.duration
	card.DailySanLoss = prior.sanLoss
	card.DailySanLossDay = prior.sanLossDay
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
