package api

import (
	"encoding/json"
	"errors"
	"time"

	"most/core/store"
)

func (c *Core) refreshSuggestionEvidence() error {
	rebuilt := false
	_, err, _ := c.suggestionRefresh.Do("evidence", func() (any, error) {
		rebuilt = true
		c.suggestionSettingsMu.Lock()
		defer c.suggestionSettingsMu.Unlock()
		avatars := c.people.AvatarIndex
		if avatars == nil {
			return nil, c.people.RefreshSuggestions(c.ctx)
		}
		avatars.RetryUnavailable()
		revision := avatars.Revision()
		if err := c.people.RefreshSuggestions(c.ctx); err != nil {
			return nil, err
		}
		avatars.Work(c.ctx, 512, 2*time.Second)
		if avatars.Revision() != revision {
			return nil, c.people.RefreshSuggestions(c.ctx)
		}
		return nil, nil
	})
	if rebuilt && err == nil {
		c.publishPeopleSuggestions(c.discoveryHidden(c.ctx))
	}
	return err
}

func (c *Core) recalculateSuggestions(profileID string) error {
	if profileID != "" && profileID != store.EverythingProfile && profileID != store.GlobalProfile {
		profile, err := c.Store.GetProfile(c.ctx, profileID)
		if err != nil {
			return err
		}
		if profile == nil {
			return errors.New("the selected profile is unavailable")
		}
	}
	if err := c.refreshSuggestionEvidence(); err != nil {
		return err
	}
	_, err := c.groupSuggestionSnapshot(profileID, c.discoveryHidden(c.ctx))
	return err
}

func (c *Core) setSuggestionSettings(params json.RawMessage) (store.SuggestionSettings, error) {
	p, err := parse[struct {
		PeopleMode            string `json:"people_mode"`
		IncludePossibleGroups *bool  `json:"include_possible_groups"`
	}](params)
	if err != nil {
		return store.SuggestionSettings{}, err
	}
	if p.IncludePossibleGroups == nil {
		return store.SuggestionSettings{}, errors.New("choose whether to include possible group matches")
	}
	settings := store.SuggestionSettings{PeopleMode: p.PeopleMode, IncludePossibleGroups: *p.IncludePossibleGroups}
	c.suggestionSettingsMu.Lock()
	err = c.applySuggestionSettings(settings)
	c.suggestionSettingsMu.Unlock()
	if err != nil {
		return store.SuggestionSettings{}, err
	}
	c.publishPeopleSuggestions(c.discoveryHidden(c.ctx))
	return settings, nil
}

func (c *Core) applySuggestionSettings(settings store.SuggestionSettings) error {
	previous, err := c.Store.SuggestionSettings(c.ctx)
	if err != nil {
		return err
	}
	if settings == previous {
		return nil
	}
	if err = c.Store.SetSuggestionSettings(c.ctx, settings); err != nil {
		return err
	}
	if settings.PeopleMode != previous.PeopleMode {
		if err = c.people.RefreshSuggestions(c.ctx); err != nil {
			return errors.Join(err, c.Store.SetSuggestionSettings(c.ctx, previous))
		}
	}
	return nil
}

// avatarSuggestionLoop gives initial load priority and advances the local image index in batches.
func (c *Core) avatarSuggestionLoop() {
	defer c.peopleWG.Done()
	index := c.people.AvatarIndex
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-index.Wake():
		}
		delay := 1500 * time.Millisecond
		for {
			timer := time.NewTimer(delay)
			select {
			case <-c.ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			changed, pending := index.Work(c.ctx, 128, 250*time.Millisecond)
			if changed && c.people.RefreshSuggestions(c.ctx) == nil {
				c.publishPeopleSuggestions(c.discoveryHidden(c.ctx))
			}
			if !pending {
				break
			}
			delay = 350 * time.Millisecond
		}
	}
}
