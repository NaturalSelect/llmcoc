package agent

import "github.com/llmcoc/server/internal/models"

func upsertSessionRelation(list []models.SessionRelation, rel models.SocialRelation, removed bool) []models.SessionRelation {
	// NOTE: manage_relation 只能改近况，不能通过工具参数伪造往事。
	rel.Journal = nil
	for i := range list {
		if list[i].Name == rel.Name {
			list[i].SocialRelation = rel
			list[i].Removed = removed
			return list
		}
	}
	return append(list, models.SessionRelation{SocialRelation: rel, Removed: removed})
}

// NOTE: 本局覆盖关系近况，但旧经历始终以人物卡为准。
func effectiveRelations(card []models.SocialRelation, sess []models.SessionRelation) []models.SocialRelation {
	sessByName := make(map[string]models.SessionRelation, len(sess))
	for _, r := range sess {
		sessByName[r.Name] = r
	}
	result := make([]models.SocialRelation, 0, len(card)+len(sess))
	for _, r := range card {
		if s, ok := sessByName[r.Name]; ok {
			if s.Removed {
				continue
			}
			s.Journal = r.Journal
			r = s.SocialRelation
		}
		result = append(result, r)
	}
	return append(result, sessionRelationCandidates(card, sess)...)
}

func relationNames(card []models.SocialRelation) map[string]bool {
	cardNames := make(map[string]bool, len(card))
	for _, r := range card {
		cardNames[r.Name] = true
	}
	return cardNames
}

func sessionRelationCandidates(card []models.SocialRelation, sess []models.SessionRelation) []models.SocialRelation {
	cardNames := relationNames(card)
	var out []models.SocialRelation
	for _, r := range sess {
		if r.Removed || cardNames[r.Name] {
			continue
		}
		out = append(out, r.SocialRelation)
	}
	return out
}

type relationUpdate struct {
	Note    string
	Journal *models.RelationJournal
	Diary   *models.RelationJournal
}

// NOTE: 旧关系的显式变更不依赖模型成功，新关系仅在入选时转正。
func mergeSessionRelations(card []models.SocialRelation, sess []models.SessionRelation, updates map[string]relationUpdate) []models.SocialRelation {
	known := relationNames(card)
	rels := effectiveRelations(card, sess)
	kept := rels[:0]
	for _, r := range rels {
		u, selected := updates[r.Name]
		if !known[r.Name] && !selected {
			continue
		}
		if u.Note != "" {
			r.Note = u.Note
		}
		if u.Journal != nil {
			r.Journal = u.Journal
		}
		kept = append(kept, r)
	}
	return kept
}

func applyRelationUpdates(player *models.SessionPlayer, updates map[string]relationUpdate) {
	card := &player.CharacterCard
	card.SocialRelations.Data = mergeSessionRelations(card.SocialRelations.Data, player.SessionRelations.Data, updates)
	// NOTE: 只保留仍在卡上的关系，避免删除后同名人物继承私人日记。
	diaries := make(map[string]models.RelationJournal)
	for _, r := range card.SocialRelations.Data {
		diary, ok := card.NPCDiaries.Data[r.Name]
		if next := updates[r.Name].Diary; next != nil {
			diary, ok = *next, true
		}
		if ok {
			diaries[r.Name] = diary
		}
	}
	card.NPCDiaries.Data = diaries
}
