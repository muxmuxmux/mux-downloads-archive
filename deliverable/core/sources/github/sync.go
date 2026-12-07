package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog"

	"most/core/people"
	"most/core/sources"
	"most/core/store"
)

const (
	Network = store.GitHubNetwork

	// Poll cadence (github.md "Sync").
	ForegroundEvery = time.Minute
	BackgroundEvery = 15 * time.Minute
	fullEvery       = 15 * time.Minute
	firstWindow     = 30 * 24 * time.Hour
	firstPages      = 5
	ciEvery         = 5 * time.Minute
	userEvery       = 7 * 24 * time.Hour
	usersPerPoll    = 10
	commentPages    = 5
)

type PollCadence string

const (
	PollDefault  PollCadence = "provider_default"
	PollWeekly   PollCadence = "weekly"
	PollOnDemand PollCadence = "on_demand"
	PollOff      PollCadence = "off"
)

// ValidPollCadence identifies supported persisted inbox modes.
func ValidPollCadence(mode PollCadence) bool {
	return mode == PollDefault || mode == PollWeekly || mode == PollOnDemand || mode == PollOff
}

// AccountID is the most account ID of a GitHub login.
func AccountID(login string) string { return Network + ":" + lower(login) }

// Options configures one GitHub account.
type Options struct {
	AccountID string
	Login     string
	Token     string
	Store     *store.Store
	Sink      sources.Sink
	Log       zerolog.Logger
	// API is GitHub's API base; tests point it at a fake server.
	API string
	// Avatar stores a fetched avatar in the blob store and returns its URI (github.md "Profiles
	// and pictures"); nil keeps identities without pictures.
	Avatar func(ctx context.Context, data []byte) (string, error)
	// PeopleOn reports whether the people pass may run: Graph and its GitHub people source are on
	// (github.md "People from GitHub"). Nil means never.
	PeopleOn func() bool
	// Polled is called after each poll, so the core can re-arm its shared timer.
	Polled func()
	// Hold, when it reports true, holds a timed poll until the next Kick: the core's wake policy
	// allows polls only at its poll passes while the phone is unused (battery.md "Polls").
	Hold        func() bool
	Now         func() time.Time
	PollCadence PollCadence
}

// Account polls one GitHub account's inbox and runs its actions.
type Account struct {
	opts   Options
	client *Client
	log    zerolog.Logger
	kick   chan struct{}

	mu          sync.Mutex
	foreground  bool
	pollCadence PollCadence
	wakePoll    bool
	manualPoll  bool
	pollRunning bool
	lastPoll    time.Time
	pollEvery   time.Duration // X-Poll-Interval
	lastState   string
	stopped     bool // the token was rejected
	reauth      bool // the token lacks read:org or read:user

	// Sparse logging (github.md "Sync"): unchanged polls are counted and summarised with each full
	// pass; a low rate limit and a backoff are logged once when they start and end.
	unchanged int
	lowLogged bool
	backoff   bool
	fetched   int // threads fetched in the running poll

	// synced, when set, is called after each poll (tests).
	synced func(error)

	// The people pass (github.md "People from GitHub"): its pacer, its runner's kick, the lock of
	// a running pass and of its state, the running pass's counts, and a sleep tests replace.
	pacer      *Pacer
	peopleKick chan struct{}
	passMu     sync.Mutex
	stateMu    sync.Mutex
	pass       *passState
	sleep      func(context.Context, time.Duration) error
	// logMu guards what the pass's log and the settings read: the wait and the low-limit notes.
	logMu    sync.Mutex
	waiting  WaitState
	lowNoted map[string]bool
	// passSeen is set once this process has run or resumed a pass.
	passSeen bool
}

// New returns an account; Run starts polling.
func New(opts Options) *Account {
	opts.Login = lower(opts.Login)
	if opts.AccountID == "" {
		opts.AccountID = AccountID(opts.Login)
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	c := NewClient(opts.API, opts.Token)
	c.Now = opts.Now
	pacer := NewPacer(opts.Now)
	a := &Account{opts: opts, client: c, kick: make(chan struct{}, 1), pollEvery: time.Minute, pacer: pacer, peopleKick: make(chan struct{}, 1),
		pollCadence: opts.PollCadence, log: opts.Log.With().Str("source", Network).Str("account", opts.AccountID).Logger()}
	c.Observe = func(resource string, limit, remaining int, reset time.Time) {
		pacer.Observe(resource, limit, remaining, reset)
		a.noteLimit(resource, limit, remaining, reset)
	}
	return a
}

func (a *Account) ID() string    { return a.opts.AccountID }
func (a *Account) Login() string { return a.opts.Login }

// SetForeground switches between the on-screen and background cadence.
func (a *Account) SetForeground(on bool) {
	a.mu.Lock()
	changed := a.foreground != on
	a.foreground = on
	a.mu.Unlock()
	if changed && on {
		a.Kick()
	}
}

// SetPollCadence changes the schedule without replacing the live account or inbox cursor.
func (a *Account) SetPollCadence(mode PollCadence) {
	a.mu.Lock()
	if a.pollCadence == mode {
		a.mu.Unlock()
		return
	}
	a.pollCadence, a.wakePoll = mode, false
	if mode == PollOff {
		a.manualPoll = false
	}
	a.mu.Unlock()
	a.signalPoll()
}

func (a *Account) signalPoll() {
	select {
	case a.kick <- struct{}{}:
	default:
	}
}

// Kick is an automatic wake. Weekly mode can use a wake only when already due.
func (a *Account) Kick() {
	a.mu.Lock()
	due := a.nextDueLocked()
	wake := !due.IsZero() && (a.pollCadence != PollWeekly || !due.After(a.opts.Now()))
	if wake {
		a.wakePoll = true
	}
	a.mu.Unlock()
	if wake {
		a.signalPoll()
	}
}

// SyncNow queues one explicit inbox poll or joins the currently running pass.
func (a *Account) SyncNow() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stopped {
		return ErrBadCredentials
	}
	if a.pollCadence == PollOff {
		return errors.New("GitHub inbox sync is off")
	}
	if !a.pollRunning {
		a.manualPoll = true
		a.signalPoll()
	}
	return nil
}

// NextDue is when the account next polls automatically, for the core's shared timer.
func (a *Account) NextDue() time.Time {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.nextDueLocked()
}

func (a *Account) nextDueLocked() time.Time {
	if a.stopped || a.pollCadence == PollOff || a.pollCadence == PollOnDemand {
		return time.Time{}
	}
	every := BackgroundEvery
	if a.pollCadence == PollWeekly {
		every = 7 * 24 * time.Hour
	} else if a.foreground {
		every = ForegroundEvery
	}
	return a.pollDueLocked(max(every, a.pollEvery))
}

func (a *Account) pollDueLocked(every time.Duration) time.Time {
	due, blocked := a.lastPoll.Add(every), a.client.BlockedUntil()
	if blocked.After(due) {
		return blocked
	}
	return due
}

func (a *Account) setState(ctx context.Context, state, msg string) {
	a.mu.Lock()
	same := a.lastState == state+"\x00"+msg
	a.lastState = state + "\x00" + msg
	a.mu.Unlock()
	if !same && a.opts.Sink != nil {
		a.opts.Sink.AccountState(ctx, a.opts.AccountID, state, msg)
	}
}

// Run polls until ctx ends. After a restart the first poll keeps the cadence from the last one
// (github.md "Sync"): a start is not a reason to poll early.
func (a *Account) Run(ctx context.Context) {
	a.mu.Lock()
	paused := a.pollCadence == PollOnDemand || a.pollCadence == PollOff
	a.mu.Unlock()
	if !paused {
		a.setState(ctx, sources.StateConnecting, "")
	}
	startup := !a.resume(ctx)
	if startup && paused {
		a.okState(ctx, sources.StateConnected)
	}
	for a.waitForPoll(ctx, startup) {
		startup = false
		err := a.Poll(ctx)
		if ctx.Err() == nil {
			a.reportPoll(ctx, err)
		}
		a.mu.Lock()
		a.pollRunning = false
		a.mu.Unlock()
		if a.synced != nil {
			a.synced(err)
		}
		if a.opts.Polled != nil {
			a.opts.Polled()
		}
		if errors.Is(err, ErrBadCredentials) {
			// Wait for a new sign-in, which restarts the account.
			<-ctx.Done()
			return
		}
	}
}

// waitForPoll rechecks the mode and the rate-limit floor before claiming the worker.
func (a *Account) waitForPoll(ctx context.Context, startup bool) bool {
	for ctx.Err() == nil {
		held := a.opts.Hold != nil && a.opts.Hold()
		a.mu.Lock()
		due := a.nextDueLocked()
		if a.manualPoll || (a.wakePoll && a.pollCadence != PollWeekly) {
			due = a.pollDueLocked(a.pollEvery)
		}
		wait := time.Until(due)
		allowed := !held || a.manualPoll || a.wakePoll || (startup && (a.pollCadence == "" || a.pollCadence == PollDefault))
		if !due.IsZero() && wait <= 0 && allowed {
			a.manualPoll, a.wakePoll, a.pollRunning = false, false, true
			a.mu.Unlock()
			return true
		}
		a.mu.Unlock()
		var timer *time.Timer
		var tick <-chan time.Time
		if !due.IsZero() && wait > 0 {
			timer = time.NewTimer(wait)
			tick = timer.C
		}
		select {
		case <-ctx.Done():
		case <-tick:
		case <-a.kick:
		}
		if timer != nil {
			timer.Stop()
		}
	}
	return false
}

// resume reads the last poll's time and X-Poll-Interval from the stored inbox cursor, so the cadence
// carries across a restart. It reports whether an earlier poll was found; an account that synced
// before shows as connected until its next poll says otherwise.
func (a *Account) resume(ctx context.Context) bool {
	var in inboxState
	if _, err := a.opts.Store.SourceStateJSON(ctx, a.opts.AccountID, inboxKey, &in); err != nil || in.LastPoll == 0 {
		return false
	}
	a.mu.Lock()
	a.lastPoll = time.UnixMilli(in.LastPoll)
	a.pollEvery = max(time.Duration(in.PollEvery)*time.Second, time.Minute)
	a.mu.Unlock()
	if in.Initialized {
		a.okState(ctx, sources.StateConnected)
	}
	return true
}

// reportPoll turns a poll's outcome into the account's health (login-and-health.md).
func (a *Account) reportPoll(ctx context.Context, err error) {
	var rl *RateLimitError
	if a.backoff && !errors.As(err, &rl) {
		a.backoff = false
		a.log.Info().Msg("GitHub rate limit over; polling again")
	}
	switch {
	case err == nil:
		a.okState(ctx, sources.StateConnected)
	case errors.Is(err, ErrBadCredentials):
		a.mu.Lock()
		a.stopped = true
		a.mu.Unlock()
		a.setState(ctx, sources.StateBadCreds, "GitHub rejected the token; sign in again")
		a.log.Warn().Msg("GitHub token rejected")
	case errors.As(err, &rl):
		a.setState(ctx, sources.StateTransient, "Rate limited until "+rl.Until.Local().Format("15:04"))
		if !a.backoff {
			a.backoff = true
			a.log.Warn().Time("until", rl.Until).Msg("GitHub rate limit; backing off")
		}
	default:
		a.setState(ctx, sources.StateTransient, err.Error())
		a.log.Warn().Err(err).Msg("GitHub poll failed")
	}
}

// NeedsReauthMessage is the health message of a token without the people pass's scopes.
const NeedsReauthMessage = "GitHub needs new permissions: Sign in again"

// okState reports a working account: state, or NEEDS_REAUTH while the token GitHub last described
// lacks read:org or read:user (github.md "New permissions"). The inbox keeps polling either way.
func (a *Account) okState(ctx context.Context, state string) {
	missing := a.MissingScopes()
	a.mu.Lock()
	was := a.reauth
	a.reauth = len(missing) > 0
	a.mu.Unlock()
	if len(missing) > 0 {
		if !was {
			a.log.Info().Strs("missing", missing).Msg("GitHub token lacks scopes the people pass needs; asking to sign in again")
		}
		a.setState(ctx, sources.StateNeedsReauth, NeedsReauthMessage)
		return
	}
	if was {
		a.log.Info().Msg("GitHub token has the people pass's scopes again")
		// Organizations and teams can be read now: a pass at once (github.md "New permissions").
		if err := a.requestPass(ctx, TriggerScopeChange); err != nil {
			a.log.Warn().Err(err).Msg("GitHub people pass not queued")
		}
	}
	a.setState(ctx, state, "")
}

// MissingScopes lists the people pass's scopes the token lacks, from the X-OAuth-Scopes GitHub
// last sent; nil while GitHub has not said (fine-grained tokens never say).
func (a *Account) MissingScopes() []string {
	scopes, ok := a.client.Scopes()
	if !ok {
		return nil
	}
	return MissingPeopleScopes(scopes)
}

// noteRate logs, once each way, when the hourly request budget runs low and when it recovers.
func (a *Account) noteRate() {
	remaining, reset := a.client.Remaining()
	low := a.client.Low()
	switch {
	case low && !a.lowLogged:
		a.lowLogged = true
		a.log.Info().Int("remaining", remaining).Time("reset", reset).Msg("GitHub requests running low; only the inbox is polled until the reset")
	case !low && a.lowLogged:
		a.lowLogged = false
		a.log.Info().Int("remaining", remaining).Msg("GitHub requests available again")
	}
}

// inboxState is the account's inbox cursor (data-model.md "Storage layout").
type inboxState struct {
	LastModified string `json:"last_modified"`
	PollEvery    int    `json:"poll_every"`
	LastFull     int64  `json:"last_full"`
	Initialized  bool   `json:"initialized"`
	// LastPoll is when the inbox was last read, so the cadence survives a restart.
	LastPoll int64 `json:"last_poll,omitempty"`
}

const inboxKey = "gh/inbox"

func threadKey(r store.GitHubThreadRef) string {
	if r.Type == store.GitHubRepoEvents {
		return "gh/thread/" + strings.ToLower(r.Owner+"/"+r.Repo+"/"+store.GitHubRepoEvents)
	}
	return "gh/thread/" + strings.ToLower(r.Owner+"/"+r.Repo+"/"+r.Type+"/"+strconv.Itoa(r.Number))
}

func (a *Account) loadThread(ctx context.Context, r store.GitHubThreadRef) (*ThreadState, error) {
	st := &ThreadState{}
	if _, err := a.opts.Store.SourceStateJSON(ctx, a.opts.AccountID, threadKey(r), st); err != nil {
		return nil, err
	}
	if st.ETags == nil {
		st.ETags = map[string]string{}
	}
	return st, nil
}

func (a *Account) saveThread(ctx context.Context, r store.GitHubThreadRef, st *ThreadState) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	// A background poll and a native chat action can each hold an earlier copy of this row.
	// Once direct involvement has been verified, saving either copy preserves it.
	return a.opts.Store.DB.QueryRowContext(ctx, `
		INSERT INTO most_source_state (account_id, key, value) VALUES (?, ?, ?)
		ON CONFLICT(account_id, key) DO UPDATE SET value =
			CASE WHEN CASE WHEN json_valid(most_source_state.value)
				THEN json_extract(most_source_state.value, '$.direct_involvement') ELSE 0 END = 1
			THEN json_set(excluded.value, '$.direct_involvement', json('true')) ELSE excluded.value END
		RETURNING COALESCE(json_extract(value, '$.direct_involvement'), 0)`,
		a.opts.AccountID, threadKey(r), string(raw)).Scan(&st.DirectInvolvement)
}

// Thread returns a conversation's thread state, or nil when it is not this account's.
func (a *Account) Thread(ctx context.Context, conv *store.Conversation) (*ThreadState, store.GitHubThreadRef, error) {
	r, ok := store.ParseGitHubNativeID(conv.NativeID)
	if !ok || conv.AccountID != a.opts.AccountID {
		return nil, r, errors.New("not a thread of this GitHub account")
	}
	st, err := a.loadThread(ctx, r)
	return st, r, err
}

// Poll reads the inbox once and fetches the threads that changed.
func (a *Account) Poll(ctx context.Context) error {
	st := a.opts.Store
	now := a.opts.Now()
	var in inboxState
	if _, err := st.SourceStateJSON(ctx, a.opts.AccountID, inboxKey, &in); err != nil {
		return err
	}
	full := !in.Initialized || now.Sub(time.UnixMilli(in.LastFull)) >= fullEvery
	a.mu.Lock()
	a.lastPoll = now
	a.mu.Unlock()

	q := url.Values{"all": {"true"}, "per_page": {"50"}}
	if full {
		q.Set("since", now.Add(-firstWindow).UTC().Format(time.RFC3339))
	}
	resp, err := a.client.Do(ctx, Request{Path: "/notifications?" + q.Encode(), IfModifiedSince: in.LastModified})
	if err != nil {
		return err
	}
	if v := resp.Header.Get("X-Poll-Interval"); v != "" {
		if s, err := strconv.Atoi(v); err == nil && s > 0 {
			in.PollEvery = s
		}
	}
	a.mu.Lock()
	a.pollEvery = max(time.Duration(in.PollEvery)*time.Second, time.Minute)
	a.mu.Unlock()
	in.LastPoll = now.UnixMilli()
	a.noteRate()
	// The inbox answered: the account is up, filling in on its first sync (login-and-health.md).
	if in.Initialized || resp.NotModified {
		a.okState(ctx, sources.StateConnected)
	} else {
		a.okState(ctx, sources.StateBackfilling)
	}
	if resp.NotModified {
		a.unchanged++
		a.log.Debug().Msg("GitHub inbox not modified")
		if full {
			in.LastFull = now.UnixMilli()
			a.log.Info().Int("unchanged_polls", a.unchanged).Msg("GitHub inbox unchanged")
			a.unchanged = 0
		}
		return st.SetSourceStateJSON(ctx, a.opts.AccountID, inboxKey, &in)
	}
	a.fetched = 0
	first := !in.Initialized
	defer func(start time.Time) {
		a.log.Info().Bool("first_sync", first).Int("threads_fetched", a.fetched).Int("unchanged_polls", a.unchanged).
			Dur("took", time.Since(start)).Msg("GitHub inbox polled")
		a.unchanged = 0
	}(time.Now())
	var list []ghNotification
	if err = json.Unmarshal(resp.Body, &list); err != nil {
		return fmt.Errorf("decode notifications: %w", err)
	}
	complete := true
	pages := 1
	for next := nextLink(resp.Header); next != ""; next = nextLink(resp.Header) {
		if !full || pages >= firstPages {
			complete = false
			break
		}
		if resp, err = a.client.Do(ctx, Request{Path: next}); err != nil {
			return err
		}
		var more []ghNotification
		if err = json.Unmarshal(resp.Body, &more); err != nil {
			return fmt.Errorf("decode notifications: %w", err)
		}
		list = append(list, more...)
		pages++
	}
	seen := map[string]bool{}
	users := map[string]bool{}
	var firstErr error
	for i := range list {
		n := &list[i]
		if kind := repoEventKind(n.Subject.Type); kind != "" {
			seen[repoNotificationSeen(n.ID)] = true
			if err := a.applyRepoEvent(ctx, n, kind, in.Initialized); err != nil {
				if isStop(err) {
					return err
				}
				a.log.Warn().Err(err).Str("subject", n.Subject.Type).Msg("GitHub repository event failed")
				if firstErr == nil {
					firstErr = err
				}
			}
			continue
		}
		ref, ok, err := a.refOf(ctx, n)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if !ok {
			continue
		}
		seen[ref.NativeID()] = true
		if err = a.applyNotification(ctx, n, ref, in.Initialized, users); err != nil {
			if isStop(err) {
				return err
			}
			a.log.Warn().Err(err).Str("thread", ref.NativeID()).Msg("GitHub thread fetch failed")
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	if full && complete {
		if err = a.archiveDone(ctx, seen, now); err != nil {
			return err
		}
	}
	if a.fetched > 0 {
		if _, err := st.ReconcileGitHubDiscussions(ctx, a.opts.AccountID); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	a.lookupEmails(ctx, users)
	in.LastModified = resp.LastModified
	if firstErr != nil {
		// Refetch everything next time rather than skip the failed threads.
		in.LastModified = ""
	}
	if full {
		in.LastFull = now.UnixMilli()
	}
	in.Initialized = true
	if err = st.SetSourceStateJSON(ctx, a.opts.AccountID, inboxKey, &in); err != nil {
		return err
	}
	st.MarkThreadsDirty()
	return firstErr
}

func isStop(err error) bool {
	var rl *RateLimitError
	return errors.Is(err, ErrBadCredentials) || errors.As(err, &rl) || errors.Is(err, context.Canceled)
}

var numberRe = regexp.MustCompile(`/(issues|pulls)/(\d+)$`)

// refOf names a notification's thread; ok is false for subjects that are not threads.
func (a *Account) refOf(ctx context.Context, n *ghNotification) (store.GitHubThreadRef, bool, error) {
	typ := threadType(n.Subject.Type)
	owner, name, found := strings.Cut(n.Repository.FullName, "/")
	if typ == "" || !found {
		return store.GitHubThreadRef{}, false, nil
	}
	ref := store.GitHubThreadRef{AccountID: a.opts.AccountID, Owner: lower(owner), Repo: lower(name), Type: typ}
	if m := numberRe.FindStringSubmatch(n.Subject.URL); m != nil {
		ref.Number, _ = strconv.Atoi(m[2])
		return ref, true, nil
	}
	if i := strings.LastIndexByte(n.Subject.URL, '/'); typ == "discussion" && i >= 0 {
		if num, err := strconv.Atoi(n.Subject.URL[i+1:]); err == nil {
			ref.Number = num
			return ref, true, nil
		}
	}
	if typ != "discussion" {
		return ref, false, nil
	}
	// Discussion notifications carry no URL: find the number by title, once.
	key := "gh/discussion/" + n.ID
	if v, err := a.opts.Store.SourceState(ctx, a.opts.AccountID, key); err != nil {
		return ref, false, err
	} else if v != "" {
		ref.Number, _ = strconv.Atoi(v)
		return ref, ref.Number > 0, nil
	}
	num, err := a.findDiscussion(ctx, owner, name, n.Subject.Title)
	if err != nil || num == 0 {
		return ref, false, err
	}
	ref.Number = num
	return ref, true, a.opts.Store.SetSourceState(ctx, a.opts.AccountID, key, strconv.Itoa(num))
}

// applyNotification updates one thread from its notification and fetches it when it changed.
func (a *Account) applyNotification(ctx context.Context, n *ghNotification, ref store.GitHubThreadRef, initialized bool, users map[string]bool) error {
	st := a.opts.Store
	convID, created, err := st.EnsureConversation(ctx, ref.NativeID(), a.opts.AccountID, "thread")
	if err != nil {
		return err
	}
	if created {
		if err = st.SetConversationThread(ctx, convID, "standalone", nil); err != nil {
			return err
		}
	}
	ts, err := a.loadThread(ctx, ref)
	if err != nil {
		return err
	}
	ts.NotificationID, ts.Reason, ts.Unread, ts.UpdatedAt, ts.Done = n.ID, n.Reason, n.Unread, n.UpdatedAt, false
	ts.DirectInvolvement = ts.DirectInvolvement || directThreadReason(n.Reason)
	if ts.Title == "" {
		ts.Title = n.Subject.Title
	}
	if ts.Synced != n.UpdatedAt && !a.client.Low() {
		notify := initialized && n.Unread
		var pending []deferredGitHubItem
		fetchCtx := ctx
		if teamReason(n.Reason) {
			fetchCtx = context.WithValue(ctx, githubDeferredItemsKey{}, &pending)
		}
		switch ref.Type {
		case "discussion":
			err = a.fetchDiscussion(fetchCtx, convID, ref, ts, notify, users)
		default:
			err = a.fetchIssue(fetchCtx, convID, ref, ts, notify, users)
		}
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.Status >= 400 && apiErr.Status < 500 {
			// Gone, or not readable with this token (a deleted repository, an organisation behind
			// single sign-on): not retried until the thread changes again.
			a.log.Warn().Int("status", apiErr.Status).Str("thread", ref.NativeID()).Msg("GitHub thread not readable; skipped")
			ts.ReviewUsersKnown = false
			err = nil
		}
		if err == nil {
			ts.Synced = n.UpdatedAt
			a.fetched++
		}
		evidenceRead := teamReason(n.Reason) && readTeamEvidence(ctx, st, convID, a.opts.Login, ref.Owner, ts) == nil
		saveErr := a.saveThread(ctx, ref, ts)
		var quiet bool
		if evidenceRead && saveErr == nil && !ts.DirectInvolvement {
			policy, policyErr := loadTeamPolicy(ctx, st, a.opts.AccountID)
			quiet = policyErr == nil && quietTeamThread(ts, ref.Owner, policy.rules[ref.Owner], policy.members)
		}
		for _, item := range pending {
			a.opts.Sink.ItemAdded(ctx, item.item, item.alert && !quiet)
		}
		if err != nil {
			return err
		}
		if saveErr != nil {
			return saveErr
		}
		return a.finishConversation(ctx, convID, ref, ts)
	}
	if err = a.saveThread(ctx, ref, ts); err != nil {
		return err
	}
	return a.finishConversation(ctx, convID, ref, ts)
}

// finishConversation sets a thread conversation's title, unread count and archive flag.
func (a *Account) finishConversation(ctx context.Context, convID int64, ref store.GitHubThreadRef, ts *ThreadState) error {
	st := a.opts.Store
	title := ref.FullName() + "#" + strconv.Itoa(ref.Number)
	if ts.Title != "" {
		title += " " + ts.Title
	}
	unread := 0
	if ts.Unread && !ts.Done {
		unread = 1
	}
	if ref.Type == store.GitHubRepoEvents {
		title = ref.FullName()
		if strings.EqualFold(ts.Title, title) {
			title = ts.Title
		}
		unread = repoEventsTally(ts)
	}
	conv, err := st.GetConversation(ctx, convID)
	if err != nil || conv == nil {
		return err
	}
	if conv.Title != title {
		if err = st.SetConversationTitle(ctx, convID, title); err != nil {
			return err
		}
	}
	if err = st.SetConversationUnreadCount(ctx, convID, unread); err != nil {
		return err
	}
	if err = st.SetConversationArchived(ctx, convID, ts.Done); err != nil {
		return err
	}
	if conv.LastActivityTS == 0 {
		// A thread whose items could not be read yet still shows, at its notification's time.
		if t, err := time.Parse(time.RFC3339, ts.UpdatedAt); err == nil {
			_, _ = st.DB.ExecContext(ctx, `UPDATE most_conversation SET last_activity_ts = ? WHERE id = ? AND last_activity_ts = 0`, t.UnixMilli(), convID)
		}
	}
	if a.opts.Sink != nil {
		a.opts.Sink.ConversationChanged(ctx, convID)
	}
	return nil
}

// archiveDone archives known threads that GitHub no longer lists: they were marked done elsewhere.
func (a *Account) archiveDone(ctx context.Context, seen map[string]bool, now time.Time) error {
	ids, err := a.opts.Store.ConversationsOfAccount(ctx, a.opts.AccountID)
	if err != nil {
		return err
	}
	for _, id := range ids {
		conv, err := a.opts.Store.ConversationLite(ctx, id)
		if err != nil || conv == nil {
			continue
		}
		ref, ok := store.ParseGitHubNativeID(conv.NativeID)
		if !ok || seen[conv.NativeID] {
			continue
		}
		ts, err := a.loadThread(ctx, ref)
		if err != nil {
			return err
		}
		if ref.Type == store.GitHubRepoEvents {
			if err = a.archiveRepoEvents(ctx, id, ref, ts, seen, now); err != nil {
				return err
			}
			continue
		}
		updated, err := time.Parse(time.RFC3339, ts.UpdatedAt)
		if ts.Done || ts.NotificationID == "" || err != nil || now.Sub(updated) > firstWindow {
			continue
		}
		ts.Done, ts.Unread = true, false
		if err = a.saveThread(ctx, ref, ts); err != nil {
			return err
		}
		if err = a.finishConversation(ctx, id, ref, ts); err != nil {
			return err
		}
	}
	return nil
}

// ---- issues and pull requests ----

func repoPath(r store.GitHubThreadRef) string {
	return "/repos/" + url.PathEscape(r.Owner) + "/" + url.PathEscape(r.Repo)
}

func (a *Account) fetchIssue(ctx context.Context, convID int64, r store.GitHubThreadRef, ts *ThreadState, notify bool, users map[string]bool) error {
	base := repoPath(r)
	var issue ghIssue
	resp, err := a.client.GetJSON(ctx, base+"/issues/"+strconv.Itoa(r.Number), ts.ETags["issue"], &issue)
	if err != nil {
		return err
	}
	if !resp.NotModified {
		ts.ETags["issue"] = resp.ETag
		ts.Title, ts.URL, ts.NodeID = issue.Title, issue.HTMLURL, issue.NodeID
		if lower(issue.User.Login) == a.opts.Login || (issue.Assignee != nil && lower(issue.Assignee.Login) == a.opts.Login) {
			ts.DirectInvolvement = true
		}
		for _, who := range issue.Assignees {
			ts.DirectInvolvement = ts.DirectInvolvement || lower(who.Login) == a.opts.Login
		}
		ts.State = issue.State
		if issue.PullRequest != nil && issue.PullRequest.MergedAt != "" {
			ts.State = "merged"
		}
		p := &Payload{Type: "opening", ID: issue.ID, NodeID: issue.NodeID, Body: issue.Body, URL: issue.HTMLURL,
			UpdatedAt: issue.UpdatedAt, Reactions: issue.Reactions.counts()}
		if err = a.storeItem(ctx, convID, r, "opening/"+strconv.Itoa(r.Number), issue.User, issue.CreatedAt, p, notify, users); err != nil {
			return err
		}
	}
	// Issue comments newer than the last one stored.
	next := base + "/issues/" + strconv.Itoa(r.Number) + "/comments?per_page=100"
	if ts.Since != "" {
		next += "&since=" + url.QueryEscape(ts.Since)
	}
	for page := 0; next != "" && page < commentPages; page++ {
		var list []ghComment
		resp, err := a.client.GetJSON(ctx, next, "", &list)
		if err != nil {
			return err
		}
		for _, cm := range list {
			p := &Payload{Type: "comment", ID: cm.ID, NodeID: cm.NodeID, Body: cm.Body, URL: cm.HTMLURL, UpdatedAt: cm.UpdatedAt,
				Reactions: cm.Reactions.counts()}
			if err = a.storeItem(ctx, convID, r, "comment/"+strconv.FormatInt(cm.ID, 10), cm.User, cm.CreatedAt, p, notify, users); err != nil {
				return err
			}
			ts.Since = maxTime(ts.Since, cm.UpdatedAt)
		}
		next = nextLink(resp.Header)
	}
	if r.Type != "pull" {
		return nil
	}
	return a.fetchPull(ctx, convID, r, ts, notify, users)
}

func (a *Account) fetchPull(ctx context.Context, convID int64, r store.GitHubThreadRef, ts *ThreadState, notify bool, users map[string]bool) error {
	base := repoPath(r) + "/pulls/" + strconv.Itoa(r.Number)
	var pr ghPull
	resp, err := a.client.GetJSON(ctx, base, ts.ETags["pull"], &pr)
	if err != nil {
		return err
	}
	if !resp.NotModified {
		ts.ETags["pull"] = resp.ETag
		ts.ReviewUsersKnown = pr.RequestedReviewers != nil
		ts.RequestedTeams = nil
		for _, who := range pr.RequestedReviewers {
			login := lower(who.Login)
			ts.ReviewUsersKnown = ts.ReviewUsersKnown && login != ""
			ts.DirectInvolvement = ts.DirectInvolvement || login == a.opts.Login
		}
		for _, team := range pr.RequestedTeams {
			org, slug := lower(team.Organization.Login), lower(team.Slug)
			if slug != "" && (org == "" || org == r.Owner) {
				ts.RequestedTeams = append(ts.RequestedTeams, slug)
			}
		}
		switch {
		case pr.Merged:
			ts.State = "merged"
		case pr.State == "open" && pr.Draft:
			ts.State = "draft"
		default:
			ts.State = pr.State
		}
		if pr.Head.SHA != ts.HeadSHA {
			ts.HeadSHA, ts.CIChecked = pr.Head.SHA, 0
		}
	}
	var reviews []ghReview
	resp, err = a.client.GetJSON(ctx, base+"/reviews?per_page=100", ts.ETags["reviews"], &reviews)
	if err != nil {
		return err
	}
	if !resp.NotModified {
		ts.ETags["reviews"] = resp.ETag
		for _, rv := range reviews {
			if rv.State == "PENDING" || rv.State == "DISMISSED" || rv.State == "COMMENTED" && strings.TrimSpace(rv.Body) == "" {
				continue
			}
			p := &Payload{Type: "review", ID: rv.ID, NodeID: rv.NodeID, Body: rv.Body, URL: rv.HTMLURL, ReviewState: rv.State}
			if err = a.storeItem(ctx, convID, r, "review/"+strconv.FormatInt(rv.ID, 10), rv.User, rv.SubmittedAt, p, notify, users); err != nil {
				return err
			}
		}
	}
	next := base + "/comments?per_page=100"
	if ts.ReviewSince != "" {
		next += "&since=" + url.QueryEscape(ts.ReviewSince)
	}
	for page := 0; next != "" && page < commentPages; page++ {
		var list []ghComment
		resp, err := a.client.GetJSON(ctx, next, "", &list)
		if err != nil {
			return err
		}
		for _, cm := range list {
			p := &Payload{Type: "review_comment", ID: cm.ID, NodeID: cm.NodeID, Body: cm.Body, URL: cm.HTMLURL, UpdatedAt: cm.UpdatedAt,
				Path: cm.Path, Line: cm.Line, DiffHunk: lastLines(cm.DiffHunk, 6), Reactions: cm.Reactions.counts()}
			if err = a.storeItem(ctx, convID, r, "review_comment/"+strconv.FormatInt(cm.ID, 10), cm.User, cm.CreatedAt, p, notify, users); err != nil {
				return err
			}
			ts.ReviewSince = maxTime(ts.ReviewSince, cm.UpdatedAt)
		}
		next = nextLink(resp.Header)
	}
	return a.fetchCI(ctx, r, ts)
}

// fetchCI reads an open pull request's check runs, at most every ciEvery (github.md "Sync").
func (a *Account) fetchCI(ctx context.Context, r store.GitHubThreadRef, ts *ThreadState) error {
	now := a.opts.Now()
	if (ts.State != "open" && ts.State != "draft") || ts.HeadSHA == "" || ts.CINone || now.Sub(time.UnixMilli(ts.CIChecked)) < ciEvery {
		if ts.State != "open" && ts.State != "draft" {
			ts.CI = ""
		}
		return nil
	}
	var runs ghCheckRuns
	resp, err := a.client.GetJSON(ctx, repoPath(r)+"/commits/"+url.PathEscape(ts.HeadSHA)+"/check-runs?per_page=100", ts.ETags["checks"], &runs)
	var apiErr *APIError
	if errors.As(err, &apiErr) && (apiErr.Status == 403 || apiErr.Status == 404) {
		// The token cannot read checks: skip CI for this thread.
		ts.CINone, ts.CI = true, ""
		return nil
	} else if err != nil {
		return err
	}
	ts.CIChecked = now.UnixMilli()
	if resp.NotModified {
		return nil
	}
	ts.ETags["checks"] = resp.ETag
	ts.CI = ciState(&runs)
	return nil
}

// ciState rolls check runs into success, failure, pending or "" (none).
func ciState(runs *ghCheckRuns) string {
	if len(runs.CheckRuns) == 0 {
		return ""
	}
	pending := false
	for _, r := range runs.CheckRuns {
		if r.Status != "completed" {
			pending = true
			continue
		}
		switch r.Conclusion {
		case "failure", "cancelled", "timed_out", "action_required", "startup_failure":
			return "failure"
		}
	}
	if pending {
		return "pending"
	}
	return "success"
}

func maxTime(a, b string) string {
	if b > a {
		return b
	}
	return a
}

func lastLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// ---- items and identities ----

func (a *Account) itemNativeID(r store.GitHubThreadRef, suffix string) string {
	return a.opts.AccountID + "/" + strings.ToLower(r.Owner+"/"+r.Repo) + "/" + r.Type + "/" + strconv.Itoa(r.Number) + "/" + suffix
}

type githubDeferredItemsKey struct{}

type deferredGitHubItem struct {
	item  *store.Item
	alert bool
}

// storeItem inserts or updates one github item.
func (a *Account) storeItem(ctx context.Context, convID int64, r store.GitHubThreadRef, suffix string, author ghUser, created string,
	p *Payload, notify bool, users map[string]bool) error {
	st := a.opts.Store
	p.ThreadType, p.Repo, p.Number, p.Author = r.Type, r.FullName(), r.Number, author.Login
	nativeID := a.itemNativeID(r, suffix)
	summary := Summary(p)
	fromMe := lower(author.Login) == a.opts.Login
	if !fromMe && author.Login != "" && !people.IsGitHubBot(author.Login, author.Type) {
		users[lower(author.Login)] = true
	}
	if fromMe && p.Type == "comment" {
		unlock := st.LockGitHubComments(a.opts.AccountID)
		defer unlock()
		local, err := st.GitHubCommentReceipt(ctx, a.opts.AccountID, nativeID)
		if err != nil {
			return err
		}
		if local != nil && local.ConversationID == convID && local.AccountID == a.opts.AccountID {
			if t, err := time.Parse(time.RFC3339, created); err == nil {
				local.TS = t.UnixMilli()
			}
			raw, _ := json.Marshal(p)
			if err = st.ConfirmGitHubComment(ctx, local, nativeID, summary, raw); err != nil {
				return err
			}
			if a.opts.Sink != nil {
				a.opts.Sink.ItemChanged(ctx, convID, nativeID)
			}
			return nil
		}
	}
	if old, err := st.ItemByNativeID(ctx, nativeID); err != nil {
		return err
	} else if old != nil {
		prev, _ := DecodePayload(old.Payload)
		if p.MyReactions == nil {
			// REST does not say whose reactions they are: keep the ones the user added here.
			p.MyReactions = prev.MyReactions
		} else {
			for k, id := range prev.MyReactions {
				if _, ok := p.MyReactions[k]; ok && id != "" {
					p.MyReactions[k] = id
				}
			}
		}
		if prev.UpdatedAt == p.UpdatedAt && equalCounts(prev.Reactions, p.Reactions) && prev.Body == p.Body &&
			len(prev.MyReactions) == len(p.MyReactions) {
			return nil
		}
		raw, _ := json.Marshal(p)
		if err = st.UpdateItemContent(ctx, old.ID, summary, raw, ""); err != nil {
			return err
		}
		if a.opts.Sink != nil {
			a.opts.Sink.ItemChanged(ctx, convID, nativeID)
		}
		return nil
	}
	senderID, err := a.identity(ctx, author)
	if err != nil {
		return err
	}
	ts := a.opts.Now()
	if t, err := time.Parse(time.RFC3339, created); err == nil {
		ts = t
	}
	raw, _ := json.Marshal(p)
	it := &store.Item{AccountID: a.opts.AccountID, ConversationID: convID, Kind: "github", NativeID: nativeID,
		FromMe: fromMe, TS: ts.UnixMilli(), Summary: summary, Payload: raw}
	if senderID != 0 {
		it.SenderIdentityID = &senderID
	}
	inserted, err := st.InsertItem(ctx, it, false)
	if err != nil || !inserted {
		return err
	}
	if senderID != 0 {
		if err = st.AddItemIdentity(ctx, it.ID, senderID, "from"); err != nil {
			return err
		}
	}
	if a.opts.Sink != nil {
		// Only recent activity notifies, never history fetched for an older thread.
		recent := a.opts.Now().Sub(ts) < time.Hour
		alert := notify && !fromMe && recent
		if pending, ok := ctx.Value(githubDeferredItemsKey{}).(*[]deferredGitHubItem); ok {
			*pending = append(*pending, deferredGitHubItem{item: it, alert: alert})
		} else {
			a.opts.Sink.ItemAdded(ctx, it, alert)
		}
	}
	return nil
}

func equalCounts(a, b map[string]int) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// identity returns the github identity of a login, with its github key (github.md "Sync").
func (a *Account) identity(ctx context.Context, u ghUser) (int64, error) {
	login := lower(u.Login)
	if login == "" || people.IsGitHubBot(login, u.Type) {
		// An app or bot is never a person (github.md "Sync", Apps are not authors).
		return 0, nil
	}
	st := a.opts.Store
	id, created, err := st.EnsureIdentity(ctx, Network, login, "")
	if err != nil {
		return 0, err
	}
	if created {
		name := u.Login
		if u.Name != "" {
			name = u.Name
		}
		if err = st.SetIdentityName(ctx, id, name); err != nil {
			return 0, err
		}
		if err = st.AddIdentityKey(ctx, id, "github", login); err != nil {
			return 0, err
		}
	}
	return id, nil
}

// refreshContributorProfiles reuses stored contributors when the thread endpoints return 304.
func (a *Account) refreshContributorProfiles(ctx context.Context, conversationID int64) {
	st := a.opts.Store
	participants, err := st.GitHubDiscussionParticipants(ctx, a.opts.AccountID, conversationID)
	if err != nil {
		return
	}
	users := make([]string, 0, len(participants))
	repair := map[string]bool{}
	for _, participant := range participants {
		id := participant.IdentityID
		ident, err := st.GetIdentity(ctx, id)
		if err != nil || ident == nil {
			continue
		}
		users = append(users, ident.NativeID)
		var cached Profile
		if err := st.IdentityExtraField(ctx, id, ProfileExtra, &cached); err == nil && cached.AvatarURL == "" && !cached.Identicon {
			repair[ident.NativeID] = true
		}
	}
	a.lookupProfiles(ctx, users, repair)
}

func (a *Account) lookupEmails(ctx context.Context, users map[string]bool) {
	if len(users) == 0 {
		return
	}
	participants, err := a.opts.Store.GitHubDiscussionParticipants(ctx, a.opts.AccountID, 0)
	if err != nil {
		return
	}
	logins := make([]string, 0, len(users))
	for _, participant := range participants {
		if users[participant.Login] {
			logins = append(logins, participant.Login)
			delete(users, participant.Login)
		}
	}
	a.lookupProfiles(ctx, logins, nil)
}

// lookupProfiles keeps a separate cooldown for an explicit repair of missing profile data.
func (a *Account) lookupProfiles(ctx context.Context, logins []string, repair map[string]bool) {
	st := a.opts.Store
	now := a.opts.Now()
	n := 0
	for _, login := range logins {
		if n >= usersPerPoll || a.client.Low() {
			return
		}
		if login == a.opts.Login || !loginRe.MatchString(login) {
			continue
		}
		key := "gh/user/" + login
		cooldown := key
		if repair[login] {
			cooldown = "gh/profile-repair/" + login
		}
		if v, err := st.SourceState(ctx, a.opts.AccountID, cooldown); err != nil {
			return
		} else if last, _ := strconv.ParseInt(v, 10, 64); last > 0 && now.Sub(time.UnixMilli(last)) < userEvery {
			continue
		}
		n++
		var u ghUser
		if _, err := a.client.GetJSON(ctx, "/users/"+url.PathEscape(login), "", &u); err != nil {
			if isStop(err) {
				return
			}
			continue
		}
		timestamp := strconv.FormatInt(now.UnixMilli(), 10)
		_ = st.SetSourceState(ctx, a.opts.AccountID, key, timestamp)
		if cooldown != key {
			_ = st.SetSourceState(ctx, a.opts.AccountID, cooldown, timestamp)
		}
		if u.Login == "" {
			u.Login = login
		}
		if err := a.applyProfile(ctx, u.profile()); err != nil {
			a.log.Warn().Err(err).Msg("GitHub profile not kept")
		}
	}
}
