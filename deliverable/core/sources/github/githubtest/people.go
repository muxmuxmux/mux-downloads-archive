package githubtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The people pass's side of the fake (github.md "People from GitHub"): repositories with
// contributors, pull requests, reviews and commits, the user's contribution years, organizations
// with members and teams, and profiles with avatars. Fictional data only.

// Contrib is one contributor of a repository.
type Contrib struct {
	Login   string
	Commits int
}

// PRReview is one review of a pull request.
type PRReview struct {
	By    string
	State string
	At    time.Time
}

// PR is one pull request.
type PR struct {
	Number  int
	Author  string
	Created time.Time
	Updated time.Time
	Reviews []PRReview
}

// CommitEmail is one commit by a login: the Git author email, and whether GitHub linked it.
type CommitEmail struct {
	Email  string
	Linked bool
}

// Repo is one repository.
type Repo struct {
	Name         string // owner/name
	Fork         bool
	Own          bool
	Contributors []Contrib
	PRs          []*PR
	Commits      map[string][]CommitEmail // by author login
	// Computing answers /contributors with 202 that many times first, as GitHub does while it
	// computes a repository's statistics; Empty answers 204, as for a repository with no commits.
	Computing int
	Empty     bool
}

// Contribution is the user's activity in one repository in one year.
type Contribution struct {
	Repo                  string
	Commits, PRs, Reviews int
}

// Org is one organization.
type Org struct {
	Login   string
	Members []string
	Teams   map[string][]string // slug → members
}

// Person is one public profile.
type Person struct {
	Name, Email, Company, Location, Bio, Twitter, Website string
	Social                                                []map[string]string
	Pronouns                                              string
	// Status is the user's status; nil answers null, as GitHub does without one.
	Status *Status
	// Avatar is the PNG served at the avatar URL; nil serves none.
	Avatar []byte
}

// Status is a GitHub user status. ExpiresAt zero means none.
type Status struct {
	Emoji, EmojiHTML, Message string
	Busy                      bool
	ExpiresAt, UpdatedAt      time.Time
}

// PeopleData is the fake's people pass data; set it before the pass runs.
type PeopleData struct {
	Repos         map[string]*Repo
	Contributions map[int][]Contribution
	Orgs          map[string]*Org
	Profiles      map[string]*Person
	// Limit is X-RateLimit-Limit (5000 when 0).
	Limit int
}

func (s *Server) people() *PeopleData {
	if s.People == nil {
		s.People = &PeopleData{}
	}
	return s.People
}

// AvatarURL is where the fake serves a login's avatar.
func (s *Server) AvatarURL(login string) string { return s.URL + "/avatars/u/" + login + "?v=4" }

var linkPage = regexp.MustCompile(`[?&]page=(\d+)`)

func pageOf(r *http.Request) int {
	if n, err := strconv.Atoi(r.URL.Query().Get("page")); err == nil && n > 0 {
		return n
	}
	return 1
}

// pageList answers one page of 100 with an ETag and a Link to the next.
func pageList[T any](s *Server, w http.ResponseWriter, r *http.Request, all []T) {
	page := pageOf(r)
	from := min((page-1)*100, len(all))
	to := min(from+100, len(all))
	if to < len(all) {
		q := r.URL.Query()
		q.Set("page", strconv.Itoa(page+1))
		w.Header().Set("Link", fmt.Sprintf(`<%s%s?%s>; rel="next"`, s.URL, r.URL.Path, q.Encode()))
	}
	out := append([]T{}, all[from:to]...)
	raw, _ := json.Marshal(out)
	tag := fmt.Sprintf(`"%x-%d"`, sum(raw), len(raw))
	if r.Header.Get("If-None-Match") == tag {
		s.NotModified++
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("ETag", tag)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(raw)
}

// servePeople answers the people pass's REST calls; false when the path is not one of them.
func (s *Server) servePeople(w http.ResponseWriter, r *http.Request, p string) bool {
	pd := s.people()
	parts := strings.Split(strings.Trim(p, "/"), "/")
	switch {
	case p == "/user/repos":
		var out []map[string]any
		for _, rp := range sortedRepos(pd) {
			if rp.Own {
				out = append(out, map[string]any{"full_name": rp.Name, "fork": rp.Fork})
			}
		}
		pageList(s, w, r, out)
	case p == "/user/orgs":
		if !strings.Contains(s.Scopes, "read:org") && !strings.Contains(s.Scopes, "admin:org") {
			writeJSON(w, http.StatusForbidden, map[string]string{"message": "You need at least read:org scope to list your organizations."})
			return true
		}
		var out []map[string]any
		for _, o := range sortedOrgs(pd) {
			out = append(out, map[string]any{"login": o.Login})
		}
		pageList(s, w, r, out)
	case len(parts) == 3 && parts[0] == "orgs" && parts[2] == "members":
		o := pd.Orgs[parts[1]]
		if o == nil {
			writeJSON(w, 404, map[string]string{"message": "Not Found"})
			return true
		}
		var out []map[string]any
		for _, m := range o.Members {
			out = append(out, user(m))
		}
		pageList(s, w, r, out)
	case len(parts) == 5 && parts[0] == "orgs" && parts[2] == "teams" && parts[4] == "members":
		o := pd.Orgs[parts[1]]
		if o == nil || o.Teams[parts[3]] == nil {
			writeJSON(w, 404, map[string]string{"message": "Not Found"})
			return true
		}
		var out []map[string]any
		for _, m := range o.Teams[parts[3]] {
			out = append(out, user(m))
		}
		pageList(s, w, r, out)
	case len(parts) == 4 && parts[0] == "repos" && (parts[3] == "contributors" || parts[3] == "commits"):
		rp := pd.Repos[parts[1]+"/"+parts[2]]
		if rp == nil {
			return false
		}
		if parts[3] == "contributors" {
			if rp.Computing > 0 {
				rp.Computing--
				w.WriteHeader(http.StatusAccepted)
				_, _ = w.Write([]byte("{}"))
				return true
			}
			if rp.Empty {
				w.WriteHeader(http.StatusNoContent)
				return true
			}
			var out []map[string]any
			for _, c := range rp.Contributors {
				u := user(c.Login)
				u["contributions"] = c.Commits
				out = append(out, u)
			}
			pageList(s, w, r, out)
			return true
		}
		login := r.URL.Query().Get("author")
		var out []map[string]any
		for _, c := range rp.Commits[login] {
			var author any
			if c.Linked {
				author = user(login)
			}
			out = append(out, map[string]any{"author": author, "commit": map[string]any{"author": map[string]any{"email": c.Email, "name": login}}})
		}
		pageList(s, w, r, out)
	default:
		return false
	}
	return true
}

// serveAvatar answers an avatar without the token, as avatars.githubusercontent.com does.
func (s *Server) serveAvatar(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Requests = append(s.Requests, "AVATAR "+r.URL.Path)
	login := strings.TrimPrefix(r.URL.Path, "/avatars/u/")
	if p := s.people().Profiles[login]; p != nil && p.Avatar != nil {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(p.Avatar)
		return
	}
	http.NotFound(w, r)
}

func sortedRepos(pd *PeopleData) []*Repo {
	var out []*Repo
	for name, r := range pd.Repos {
		r.Name = name
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func sortedOrgs(pd *PeopleData) []*Org {
	var out []*Org
	for login, o := range pd.Orgs {
		o.Login = login
		out = append(out, o)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Login < out[j].Login })
	return out
}

var aliasRe = regexp.MustCompile(`u(\d+): user\(login: "([^"]+)"\)`)

func gqlPRs(prs []*PR) []any {
	out := []any{}
	for _, pr := range prs {
		reviews := []any{}
		for _, rv := range pr.Reviews {
			reviews = append(reviews, map[string]any{"author": map[string]any{"login": rv.By}, "state": rv.State, "submittedAt": ts(rv.At)})
		}
		out = append(out, map[string]any{"number": pr.Number, "createdAt": ts(pr.Created), "updatedAt": ts(pr.Updated),
			"author": map[string]any{"login": pr.Author}, "reviews": map[string]any{"nodes": reviews}})
	}
	return out
}

// pagePRs answers 50 pull requests from the cursor "i:<offset>".
func pagePRs(prs []*PR, after any) map[string]any {
	from := 0
	if s, ok := after.(string); ok {
		from, _ = strconv.Atoi(strings.TrimPrefix(s, "i:"))
	}
	from = min(from, len(prs))
	to := min(from+50, len(prs))
	return map[string]any{"pageInfo": map[string]any{"hasNextPage": to < len(prs), "endCursor": "i:" + strconv.Itoa(to)}, "nodes": gqlPRs(prs[from:to])}
}

// servePeopleGraphQL answers the people pass's GraphQL queries (marked "#people").
func (s *Server) servePeopleGraphQL(w http.ResponseWriter, body []byte) {
	pd := s.people()
	var in struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	_ = json.Unmarshal(body, &in)
	q := in.Query
	switch {
	case strings.Contains(q, "contributionYears"):
		var years []int
		for y := range pd.Contributions {
			years = append(years, y)
		}
		sort.Sort(sort.Reverse(sort.IntSlice(years)))
		writeJSON(w, 200, map[string]any{"data": map[string]any{"viewer": map[string]any{"login": s.Login,
			"contributionsCollection": map[string]any{"contributionYears": years}}}})
	case strings.Contains(q, "commitContributionsByRepository"):
		from, _ := in.Variables["from"].(string)
		t, _ := time.Parse(time.RFC3339, from)
		var commits, prs, reviews []any
		for _, c := range pd.Contributions[t.Year()] {
			fork := pd.Repos[c.Repo] != nil && pd.Repos[c.Repo].Fork
			repo := map[string]any{"nameWithOwner": c.Repo, "isFork": fork}
			if c.Commits > 0 {
				commits = append(commits, map[string]any{"repository": repo, "contributions": map[string]any{"totalCount": c.Commits}})
			}
			if c.PRs > 0 {
				prs = append(prs, map[string]any{"repository": repo, "contributions": map[string]any{"totalCount": c.PRs}})
			}
			if c.Reviews > 0 {
				reviews = append(reviews, map[string]any{"repository": repo, "contributions": map[string]any{"totalCount": c.Reviews}})
			}
		}
		writeJSON(w, 200, map[string]any{"data": map[string]any{"viewer": map[string]any{"contributionsCollection": map[string]any{
			"commitContributionsByRepository": commits, "pullRequestContributionsByRepository": prs, "pullRequestReviewContributionsByRepository": reviews}}}})
	case strings.Contains(q, "pullRequests(first"):
		name := fmt.Sprint(in.Variables["owner"]) + "/" + fmt.Sprint(in.Variables["name"])
		rp := pd.Repos[name]
		if rp == nil {
			writeJSON(w, 200, map[string]any{"data": map[string]any{"repository": nil}})
			return
		}
		prs := append([]*PR{}, rp.PRs...)
		sort.SliceStable(prs, func(i, j int) bool { return prs[i].Updated.After(prs[j].Updated) })
		writeJSON(w, 200, map[string]any{"data": map[string]any{"repository": map[string]any{"isFork": rp.Fork, "pullRequests": pagePRs(prs, in.Variables["after"])}}})
	case strings.Contains(q, "search(query"):
		query, _ := in.Variables["q"].(string)
		var repo, who string
		for _, f := range strings.Fields(query) {
			if v, ok := strings.CutPrefix(f, "repo:"); ok {
				repo = v
			}
			if v, ok := strings.CutPrefix(f, "involves:"); ok {
				who = v
			}
		}
		var prs []*PR
		if rp := pd.Repos[repo]; rp != nil {
			for _, pr := range rp.PRs {
				involved := strings.EqualFold(pr.Author, who)
				for _, rv := range pr.Reviews {
					involved = involved || strings.EqualFold(rv.By, who)
				}
				if involved {
					prs = append(prs, pr)
				}
			}
		}
		writeJSON(w, 200, map[string]any{"data": map[string]any{"search": pagePRs(prs, in.Variables["after"])}})
	case strings.Contains(q, "user(login:"):
		out := map[string]any{}
		for _, m := range aliasRe.FindAllStringSubmatch(q, -1) {
			p := pd.Profiles[m[2]]
			if p == nil {
				out["u"+m[1]] = nil
				continue
			}
			social := []any{}
			for _, sa := range p.Social {
				social = append(social, map[string]any{"provider": sa["provider"], "url": sa["url"]})
			}
			avatar := ""
			if p.Avatar != nil {
				avatar = s.AvatarURL(m[2])
			}
			out["u"+m[1]] = map[string]any{"login": m[2], "name": p.Name, "email": p.Email, "avatarUrl": avatar, "company": p.Company,
				"location": p.Location, "websiteUrl": p.Website, "bio": p.Bio, "twitterUsername": p.Twitter, "createdAt": "2015-03-01T00:00:00Z",
				"socialAccounts": map[string]any{"nodes": social}, "pronouns": p.Pronouns, "status": nil}
			if st := p.Status; st != nil {
				status := map[string]any{"emoji": st.Emoji, "emojiHTML": st.EmojiHTML, "message": st.Message,
					"indicatesLimitedAvailability": st.Busy, "expiresAt": nil, "updatedAt": ts(st.UpdatedAt)}
				if !st.ExpiresAt.IsZero() {
					status["expiresAt"] = ts(st.ExpiresAt)
				}
				out["u"+m[1]].(map[string]any)["status"] = status
			}
		}
		writeJSON(w, 200, map[string]any{"data": out})
	default:
		writeJSON(w, 200, map[string]any{"errors": []any{map[string]any{"message": "unsupported people query"}}})
	}
}
