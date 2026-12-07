package github

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"

	"most/core/store"
)

// Team mentions (github.md "Team mentions"): per organisation, the user can ignore notifications
// whose only reason is that one of their teams was @-mentioned. Such a thread still arrives and
// keeps its unread state, but its new items never notify, like a muted account's. A direct
// @-mention of the user, or a thread the user wrote in, still notifies.

const (
	teamRulesKey = "gh/team_mentions"
	teamsKey     = "gh/teams"
	teamsEvery   = time.Hour
	teamPages    = 5
)

// TeamRule is one organisation's choice. All ignores team-only mentions of every team in the
// organisation; otherwise only those of Teams (team slugs, lowercased).
type TeamRule struct {
	All   bool     `json:"all,omitempty"`
	Teams []string `json:"teams,omitempty"`
}

func (r TeamRule) empty() bool { return !r.All && len(r.Teams) == 0 }

func (r TeamRule) ignores(slug string) bool {
	if r.All {
		return true
	}
	for _, t := range r.Teams {
		if t == slug {
			return true
		}
	}
	return false
}

// Team is one of the user's teams.
type Team struct {
	Org  string `json:"org"`
	Slug string `json:"slug"`
	Name string `json:"name"`
}

type teamsState struct {
	Teams   []Team `json:"teams,omitempty"`
	Checked int64  `json:"checked,omitempty"`
	Error   string `json:"error,omitempty"`
}

// TeamOrg is one organisation in the account's team-mention settings.
type TeamOrg struct {
	Org   string       `json:"org"`
	All   bool         `json:"all"`
	Teams []TeamChoice `json:"teams"`
}

// TeamChoice is one of the user's teams in an organisation and whether its mentions are ignored.
type TeamChoice struct {
	Slug    string `json:"slug"`
	Name    string `json:"name"`
	Ignored bool   `json:"ignored"`
}

// TeamMentions is the account's team-mention settings: one entry per organisation, from the
// user's teams when GitHub lists them, else from the repository owners seen so far.
type TeamMentions struct {
	Orgs []TeamOrg `json:"orgs"`
	// TeamsError says why the teams could not be listed ("" when they were).
	TeamsError string `json:"teams_error,omitempty"`
}

func (a *Account) teamRules(ctx context.Context) (map[string]TeamRule, error) {
	rules := map[string]TeamRule{}
	_, err := a.opts.Store.SourceStateJSON(ctx, a.opts.AccountID, teamRulesKey, &rules)
	return rules, err
}

// SetTeamMention changes one organisation's rule: team "" is the organisation's switch, any other
// value one team's checkbox. It takes effect at the next item.
func (a *Account) SetTeamMention(ctx context.Context, org, team string, ignored bool) error {
	org, team = lower(org), lower(team)
	if org == "" {
		return errors.New("no organisation")
	}
	rules, err := a.teamRules(ctx)
	if err != nil {
		return err
	}
	r := rules[org]
	if team == "" {
		r.All = ignored
	} else {
		var keep []string
		for _, t := range r.Teams {
			if t != team {
				keep = append(keep, t)
			}
		}
		if ignored {
			keep = append(keep, team)
			sort.Strings(keep)
		}
		r.Teams = keep
	}
	if r.empty() {
		delete(rules, org)
	} else {
		rules[org] = r
	}
	a.log.Info().Str("org", org).Str("team", team).Bool("ignored", ignored).Msg("GitHub team mentions changed")
	return a.opts.Store.SetSourceStateJSON(ctx, a.opts.AccountID, teamRulesKey, rules)
}

type apiTeam struct {
	Slug         string `json:"slug"`
	Name         string `json:"name"`
	Organization struct {
		Login string `json:"login"`
	} `json:"organization"`
}

// teams lists the user's teams (GET /user/teams), at most once an hour unless refresh. A token
// that may not list them keeps the error, and the settings fall back to repository owners.
func (a *Account) teams(ctx context.Context, refresh bool) (teamsState, error) {
	st := a.opts.Store
	var in teamsState
	if _, err := st.SourceStateJSON(ctx, a.opts.AccountID, teamsKey, &in); err != nil {
		return in, err
	}
	now := a.opts.Now()
	if !refresh && in.Checked != 0 && now.Sub(time.UnixMilli(in.Checked)) < teamsEvery {
		return in, nil
	}
	if a.client.Low() || !a.client.BlockedUntil().IsZero() {
		return in, nil
	}
	var teams []Team
	next := "/user/teams?per_page=100"
	var err error
	for page := 0; next != "" && page < teamPages; page++ {
		var list []apiTeam
		var resp *Response
		if resp, err = a.client.GetJSON(ctx, next, "", &list); err != nil {
			break
		}
		for _, t := range list {
			if t.Slug != "" && t.Organization.Login != "" {
				teams = append(teams, Team{Org: lower(t.Organization.Login), Slug: lower(t.Slug), Name: t.Name})
			}
		}
		next = nextLink(resp.Header)
	}
	in.Checked = now.UnixMilli()
	if err != nil {
		var apiErr *APIError
		if !errors.As(err, &apiErr) {
			return in, err // network or rate limit: keep what was read before
		}
		in.Error = "GitHub did not list your teams (" + apiErr.Error() + "). A token with the repo or read:org scope can."
		a.log.Info().Int("status", apiErr.Status).Msg("GitHub teams not listed; team mentions are per organisation only")
	} else {
		in.Teams, in.Error = teams, ""
	}
	return in, st.SetSourceStateJSON(ctx, a.opts.AccountID, teamsKey, &in)
}

// TeamMentions answers the account's team-mention settings, listing the user's teams again when
// refresh is set or an hour has passed.
func (a *Account) TeamMentions(ctx context.Context, refresh bool) (*TeamMentions, error) {
	in, err := a.teams(ctx, refresh)
	if err != nil {
		return nil, err
	}
	rules, err := a.teamRules(ctx)
	if err != nil {
		return nil, err
	}
	byOrg := map[string]*TeamOrg{}
	var order []string
	add := func(org string) *TeamOrg {
		if o := byOrg[org]; o != nil {
			return o
		}
		o := &TeamOrg{Org: org, All: rules[org].All, Teams: []TeamChoice{}}
		byOrg[org] = o
		order = append(order, org)
		return o
	}
	for _, t := range in.Teams {
		o := add(t.Org)
		o.Teams = append(o.Teams, TeamChoice{Slug: t.Slug, Name: t.Name, Ignored: rules[t.Org].ignores(t.Slug)})
	}
	if len(in.Teams) == 0 {
		// Without the teams, any organisation whose repositories were seen (never the user's own).
		repos, err := a.opts.Store.GitHubRepos(ctx, a.opts.AccountID, "")
		if err != nil {
			return nil, err
		}
		for _, r := range repos {
			if owner := lower(r.Owner); owner != a.opts.Login {
				add(owner)
			}
		}
	}
	for org, r := range rules {
		o := add(org) // a rule set earlier stays visible, so it can be turned off
		for _, slug := range r.Teams {
			found := false
			for _, c := range o.Teams {
				found = found || c.Slug == slug
			}
			if !found {
				o.Teams = append(o.Teams, TeamChoice{Slug: slug, Name: slug, Ignored: true})
			}
		}
	}
	sort.Strings(order)
	out := &TeamMentions{Orgs: []TeamOrg{}, TeamsError: in.Error}
	for _, org := range order {
		o := byOrg[org]
		sort.Slice(o.Teams, func(i, j int) bool { return o.Teams[i].Slug < o.Teams[j].Slug })
		out.Orgs = append(out.Orgs, *o)
	}
	return out, nil
}

// teamMentionRe finds @org/team mentions; mentionRe finds @login mentions.
var teamMentionRe = regexp.MustCompile(`(?i)(?:^|[^\w@/.-])@([a-z0-9][a-z0-9-]*)/([a-z0-9][a-z0-9_.-]*)`)

func mentionsLogin(body, login string) bool {
	if login == "" {
		return false
	}
	re := regexp.MustCompile(`(?i)(?:^|[^\w@/.-])@` + regexp.QuoteMeta(login) + `(?:$|[^\w/-])`)
	return re.MatchString(body)
}

// mentionedTeams lists the team slugs of org @-mentioned in body.
func mentionedTeams(body, org string) []string {
	var out []string
	for _, m := range teamMentionRe.FindAllStringSubmatch(body, -1) {
		if lower(m[1]) == org {
			out = append(out, strings.TrimRight(lower(m[2]), ".-"))
		}
	}
	return out
}

// readTeamEvidence records direct involvement and named teams from the saved thread.
func readTeamEvidence(ctx context.Context, st *store.Store, convID int64, login, org string, ts *ThreadState) error {
	items, err := st.ConversationItems(ctx, convID)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	ts.MentionedTeams = nil
	for _, it := range items {
		if it.FromMe {
			ts.DirectInvolvement = true
		}
		if p, err := DecodePayload(it.Payload); err == nil {
			if lower(p.Author) == login || mentionsLogin(p.Body, login) {
				ts.DirectInvolvement = true
			}
			for _, slug := range mentionedTeams(p.Body, org) {
				if !seen[slug] {
					seen[slug] = true
					ts.MentionedTeams = append(ts.MentionedTeams, slug)
				}
			}
		}
	}
	ts.TeamEvidenceRead = true
	return nil
}

func teamReason(reason string) bool {
	return reason == "team_mention" || reason == "review_requested"
}

func directThreadReason(reason string) bool {
	switch reason {
	case "mention", "assign", "author", "comment":
		return true
	}
	return false
}

func quietTeamThread(ts *ThreadState, org string, rule TeamRule, membership teamsState) bool {
	if rule.empty() || ts.DirectInvolvement {
		return false
	}
	if ts.Reason == "team_mention" && rule.All {
		return true
	}
	mine := map[string]bool{}
	for _, team := range membership.Teams {
		if team.Org == org {
			mine[team.Slug] = true
		}
	}
	var named []string
	switch ts.Reason {
	case "team_mention":
		named = ts.MentionedTeams
	case "review_requested":
		if !ts.ReviewUsersKnown || ts.Synced == "" || ts.Synced != ts.UpdatedAt || membership.Error != "" || len(mine) == 0 {
			return false
		}
		named = ts.RequestedTeams
	default:
		return false
	}
	found := false
	for _, slug := range named {
		if len(mine) > 0 && !mine[slug] {
			continue
		}
		if !rule.ignores(slug) {
			return false
		}
		found = true
	}
	return found
}

type teamPolicy struct {
	rules   map[string]TeamRule
	members teamsState
}

func loadTeamPolicy(ctx context.Context, st *store.Store, accountID string) (teamPolicy, error) {
	var policy teamPolicy
	if _, err := st.SourceStateJSON(ctx, accountID, teamRulesKey, &policy.rules); err != nil {
		return policy, err
	}
	if len(policy.rules) > 0 {
		if _, err := st.SourceStateJSON(ctx, accountID, teamsKey, &policy.members); err != nil {
			return policy, err
		}
	}
	return policy, nil
}

// TeamMutedConversations is an effective Inbox mute, kept separate from explicit chat settings.
// It reads saved GitHub facts and rules without refreshing the provider.
func TeamMutedConversations(ctx context.Context, st *store.Store, account *store.Account) (map[int64]bool, error) {
	out := map[int64]bool{}
	if account.Network != Network || lower(account.LoginID) == "" {
		return out, nil
	}
	policy, err := loadTeamPolicy(ctx, st, account.ID)
	if err != nil || len(policy.rules) == 0 {
		return out, err
	}
	rows, err := st.DB.QueryContext(ctx, `
        SELECT c.id, c.native_id, ss.value,
            EXISTS (SELECT 1 FROM most_item i WHERE i.conversation_id = c.id AND i.from_me = 1)
        FROM most_source_state ss
        JOIN most_conversation c ON c.account_id = ss.account_id
            AND c.native_id = lower(ss.account_id) || '/' || substr(ss.key, 11)
        WHERE ss.account_id = ? AND ss.key GLOB 'gh/thread/*'
            AND CASE WHEN json_valid(ss.value) THEN json_extract(ss.value, '$.reason') IN ('team_mention','review_requested') ELSE 0 END`, account.ID)
	if err != nil {
		return out, err
	}
	type candidate struct {
		id  int64
		org string
		ts  ThreadState
	}
	var candidates []candidate
	for rows.Next() {
		var row candidate
		var nativeID, raw string
		var replied bool
		if err = rows.Scan(&row.id, &nativeID, &raw, &replied); err != nil {
			rows.Close()
			return out, err
		}
		ref, ok := store.ParseGitHubNativeID(nativeID)
		if !ok || replied || ref.AccountID != account.ID || policy.rules[ref.Owner].empty() {
			continue
		}
		row.org = ref.Owner
		if json.Unmarshal([]byte(raw), &row.ts) == nil {
			candidates = append(candidates, row)
		}
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return out, err
	}
	for _, row := range candidates {
		// Threads fetched by an older build still have their local authors and mention text.
		if !row.ts.TeamEvidenceRead && !row.ts.DirectInvolvement {
			if err := readTeamEvidence(ctx, st, row.id, lower(account.LoginID), row.org, &row.ts); err != nil {
				return nil, err
			}
		}
		if quietTeamThread(&row.ts, row.org, policy.rules[row.org], policy.members) {
			out[row.id] = true
		}
	}
	return out, nil
}
