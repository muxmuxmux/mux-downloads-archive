package github

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The people pass reconciles verified participants from saved GitHub threads and refreshes their
// profiles inside the account's existing rate budget (github.md "People from GitHub").
const (
	profileBatch         = 50
	pausedRetry          = 5 * time.Minute
	recheckEvery         = time.Hour
	contactPolicyVersion = 1
)

const (
	stepIdentities = iota
	stepProfiles
	stepDone
)

var stepNames = []string{"identities", "profiles", "done"}

// errPaused stops a pass for now: no budget the inbox could spare, a rate limit, the token
// rejected, or Graph turned off. The pass continues later where it stopped.
var errPaused = errors.New("GitHub people pass paused")

// A missing profile can be skipped without aborting the rest of a batch.
func skippable(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status >= 400 && apiErr.Status < 500 && apiErr.Status != 429
}

// passState is the pass's progress (github.md "Schedule").
type passState struct {
	Policy       int   `json:"contact_policy,omitempty"`
	Running      bool  `json:"running,omitempty"`
	Requested    bool  `json:"requested,omitempty"` // Sync now
	Step         int   `json:"step,omitempty"`
	Index        int   `json:"index,omitempty"`
	Gen          int64 `json:"gen,omitempty"`
	Started      int64 `json:"started,omitempty"`
	LastFinished int64 `json:"last_finished,omitempty"`
	// Counts of the running or last pass, for the log and the settings.
	Requests    int `json:"requests,omitempty"`
	NotModified int `json:"not_modified,omitempty"`
	People      int `json:"people,omitempty"`
	New         int `json:"new,omitempty"`
	Updated     int `json:"updated,omitempty"`
	// Trigger is why the running pass started, or why one is asked for (github.md "Pass log").
	Trigger string `json:"trigger,omitempty"`
	// Total is how many items the running step goes through (Index counts them).
	Total int `json:"total,omitempty"`
	// Steps are the running pass's step summaries; Last is the last finished pass.
	Steps []StepStat   `json:"steps,omitempty"`
	Last  *PassSummary `json:"last,omitempty"`
}

func (a *Account) load(ctx context.Context, key string, v any) error {
	_, err := a.opts.Store.SourceStateJSON(ctx, a.opts.AccountID, key, v)
	return err
}

func (a *Account) save(ctx context.Context, key string, v any) error {
	return a.opts.Store.SetSourceStateJSON(ctx, a.opts.AccountID, key, v)
}

func (a *Account) peopleSettings(ctx context.Context) PeopleSettings {
	var s PeopleSettings
	_ = a.load(ctx, peopleSettingsKey, &s)
	return s
}

func (a *Account) loadPass(ctx context.Context) passState {
	var p passState
	_ = a.load(ctx, passKey, &p)
	if p.Policy != contactPolicyVersion {
		return passState{Policy: contactPolicyVersion, Requested: p.Requested, Trigger: p.Trigger}
	}
	return p
}

func everyDuration(every string) time.Duration {
	switch every {
	case EveryDaily:
		return 24 * time.Hour
	case EveryMonthly:
		return 30 * 24 * time.Hour
	}
	return 7 * 24 * time.Hour
}

// KickPeople asks the pass runner to look again now (a setting changed, Graph turned on).
func (a *Account) KickPeople() {
	select {
	case a.peopleKick <- struct{}{}:
	default:
	}
}

// SyncPeopleNow starts a pass at once, still paced (github.md "People settings").
func (a *Account) SyncPeopleNow(ctx context.Context) error {
	return a.requestPass(ctx, TriggerManual)
}

// requestPass asks for a pass with a trigger. A running pass serves the request itself.
func (a *Account) requestPass(ctx context.Context, trigger string) error {
	a.stateMu.Lock()
	p := a.loadPass(ctx)
	if p.Running {
		a.stateMu.Unlock()
		step := ""
		if p.Step < len(stepNames) {
			step = stepNames[p.Step]
		}
		a.log.Info().Str("trigger", trigger).Str("step", step).Msg("GitHub people pass already running; it serves the request")
		a.KickPeople()
		return nil
	}
	p.Requested, p.Trigger = true, trigger
	err := a.save(ctx, passKey, &p)
	a.stateMu.Unlock()
	a.log.Info().Str("trigger", trigger).Msg("GitHub people pass queued")
	a.KickPeople()
	return err
}

// PeopleDue is when the next pass is due (github.md "Schedule"): at once while one is running or
// Sync now was asked, else one interval after the last finished pass, at once for the first; zero
// for Manual, which runs only on Sync now.
func (a *Account) PeopleDue(ctx context.Context) time.Time {
	p := a.loadPass(ctx)
	now := a.opts.Now()
	if p.Running || p.Requested {
		return now
	}
	every := a.peopleSettings(ctx).every()
	switch {
	case every == EveryManual:
		return time.Time{}
	case p.LastFinished == 0:
		return now
	}
	return time.UnixMilli(p.LastFinished).Add(everyDuration(every))
}

// peopleWait is how long until the pass should next run, at most recheckEvery.
func (a *Account) peopleWait(ctx context.Context) time.Duration {
	due := a.PeopleDue(ctx)
	if due.IsZero() {
		return recheckEvery
	}
	return min(max(0, due.Sub(a.opts.Now())), recheckEvery)
}

func (a *Account) peopleReady() bool {
	a.mu.Lock()
	stopped := a.stopped
	a.mu.Unlock()
	return !stopped && a.opts.PeopleOn != nil && a.opts.PeopleOn() && (a.opts.Hold == nil || !a.opts.Hold())
}

// RunPeople runs the people pass whenever it is due and allowed, until ctx ends.
func (a *Account) RunPeople(ctx context.Context) {
	// Not in the startup burst: the bridges write their databases then, and a resumed or due pass
	// would contend with them (github.md "Schedule").
	if peopleStartDelay > 0 {
		a.log.Debug().Dur("delay", peopleStartDelay).Msg("GitHub people pass waits for the startup to settle")
		t := time.NewTimer(peopleStartDelay)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
	retry := time.Duration(0)
	for ctx.Err() == nil {
		wait := max(a.peopleWait(ctx), retry)
		if !a.peopleReady() {
			wait = max(wait, recheckEvery)
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		case <-a.peopleKick:
			t.Stop()
			retry = 0
			continue
		}
		if !a.peopleReady() || a.peopleWait(ctx) > 0 {
			continue
		}
		err := a.PeoplePass(ctx)
		switch {
		case err == nil:
			retry = 0
		case errors.Is(err, errPaused) || isStop(err):
			retry = pausedRetry
		case ctx.Err() != nil:
			return
		default:
			// Only the class and a short message: an error text may name a repository (github.md
			// "Pass log"). A local failure is tried again soon, anything else in an hour.
			class, msg := errClass(err)
			retry = recheckEvery
			if class == ErrClassDBLocked {
				retry = localRetryAfter
			}
			a.log.Warn().Int("status", statusOf(err)).Str("class", class).Str("error", msg).Dur("retry_in", retry).
				Msg("GitHub people pass failed; trying again later")
		}
	}
}

// PeoplePass runs (or continues) one full pass. It returns errPaused when it must wait for
// budget; its progress is saved after every step and repository.
func (a *Account) PeoplePass(ctx context.Context) error {
	a.passMu.Lock()
	defer a.passMu.Unlock()
	if a.opts.PeopleOn == nil || !a.opts.PeopleOn() {
		return errPaused
	}
	a.stateMu.Lock()
	p := a.loadPass(ctx)
	if !p.Running {
		trigger := TriggerScheduled
		switch {
		case p.Requested && p.Trigger != "":
			trigger = p.Trigger
		case p.Requested:
			trigger = TriggerManual
		case p.LastFinished == 0:
			trigger = TriggerFirstTime
		}
		now := a.opts.Now().UnixMilli()
		p = passState{Policy: contactPolicyVersion, Running: true, Started: now, Gen: now, LastFinished: p.LastFinished, Last: p.Last, Trigger: trigger}
		ev := a.log.Info().Str("trigger", trigger).Str("steps", strings.Join(stepNames[:stepDone], ","))
		for _, b := range a.pacer.Status() {
			ev = ev.Int(b.Resource+"_per_hour", b.PerHour).Int(b.Resource+"_tokens", int(b.Tokens))
			if b.Allowance > 0 {
				ev = ev.Int(b.Resource+"_window_left", b.Allowance-b.Used)
			}
		}
		ev.Msg("GitHub people pass started")
	} else if !a.passSeen {
		step := ""
		if p.Step < len(stepNames) {
			step = stepNames[p.Step]
		}
		a.log.Info().Str("trigger", p.Trigger).Str("step", step).Int("index", p.Index).Msg("GitHub people pass resumed after a restart")
	}
	a.passSeen = true
	err := a.retryLocal(ctx, func() error { return a.save(ctx, passKey, &p) })
	a.stateMu.Unlock()
	if err != nil {
		return err
	}
	a.pass = &p
	defer func() { a.pass = nil }()
	saveProgress := func() error {
		a.stateMu.Lock()
		defer a.stateMu.Unlock()
		cur := a.loadPass(ctx)
		p.Requested = p.Requested && cur.Requested
		return a.retryLocal(ctx, func() error { return a.save(ctx, passKey, &p) })
	}
	for p.Step < stepDone {
		if s := a.cur(); s == nil || s.Step != stepNames[p.Step] {
			p.Steps = append(p.Steps, StepStat{Step: stepNames[p.Step], Started: a.opts.Now().UnixMilli()})
			a.log.Info().Str("step", stepNames[p.Step]).Msg("GitHub people pass step started")
		}
		var err error
		for attempt := 0; ; attempt++ {
			err = a.runStep(ctx, &p, saveProgress)
			if serr := saveProgress(); serr != nil && err == nil {
				err = serr
			}
			// The local database busy (bridges writing at startup): the step continues from its
			// saved index after a short wait, a few times, before the pass gives up for now.
			if !isDBLocked(err) || attempt >= len(localRetries) {
				break
			}
			wait := localRetries[attempt]
			a.log.Info().Str("step", stepNames[p.Step]).Str("class", ErrClassDBLocked).Int("attempt", attempt+1).Dur("retry_in", wait).
				Msg("GitHub people pass step hit a busy database; retrying")
			a.setWait("the database is busy", a.opts.Now().Add(wait))
			if serr := a.sleepFor(ctx, wait); serr != nil {
				err = serr
				break
			}
		}
		s := a.cur()
		if err != nil {
			if errors.Is(err, errPaused) || isStop(err) {
				a.log.Info().Str("step", s.Step).Int("index", p.Index).Int("total", p.Total).Int("requests", s.Requests).
					Str("reason", a.waitState().Reason).Msg("GitHub people pass paused; continues where it stopped")
			} else if ctx.Err() == nil {
				class, msg := errClass(err)
				a.log.Warn().Str("step", s.Step).Int("index", p.Index).Int("status", statusOf(err)).Str("class", class).Str("error", msg).
					Str("retry", retryPlan(err)).Msg("GitHub people pass step failed")
			}
			return err
		}
		s.Ended = a.opts.Now().UnixMilli()
		ev := a.log.Info().Str("step", s.Step).Int("in", s.In).Int("out", s.Out).Int("requests", s.Requests).
			Int("not_modified", s.NotModified).Int("errors", s.Errors).Int("waits", s.Waits).Dur("waited", time.Duration(s.WaitedMS)*time.Millisecond).
			Dur("took", time.Duration(s.Ended-s.Started)*time.Millisecond)
		for k, v := range s.Skips {
			ev = ev.Int("skip_"+strings.ReplaceAll(k, " ", "_"), v)
		}
		for k, v := range s.Counts {
			ev = ev.Int(k, v)
		}
		ev.Msg("GitHub people pass step done")
		p.Step++
		p.Index, p.Total = 0, 0
	}
	now := a.opts.Now().UnixMilli()
	sum := &PassSummary{Trigger: p.Trigger, Started: p.Started, Ended: now, Steps: p.Steps, Requests: p.Requests, NotModified: p.NotModified,
		People: p.People, New: p.New, Updated: p.Updated}
	for _, s := range p.Steps {
		sum.Errors += s.Errors
	}
	p.Running, p.Requested, p.Trigger = false, false, ""
	p.LastFinished, p.Last, p.Steps = now, sum, nil
	a.setWait("", time.Time{})
	a.log.Info().Str("trigger", sum.Trigger).Int("requests", sum.Requests).Int("not_modified", sum.NotModified).Int("people", sum.People).
		Int("new", sum.New).Int("updated", sum.Updated).Int("links", sum.Links).Int("errors", sum.Errors).
		Dur("took", time.Duration(sum.Ended-sum.Started)*time.Millisecond).Msg("GitHub people pass finished")
	return saveProgress()
}

func (a *Account) runStep(ctx context.Context, p *passState, save func() error) error {
	switch p.Step {
	case stepIdentities:
		n, err := a.opts.Store.ReconcileGitHubDiscussions(ctx, a.opts.AccountID)
		p.People = n
		a.items(n, n)
		return err
	case stepProfiles:
		return a.stepProfiles(ctx, p, save)
	}
	return nil
}

// ---- paced requests ----

// sleepFor waits d or until ctx ends; tests replace it to move a fake clock.
func (a *Account) sleepFor(ctx context.Context, d time.Duration) error {
	if a.sleep != nil {
		return a.sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// pace waits for the pacer to allow cost on resource. It pauses the pass instead when the inbox
// could run short (github.md "Pacing"): fewer than 100 REST requests left, a rate limit, a rejected
// token, or the people pass turned off.
func (a *Account) pace(ctx context.Context, resource string, cost float64) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		a.mu.Lock()
		stopped := a.stopped
		a.mu.Unlock()
		reason := ""
		var until time.Time
		switch {
		case stopped:
			reason = "GitHub rejected the token"
		case a.opts.PeopleOn == nil || !a.opts.PeopleOn():
			reason = "Graph or its GitHub people source is off"
		case !a.client.BlockedUntil().IsZero():
			reason, until = "GitHub rate limit", a.client.BlockedUntil()
		case a.client.Low():
			_, reset := a.client.Remaining()
			reason, until = "the inbox's GitHub budget is low", reset
		}
		if reason != "" {
			a.setWait(reason, until)
			return errPaused
		}
		wait, why, used := a.pacer.TakeWhy(resource, cost)
		if wait == 0 {
			a.setWait("", time.Time{})
			return nil
		}
		what := "REST"
		if resource == ResourceGraphQL {
			what = "GraphQL"
		}
		reason = "GitHub rate budget (" + what + ")"
		if why == WaitWindow {
			reason = "GitHub rate budget (" + what + ", a tenth of what is left this hour)"
		}
		a.setWait(reason, a.opts.Now().Add(wait))
		if s := a.cur(); s != nil {
			s.Waits++
			s.WaitedMS += wait.Milliseconds()
		}
		if wait >= 10*time.Second {
			step := ""
			if s := a.cur(); s != nil {
				step = s.Step
			}
			a.log.Info().Str("step", step).Str("resource", resource).Str("why", why).Int("used_pct", used).Dur("wait", wait).
				Bool("pausing", wait > pausedRetry).Msg("GitHub people pass waiting for budget")
		}
		if wait > pausedRetry {
			return errPaused
		}
		if err := a.sleepFor(ctx, wait); err != nil {
			return err
		}
	}
}

func (a *Account) count(notModified bool) {
	if a.pass != nil {
		a.pass.Requests++
		if notModified {
			a.pass.NotModified++
		}
	}
	if s := a.cur(); s != nil {
		s.Requests++
		if notModified {
			s.NotModified++
		}
	}
}

// pget is a paced, conditional GET. A 304 gives its token back.
func (a *Account) pgraphql(ctx context.Context, query string, vars map[string]any, v any) error {
	if err := a.pace(ctx, ResourceGraphQL, 1); err != nil {
		return err
	}
	a.count(false)
	err := a.client.GraphQL(ctx, query, vars, v)
	if err != nil && ctx.Err() == nil {
		a.requestFailed("graphql", err)
	}
	return err
}

// skippable is an answer about one repository or organization that should not stop the pass: gone,
// not readable with this token, or behind single sign-on.
func (a *Account) importIdentities(ctx context.Context, _ int64) (int, error) {
	return a.opts.Store.ReconcileGitHubDiscussions(ctx, a.opts.AccountID)
}

var loginRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,38})$`)

type gqlUser struct {
	Login           string `json:"login"`
	Name            string `json:"name"`
	Email           string `json:"email"`
	AvatarURL       string `json:"avatarUrl"`
	Company         string `json:"company"`
	Location        string `json:"location"`
	WebsiteURL      string `json:"websiteUrl"`
	Bio             string `json:"bio"`
	TwitterUsername string `json:"twitterUsername"`
	CreatedAt       string `json:"createdAt"`
	SocialAccounts  struct {
		Nodes []Social `json:"nodes"`
	} `json:"socialAccounts"`
	Pronouns string      `json:"pronouns"`
	Status   *UserStatus `json:"status"`
}

const userFields = `login name email avatarUrl company location websiteUrl bio twitterUsername createdAt pronouns ` +
	`status { emoji emojiHTML message indicatesLimitedAvailability expiresAt updatedAt } socialAccounts(first: 10) { nodes { provider url } }`

// profilesDue lists the people whose profile is older than a week, sorted.
func (a *Account) profilesDue(ctx context.Context) ([]string, error) {
	participants, err := a.opts.Store.GitHubDiscussionParticipants(ctx, a.opts.AccountID, 0)
	if err != nil {
		return nil, err
	}
	now := a.opts.Now()
	var out []string
	seen := map[string]bool{}
	for _, participant := range participants {
		login := participant.Login
		if seen[login] {
			continue
		}
		seen[login] = true
		if !loginRe.MatchString(login) {
			continue
		}
		v, _ := a.opts.Store.SourceState(ctx, a.opts.AccountID, "gh/user/"+login)
		if last, _ := strconv.ParseInt(v, 10, 64); last > 0 && now.Sub(time.UnixMilli(last)) < userEvery {
			continue
		}
		out = append(out, login)
	}
	sort.Strings(out)
	return out, nil
}

func (a *Account) stepProfiles(ctx context.Context, p *passState, save func() error) error {
	due, err := a.profilesDue(ctx)
	if err != nil {
		return err
	}
	if p.Index == 0 {
		a.items(len(due), 0)
	}
	p.Total = p.Index + (len(due)+profileBatch-1)/profileBatch
	for len(due) > 0 {
		batch := due[:min(profileBatch, len(due))]
		due = due[len(batch):]
		var q strings.Builder
		q.WriteString("#people\nquery {")
		for i, l := range batch {
			fmt.Fprintf(&q, " u%d: user(login: %q) { %s }", i, l, userFields)
		}
		q.WriteString(" }")
		out := map[string]*gqlUser{}
		if err = a.pgraphql(ctx, q.String(), nil, &out); err != nil {
			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				return err
			}
			// A login that no longer exists fails its alias; the rest still answered.
		}
		now := strconv.FormatInt(a.opts.Now().UnixMilli(), 10)
		for i, l := range batch {
			u := out["u"+strconv.Itoa(i)]
			_ = a.opts.Store.SetSourceState(ctx, a.opts.AccountID, "gh/user/"+l, now)
			if u == nil || lower(u.Login) != l {
				a.skipped(SkipNoProfile, 1)
				continue
			}
			a.items(0, 1)
			prof := &Profile{Login: l, Name: u.Name, Company: u.Company, Location: u.Location, Blog: u.WebsiteURL, Bio: u.Bio,
				Twitter: u.TwitterUsername, Social: u.SocialAccounts.Nodes, CreatedAt: u.CreatedAt, AvatarURL: u.AvatarURL, Email: u.Email}
			if err := a.applyProfile(ctx, prof); err != nil {
				return err
			}
			if err := a.applyStatus(ctx, l, u.Status, u.Pronouns); err != nil {
				return err
			}
		}
		p.Index++
		if err = save(); err != nil {
			return err
		}
	}
	return nil
}

func (a *Account) retryLocal(ctx context.Context, f func() error) error {
	wait := 100 * time.Millisecond
	for attempt := 0; ; attempt++ {
		err := f()
		if !isDBLocked(err) || attempt >= 6 {
			return err
		}
		if serr := a.sleepFor(ctx, wait); serr != nil {
			return serr
		}
		wait = min(2*wait, 3*time.Second)
	}
}

// ---- step 8: repositories GitHub was still computing ----
