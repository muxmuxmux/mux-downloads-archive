package store

import (
	"context"
	"sort"
	"strconv"
	"strings"
)

// GitHub conversations and repositories (github.md "Repositories"). A GitHub conversation's native
// ID names its account and repository, so a conversation's repository needs no column of its own:
// github:<login>/<owner>/<repo>/<issue|pull|discussion>/<number>, lowercased. A repository's events
// (check suites, security alerts, releases) share one conversation per account and repository:
// github:<login>/<owner>/<repo>/repo.

// GitHubNetwork is the network of GitHub accounts.
const GitHubNetwork = "github"

// GitHubThreadRef names one issue, pull request or discussion seen from one account.
type GitHubThreadRef struct {
	AccountID string // github:<login>
	Owner     string
	Repo      string
	Type      string // issue, pull, discussion, or repo for the repository's events
	Number    int    // 0 for repo
}

// GitHubRepoEvents is the Type of a repository's events conversation.
const GitHubRepoEvents = "repo"

// FullName is "owner/name".
func (r GitHubThreadRef) FullName() string { return r.Owner + "/" + r.Repo }

// NativeID is the conversation's native ID.
func (r GitHubThreadRef) NativeID() string {
	if r.Type == GitHubRepoEvents {
		return strings.ToLower(r.AccountID + "/" + r.Owner + "/" + r.Repo + "/" + GitHubRepoEvents)
	}
	return strings.ToLower(r.AccountID + "/" + r.Owner + "/" + r.Repo + "/" + r.Type + "/" + strconv.Itoa(r.Number))
}

// ParseGitHubNativeID reads a GitHub conversation's native ID.
func ParseGitHubNativeID(nativeID string) (GitHubThreadRef, bool) {
	if !strings.HasPrefix(nativeID, GitHubNetwork+":") {
		return GitHubThreadRef{}, false
	}
	parts := strings.Split(nativeID, "/")
	if len(parts) == 4 && parts[1] != "" && parts[2] != "" && parts[3] == GitHubRepoEvents {
		return GitHubThreadRef{AccountID: parts[0], Owner: parts[1], Repo: parts[2], Type: GitHubRepoEvents}, true
	}
	if len(parts) != 5 || parts[1] == "" || parts[2] == "" {
		return GitHubThreadRef{}, false
	}
	n, err := strconv.Atoi(parts[4])
	if err != nil {
		return GitHubThreadRef{}, false
	}
	switch parts[3] {
	case "issue", "pull", "discussion":
	default:
		return GitHubThreadRef{}, false
	}
	return GitHubThreadRef{AccountID: parts[0], Owner: parts[1], Repo: parts[2], Type: parts[3], Number: n}, true
}

// GitHubRepoOf returns "owner/name" of a GitHub conversation, or "".
func GitHubRepoOf(c *Conversation) string {
	if c == nil {
		return ""
	}
	if r, ok := ParseGitHubNativeID(c.NativeID); ok {
		return r.FullName()
	}
	return ""
}

// RepoKey is the profile member key of a repository on an account; name "*" covers the owner.
func RepoKey(accountID, owner, name string) string {
	return "repo:" + accountID + "/" + strings.ToLower(owner) + "/" + strings.ToLower(name)
}

// ParseRepoKey reads a repository member key.
func ParseRepoKey(key string) (accountID, owner, name string, ok bool) {
	rest, found := strings.CutPrefix(key, "repo:")
	if !found {
		return "", "", "", false
	}
	i := strings.LastIndexByte(rest, '/')
	if i <= 0 {
		return "", "", "", false
	}
	name, rest = rest[i+1:], rest[:i]
	j := strings.LastIndexByte(rest, '/')
	if j <= 0 {
		return "", "", "", false
	}
	owner, accountID = rest[j+1:], rest[:j]
	if owner == "" || name == "" || accountID == "" {
		return "", "", "", false
	}
	return accountID, owner, name, true
}

// repoMatchKeys are the keys a conversation's repository member could have: the repository and
// its owner's wildcard.
func repoMatchKeys(c *Conversation) []string {
	r, ok := ParseGitHubNativeID(c.NativeID)
	if !ok || r.AccountID != c.AccountID {
		return nil
	}
	return []string{RepoKey(r.AccountID, r.Owner, r.Repo), RepoKey(r.AccountID, r.Owner, "*")}
}

// RepoInfo is one repository seen on a GitHub account.
type RepoInfo struct {
	AccountID      string `json:"account_id"`
	Repo           string `json:"repo"` // owner/name
	Owner          string `json:"owner"`
	Name           string `json:"name"`
	Key            string `json:"key"`
	Threads        int    `json:"threads"`
	UnreadThreads  int    `json:"unread_threads"`
	LastActivityTS int64  `json:"last_activity_ts"`
}

// GitHubRepos lists the repositories seen so far, most recently active first. A non-empty
// profileID counts only that profile's conversations and leaves out repositories with none.
func (s *Store) GitHubRepos(ctx context.Context, accountID, profileID string) ([]*RepoInfo, error) {
	where := `a.network = '` + GitHubNetwork + `' AND c.last_activity_ts > 0`
	var args []any
	if accountID != "" {
		where += ` AND c.account_id = ?`
		args = append(args, accountID)
	}
	convs, err := s.liteConversations(ctx, where, args...)
	if err != nil {
		return nil, err
	}
	var m *Membership
	if profileID != "" && profileID != EverythingProfile {
		if m, err = s.LoadMembership(ctx); err != nil {
			return nil, err
		}
	}
	byKey := map[string]*RepoInfo{}
	var out []*RepoInfo
	for _, c := range convs {
		r, ok := ParseGitHubNativeID(c.NativeID)
		if !ok {
			continue
		}
		if m != nil && !m.In(c, profileID) {
			continue
		}
		key := RepoKey(c.AccountID, r.Owner, r.Repo)
		info := byKey[key]
		if info == nil {
			info = &RepoInfo{AccountID: c.AccountID, Repo: r.FullName(), Owner: r.Owner, Name: r.Repo, Key: key}
			byKey[key] = info
			out = append(out, info)
		}
		info.Threads++
		if c.UnreadCount > 0 {
			info.UnreadThreads++
		}
		info.LastActivityTS = max(info.LastActivityTS, c.LastActivityTS)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].LastActivityTS != out[j].LastActivityTS {
			return out[i].LastActivityTS > out[j].LastActivityTS
		}
		return out[i].Key < out[j].Key
	})
	if out == nil {
		out = []*RepoInfo{}
	}
	return out, nil
}

// matchesRepoFilter reports whether a conversation matches one of the hub's repository filters
// (repo:<account>/<owner>/<name>, or <name> "*" for the whole owner).
func matchesRepoFilter(c *Conversation, filters []string) bool {
	keys := repoMatchKeys(c)
	for _, f := range filters {
		f = strings.ToLower(f)
		for _, k := range keys {
			if k == f {
				return true
			}
		}
	}
	return false
}

// SetRepoMember adds or removes a repository member of a custom profile (views.md "Profile
// editor"). name "*" covers every repository of the owner.
func (s *Store) SetRepoMember(ctx context.Context, profileID, accountID, owner, name string, member bool) error {
	if profileID == GlobalProfile {
		return errGlobalMembers
	}
	if err := s.profileExists(ctx, profileID); err != nil {
		return err
	}
	if accountID == "" || owner == "" || name == "" || strings.ContainsRune(owner+name, '/') {
		return errBadRepo
	}
	key := RepoKey(accountID, owner, name)
	if !member {
		_, err := s.DB.ExecContext(ctx, `DELETE FROM most_profile_member WHERE profile_id = ? AND member_key = ? AND mode = ?`, profileID, key, MemberInclude)
		return err
	}
	_, err := s.DB.ExecContext(ctx, `INSERT OR IGNORE INTO most_profile_member (profile_id, member_key, mode, added_ts) VALUES (?, ?, ?, ?)`,
		profileID, key, MemberInclude, now())
	return err
}

type storeError string

func (e storeError) Error() string { return string(e) }

const (
	errGlobalMembers = storeError("Global has no members")
	errBadRepo       = storeError("a repository needs an account, an owner and a name")
)
