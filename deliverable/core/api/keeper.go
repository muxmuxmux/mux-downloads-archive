package api

import (
	"errors"
	"most/core/localmx"
	"sync"
	"time"

	"maunium.net/go/mautrix/bridgev2/status"
)

// loginKeeper keeps chat logins connected (apps.md "Background connection"):
//   - it remembers each login's last state and when it changed, so a keepalive restart happens only
//     on a login that has been connected for a while and never races the connector's own reconnect;
//   - it serializes restarts per login, so two requests cause one restart;
//   - it recovers a login that ends in an unknown (non-auth) error, with backoff, until it connects.
type loginKeeper struct {
	mu         sync.Mutex
	states     map[string]keeperState // by account ID
	restarting map[string]bool
	attempts   map[string]int
	timers     map[string]*time.Timer

	// stableAfter is how long a login must have been CONNECTED before a keepalive may restart it.
	stableAfter time.Duration
	// backoff is the wait before each recovery attempt; the last value repeats.
	backoff []time.Duration
	// restart recreates and connects a login's client.
	restart func(accountID, reason string) error
	now     func() time.Time
	logf    func(accountID, msg string)
}

type keeperState struct {
	state string
	since time.Time
}

func newLoginKeeper(restart func(accountID, reason string) error) *loginKeeper {
	return &loginKeeper{
		states: map[string]keeperState{}, restarting: map[string]bool{}, attempts: map[string]int{}, timers: map[string]*time.Timer{},
		stableAfter: 15 * time.Second,
		backoff:     []time.Duration{10 * time.Second, 30 * time.Second, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute},
		restart:     restart,
		now:         time.Now,
		logf:        func(string, string) {},
	}
}

// onState records a login's new state. An unknown error schedules a recovery; connected cancels it.
func (k *loginKeeper) onState(accountID, state string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	prev := k.states[accountID]
	if prev.state != state {
		k.states[accountID] = keeperState{state: state, since: k.now()}
	}
	switch status.BridgeStateEvent(state) {
	case status.StateConnected, status.StateBackfilling:
		k.attempts[accountID] = 0
		k.stopTimerLocked(accountID)
	case status.StateUnknownError:
		if k.timers[accountID] == nil {
			k.scheduleLocked(accountID)
		}
	case status.StateBadCredentials, status.StateLoggedOut:
		// The user must log in again; reconnecting cannot help.
		k.stopTimerLocked(accountID)
	}
}

// stable reports whether a login has been connected for at least stableAfter.
func (k *loginKeeper) stable(accountID string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	st, ok := k.states[accountID]
	return ok && st.state == string(status.StateConnected) && k.now().Sub(st.since) >= k.stableAfter && !k.restarting[accountID]
}

// stopAll cancels every pending recovery (shutdown).
func (k *loginKeeper) stopAll() {
	k.mu.Lock()
	defer k.mu.Unlock()
	for id := range k.timers {
		k.stopTimerLocked(id)
	}
}

// forget drops a removed login.
func (k *loginKeeper) forget(accountID string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.stopTimerLocked(accountID)
	delete(k.states, accountID)
	delete(k.attempts, accountID)
}

func (k *loginKeeper) stopTimerLocked(accountID string) {
	if t := k.timers[accountID]; t != nil {
		t.Stop()
		delete(k.timers, accountID)
	}
}

func (k *loginKeeper) scheduleLocked(accountID string) {
	n := k.attempts[accountID]
	wait := k.backoff[min(n, len(k.backoff)-1)]
	k.logf(accountID, "Login ended in an unknown error; recovering in "+wait.String())
	k.timers[accountID] = time.AfterFunc(wait, func() { k.recover(accountID) })
}

// recover runs one recovery attempt if the login is still in an unknown error, and schedules the
// next one in case this attempt does not bring it back.
func (k *loginKeeper) recover(accountID string) {
	k.mu.Lock()
	delete(k.timers, accountID)
	st := k.states[accountID]
	if st.state != string(status.StateUnknownError) {
		k.mu.Unlock()
		return
	}
	k.attempts[accountID]++
	k.scheduleLocked(accountID)
	k.mu.Unlock()
	k.requestRestart(accountID, "recover")
}

// requestRestart restarts a login unless a restart of it is already running. It reports whether
// this call started one.
func (k *loginKeeper) requestRestart(accountID, reason string) bool {
	k.mu.Lock()
	if k.restarting[accountID] {
		k.mu.Unlock()
		return false
	}
	k.restarting[accountID] = true
	k.mu.Unlock()
	go func() {
		defer func() {
			k.mu.Lock()
			delete(k.restarting, accountID)
			k.mu.Unlock()
		}()
		if err := k.restart(accountID, reason); err != nil {
			k.logf(accountID, "Restart failed: "+err.Error())
		}
	}()
	return true
}

// restartLogin recreates a bridge login's client and connects it, the way bridgev2 recovers from an
// unknown error: a connector's client (Telegram's especially) cannot be connected again once it has
// been disconnected, so a new one is loaded first.
func (c *Core) restartLogin(accountID, reason string) error {
	acc, err := c.Store.GetAccount(c.ctx, accountID)
	if err != nil {
		return err
	} else if acc == nil || acc.BridgeID == "" {
		return errors.New("not a chat account")
	}
	login, err := c.bridgeLogin(acc)
	if err != nil {
		return err
	}
	log := c.log.With().Str("network", acc.Network).Str("account", accountID).Str("reason", reason).Logger()
	log.Info().Msg("Restarting the connection")
	return localmx.RecreateClient(login)
}
