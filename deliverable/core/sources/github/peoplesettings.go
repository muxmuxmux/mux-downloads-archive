package github

import (
	"context"
	"errors"
	"sort"
	"strings"

	"most/core/store"
)

// People settings (github.md "People settings"): the schedule, Sync now, the include setting, and
// one switch per organization, on by default, with Forget.

// PeopleOrg is one organization in the settings.
type PeopleOrg struct {
	Login   string `json:"login"`
	On      bool   `json:"on"`
	Members int    `json:"members,omitempty"`
	// Note says what blocks it: "Needs read:org", "Authorise single sign-on", or GitHub's answer.
	Note string `json:"note,omitempty"`
}

// PeopleView is the account's People from GitHub block.
type PeopleView struct {
	Enabled        bool         `json:"enabled"` // Graph and its GitHub people source are on
	Every          string       `json:"every"`
	IncludeMembers bool         `json:"include_members"`
	Running        bool         `json:"running"`
	Step           string       `json:"step,omitempty"`
	LastFinished   int64        `json:"last_finished,omitempty"`
	People         int          `json:"people"`
	Requests       int          `json:"requests"`
	Pace           []PaceStatus `json:"pace"`
	Orgs           []PeopleOrg  `json:"orgs"`
	MissingScopes  []string     `json:"missing_scopes,omitempty"`
	// Index and Total are the running step's progress; Wait says why the pass waits and WaitUntil
	// (ms) until when, for "Waiting for GitHub rate budget · next step in 7m".
	Index     int    `json:"index,omitempty"`
	Total     int    `json:"total,omitempty"`
	Wait      string `json:"wait,omitempty"`
	WaitUntil int64  `json:"wait_until,omitempty"`
	// Current are the running pass's step summaries and Last the last finished pass's, in words,
	// for the Details expander.
	Current []string `json:"current"`
	Last    []string `json:"last"`
}

// People answers the account's People from GitHub block.
func (a *Account) People(ctx context.Context) (*PeopleView, error) {
	s := a.peopleSettings(ctx)
	p := a.loadPass(ctx)
	v := &PeopleView{Enabled: a.opts.PeopleOn != nil && a.opts.PeopleOn(), Every: s.every(), IncludeMembers: s.IncludeMembers,
		Running: p.Running, LastFinished: p.LastFinished, People: p.People, Requests: p.Requests, Pace: a.pacer.Status(),
		Orgs: []PeopleOrg{}, MissingScopes: a.MissingScopes()}
	if p.Running && p.Step < len(stepNames) {
		v.Step = stepNames[p.Step]
		v.Index, v.Total = p.Index, p.Total
		if p.Last != nil {
			v.People = p.Last.People
		}
	}
	if w := a.waitState(); p.Running && w.Reason != "" {
		v.Wait = w.Reason
		if !w.Until.IsZero() {
			v.WaitUntil = w.Until.UnixMilli()
		}
	}
	v.Current, v.Last = []string{}, []string{}
	for _, st := range p.Steps {
		v.Current = append(v.Current, st.Line())
	}
	if p.Last != nil {
		v.Last = append(v.Last, p.Last.Line())
		for _, st := range p.Last.Steps {
			v.Last = append(v.Last, st.Line())
		}
	}
	var os OrgsState
	if err := a.load(ctx, orgsKey, &os); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, o := range os.Orgs {
		seen[o.Login] = true
		po := PeopleOrg{Login: o.Login, On: s.orgOn(o.Login), Members: o.Members}
		switch o.Error {
		case "":
		case "needs_read_org":
			po.Note = "Needs read:org"
		case "sso":
			po.Note = "Authorise single sign-on"
		default:
			po.Note = o.Error
		}
		v.Orgs = append(v.Orgs, po)
	}
	for _, off := range s.OrgsOff {
		if !seen[off] {
			v.Orgs = append(v.Orgs, PeopleOrg{Login: off})
		}
	}
	sort.Slice(v.Orgs, func(i, j int) bool { return v.Orgs[i].Login < v.Orgs[j].Login })
	return v, nil
}

// SetPeople changes the schedule (daily, weekly, monthly or manual) and the include setting; nil
// leaves one as it is. A change of the include setting applies to the identities at once.
func (a *Account) SetPeople(ctx context.Context, every *string, include *bool) error {
	a.stateMu.Lock()
	s := a.peopleSettings(ctx)
	if every != nil {
		switch *every {
		case EveryDaily, EveryWeekly, EveryMonthly, EveryManual:
			s.Every = *every
		default:
			a.stateMu.Unlock()
			return errors.New("sync people is daily, weekly, monthly or manual")
		}
	}
	changedInclude := include != nil && *include != s.IncludeMembers
	if include != nil {
		s.IncludeMembers = *include
	}
	err := a.save(ctx, peopleSettingsKey, &s)
	a.stateMu.Unlock()
	if err != nil {
		return err
	}
	a.log.Info().Str("every", s.every()).Bool("include_members", s.IncludeMembers).Bool("pass_running", a.loadPass(ctx).Running).
		Msg("GitHub people settings changed; a running pass continues with them")
	if changedInclude {
		if _, err = a.importIdentities(ctx, a.opts.Now().UnixMilli()); err != nil {
			return err
		}
	}
	a.KickPeople()
	return nil
}

// SetOrgOn turns one organization on or off. Off stops reading it; the next finished pass drops
// what it gave.
func (a *Account) SetOrgOn(ctx context.Context, org string, on bool) error {
	org = lower(org)
	if org == "" {
		return errors.New("no organization")
	}
	a.stateMu.Lock()
	s := a.peopleSettings(ctx)
	var keep []string
	for _, o := range s.OrgsOff {
		if o != org {
			keep = append(keep, o)
		}
	}
	if !on {
		keep = append(keep, org)
		sort.Strings(keep)
	}
	s.OrgsOff = keep
	err := a.save(ctx, peopleSettingsKey, &s)
	a.stateMu.Unlock()
	a.log.Info().Str("org", hid(org)).Bool("on", on).Bool("pass_running", a.loadPass(ctx).Running).
		Msg("GitHub organization switched; a running pass continues with it")
	a.KickPeople()
	return err
}

// ForgetOrg turns an organization off and deletes at once what was learned from it: its
// repositories, members and teams, and the provenance they gave.
func (a *Account) ForgetOrg(ctx context.Context, org string) error {
	org = lower(org)
	if err := a.SetOrgOn(ctx, org, false); err != nil {
		return err
	}
	st := a.opts.Store
	states, err := st.SourceStatesWithPrefix(ctx, a.opts.AccountID, repoPrefix+org+"/")
	if err != nil {
		return err
	}
	for key := range states {
		if err = st.SetSourceState(ctx, a.opts.AccountID, key, ""); err != nil {
			return err
		}
	}
	if err = st.SetSourceState(ctx, a.opts.AccountID, orgPrefix+org, ""); err != nil {
		return err
	}
	if _, err = a.importIdentities(ctx, a.opts.Now().UnixMilli()); err != nil {
		return err
	}
	a.log.Info().Str("org", hid(org)).Msg("GitHub organization forgotten")
	return nil
}

// ForgetPeople deletes everything the people pass learned for this account and its directory
// provenance; the next pass starts from nothing. The settings are kept.
func (a *Account) ForgetPeople(ctx context.Context) error {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	st := a.opts.Store
	states, err := st.SourceStatesWithPrefix(ctx, a.opts.AccountID, peoplePrefix)
	if err != nil {
		return err
	}
	for key := range states {
		if key == peopleSettingsKey || strings.HasPrefix(key, peopleSettingsKey) {
			continue
		}
		if err = st.SetSourceState(ctx, a.opts.AccountID, key, ""); err != nil {
			return err
		}
	}
	if _, err = st.RemoveAccountSources(ctx, a.opts.AccountID, store.OriginDirectory); err != nil {
		return err
	}
	a.log.Info().Msg("GitHub people forgotten")
	return nil
}
