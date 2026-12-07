package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// The OAuth device flow with the user's own OAuth App (github.md "Accounts and login"). most never
// creates the app; the user pastes its client ID.

// DefaultLogin is where the device flow runs.
const DefaultLogin = "https://github.com"

// Scopes asked for by the device flow: the inbox (notifications, repo) and the people pass
// (read:org for organizations, members and teams; read:user for private contributions).
const Scopes = "notifications repo read:org read:user"

// DeviceCode is GitHub's answer to a device code request.
type DeviceCode struct {
	DeviceCode      string `json:"device_code"`
	UserCode        string `json:"user_code"`
	VerificationURI string `json:"verification_uri"`
	ExpiresIn       int    `json:"expires_in"`
	Interval        int    `json:"interval"`
}

func postForm(ctx context.Context, endpoint string, form url.Values, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", userAgent)
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("GitHub answered %d", resp.StatusCode)
	}
	return json.Unmarshal(data, v)
}

// RequestDeviceCode starts the device flow.
func RequestDeviceCode(ctx context.Context, loginBase, clientID string) (*DeviceCode, error) {
	if loginBase == "" {
		loginBase = DefaultLogin
	}
	var out struct {
		DeviceCode
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	if err := postForm(ctx, loginBase+"/login/device/code", url.Values{"client_id": {clientID}, "scope": {Scopes}}, &out); err != nil {
		return nil, err
	}
	if out.Error != "" {
		if out.Error == "device_flow_disabled" {
			return nil, errors.New("Device Flow is off for this OAuth App: tick Enable Device Flow in its settings")
		}
		return nil, fmt.Errorf("GitHub refused the client ID: %s", firstNonEmpty(out.ErrorDescription, out.Error))
	}
	if out.Interval <= 0 {
		out.Interval = 5
	}
	return &out.DeviceCode, nil
}

// PollDeviceToken waits for the user to approve the code and returns the token.
func PollDeviceToken(ctx context.Context, loginBase, clientID string, dc *DeviceCode) (string, error) {
	if loginBase == "" {
		loginBase = DefaultLogin
	}
	interval := time.Duration(dc.Interval) * time.Second
	deadline := time.Now().Add(time.Duration(max(dc.ExpiresIn, 60)) * time.Second)
	for {
		t := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			t.Stop()
			return "", ctx.Err()
		case <-t.C:
		}
		if time.Now().After(deadline) {
			return "", errors.New("the code expired; start again")
		}
		var out struct {
			AccessToken string `json:"access_token"`
			Error       string `json:"error"`
			Interval    int    `json:"interval"`
		}
		err := postForm(ctx, loginBase+"/login/oauth/access_token", url.Values{"client_id": {clientID}, "device_code": {dc.DeviceCode},
			"grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}}, &out)
		if err != nil {
			return "", err
		}
		switch out.Error {
		case "":
			if out.AccessToken == "" {
				return "", errors.New("GitHub returned no token")
			}
			return out.AccessToken, nil
		case "authorization_pending":
		case "slow_down":
			interval += 5 * time.Second
			if out.Interval > 0 {
				interval = time.Duration(out.Interval) * time.Second
			}
		case "expired_token":
			return "", errors.New("the code expired; start again")
		case "access_denied":
			return "", errors.New("the sign-in was declined on GitHub")
		default:
			return "", fmt.Errorf("GitHub sign-in failed: %s", out.Error)
		}
	}
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
