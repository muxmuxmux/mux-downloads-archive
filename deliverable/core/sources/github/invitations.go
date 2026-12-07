package github

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Invitations (requests.md): the account's pending repository and organization invitations, read
// with conditional requests, and accepted or declined only on the user's tap.

// Invitation kinds, the same strings as the store's request kinds.
const (
	InviteRepo = "repo_invite"
	InviteOrg  = "org_invite"
)

// Invitation is one pending invitation.
type Invitation struct {
	Kind string `json:"kind"`
	// Key is the repository invitation's ID, or the organization's login.
	Key        string `json:"key"`
	Target     string `json:"target"` // "owner/name" or the organization
	Inviter    string `json:"inviter,omitempty"`
	Avatar     string `json:"avatar,omitempty"`
	Permission string `json:"permission,omitempty"`
	URL        string `json:"url,omitempty"`
	TS         int64  `json:"ts,omitempty"`
}

const invitesKey = "gh/invites"

type invitesState struct {
	RepoETag string       `json:"repo_etag,omitempty"`
	OrgETag  string       `json:"org_etag,omitempty"`
	Repos    []Invitation `json:"repos,omitempty"`
	Orgs     []Invitation `json:"orgs,omitempty"`
}

type apiRepoInvitation struct {
	ID         int64  `json:"id"`
	Permission string `json:"permissions"`
	CreatedAt  string `json:"created_at"`
	HTMLURL    string `json:"html_url"`
	Repository struct {
		FullName string `json:"full_name"`
		HTMLURL  string `json:"html_url"`
	} `json:"repository"`
	Inviter *struct {
		Login     string `json:"login"`
		AvatarURL string `json:"avatar_url"`
	} `json:"inviter"`
}

type apiOrgMembership struct {
	State        string `json:"state"`
	Role         string `json:"role"`
	Organization struct {
		Login     string `json:"login"`
		AvatarURL string `json:"avatar_url"`
	} `json:"organization"`
}

func parseTS(s string) int64 {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UnixMilli()
	}
	return 0
}

// Invitations reads the pending invitations: two conditional GETs, which change nothing when GitHub
// answers not modified. While the rate limit is low or blocked it answers what it last read.
func (a *Account) Invitations(ctx context.Context) ([]Invitation, error) {
	st := a.opts.Store
	var in invitesState
	if _, err := st.SourceStateJSON(ctx, a.opts.AccountID, invitesKey, &in); err != nil {
		return nil, err
	}
	if a.client.Low() || !a.client.BlockedUntil().IsZero() {
		return append(append([]Invitation{}, in.Repos...), in.Orgs...), nil
	}
	var repos []apiRepoInvitation
	resp, err := a.client.GetJSON(ctx, "/user/repository_invitations?per_page=100", in.RepoETag, &repos)
	if err != nil {
		return nil, err
	}
	if !resp.NotModified {
		in.Repos = in.Repos[:0]
		for _, r := range repos {
			inv := Invitation{Kind: InviteRepo, Key: strconv.FormatInt(r.ID, 10), Target: r.Repository.FullName,
				Permission: r.Permission, URL: r.HTMLURL, TS: parseTS(r.CreatedAt)}
			if inv.URL == "" && r.Repository.HTMLURL != "" {
				inv.URL = r.Repository.HTMLURL + "/invitations"
			}
			if r.Inviter != nil {
				inv.Inviter, inv.Avatar = r.Inviter.Login, r.Inviter.AvatarURL
			}
			in.Repos = append(in.Repos, inv)
		}
		in.RepoETag = resp.ETag
	}
	var orgs []apiOrgMembership
	resp, err = a.client.GetJSON(ctx, "/user/memberships/orgs?state=pending&per_page=100", in.OrgETag, &orgs)
	if err != nil {
		return nil, err
	}
	if !resp.NotModified {
		in.Orgs = in.Orgs[:0]
		for _, m := range orgs {
			if m.State != "pending" || m.Organization.Login == "" {
				continue
			}
			in.Orgs = append(in.Orgs, Invitation{Kind: InviteOrg, Key: m.Organization.Login, Target: m.Organization.Login,
				Avatar: m.Organization.AvatarURL, Permission: m.Role, URL: "https://github.com/orgs/" + url.PathEscape(m.Organization.Login) + "/invitation"})
		}
		in.OrgETag = resp.ETag
	}
	if err = st.SetSourceStateJSON(ctx, a.opts.AccountID, invitesKey, &in); err != nil {
		return nil, err
	}
	return append(append([]Invitation{}, in.Repos...), in.Orgs...), nil
}

// AnswerInvitation accepts or declines one invitation, on the user's tap. GitHub has no call for a
// user to decline an organization invitation.
func (a *Account) AnswerInvitation(ctx context.Context, kind, key string, accept bool) error {
	var req Request
	switch {
	case kind == InviteRepo:
		if _, err := strconv.ParseInt(key, 10, 64); err != nil {
			return errors.New("not a repository invitation")
		}
		req = Request{Method: http.MethodPatch, Path: "/user/repository_invitations/" + key}
		if !accept {
			req.Method = http.MethodDelete
		}
	case kind == InviteOrg && accept:
		if key == "" || strings.ContainsAny(key, "/?#") {
			return errors.New("not an organization invitation")
		}
		req = Request{Method: http.MethodPatch, Path: "/user/memberships/orgs/" + key, Body: map[string]string{"state": "active"}}
	case kind == InviteOrg:
		return errors.New("GitHub has no way to decline an organization invitation here; open it on GitHub")
	default:
		return errors.New("not a GitHub invitation")
	}
	if _, err := a.client.Do(ctx, req); err != nil {
		return err
	}
	// The next read drops it; clearing the ETags makes sure that read is not answered from cache.
	var in invitesState
	if _, err := a.opts.Store.SourceStateJSON(ctx, a.opts.AccountID, invitesKey, &in); err == nil {
		in.RepoETag, in.OrgETag = "", ""
		_ = a.opts.Store.SetSourceStateJSON(ctx, a.opts.AccountID, invitesKey, &in)
	}
	return nil
}
