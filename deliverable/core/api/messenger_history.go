package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/localmx"
	"most/core/networks"
	"most/core/store"
)

// Messenger encrypted history (chat-networks.md "Messenger encrypted history", safety.md
// "Messenger encrypted history").
const (
	encHistoryScope = "messenger-history"
	// encHistoryGap and encHistoryDayCap are the Meta pacing: one page at a time per account, at
	// least 20 seconds apart, at most 300 pages a day.
	encHistoryGap    = 20 * time.Second
	encHistoryDayCap = 300
	// encHistoryConfirmAt is the attempts-left count at and below which the user must confirm.
	encHistoryConfirmAt = 2
	encHistoryOffline   = time.Minute
	encHistoryIdle      = time.Hour
)

var (
	errEncHistoryConfirm    = errors.New("Messenger has few PIN attempts left. Confirm that you understand history may be lost")
	errEncHistoryNoAttempts = errors.New("Messenger reports no PIN attempts left. Reset your PIN in Messenger on a device where your chats are available")
	errEncHistoryOffline    = errors.New("the Messenger account is not connected")
	errEncHistoryStatus     = errors.New("could not check the Messenger PIN backup")
	errEncHistoryOutcome    = errors.New("Messenger did not confirm the outcome. Check backup status before trying another PIN")
	errEncHistoryUnenrolled = errors.New("this device is not enrolled in the Messenger backup")
)

// encHistoryState is one account's restore job, kept in prefs so it survives a restart.
type encHistoryState struct {
	Active bool `json:"active,omitempty"`
	Paused bool `json:"paused,omitempty"`
	// Queue holds the conversations still to restore, the current one first.
	Queue    []int64 `json:"queue,omitempty"`
	Total    int     `json:"total,omitempty"`
	Done     int     `json:"done,omitempty"`
	Reopened bool    `json:"reopened,omitempty"`
	Messages int     `json:"messages,omitempty"`
	Day      string  `json:"day,omitempty"`
	Pages    int     `json:"pages,omitempty"`
	Next     int64   `json:"next,omitempty"`
	Status   string  `json:"status,omitempty"`
}

type encHistoryRuntime struct {
	mu      sync.Mutex
	attempt sync.Mutex
	wake    chan struct{}
}

func encHistoryDay(t time.Time) string { return t.Format("2006-01-02") }

func encHistoryNextDay(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d+1, 0, 0, 0, 0, t.Location())
}

// due is when the job's next page may run, 0 when nothing is to run.
func (s encHistoryState) due(now time.Time) int64 {
	if !s.Active || s.Paused || len(s.Queue) == 0 {
		return 0
	}
	if s.Day == encHistoryDay(now) && s.Pages >= encHistoryDayCap {
		return encHistoryNextDay(now).UnixMilli()
	}
	return max(s.Next, 1)
}

// start begins a job over the given chats; a running job keeps its progress.
func (s *encHistoryState) start(queue []int64) {
	if s.Active {
		s.Paused = false
		return
	}
	*s = encHistoryState{Active: true, Queue: queue, Total: len(queue), Messages: s.Messages, Day: s.Day, Pages: s.Pages}
	s.Status = "Restoring encrypted chat history."
	s.finishIfEmpty()
}

func (s *encHistoryState) finishIfEmpty() {
	if s.Active && len(s.Queue) == 0 {
		s.Active, s.Paused, s.Reopened, s.Next = false, false, false, 0
		s.Status = fmt.Sprintf("Restored %d messages from %d chats.", s.Messages, s.Total)
	}
}

func (s *encHistoryState) nextChat() {
	if len(s.Queue) > 0 {
		s.Queue = s.Queue[1:]
		s.Done++
	}
	s.Reopened = false
	s.finishIfEmpty()
}

// afterPage records one page sent to Messenger. An error ends that chat's pass.
func (s *encHistoryState) afterPage(now time.Time, added int, chatDone bool, err error) {
	if s.Day != encHistoryDay(now) {
		s.Day, s.Pages = encHistoryDay(now), 0
	}
	s.Pages++
	s.Next = now.Add(encHistoryGap).UnixMilli()
	s.Messages += max(added, 0)
	s.Reopened = true
	if err != nil {
		s.Status = "Couldn't restore one chat. Continuing with the next."
		chatDone = true
	} else {
		s.Status = "Restoring encrypted chat history."
	}
	if chatDone {
		s.nextChat()
	}
}

func encHistoryStates(raw map[string]string) map[string]encHistoryState {
	out := map[string]encHistoryState{}
	for key, value := range raw {
		account, ok := strings.CutPrefix(key, "account:")
		if !ok {
			continue
		}
		var state encHistoryState
		if json.Unmarshal([]byte(value), &state) == nil {
			out[account] = state
		}
	}
	return out
}

func (c *Core) encHistoryState(accountID string) (encHistoryState, error) {
	raw, err := c.Store.Prefs(c.ctx, encHistoryScope)
	if err != nil {
		return encHistoryState{}, err
	}
	return encHistoryStates(raw)[accountID], nil
}

func (c *Core) saveEncHistory(accountID string, state encHistoryState) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return c.Store.SetPref(c.ctx, encHistoryScope, "account:"+accountID, string(raw))
}

func (c *Core) encHistoryChanged() {
	c.publish(map[string]any{"type": "messenger_history.changed"})
	c.wakeEncHistory()
}

func (c *Core) wakeEncHistory() {
	if c.encHist.wake == nil {
		return
	}
	select {
	case c.encHist.wake <- struct{}{}:
	default:
	}
}

// encHistoryPager restores one page of one chat. skip means the chat is not an encrypted Messenger
// chat and nothing was sent. errEncHistoryOffline means nothing was sent and the job should wait.
type encHistoryPager interface {
	page(ctx context.Context, account *store.Account, conv int64, reopen bool) (added int, done, skip bool, err error)
}

// encHistoryStep runs at most one due page and returns how long to wait before the next step.
func (c *Core) encHistoryStep(pager encHistoryPager) time.Duration {
	c.encHist.mu.Lock()
	raw, err := c.Store.Prefs(c.ctx, encHistoryScope)
	if err != nil {
		c.encHist.mu.Unlock()
		return encHistoryOffline
	}
	now := c.now()
	var accountID string
	var state encHistoryState
	var due int64
	for id, s := range encHistoryStates(raw) {
		if d := s.due(now); d > 0 && (due == 0 || d < due) {
			accountID, state, due = id, s, d
		}
	}
	c.encHist.mu.Unlock()
	if accountID == "" {
		return encHistoryIdle
	}
	if wait := time.UnixMilli(due).Sub(now); wait > 0 {
		return wait
	}
	conv := state.Queue[0]
	account, err := c.Store.GetAccount(c.ctx, accountID)
	if err != nil || account == nil {
		account = nil
	}
	added, done, skip := 0, false, false
	if account == nil {
		skip = true
	} else {
		ctx, cancel := context.WithTimeout(c.ctx, 2*time.Minute)
		added, done, skip, err = pager.page(ctx, account, conv, !state.Reopened)
		cancel()
	}
	c.encHist.mu.Lock()
	defer c.encHist.mu.Unlock()
	current, readErr := c.encHistoryState(accountID)
	if readErr != nil || !current.Active || len(current.Queue) == 0 || current.Queue[0] != conv {
		return 0
	}
	now = c.now()
	switch {
	case errors.Is(err, errEncHistoryOffline) || errors.Is(err, errEncHistoryUnenrolled):
		current.Next = now.Add(encHistoryOffline).UnixMilli()
		current.Status = "Waiting for the Messenger account to connect."
	case skip:
		current.nextChat()
	default:
		if err != nil {
			c.log.Warn().Err(err).Msg("Messenger encrypted history page failed")
		}
		current.afterPage(now, added, done, err)
	}
	if c.saveEncHistory(accountID, current) != nil {
		return encHistoryOffline
	}
	c.publish(map[string]any{"type": "messenger_history.changed"})
	return 0
}

func (c *Core) encHistoryLoop() {
	defer c.peopleWG.Done()
	for {
		wait := c.encHistoryStep((*coreEncHistoryPager)(c))
		timer := time.NewTimer(wait)
		select {
		case <-c.ctx.Done():
			timer.Stop()
			return
		case <-c.encHist.wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// encHistoryLogin is the exact connected Messenger login of an account.
func (c *Core) encHistoryLogin(accountID string) (*store.Account, *bridgev2.UserLogin, networks.EncryptedHistory, error) {
	account, err := c.Store.GetAccount(c.ctx, accountID)
	if err != nil {
		return nil, nil, nil, err
	} else if account == nil || account.Network != "messenger" {
		return nil, nil, nil, errors.New("encrypted history restore is only available for Messenger accounts")
	}
	h, err := c.bridge(account.Network)
	if err != nil || h.br == nil {
		return account, nil, nil, errEncHistoryOffline
	}
	login := h.br.GetCachedUserLoginByID(networkid.UserLoginID(account.LoginID))
	if login == nil || login.Client == nil || !login.Client.IsLoggedIn() {
		return account, nil, nil, errEncHistoryOffline
	}
	history := networks.MessengerEncryptedHistory(login)
	if history == nil {
		return account, nil, nil, errors.New("encrypted history restore is only available for Messenger accounts")
	}
	return account, login, history, nil
}

type coreEncHistoryPager Core

func (p *coreEncHistoryPager) page(ctx context.Context, account *store.Account, conv int64, reopen bool) (int, bool, bool, error) {
	c := (*Core)(p)
	r, err := c.chatRoom(conv)
	if err != nil || r.portal == nil || r.conv.AccountID != account.ID {
		return 0, false, true, nil
	}
	if r.login == nil || r.login.ID != networkid.UserLoginID(account.LoginID) || r.login.Client == nil || !r.login.Client.IsLoggedIn() {
		return 0, false, false, errEncHistoryOffline
	}
	history := networks.MessengerEncryptedHistory(r.login)
	if history == nil || !history.IsEncryptedPortal(r.portal) {
		return 0, false, true, nil
	} else if !history.Enrolled() {
		return 0, false, false, errEncHistoryUnenrolled
	}
	db := r.h.br.DB
	if anchor, err := db.Message.GetFirstPortalMessage(ctx, r.portal.PortalKey); err != nil {
		return 0, false, false, err
	} else if anchor == nil {
		// Without a message there is nothing to page back from; the chat's own first sync does it.
		return 0, false, true, nil
	}
	if reopen {
		if _, err := history.Reopen(ctx, r.portal); err != nil {
			return 0, false, false, err
		}
	}
	task, err := db.BackfillTask.GetNextForPortal(ctx, r.portal.PortalKey, true)
	if err != nil {
		return 0, false, false, err
	} else if task == nil || task.UserLoginID != r.login.ID {
		return 0, false, true, nil
	} else if task.IsDone {
		return 0, true, false, nil
	}
	before, err := c.Store.CountMessages(ctx, conv)
	if err != nil {
		return 0, false, false, err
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
	case err = <-result:
	default:
		err = errors.New("the history page did not complete")
	}
	if err != nil && strings.Contains(err.Error(), "no messages left to backfill after cutting off") {
		// Every message on the page was already stored; the cursor still moved back.
		err = nil
	}
	after, countErr := c.Store.CountMessages(ctx, conv)
	if countErr != nil {
		after = before
	}
	task, taskErr := db.BackfillTask.GetNextForPortal(ctx, r.portal.PortalKey, true)
	done := taskErr == nil && (task == nil || task.IsDone)
	return after - before, done, false, err
}

// encHistoryQueue lists the account's encrypted Messenger chats, most recent activity first.
func (c *Core) encHistoryQueue(ctx context.Context, account *store.Account, history networks.EncryptedHistory) ([]int64, error) {
	ids, err := c.Store.RestoreConversations(ctx, account.ID)
	if err != nil {
		return nil, err
	}
	out := []int64{}
	for _, id := range ids {
		r, err := c.chatRoom(id)
		if err != nil || r.portal == nil || !history.IsEncryptedPortal(r.portal) {
			continue
		}
		out = append(out, id)
	}
	return out, nil
}

// extractPIN copies the digits of a JSON string into a fresh buffer and zeroes raw.
func extractPIN(raw json.RawMessage) ([]byte, error) {
	defer clear(raw)
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) != 8 || trimmed[0] != '"' || trimmed[7] != '"' {
		return nil, networks.ErrHistoryPINFormat
	}
	pin := make([]byte, 6)
	for i, b := range trimmed[1:7] {
		if b < '0' || b > '9' {
			clear(pin)
			return nil, networks.ErrHistoryPINFormat
		}
		pin[i] = b
	}
	return pin, nil
}

func encHistoryNeedsConfirm(attempts *int, confirmed bool) error {
	if attempts == nil {
		return nil
	} else if *attempts <= 0 {
		return errEncHistoryNoAttempts
	} else if *attempts <= encHistoryConfirmAt && !confirmed {
		return errEncHistoryConfirm
	}
	return nil
}

func encHistoryProgress(state encHistoryState) map[string]any {
	return map[string]any{
		"active": state.Active, "paused": state.Paused, "total": state.Total, "done": state.Done,
		"messages": state.Messages, "status": state.Status,
	}
}

func (c *Core) handleMessengerHistory(method string, params json.RawMessage) (any, error) {
	if method == "messenger_history.restore" {
		return c.restoreMessengerHistory(params)
	}
	p, err := parse[struct {
		Account string `json:"account_id"`
	}](params)
	if err != nil {
		return nil, err
	}
	switch method {
	case "messenger_history.progress":
		account, err := c.Store.GetAccount(c.ctx, p.Account)
		if err != nil {
			return nil, err
		} else if account == nil || account.Network != "messenger" || account.LoginID == "" {
			return map[string]any{"supported": false}, nil
		}
		if _, err := networks.Get("messenger"); err != nil {
			return map[string]any{"supported": false}, nil
		}
		c.encHist.mu.Lock()
		state, err := c.encHistoryState(p.Account)
		c.encHist.mu.Unlock()
		if err != nil {
			return nil, err
		}
		out := encHistoryProgress(state)
		out["supported"] = true
		out["connected"] = false
		if _, _, history, err := c.encHistoryLogin(p.Account); err == nil {
			out["connected"] = true
			out["enrolled"] = history.Enrolled()
		}
		return out, nil
	case "messenger_history.status":
		_, _, history, err := c.encHistoryLogin(p.Account)
		if err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(c.ctx, time.Minute)
		defer cancel()
		status, err := history.Status(ctx)
		if err != nil {
			return nil, errEncHistoryStatus
		}
		return map[string]any{"enrolled": status.Enrolled, "pending": status.Pending,
			"has_backup": status.HasBackup, "attempts_remaining": status.AttemptsRemaining}, nil
	case "messenger_history.start":
		// An enrolled device restores without a PIN.
		account, _, history, err := c.encHistoryLogin(p.Account)
		if err != nil {
			return nil, err
		} else if !history.Enrolled() {
			return nil, errEncHistoryUnenrolled
		}
		return c.startEncHistory(account, history)
	case "messenger_history.pause", "messenger_history.resume":
		c.encHist.mu.Lock()
		state, err := c.encHistoryState(p.Account)
		if err == nil {
			if method == "messenger_history.pause" && state.Active {
				state.Paused, state.Status = true, "Paused."
			} else if method == "messenger_history.resume" && state.Active {
				state.Paused, state.Status = false, "Restoring encrypted chat history."
			}
			err = c.saveEncHistory(p.Account, state)
		}
		c.encHist.mu.Unlock()
		if err == nil {
			c.encHistoryChanged()
		}
		return nil, err
	}
	return nil, fmt.Errorf("unknown method %q", method)
}

// restoreMessengerHistory makes exactly one PIN attempt for one tap. The PIN is never stored or
// logged, and every buffer that held it is zeroed.
func (c *Core) restoreMessengerHistory(params json.RawMessage) (any, error) {
	defer clear(params)
	var p struct {
		Account string          `json:"account_id"`
		Confirm bool            `json:"confirm_risk"`
		PIN     json.RawMessage `json:"pin"`
	}
	err := json.Unmarshal(params, &p)
	pin, pinErr := extractPIN(p.PIN)
	defer clear(pin)
	if err != nil {
		return nil, errors.New("invalid params")
	} else if pinErr != nil {
		return nil, pinErr
	}
	if !c.encHist.attempt.TryLock() {
		return nil, networks.ErrHistoryRunning
	}
	defer c.encHist.attempt.Unlock()
	account, _, history, err := c.encHistoryLogin(p.Account)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(c.ctx, 2*time.Minute)
	defer cancel()
	status, err := history.Status(ctx)
	if err != nil {
		return nil, errEncHistoryStatus
	}
	if !status.Enrolled {
		if status.Pending {
			return nil, networks.ErrHistoryPending
		} else if !status.HasBackup {
			return nil, networks.ErrHistoryNoBackup
		} else if err := encHistoryNeedsConfirm(status.AttemptsRemaining, p.Confirm); err != nil {
			return map[string]any{"accepted": false, "attempts_remaining": status.AttemptsRemaining, "needs_confirm": errors.Is(err, errEncHistoryConfirm)}, nil
		}
		err = history.RestoreWithPIN(ctx, pin)
		var refused *networks.HistoryPINError
		if errors.As(err, &refused) {
			return map[string]any{"accepted": false, "attempts_remaining": refused.AttemptsRemaining}, nil
		} else if err != nil {
			switch {
			case errors.Is(err, networks.ErrHistoryNoBackup):
				return nil, networks.ErrHistoryNoBackup
			case errors.Is(err, networks.ErrHistoryPending):
				return nil, networks.ErrHistoryPending
			case errors.Is(err, networks.ErrHistoryRunning):
				return nil, networks.ErrHistoryRunning
			case errors.Is(err, networks.ErrHistoryPINFormat):
				return nil, networks.ErrHistoryPINFormat
			default:
				return nil, errEncHistoryOutcome
			}
		}
	}
	return c.startEncHistory(account, history)
}

func (c *Core) startEncHistory(account *store.Account, history networks.EncryptedHistory) (any, error) {
	queue, err := c.encHistoryQueue(c.ctx, account, history)
	if err != nil {
		return nil, err
	}
	c.encHist.mu.Lock()
	state, err := c.encHistoryState(account.ID)
	if err == nil {
		state.start(queue)
		err = c.saveEncHistory(account.ID, state)
	}
	c.encHist.mu.Unlock()
	if err != nil {
		return nil, err
	}
	c.encHistoryChanged()
	return map[string]any{"accepted": true, "total": state.Total}, nil
}

func messengerHistoryErrorCode(err error) string {
	switch {
	case errors.Is(err, errEncHistoryOffline):
		return "messenger_history_offline"
	case errors.Is(err, errEncHistoryStatus):
		return "messenger_history_status_failed"
	case errors.Is(err, networks.ErrHistoryNoBackup):
		return "messenger_history_no_pin_backup"
	case errors.Is(err, networks.ErrHistoryPending):
		return "messenger_history_pending"
	case errors.Is(err, networks.ErrHistoryRunning):
		return "messenger_history_running"
	default:
		return ""
	}
}
