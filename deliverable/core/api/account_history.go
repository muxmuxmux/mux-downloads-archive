package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/localmx"
	"most/core/store"
)

const (
	historyScope    = "account-history"
	historyDefault  = "on_demand"
	historyInterval = 7 * 24 * time.Hour
	historyRetry    = time.Hour
)

func supportsOlderHistory(network string) bool { return network == "matrix" || network == "reddit" }

type historyDefaultSettings struct {
	Mode    string `json:"mode"`
	Changed int64  `json:"changed"`
}

type accountHistoryState struct {
	Mode      string `json:"mode,omitempty"`
	Changed   int64  `json:"changed,omitempty"`
	Manual    int64  `json:"manual,omitempty"`
	Requested int64  `json:"requested,omitempty"`
	Retry     int64  `json:"retry,omitempty"`
	Attempts  int    `json:"attempts,omitempty"`
	Cursor    int64  `json:"cursor,omitempty"`
	Next      int64  `json:"next,omitempty"`
	Status    string `json:"status,omitempty"`
}

func historyMode(mode string) bool {
	return mode == "off" || mode == historyDefault || mode == "weekly"
}

func historySettings(raw map[string]string) historyDefaultSettings {
	cfg := historyDefaultSettings{}
	_ = json.Unmarshal([]byte(raw["default"]), &cfg)
	if !historyMode(cfg.Mode) {
		cfg.Mode = historyDefault
	}
	return cfg
}

func historyState(raw map[string]string, accountID string) accountHistoryState {
	state := accountHistoryState{}
	_ = json.Unmarshal([]byte(raw["account:"+accountID]), &state)
	return state
}

func (s accountHistoryState) effective(d historyDefaultSettings) string {
	if historyMode(s.Mode) {
		return s.Mode
	}
	return d.Mode
}

func (s accountHistoryState) due(d historyDefaultSettings) int64 {
	mode := s.effective(d)
	if mode == "off" {
		return 0
	}
	if s.Manual != 0 {
		return max(s.Requested, s.Retry)
	}
	if mode != "weekly" {
		return 0
	}
	changed := d.Changed
	if historyMode(s.Mode) {
		changed = s.Changed
	}
	return max(s.Next, changed+historyInterval.Milliseconds())
}

func (c *Core) saveHistory(key string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return c.Store.SetPref(c.ctx, historyScope, key, string(raw))
}

func (c *Core) historyChanged() {
	c.publish(map[string]any{"type": "account_history.changed"})
	select {
	case c.reminderWake <- struct{}{}:
	default:
	}
	c.publishNextTimer()
}

func (c *Core) handleAccountHistory(method string, params json.RawMessage) (any, error) {
	p, err := parse[struct {
		Account      string `json:"account_id"`
		Conversation int64  `json:"conversation_id"`
		After        int64  `json:"after"`
		Mode         string `json:"mode"`
	}](params)
	if err != nil {
		return nil, err
	}
	c.historyMu.Lock()
	out, changed, err := c.accountHistoryAction(method, p.Account, p.Conversation, p.After, p.Mode)
	c.historyMu.Unlock()
	if changed {
		c.historyChanged()
		if method == "account_history.pull" {
			c.runAccountHistory()
		}
	}
	return out, err
}

func (c *Core) accountHistoryAction(method, accountID string, conversation, after int64, mode string) (any, bool, error) {
	raw, err := c.Store.Prefs(c.ctx, historyScope)
	if err != nil {
		return nil, false, err
	}
	defaults := historySettings(raw)
	now := c.now().UnixMilli()
	if accountID == "" {
		switch method {
		case "account_history.get":
			return map[string]any{"mode": defaults.Mode}, false, nil
		case "account_history.set":
			if !historyMode(mode) {
				return nil, false, errors.New("invalid history mode")
			}
			if defaults.Mode == mode {
				return nil, false, nil
			}
			err := c.saveHistory("default", historyDefaultSettings{mode, now})
			return nil, err == nil, err
		default:
			return nil, false, errors.New("choose an account")
		}
	}
	account, err := c.Store.GetAccount(c.ctx, accountID)
	if err != nil {
		return nil, false, err
	}
	if account == nil || !supportsOlderHistory(account.Network) {
		if method == "account_history.get" {
			return map[string]bool{"supported": false}, false, nil
		}
		return nil, false, errors.New("older history is not available for this account")
	}
	state := historyState(raw, accountID)
	key := "account:" + accountID
	switch method {
	case "account_history.get":
		return map[string]any{"supported": true, "mode": state.Mode, "effective": state.effective(defaults),
			"status": state.Status, "pending": state.Manual != 0 && state.effective(defaults) != "off"}, false, nil
	case "account_history.set":
		if mode != "" && !historyMode(mode) {
			return nil, false, errors.New("invalid history mode")
		}
		if state.Mode == mode {
			return nil, false, nil
		}
		state.Mode, state.Changed, state.Next = mode, now, 0
		if state.effective(defaults) == "off" {
			state.Manual, state.Requested, state.Retry, state.Attempts, state.Status = 0, 0, 0, 0, ""
		}
		err = c.saveHistory(key, state)
		return nil, err == nil, err
	case "account_history.chats":
		chats, err := c.Store.AccountHistoryConversations(c.ctx, accountID, after)
		return chats, false, err
	case "account_history.pull":
		if state.effective(defaults) == "off" {
			return nil, false, errors.New("older history is off")
		}
		if state.Manual != 0 {
			return nil, false, errors.New("a history request is already queued")
		}
		if _, err := c.Store.AccountHistoryConversation(c.ctx, accountID, conversation); err != nil {
			return nil, false, errors.New("choose an eligible chat from this account")
		}
		state.Manual, state.Requested, state.Retry, state.Attempts, state.Status = conversation, now, 0, 0, "History request queued."
		err = c.saveHistory(key, state)
		return nil, err == nil, err
	}
	return nil, false, fmt.Errorf("unknown method %q", method)
}

type historyWork struct {
	account *store.Account
	state   accountHistoryState
}

func (c *Core) historyWork() (historyWork, int64) {
	raw, err := c.Store.Prefs(c.ctx, historyScope)
	if err != nil || len(raw) == 0 {
		return historyWork{}, 0
	}
	accounts, err := c.Store.ListAccounts(c.ctx)
	if err != nil {
		return historyWork{}, 0
	}
	d := historySettings(raw)
	var next historyWork
	var due int64
	for _, a := range accounts {
		if !supportsOlderHistory(a.Network) {
			continue
		}
		state := historyState(raw, a.ID)
		if when := state.due(d); when > 0 && (due == 0 || when < due) {
			next, due = historyWork{a, state}, when
		}
	}
	return next, due
}

func (c *Core) nextAccountHistoryDue() int64 {
	_, due := c.historyWork()
	return due
}

func (c *Core) runAccountHistory() {
	c.historyMu.Lock()
	defer c.historyMu.Unlock()
	if c.historyRunning || c.ctx.Err() != nil {
		return
	}
	work, due := c.historyWork()
	if work.account == nil || due > c.now().UnixMilli() {
		return
	}
	c.historyRunning = true
	c.peopleWG.Add(1)
	go func() {
		defer c.peopleWG.Done()
		c.executeAccountHistory(work)
		c.historyMu.Lock()
		c.historyRunning = false
		c.historyMu.Unlock()
		c.historyChanged()
	}()
}

func (c *Core) executeAccountHistory(work historyWork) {
	a, state := work.account, work.state
	conv := state.Manual
	var err error
	if conv == 0 {
		var chats []*store.Conversation
		chats, err = c.Store.AccountHistoryConversations(c.ctx, a.ID, state.Cursor)
		if err == nil && len(chats) == 0 && state.Cursor != 0 {
			chats, err = c.Store.AccountHistoryConversations(c.ctx, a.ID, 0)
		}
		if len(chats) > 0 {
			conv = chats[0].ID
		}
	}
	// Record the weekly slot before calling the provider. Restarts may skip a
	// weekly pass interrupted mid-page, but cannot dispatch another page for it.
	c.historyMu.Lock()
	raw, readErr := c.Store.Prefs(c.ctx, historyScope)
	if readErr != nil || historyState(raw, a.ID) != state ||
		state.effective(historySettings(raw)) == "off" {
		c.historyMu.Unlock()
		return
	}
	if state.Manual == 0 {
		if state.effective(historySettings(raw)) != "weekly" {
			c.historyMu.Unlock()
			return
		}
		state.Next = c.now().Add(historyInterval).UnixMilli()
		state.Cursor = conv
		if c.saveHistory("account:"+a.ID, state) != nil {
			c.historyMu.Unlock()
			return
		}
	}
	c.historyMu.Unlock()
	status := "No eligible chats found."
	if conv != 0 && err == nil {
		ctx, cancel := context.WithTimeout(c.ctx, 45*time.Second)
		defer cancel()
		status, err = c.pullAccountHistory(ctx, a, conv, state.Requested)
	}
	c.historyMu.Lock()
	defer c.historyMu.Unlock()
	raw, readErr = c.Store.Prefs(c.ctx, historyScope)
	if readErr != nil {
		return
	}
	current := historyState(raw, a.ID)
	if current != state {
		return
	}
	if err != nil {
		if state.Manual != 0 {
			current.Attempts++
			if current.Attempts < 3 {
				current.Retry = c.now().Add(historyRetry).UnixMilli()
				status = "Could not load older history. Will retry when the account is available."
			} else {
				current.Manual, current.Requested, current.Retry, current.Attempts = 0, 0, 0, 0
				status = "Could not load older history. Check the connection and try again."
			}
		} else {
			status = "Could not load older history on the last weekly pass."
		}
	} else {
		current.Manual, current.Requested, current.Retry, current.Attempts = 0, 0, 0, 0
	}
	current.Status = status
	if err := c.saveHistory("account:"+a.ID, current); err != nil && c.ctx.Err() == nil {
		c.log.Warn().Msg("Could not save account history progress")
	}
}

func (c *Core) pullAccountHistory(ctx context.Context, account *store.Account, conversation, requested int64) (status string, resultErr error) {
	defer func() {
		if recover() != nil {
			status, resultErr = "", errors.New("the history connector failed")
		}
	}()
	if _, err := c.Store.AccountHistoryConversation(ctx, account.ID, conversation); err != nil {
		return "The requested chat is no longer available.", nil
	}
	r, err := c.chatRoom(conversation)
	if err != nil || r.portal == nil || r.login == nil || r.conv.AccountID != account.ID ||
		r.conv.Network != account.Network || r.login.ID != networkid.UserLoginID(account.LoginID) || !r.login.Client.IsLoggedIn() {
		return "", errors.New("exact account login is not available")
	}
	if _, ok := r.login.Client.(bridgev2.BackfillingNetworkAPI); !ok {
		return "Older history is unavailable for this chat.", nil
	}
	db := r.h.br.DB
	anchor, err := db.Message.GetFirstPortalMessage(ctx, r.portal.PortalKey)
	if err != nil {
		return "", err
	}
	if anchor == nil {
		return "This chat has no history anchor yet.", nil
	}
	tasks := db.BackfillTask
	if err := tasks.EnsureExists(ctx, r.portal.PortalKey, r.login.ID); err != nil {
		return "", err
	}
	task, err := tasks.GetNextForPortal(ctx, r.portal.PortalKey, true)
	if err != nil {
		return "", err
	}
	if task == nil || task.UserLoginID != r.login.ID {
		return "", errors.New("history task account does not match")
	}
	if task.IsDone {
		return "The provider has no more available history for this chat.", nil
	}
	if requested != 0 && task.CompletedAt.UnixMilli() >= requested {
		return "History page checked.", nil
	}
	result := make(chan error, 1)
	manual := bridgev2.ManualBackfill{Source: r.login, Portal: r.portal, DoneCallback: func(err error) {
		select {
		case result <- err:
		default:
		}
	}}
	manual.Do(localmx.WithOlderHistory(ctx))
	select {
	case err := <-result:
		if err != nil {
			return "", err
		}
		return "History page checked.", nil
	default:
		return "", errors.New("the provider has not completed the history page")
	}
}
