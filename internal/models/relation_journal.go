package models

import (
	"encoding/json"
	"errors"
	"unicode/utf8"
)

// NOTE: 整组保存，避免压缩途中读到不匹配的触发条数和保留条数。
const RelationJournalLimitsKey = "relation_journal_limits"

type JournalTextLimit struct {
	Target int `json:"target"`
	Max    int `json:"max"`
}

func (l JournalTextLimit) TooLong(text string) bool {
	return utf8.RuneCountInString(text) > l.Max
}

type RelationJournalLimits struct {
	EntryLimit int              `json:"entry_limit"`
	KeepRecent int              `json:"keep_recent"`
	Note       JournalTextLimit `json:"note"`
	Entry      JournalTextLimit `json:"entry"`
	Summary    JournalTextLimit `json:"summary"`
	Draft      JournalTextLimit `json:"draft"`
}

func DefaultRelationJournalLimits() RelationJournalLimits {
	return RelationJournalLimits{
		EntryLimit: 8,
		KeepRecent: 3,
		Note:       JournalTextLimit{Target: 60, Max: 80},
		Entry:      JournalTextLimit{Target: 200, Max: 300},
		Summary:    JournalTextLimit{Target: 400, Max: 500},
		Draft:      JournalTextLimit{Target: 300, Max: 400},
	}
}

func (l RelationJournalLimits) SettingValue() string {
	b, _ := json.Marshal(l)
	return string(b)
}

func ParseRelationJournalLimits(raw string) (RelationJournalLimits, error) {
	var l RelationJournalLimits
	if err := json.Unmarshal([]byte(raw), &l); err != nil {
		return l, errors.New("关系历史设置格式有误，请填写整数")
	}
	if l.EntryLimit < 1 || l.KeepRecent < 1 || l.KeepRecent > l.EntryLimit {
		return l, errors.New("条数必须是正整数，保留条数不能超过压缩阈值")
	}
	for _, limit := range []JournalTextLimit{l.Note, l.Entry, l.Summary, l.Draft} {
		if limit.Target < 1 || limit.Target > limit.Max {
			return l, errors.New("字数必须是正整数，目标字数不能超过对应的接收上限")
		}
	}
	return l, nil
}

func LoadRelationJournalLimits() RelationJournalLimits {
	l, err := ParseRelationJournalLimits(GetSiteSetting(RelationJournalLimitsKey, ""))
	if err != nil {
		return DefaultRelationJournalLimits()
	}
	return l
}
