package api

import (
	"encoding/json"
	"errors"

	"most/core/sources/github"
)

const githubInboxPrefs = "github-inbox-sync"

func githubInboxModes(defaultMode, mode github.PollCadence, isDefault bool) (github.PollCadence, github.PollCadence) {
	if !github.ValidPollCadence(defaultMode) {
		defaultMode = github.PollDefault
	}
	if isDefault {
		return defaultMode, defaultMode
	}
	if !github.ValidPollCadence(mode) {
		return "", defaultMode
	}
	return mode, mode
}

func (c *Core) githubInboxMode(accountID string) (mode, effective github.PollCadence, err error) {
	prefs, err := c.Store.Prefs(c.ctx, githubInboxPrefs)
	if err != nil {
		return "", "", err
	}
	var saved string
	if accountID != "" {
		saved, err = c.Store.SourceState(c.ctx, accountID, githubInboxPrefs)
		if err != nil {
			return "", "", err
		}
	}
	mode, effective = githubInboxModes(github.PollCadence(prefs["default"]), github.PollCadence(saved), accountID == "")
	return mode, effective, nil
}

func (c *Core) handleGitHubInboxSync(method string, params json.RawMessage) (any, error) {
	p, err := parse[struct {
		Account string             `json:"account_id"`
		Mode    github.PollCadence `json:"mode"`
	}](params)
	if err != nil {
		return nil, err
	}
	if p.Account != "" {
		account, err := c.Store.GetAccount(c.ctx, p.Account)
		if err != nil {
			return nil, err
		}
		if account == nil || account.Network != github.Network {
			return nil, errors.New("choose a GitHub account")
		}
	}
	switch method {
	case "github.inbox_sync":
		mode, effective, err := c.githubInboxMode(p.Account)
		return map[string]any{"mode": mode, "effective": effective}, err
	case "github.inbox_sync.set":
		if !github.ValidPollCadence(p.Mode) && !(p.Account != "" && p.Mode == "") {
			return nil, errors.New("invalid inbox sync cadence")
		}
		c.github.pollSettingsMu.Lock()
		err = c.setGitHubInboxMode(p.Account, p.Mode)
		c.github.pollSettingsMu.Unlock()
		if err != nil {
			return nil, err
		}
		c.publish(map[string]any{"type": "github.inbox_sync.changed"})
		c.publishNextTimer()
		return nil, nil
	case "github.inbox_sync.now":
		if p.Account == "" {
			return nil, errors.New("choose a GitHub account")
		}
		account := c.githubAccountByID(p.Account)
		if account == nil {
			return nil, errors.New("this GitHub account is not signed in")
		}
		return nil, account.SyncNow()
	}
	return nil, errors.New("unknown inbox sync method")
}

// setGitHubInboxMode applies the stored decision to existing workers under pollSettingsMu.
func (c *Core) setGitHubInboxMode(accountID string, mode github.PollCadence) error {
	accounts := c.githubAccounts()
	if accountID != "" {
		effective := mode
		if effective == "" {
			_, value, err := c.githubInboxMode("")
			if err != nil {
				return err
			}
			effective = value
		}
		if err := c.Store.SetSourceState(c.ctx, accountID, githubInboxPrefs, string(mode)); err != nil {
			return err
		}
		for _, account := range accounts {
			if account.ID() == accountID {
				account.SetPollCadence(effective)
				break
			}
		}
		return nil
	}
	var inheritors []*github.Account
	for _, account := range accounts {
		saved, err := c.Store.SourceState(c.ctx, account.ID(), githubInboxPrefs)
		if err != nil {
			return err
		}
		if !github.ValidPollCadence(github.PollCadence(saved)) {
			inheritors = append(inheritors, account)
		}
	}
	if err := c.Store.SetPref(c.ctx, githubInboxPrefs, "default", string(mode)); err != nil {
		return err
	}
	for _, account := range inheritors {
		account.SetPollCadence(mode)
	}
	return nil
}
