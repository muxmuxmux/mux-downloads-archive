package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"most/core/secrets"
	"most/core/sources/exports"
	"most/core/sources/gphotos"
)

// The stored Google session and automatic downloads (google-photos.md "The stored Google
// session"): every Takeout sign-in is kept encrypted under gphotos.SessionKey until the export
// schedule ends, and each new export email starts its download with it. A refused session or a
// re-authentication prompt waits for the user to sign in again in the browser. Never logged.

// gphotosAutoPrefix keys an export's automatic start in the gphotos preferences.
const gphotosAutoPrefix = gphotos.AutoPrefix

// gphotosScheduleEnded is the preference holding when the schedule ended, until a new Setup.
const gphotosScheduleEnded = "schedule_ended"

// gphotosAutoDelay debounces new emails before exports are looked at.
var gphotosAutoDelay = 5 * time.Second

// gphotosSessionInfo is what the app sees of the stored session: never a cookie.
type gphotosSessionInfo struct {
	Account string `json:"account"`
	EndsTS  int64  `json:"ends_ts"`
}

// gphotosSession is the stored session, or nil.
func (c *Core) gphotosSession() *gphotos.Session {
	if c.secrets == nil {
		return nil
	}
	s, err := exports.LoadSecret[gphotos.Session](c.secrets, gphotos.SessionKey)
	if err != nil || len(s.Cookies) == 0 {
		return nil
	}
	return &s
}

// gphotosSaveSession stores the browser's session; setup starts a new year-long schedule.
func (c *Core) gphotosSaveSession(cookies map[string]string, authuser *int, userAgent, account string, setup bool) error {
	if c.secrets == nil || len(cookies) == 0 || strings.TrimSpace(account) == "" {
		return nil
	}
	now := c.now()
	old := c.gphotosSession()
	s := gphotos.Session{Cookies: cookies, AuthUser: -1, UserAgent: userAgent, Account: account, SavedTS: now.UnixMilli(),
		EndsTS: gphotos.SessionEnds(old, now, setup)}
	if authuser != nil {
		s.AuthUser = *authuser
	} else if old != nil && strings.EqualFold(old.Account, account) {
		s.AuthUser = old.AuthUser
	}
	if err := exports.SaveSecret(c.secrets, gphotos.SessionKey, s); err != nil {
		return err
	}
	if setup {
		_ = c.Store.SetPref(c.ctx, gphotosScope, gphotosScheduleEnded, "")
	}
	return nil
}

// gphotosSignOut deletes the stored session: new exports wait until the next sign-in.
func (c *Core) gphotosSignOut() {
	if c.secrets == nil {
		return
	}
	if err := c.secrets.Delete(gphotos.SessionKey); err != nil && !errors.Is(err, secrets.ErrNotFound) {
		c.log.Warn().Str("error", "secret_delete").Msg("Couldn't delete the Google Photos sign-in")
	}
}

// gphotosSessionSweep deletes the session once its export schedule has ended, and remembers that
// for the app's notice.
func (c *Core) gphotosSessionSweep() {
	s := c.gphotosSession()
	if s == nil || !s.Ended(c.now()) {
		return
	}
	c.gphotosSignOut()
	_ = c.Store.SetPref(c.ctx, gphotosScope, gphotosScheduleEnded, strconv.FormatInt(s.EndsTS, 10))
	c.log.Info().Msg("Google Photos export schedule ended; deleted its sign-in")
	c.publish(map[string]any{"type": "gphotos.changed"})
}

// gphotosStatusExtras are the session, the schedule's end and each export's automatic start, for
// gphotos.status.
func (c *Core) gphotosStatusExtras() map[string]any {
	out := map[string]any{}
	if s := c.gphotosSession(); s != nil {
		out["session"] = gphotosSessionInfo{Account: s.Account, EndsTS: s.EndsTS}
	}
	prefs, _ := c.Store.Prefs(c.ctx, gphotosScope)
	auto := map[string]string{}
	for k, v := range prefs {
		if id, ok := strings.CutPrefix(k, gphotosAutoPrefix); ok {
			auto[id] = v
		}
	}
	out["auto"] = auto
	if v, err := strconv.ParseInt(prefs[gphotosScheduleEnded], 10, 64); err == nil {
		out["schedule_ended"] = v
	}
	out["tgz_tip"] = prefs[gphotos.TgzTipKey] == "show"
	return out
}

// gphotosKickAuto looks at exports a moment after a new email.
func (c *Core) gphotosKickAuto() {
	c.gphotos.mu.Lock()
	if c.gphotos.autoPending {
		c.gphotos.mu.Unlock()
		return
	}
	c.gphotos.autoPending = true
	c.gphotos.mu.Unlock()
	// Waited for at shutdown, so it never writes after the store closes.
	c.sourcesWG.Add(1)
	go func() {
		defer c.sourcesWG.Done()
		t := time.NewTimer(gphotosAutoDelay)
		defer t.Stop()
		select {
		case <-t.C:
		case <-c.ctx.Done():
		}
		c.gphotos.mu.Lock()
		c.gphotos.autoPending = false
		c.gphotos.mu.Unlock()
		if c.ctx.Err() == nil {
			c.gphotosAutoStart()
		}
	}()
}

// gphotosAutoStart starts the download of each new export with the stored session: its parts
// from the email's links, else from its Manage page. It returns how many parts it queued.
func (c *Core) gphotosAutoStart() int {
	c.gphotos.autoMu.Lock()
	defer c.gphotos.autoMu.Unlock()
	c.gphotosSessionSweep()
	s := c.gphotosSession()
	now := c.now()
	notices, err := gphotos.Exports(c.ctx, c.Store, now.In(c.location()), c.gphotosBlobs)
	if err != nil {
		return 0
	}
	parts, err := gphotos.Parts(c.ctx, c.Store)
	if err != nil {
		return 0
	}
	started := map[string]bool{}
	for _, p := range parts {
		if p.ExportID != "" {
			started[p.ExportID] = true
		}
	}
	prefs, _ := c.Store.Prefs(c.ctx, gphotosScope)
	// Exports from before the schedule began are the user's to start.
	var since int64
	if s != nil {
		since = s.EndsTS - gphotos.ScheduleLength.Milliseconds() - 24*time.Hour.Milliseconds()
	}
	queued := 0
	for _, e := range notices {
		if e.Expired || started[e.ID] || prefs[gphotosAutoPrefix+e.ID] != "" || e.TS < since {
			continue
		}
		ready := exports.Ready{ID: e.ID, Mail: e.ReadyMail, Expired: e.Expired, Time: e.TS}
		account := ""
		if s != nil && s.AuthUser >= 0 {
			account = s.Account
		}
		state, n := exports.StartReady(c.ctx, ready, account, since, exports.ReadyState(prefs[gphotosAutoPrefix+e.ID]), s != nil,
			exports.ReadyProvider[gphotos.Request]{
				Resolve: func(ctx context.Context) ([]gphotos.Request, error) {
					return c.gphotosResolveParts(ctx, s, e)
				},
				Stage: func(_ context.Context, reqs []gphotos.Request) error {
					return c.gphotosStoreHandOvers(reqs)
				},
				Start: func(reqs []gphotos.Request) int {
					n := 0
					for _, req := range reqs {
						if c.gphotosQueueDownload(req) {
							n++
						}
					}
					return n
				},
			})
		if state == "" {
			continue
		}
		_ = c.Store.SetPref(c.ctx, gphotosScope, gphotosAutoPrefix+e.ID, string(state))
		queued += n
		c.log.Info().Str("state", string(state)).Int("parts", n).Msg("Google Photos export email handled")
	}
	// An export whose links expired while it waited for a sign-in no longer needs one.
	for _, e := range notices {
		if e.Expired {
			_ = gphotos.ExpireSignIn(c.ctx, c.Store, e.ID, now.UnixMilli())
		}
	}
	c.gphotosRefreshAccount()
	if queued > 0 {
		c.publish(map[string]any{"type": "gphotos.changed"})
	}
	return queued
}

func (c *Core) gphotosResolveParts(ctx context.Context, s *gphotos.Session, e gphotos.Export) ([]gphotos.Request, error) {
	links := map[int]string{}
	if e.Manage == "" {
		for i, link := range e.Links {
			if _, kind, _, index, ok := gphotos.TakeoutLink(link); ok && kind == "download" {
				if index < 0 {
					index = i
				}
				links[index] = link
			}
		}
	} else {
		manage := withAuthUser(e.Manage, s.AuthUser)
		if manage == "" {
			return nil, exports.ErrManual
		}
		got, err := gphotos.ManageParts(ctx, gphotos.SessionClient(s, c.gphotosTransport()), manage, s.UserAgent)
		switch {
		case errors.Is(err, gphotos.ErrSignIn):
			return nil, exports.ErrSignIn
		case errors.Is(err, gphotos.ErrNoPartLinks), errors.Is(err, gphotos.ErrExpired), errors.Is(err, exports.ErrUntrustedURL):
			return nil, exports.ErrManual
		case err != nil:
			return nil, err
		}
		links = got
	}
	reqs := make([]gphotos.Request, 0, len(links))
	for index, link := range links {
		link = withAuthUser(link, s.AuthUser)
		if link == "" {
			return nil, exports.ErrManual
		}
		req := gphotos.Request{URL: link, SourceURL: link, ExportID: e.ID, Index: index, Cookies: s.Cookies, UserAgent: s.UserAgent}
		if s.AuthUser >= 0 {
			req.AuthUser = &s.AuthUser
		}
		reqs = append(reqs, req)
	}
	return reqs, nil
}

// gphotosRefreshAccount updates the Accounts entry: its numbers, and "needs sign-in" while an
// export waits for one (login-and-health.md).
func (c *Core) gphotosRefreshAccount() {
	var exists int
	if err := c.Store.DB.QueryRowContext(c.ctx, `SELECT COUNT(*) FROM most_account WHERE id = ?`, gphotos.AccountID).Scan(&exists); err != nil {
		return
	}
	if exists == 0 && !gphotos.SignInNeeded(c.ctx, c.Store) {
		return
	}
	if gphotos.EnsureAccount(c.ctx, c.Store) == nil {
		c.publishAccount(gphotos.AccountID)
	}
}

// gphotosTransport is the download transport: the tests' fake, else nil for the default.
func (c *Core) gphotosTransport() http.RoundTripper {
	if c.gphotos.transport != nil {
		return c.gphotos.transport
	}
	return gphotosTestTransport
}

// withAuthUser applies the confirmed selector. A conflicting selector is insufficient evidence
// for a background hand-over and keeps the export as a manual browser action.
func withAuthUser(link string, authuser int) string {
	u, err := url.Parse(link)
	if err != nil || authuser < 0 {
		return ""
	}
	selected := strconv.Itoa(authuser)
	q := u.Query()
	if values := q["authuser"]; len(values) != 0 {
		if len(values) != 1 || values[0] != selected {
			return ""
		}
		return link
	}
	if _, rest, found := strings.Cut(u.Path, "/u/"); found {
		index, _, _ := strings.Cut(rest, "/")
		if index != selected {
			return ""
		}
		return link
	}
	q.Set("authuser", selected)
	u.RawQuery = q.Encode()
	return u.String()
}
