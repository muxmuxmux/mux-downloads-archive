package api

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"most/core/sources/devicecontacts"
	"most/core/sources/gphotos"
	"most/core/store"
)

// Accounts that need the user (login-and-health.md "Needs attention"). One rule, here, decides it
// for the hub's "…" dot and the Accounts page alike: the app only shows what accounts.list says.

// StuckAfter is how long a connecting or reconnecting badge may hold before it needs attention.
const StuckAfter = 30 * time.Minute

// Attention is why an account needs the user, and the one fix it offers.
type Attention struct {
	// Reason is a short code: logged_out, bad_credentials, error, contacts_off, contacts_sync_error, access_off, stuck,
	// or gphotos_sign_in.
	Reason string `json:"reason"`
	// Text says it in a few words, for the account's row.
	Text string `json:"text"`
	// Fix is the row's button: relogin, reconnect, contacts, contacts_sync, gphotos_sign_in, or empty.
	Fix string `json:"fix,omitempty"`
}

// attentionInput is what the rule looks at, besides the account itself.
type attentionInput struct {
	// Since is the earliest moment the core knows the account held its current state.
	Since time.Time
	Now   time.Time
	// GPhotosSignIn is whether a Google Photos part, not stopped by the user, waits for a new
	// sign-in in an export whose links still work.
	GPhotosSignIn bool
	CanReconnect  bool
}

// accountAttention is the rule. Only an account the user added can need attention: a bridge
// installed with no login reports UNCONFIGURED, which is the network's state, not a broken account.
func accountAttention(a *store.Account, in attentionInput) *Attention {
	if a.Network == gphotos.Network {
		if in.GPhotosSignIn {
			return &Attention{Reason: "gphotos_sign_in", Text: "Sign in to continue the export", Fix: "gphotos_sign_in"}
		}
		return nil
	}
	if a.State == "UNCONFIGURED" || (a.BridgeID != "" && a.LoginID == "") {
		return nil
	}
	reconnect := ""
	if in.CanReconnect {
		reconnect = "reconnect"
	}
	switch a.State {
	case "BAD_CREDENTIALS":
		return &Attention{Reason: "bad_credentials", Text: "Logged out by the network", Fix: "relogin"}
	case "LOGGED_OUT":
		return &Attention{Reason: "logged_out", Text: "Logged out", Fix: "relogin"}
	case "UNKNOWN_ERROR":
		if a.Network == "androidcontacts" && a.ID == devicecontacts.AccountID(a.Network) {
			return &Attention{Reason: "contacts_sync_error", Text: "Contact sync failed", Fix: "contacts_sync"}
		}
		return &Attention{Reason: "error", Text: "Error", Fix: reconnect}
	case "CONTACTS_OFF":
		return &Attention{Reason: "contacts_off", Text: "Contacts access off", Fix: "contacts"}
	case "ACCESS_OFF":
		return &Attention{Reason: "access_off", Text: "Access off"}
	case "CONNECTING", "TRANSIENT_DISCONNECT", "BRIDGE_UNREACHABLE":
		// A rate limit ends by itself at the time it names (github.md "Rate limits").
		if strings.HasPrefix(a.StateMessage, "Rate limited") || in.Since.IsZero() || in.Now.Sub(in.Since) <= StuckAfter {
			return nil
		}
		return &Attention{Reason: "stuck", Text: "Not connected for " + roughDuration(in.Now.Sub(in.Since)), Fix: reconnect}
	}
	return nil
}

// roughDuration is "40 min", "3 h" or "2 days".
func roughDuration(d time.Duration) string {
	switch {
	case d < time.Hour:
		return strconv.Itoa(int(d/time.Minute)) + " min"
	case d < 48*time.Hour:
		return strconv.Itoa(int(d/time.Hour)) + " h"
	}
	return strconv.Itoa(int(d/(24*time.Hour))) + " days"
}

// stateWatch remembers when the core first saw each account in its current state. The stored
// updated_ts is not used: a state left from before the core started looks old, and a connector
// repeating its state rewrites it.
type stateWatch struct {
	mu   sync.Mutex
	seen map[string]seenState
	// logged is the last attention set written to the log, so only changes are logged.
	logged string
}

type seenState struct {
	state string
	since time.Time
}

func (w *stateWatch) since(id, state string, now time.Time) time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.seen == nil {
		w.seen = map[string]seenState{}
	}
	s, ok := w.seen[id]
	if !ok || s.state != state {
		s = seenState{state: state, since: now}
		w.seen[id] = s
	}
	return s.since
}

// gphotosNeedsSignIn reports whether a live, incomplete export or any of its parts needs a sign-in.
func (c *Core) gphotosNeedsSignIn(ctx context.Context, st *store.Store) bool {
	ps, err := gphotos.Parts(ctx, st)
	if err != nil {
		return false
	}
	waiting := map[string]bool{}
	for _, p := range ps {
		if p.State == gphotos.StateSignIn && !p.ResumeInBrowser && p.ExportID != "" {
			waiting[p.ExportID] = true
		}
	}
	prefs, _ := st.Prefs(ctx, gphotosScope)
	for key, value := range prefs {
		if id, ok := strings.CutPrefix(key, gphotos.AutoPrefix); ok && value == "sign_in" {
			waiting[id] = true
		}
	}
	if len(waiting) == 0 {
		return false
	}
	exports, err := gphotos.Exports(ctx, st, c.now().In(c.location()), c.gphotosBlobs)
	if err != nil {
		return false
	}
	for _, e := range exports {
		if waiting[e.ID] && !e.Expired && (e.Parts == 0 || e.Done < e.Parts) {
			return true
		}
	}
	return false
}

// attend sets the views' attention. For the whole list (all), it logs which accounts need it
// whenever that changes: account IDs, networks and reason codes only.
func (c *Core) attend(ctx context.Context, st *store.Store, views []*AccountView, all bool) {
	now := c.now()
	signIn := false
	for _, v := range views {
		if v.Network == gphotos.Network {
			signIn = c.gphotosNeedsSignIn(ctx, st)
		}
	}
	var lines []string
	for _, v := range views {
		v.Attention = accountAttention(v.Account, attentionInput{
			Since: c.watch.since(v.ID, v.State, now), Now: now, GPhotosSignIn: signIn, CanReconnect: v.CanReconnect,
		})
		if v.Attention != nil {
			lines = append(lines, v.ID+" ("+v.Network+"): "+v.Attention.Reason)
		}
	}
	if !all {
		return
	}
	sort.Strings(lines)
	key := strings.Join(lines, "; ")
	c.watch.mu.Lock()
	changed := key != c.watch.logged
	c.watch.logged = key
	c.watch.mu.Unlock()
	if changed {
		c.log.Info().Int("count", len(lines)).Str("accounts", key).Msg("Accounts needing attention")
	}
}
