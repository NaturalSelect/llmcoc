package models

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	CharacterAppearanceMaxCharsKey     = "character_appearance_max_chars"
	CharacterTraitsMaxCharsKey         = "character_traits_max_chars"
	RegenGuidanceMaxCharsKey           = "regenerate_guidance_max_chars"
	DefaultCharacterAppearanceMaxChars = 100
	DefaultCharacterTraitsMaxChars     = 100
	DefaultRegenGuidanceMaxChars       = 200
)

type CharacterTextLimits struct {
	Appearance int
	Traits     int
}

func characterTextLimit(key string, fallback int) int {
	n, err := strconv.Atoi(strings.TrimSpace(GetSiteSetting(key, "")))
	if err != nil || n <= 0 {
		return fallback
	}
	return n
}

func LoadRegenGuidanceLimit() int {
	return characterTextLimit(RegenGuidanceMaxCharsKey, DefaultRegenGuidanceMaxChars)
}

func LoadCharacterTextLimits() CharacterTextLimits {
	return CharacterTextLimits{
		Appearance: characterTextLimit(CharacterAppearanceMaxCharsKey, DefaultCharacterAppearanceMaxChars),
		Traits:     characterTextLimit(CharacterTraitsMaxCharsKey, DefaultCharacterTraitsMaxChars),
	}
}

func (l CharacterTextLimits) ValidateAppearance(appearance string) error {
	if utf8.RuneCountInString(appearance) > l.Appearance {
		return fmt.Errorf("外貌描述不能超过%d字", l.Appearance)
	}
	return nil
}

func (l CharacterTextLimits) ValidateTraits(traits string) error {
	if utf8.RuneCountInString(traits) > l.Traits {
		return fmt.Errorf("性格特征不能超过%d字", l.Traits)
	}
	return nil
}
