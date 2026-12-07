package github

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
)

// Follow (people.md "Connect and add"): following a GitHub user on the user's tap, only where the
// account's token already grants user:follow. mux never asks for that scope by itself.

var loginPattern = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)

// CanFollow reports whether the token GitHub last described grants following users.
func (a *Account) CanFollow() bool {
	scopes, seen := a.client.Scopes()
	return seen && hasFollowScope(scopes)
}

func hasFollowScope(scopes string) bool {
	for _, s := range strings.Split(scopes, ",") {
		switch strings.TrimSpace(s) {
		case "user", "user:follow":
			return true
		}
	}
	return false
}

// Following reports whether the account follows login (GET /user/following/{login}: 204 or 404).
func (a *Account) Following(ctx context.Context, login string) (bool, error) {
	if !loginPattern.MatchString(login) {
		return false, errors.New("not a GitHub login")
	}
	_, err := a.client.Do(ctx, Request{Path: "/user/following/" + login})
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
		return false, nil
	}
	return err == nil, err
}

// Follow follows login (PUT /user/following/{login}).
func (a *Account) Follow(ctx context.Context, login string) error {
	if !a.CanFollow() {
		return errors.New("this GitHub account didn't grant following; open their profile on GitHub")
	}
	if !loginPattern.MatchString(login) {
		return errors.New("not a GitHub login")
	}
	_, err := a.client.Do(ctx, Request{Method: http.MethodPut, Path: "/user/following/" + login})
	return err
}
