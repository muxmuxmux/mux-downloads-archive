package github

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"sort"
	"strings"
)

// The people pass's state (github.md "People from GitHub"), kept in the account's source state in
// most.db like every source's cursors. Graph reads it from there (graph.md "Privacy"); nothing here
// reads Graph.

// State keys.
const (
	peopleSettingsKey = "gh/people/settings"
	passKey           = "gh/people/pass"
	reposKey          = "gh/people/repos"
	repoPrefix        = "gh/people/repo/"
	orgsKey           = "gh/people/orgs"
	orgPrefix         = "gh/people/org/"
	commitsKey        = "gh/people/commits"
	peoplePrefix      = "gh/people/"
)

// Sync intervals (github.md "Schedule").
const (
	EveryDaily   = "daily"
	EveryWeekly  = "weekly"
	EveryMonthly = "monthly"
	EveryManual  = "manual"
)

// Relations of GitHub directory identities (github.md "Who becomes an identity").
const (
	RelCollaborator = "collaborator"
	RelTeam         = "team"
	RelOrgMember    = "org_member"
)

// Limits (github.md "What it reads", graph.md "Edge kinds").
const (
	BigRepo        = 100  // more contributors than this: a big repository
	maxOrgMembers  = 1000 // larger organizations are not listed
	maxTeamMembers = 100  // larger teams are not read
	contribPages   = 2
	orgMemberPages = maxOrgMembers / 100
)

// PeopleSettings are the user's choices for one account's people pass.
type PeopleSettings struct {
	Every          string   `json:"every,omitempty"` // daily, weekly (default), monthly, manual
	IncludeMembers bool     `json:"include_members,omitempty"`
	OrgsOff        []string `json:"orgs_off,omitempty"`
}

func (s PeopleSettings) every() string {
	switch s.Every {
	case EveryDaily, EveryMonthly, EveryManual:
		return s.Every
	}
	return EveryWeekly
}

func (s PeopleSettings) orgOn(org string) bool {
	org = lower(org)
	for _, o := range s.OrgsOff {
		if o == org {
			return false
		}
	}
	return true
}

// Activity is one login's activity in one repository.
type Activity struct {
	Commits int `json:"c,omitempty"`
	PRs     int `json:"p,omitempty"`
	Reviews int `json:"r,omitempty"`
	// First and Last are Unix milliseconds of the earliest and latest dated activity (pull
	// requests, reviews, contribution years), 0 when unknown.
	First int64 `json:"f,omitempty"`
	Last  int64 `json:"l,omitempty"`
}

// Any reports whether there is any activity.
func (a *Activity) Any() bool { return a != nil && a.Commits+a.PRs+a.Reviews > 0 }

func (a *Activity) date(ts int64) {
	if ts <= 0 {
		return
	}
	if a.First == 0 || ts < a.First {
		a.First = ts
	}
	if ts > a.Last {
		a.Last = ts
	}
}

// RepoInfo is one of the user's repositories, from the contribution years and the user's own.
type RepoInfo struct {
	Name string `json:"name"` // owner/name, lowercased
	Fork bool   `json:"fork,omitempty"`
	Own  bool   `json:"own,omitempty"`
	// Mine is the user's own activity from the contribution years.
	Mine Activity `json:"mine"`
}

// ReposState is the list of the user's repositories.
type ReposState struct {
	Repos map[string]*RepoInfo `json:"repos"`
	// YearsRead is when the past contribution years were last read (ms).
	YearsRead int64  `json:"years_read,omitempty"`
	OwnETag   string `json:"own_etag,omitempty"`
}

// ReviewCount is how many pull requests of Of that By reviewed.
type ReviewCount struct {
	By    string `json:"by"`
	Of    string `json:"of"`
	Count int    `json:"n"`
	Last  int64  `json:"l,omitempty"`
}

// RepoData is what one non-fork repository says about its people.
type RepoData struct {
	Name string `json:"name"`
	// Contributors counts qualifying contributors (bots and anonymous ones left out); Big is more
	// than BigRepo.
	Contributors int                  `json:"n"`
	Big          bool                 `json:"big,omitempty"`
	People       map[string]*Activity `json:"people"`
	Reviews      []ReviewCount        `json:"reviews,omitempty"`
	ETags        map[string]string    `json:"etags,omitempty"`
	// Pages are the contributors' commit counts per page read, so a page answering 304 keeps its own.
	Pages map[string]map[string]int `json:"pages,omitempty"`
	// PRSince is the newest pull request update read so far (RFC 3339).
	PRSince string `json:"pr_since,omitempty"`
	// seenPRs keeps which pull requests were counted, so a re-read updated one is not counted twice.
	SeenPRs map[string]bool `json:"seen_prs,omitempty"`
}

func (d *RepoData) person(login string) *Activity {
	if d.People == nil {
		d.People = map[string]*Activity{}
	}
	a := d.People[login]
	if a == nil {
		a = &Activity{}
		d.People[login] = a
	}
	return a
}

func (d *RepoData) addReview(by, of string, ts int64) {
	for i := range d.Reviews {
		if d.Reviews[i].By == by && d.Reviews[i].Of == of {
			d.Reviews[i].Count++
			d.Reviews[i].Last = max(d.Reviews[i].Last, ts)
			return
		}
	}
	d.Reviews = append(d.Reviews, ReviewCount{By: by, Of: of, Count: 1, Last: ts})
}

// OrgInfo is one of the user's organizations.
type OrgInfo struct {
	Login   string `json:"login"`
	Members int    `json:"members,omitempty"`
	// Error says why it could not be read ("needs_read_org", "sso", or GitHub's answer).
	Error  string `json:"error,omitempty"`
	SSOURL string `json:"sso_url,omitempty"`
}

// OrgsState is the user's organizations.
type OrgsState struct {
	Orgs  []OrgInfo `json:"orgs"`
	ETag  string    `json:"etag,omitempty"`
	Error string    `json:"error,omitempty"`
	// Teams are the user's teams as the pass last read them.
	Teams     []Team `json:"teams,omitempty"`
	TeamsETag string `json:"teams_etag,omitempty"`
}

// TeamData is one of the user's teams with its members.
type TeamData struct {
	Slug    string   `json:"slug"`
	Name    string   `json:"name"`
	Members []string `json:"members"`
	TooBig  bool     `json:"too_big,omitempty"`
	ETag    string   `json:"etag,omitempty"`
}

// OrgData is one organization's members and the user's teams in it.
type OrgData struct {
	Login   string            `json:"login"`
	Members []string          `json:"members"`
	TooBig  bool              `json:"too_big,omitempty"`
	Teams   []TeamData        `json:"teams,omitempty"`
	ETags   map[string]string `json:"etags,omitempty"`
}

// PeopleState is everything one account's pass has learned, for Graph and the settings.
type PeopleState struct {
	AccountID string
	Login     string
	Settings  PeopleSettings
	Repos     []*RepoData          // non-fork repositories that are on, by name
	RepoInfo  map[string]*RepoInfo // the user's repositories
	Orgs      []*OrgData           // organizations that are on
}

// LoadPeople reads the people pass's state of every GitHub account from the main store's
// database, for Graph (graph.md "Edge kinds"). Forks and organizations that are off are left out.
func LoadPeople(ctx context.Context, db *sql.DB) ([]*PeopleState, error) {
	rows, err := db.QueryContext(ctx, `SELECT s.account_id, s.key, s.value, COALESCE(a.login_id, '') FROM most_source_state s
		JOIN most_account a ON a.id = s.account_id
		WHERE a.network = ? AND s.key LIKE 'gh/people/%' ORDER BY s.account_id, s.key`, Network)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byAcc := map[string]*PeopleState{}
	var order []string
	raw := map[string]map[string]string{}
	for rows.Next() {
		var acc, key, value, login string
		if err = rows.Scan(&acc, &key, &value, &login); err != nil {
			return nil, err
		}
		if byAcc[acc] == nil {
			byAcc[acc] = &PeopleState{AccountID: acc, Login: lower(login), RepoInfo: map[string]*RepoInfo{}}
			raw[acc] = map[string]string{}
			order = append(order, acc)
		}
		raw[acc][key] = value
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	var out []*PeopleState
	for _, acc := range order {
		ps := byAcc[acc]
		kv := raw[acc]
		_ = json.Unmarshal([]byte(kv[peopleSettingsKey]), &ps.Settings)
		var repos ReposState
		_ = json.Unmarshal([]byte(kv[reposKey]), &repos)
		for name, info := range repos.Repos {
			if !info.Fork && ps.Settings.orgOn(strings.Split(name, "/")[0]) {
				ps.RepoInfo[name] = info
			}
		}
		for key, value := range kv {
			switch {
			case strings.HasPrefix(key, repoPrefix):
				var d RepoData
				if json.Unmarshal([]byte(value), &d) != nil || ps.RepoInfo[d.Name] == nil {
					continue
				}
				ps.Repos = append(ps.Repos, &d)
			case strings.HasPrefix(key, orgPrefix):
				var o OrgData
				if json.Unmarshal([]byte(value), &o) != nil || !ps.Settings.orgOn(o.Login) {
					continue
				}
				ps.Orgs = append(ps.Orgs, &o)
			}
		}
		sort.Slice(ps.Repos, func(i, j int) bool { return ps.Repos[i].Name < ps.Repos[j].Name })
		sort.Slice(ps.Orgs, func(i, j int) bool { return ps.Orgs[i].Login < ps.Orgs[j].Login })
		out = append(out, ps)
	}
	return out, nil
}

// MyActivity is the user's activity in a repository: from its contributor and pull request data,
// else the contribution years.
func (ps *PeopleState) MyActivity(d *RepoData) Activity {
	a := Activity{}
	if m := d.People[ps.Login]; m != nil {
		a = *m
	}
	if info := ps.RepoInfo[d.Name]; info != nil {
		a.Commits = max(a.Commits, info.Mine.Commits)
		a.PRs = max(a.PRs, info.Mine.PRs)
		a.Reviews = max(a.Reviews, info.Mine.Reviews)
		if info.Mine.First > 0 {
			a.date(info.Mine.First)
		}
		a.date(info.Mine.Last)
	}
	return a
}

// Relations works out who becomes an identity and with which relation (github.md "Who becomes an
// identity"): co-contributors and reviewers in either direction are collaborators, the user's
// teammates are team, and, only with the include setting, other organization members are
// org_member. The user and bots are never included.
func (ps *PeopleState) Relations() map[string]string {
	out := map[string]string{}
	rank := map[string]int{RelCollaborator: 3, RelTeam: 2, RelOrgMember: 1}
	set := func(login, rel string) {
		login = lower(login)
		if login == "" || login == ps.Login || isBot(login) {
			return
		}
		if rank[rel] > rank[out[login]] {
			out[login] = rel
		}
	}
	for _, d := range ps.Repos {
		mine := ps.MyActivity(d)
		if !d.Big && (mine.Commits > 0 || mine.PRs > 0) {
			for login, act := range d.People {
				if act.Commits > 0 || act.PRs > 0 {
					set(login, RelCollaborator)
				}
			}
		}
		for _, r := range d.Reviews {
			if r.By == ps.Login {
				set(r.Of, RelCollaborator)
			} else if r.Of == ps.Login {
				set(r.By, RelCollaborator)
			}
		}
	}
	for _, o := range ps.Orgs {
		for _, t := range o.Teams {
			if t.TooBig {
				continue
			}
			for _, m := range t.Members {
				set(m, RelTeam)
			}
		}
		if ps.Settings.IncludeMembers && !o.TooBig {
			for _, m := range o.Members {
				set(m, RelOrgMember)
			}
		}
	}
	return out
}

func isBot(login string) bool { return strings.HasSuffix(login, "[bot]") }

// LinkCount is how many pairs of people the state links, before Graph keeps only its nodes: pairs
// of co-contributors in repositories of at most BigRepo, reviews between two others, pairs in a
// team, plus every pair in an organization of at most 1,000 members. The user is never in a pair.
func (ps *PeopleState) LinkCount() int {
	pairs := map[[2]string]bool{}
	add := func(x, y string) {
		if x == y || x == ps.Login || y == ps.Login || x == "" || y == "" {
			return
		}
		if x > y {
			x, y = y, x
		}
		pairs[[2]string{x, y}] = true
	}
	each := func(list []string) {
		for i := range list {
			for j := i + 1; j < len(list); j++ {
				add(list[i], list[j])
			}
		}
	}
	for _, d := range ps.Repos {
		if !d.Big {
			var logins []string
			for l, act := range d.People {
				if act.Commits > 0 || act.PRs > 0 {
					logins = append(logins, l)
				}
			}
			if len(logins) <= BigRepo {
				each(logins)
			}
		}
		for _, r := range d.Reviews {
			add(r.By, r.Of)
		}
	}
	// Organization pairs are counted, not listed: a big one has hundreds of thousands, and they may
	// repeat a repository or team pair.
	orgPairs := 0
	for _, o := range ps.Orgs {
		if !o.TooBig && len(o.Members) <= maxOrgMembers {
			n := len(o.Members)
			if slices.Contains(o.Members, ps.Login) {
				n--
			}
			orgPairs += n * (n - 1) / 2
		}
		for _, t := range o.Teams {
			if !t.TooBig {
				each(t.Members)
			}
		}
	}
	return len(pairs) + orgPairs
}
