package api

import (
	"context"
	"sort"
	"sync"
	"time"

	"maunium.net/go/mautrix/bridgev2"

	"most/core/localmx"
	"most/core/networks"
)

// Pull-to-refresh on the hub (views.md "What refresh does"): every source that has a cheap check
// runs it now, in parallel, each at most once per its own interval, and the call returns once all
// finished or the global timeout passed. Nothing here backfills history or bursts requests.

const (
	// hubRefreshDebounce ignores a second pull this soon after the last one.
	hubRefreshDebounce = 30 * time.Second
	// hubRefreshTimeout ends the wait even while some checks still run.
	hubRefreshTimeout = 15 * time.Second
	// refreshEvery is a target's default minimum interval.
	refreshEvery = time.Minute
	// refreshEveryCautious spaces the connection checks of networks with a ban risk (safety.md).
	refreshEveryCautious = 5 * time.Minute
)

// cautiousRefresh lists the networks that get only a connection check, at most every 5 minutes:
// Meta's, LinkedIn and X (safety.md "Ban risk").
var cautiousRefresh = map[string]bool{"whatsapp": true, "messenger": true, "instagram": true, "linkedin": true, "x": true}

// refreshTarget is one check a hub refresh runs.
type refreshTarget struct {
	key     string // unique per source and account; its interval is kept by it
	network string
	account string
	every   time.Duration
	run     func(ctx context.Context) error
}

// RefreshResult is how one target's refresh ended: ok, failed, skipped (its interval has not
// passed) or running (still working when the wait ended).
type RefreshResult struct {
	Network string `json:"network"`
	Account string `json:"account,omitempty"`
	Status  string `json:"status"`
	Error   string `json:"error,omitempty"`
}

// HubRefreshResult is hub.refresh's answer.
type HubRefreshResult struct {
	Debounced bool            `json:"debounced,omitempty"`
	Results   []RefreshResult `json:"results"`
}

// hubRefresher keeps when the last refresh started and when each target last ran.
type hubRefresher struct {
	mu      sync.Mutex
	started time.Time
	last    map[string]time.Time
}

// run starts the due targets in parallel and waits up to timeout. A pull within the debounce of
// the last one runs nothing.
func (r *hubRefresher) run(ctx context.Context, now time.Time, targets []refreshTarget, timeout time.Duration) HubRefreshResult {
	r.mu.Lock()
	if !r.started.IsZero() && now.Sub(r.started) < hubRefreshDebounce {
		r.mu.Unlock()
		return HubRefreshResult{Debounced: true, Results: []RefreshResult{}}
	}
	r.started = now
	if r.last == nil {
		r.last = map[string]time.Time{}
	}
	results := make([]RefreshResult, len(targets))
	var due []int
	for i, t := range targets {
		results[i] = RefreshResult{Network: t.network, Account: t.account, Status: "running"}
		every := t.every
		if every == 0 {
			every = refreshEvery
		}
		if last, ok := r.last[t.key]; ok && now.Sub(last) < every {
			results[i].Status = "skipped"
			continue
		}
		r.last[t.key] = now
		due = append(due, i)
	}
	r.mu.Unlock()

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	type done struct {
		i   int
		err error
	}
	finished := make(chan done, len(due))
	for _, i := range due {
		go func(i int) {
			finished <- done{i, targets[i].run(runCtx)}
		}(i)
	}
	go func() {
		// The checks keep their context until the timeout, also after the wait ends.
		<-runCtx.Done()
		cancel()
	}()
	wait := time.NewTimer(timeout)
	defer wait.Stop()
	for range due {
		select {
		case d := <-finished:
			results[d.i].Status = "ok"
			if d.err != nil {
				results[d.i].Status, results[d.i].Error = "failed", d.err.Error()
			}
		case <-wait.C:
			return HubRefreshResult{Results: results}
		case <-ctx.Done():
			return HubRefreshResult{Results: results}
		}
	}
	return HubRefreshResult{Results: results}
}

// errNoAnswer is a connection check that went unanswered and could not be reset.
type refreshError string

func (e refreshError) Error() string { return string(e) }

const errNoAnswer = refreshError("the connection did not answer")

// refreshTargets lists what a hub refresh checks now (views.md "What refresh does"). The
// Android providers (calendar, call log, SMS) are re-read by the app itself.
func (c *Core) refreshTargets() []refreshTarget {
	var targets []refreshTarget
	// Bridged chats: the same connection check as after a wake, with the keepalive's own reset rules.
	type bridgeLogin struct {
		network string
		net     *networks.Network
		login   *bridgev2.UserLogin
	}
	var logins []bridgeLogin
	c.mu.Lock()
	for id, h := range c.bridges {
		if !h.running || h.net == nil || h.net.Wake == nil {
			continue
		}
		for _, login := range h.br.GetAllCachedUserLogins() {
			if login.Client != nil {
				logins = append(logins, bridgeLogin{id, h.net, login})
			}
		}
	}
	mail := make([]*gmailHandle, 0, len(c.gmail))
	mailIDs := make([]string, 0, len(c.gmail))
	for id, h := range c.gmail {
		mail = append(mail, h)
		mailIDs = append(mailIDs, id)
	}
	c.mu.Unlock()
	for _, b := range logins {
		every := refreshEvery
		if cautiousRefresh[b.network] {
			every = refreshEveryCautious
		}
		targets = append(targets, refreshTarget{
			key: "bridge:" + b.network + ":" + string(b.login.ID), network: b.network,
			account: localmx.AccountID(b.network, b.login.ID), every: every,
			run: func(ctx context.Context) error {
				res := b.net.Wake(ctx, b.login)
				if res.Unanswered && !c.resetUnanswered(b.network, b.login, b.net.Reset, "refresh") {
					return errNoAnswer
				}
				return nil
			},
		})
	}
	// Mail: an immediate check of every account (Gmail history, an IMAP or POP3 poll).
	for i, h := range mail {
		acc := h.acc
		targets = append(targets, refreshTarget{
			key: "mail:" + mailIDs[i], network: acc.Provider().Network, account: mailIDs[i], every: 30 * time.Second,
			run: func(ctx context.Context) error { acc.Wake(ctx); return nil },
		})
	}
	// Sources that pace themselves: each call only starts what its own limits allow.
	quick := func(key, network string, every time.Duration, kick func()) {
		targets = append(targets, refreshTarget{key: key, network: network, every: every,
			run: func(context.Context) error { kick(); return nil }})
	}
	quick("github", "github", refreshEvery, c.wakeGitHub)
	quick("requests", "requests", refreshEvery, c.pollRequests)
	quick("stories", "stories", refreshEveryCautious, c.requestStoryRefresh)
	quick("tracking", "tracking", refreshEvery, c.pollTracking)
	if peer, _ := c.localsendPeer(); peer != nil {
		quick("localsend", "localsend", refreshEvery, peer.Refresh)
	}
	if node, _ := c.kdeconnectNode(); node != nil {
		quick("kdeconnect", "kdeconnect", refreshEvery, node.NetworkChanged)
	}
	targets = append(targets, refreshTarget{key: "calendarfeed", network: "calendarfeed", every: refreshEvery,
		run: func(context.Context) error { c.refreshDueCalendarSubscriptions(); return nil }})
	sort.SliceStable(targets, func(i, j int) bool { return targets[i].key < targets[j].key })
	return targets
}

// hubRefresh is the user's pull-to-refresh or Refresh on the hub. Held polls may run, the
// targets run, and the hub reloads.
func (c *Core) hubRefresh() HubRefreshResult {
	now := time.Now()
	c.refresher.mu.Lock()
	debounced := !c.refresher.started.IsZero() && now.Sub(c.refresher.started) < hubRefreshDebounce
	c.refresher.mu.Unlock()
	if debounced {
		return HubRefreshResult{Debounced: true, Results: []RefreshResult{}}
	}
	c.openPollWindow()
	res := c.refresher.run(c.ctx, now, c.refreshTargets(), hubRefreshTimeout)
	for _, r := range res.Results {
		if r.Status == "failed" {
			c.log.Info().Str("network", r.Network).Str("account", r.Account).Str("error", r.Error).Msg("Refresh failed")
		}
	}
	c.publishHubChanged()
	return res
}
