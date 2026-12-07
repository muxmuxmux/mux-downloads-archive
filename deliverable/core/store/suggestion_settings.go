package store

import (
	"context"
	"encoding/json"
	"errors"
)

const (
	PeopleSuggestionsStandard = "standard"
	PeopleSuggestionsStrict   = "strict"
	mergeSuggestionScope      = "app:merge-suggestions"
	mergeSuggestionKey        = "settings"
)

// SuggestionSettings controls which suggestions are shown on this device.
type SuggestionSettings struct {
	PeopleMode            string `json:"people_mode"`
	IncludePossibleGroups bool   `json:"include_possible_groups"`
}

func (s *Store) SuggestionSettings(ctx context.Context) (SuggestionSettings, error) {
	settings := SuggestionSettings{PeopleMode: PeopleSuggestionsStandard, IncludePossibleGroups: true}
	values, err := s.Prefs(ctx, mergeSuggestionScope)
	if err != nil || values[mergeSuggestionKey] == "" {
		return settings, err
	}
	if err = json.Unmarshal([]byte(values[mergeSuggestionKey]), &settings); err != nil {
		return SuggestionSettings{}, err
	}
	return settings, nil
}

func (s *Store) SetSuggestionSettings(ctx context.Context, settings SuggestionSettings) error {
	if settings.PeopleMode != PeopleSuggestionsStandard && settings.PeopleMode != PeopleSuggestionsStrict {
		return errors.New("choose Standard or Stricter people suggestions")
	}
	data, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	return s.SetPref(ctx, mergeSuggestionScope, mergeSuggestionKey, string(data))
}
