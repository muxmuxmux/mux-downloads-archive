//go:build !no_linkedin

package networks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	linkedin "go.mau.fi/mautrix-linkedin/pkg/connector"
	"go.mau.fi/mautrix-linkedin/pkg/linkedingo"
	"maunium.net/go/mautrix/bridgev2"
)

// LinkedIn message requests (requests.md): the connector accepts a pending conversation only by
// sending a reply, so most accepts it on the user's tap with a partial update of the conversation's
// state, on the same endpoint and with the same session, CSRF token and browser and X-LI headers
// the connector sends for a rename. Upstream code is not changed.

// linkedInConversationsURL is the connector's conversations endpoint; tests point it at a fake.
var linkedInConversationsURL = "https://www.linkedin.com/voyager/api/voyagerMessagingDashMessengerConversations"

// linkedInStatePatch is the partial update the accept sends.
type linkedInStatePatch struct {
	Patch struct {
		Set struct {
			State linkedingo.ConversationState `json:"state"`
		} `json:"$set"`
	} `json:"patch"`
}

// LinkedInAcceptMessageRequest marks one pending conversation accepted on LinkedIn.
func LinkedInAcceptMessageRequest(ctx context.Context, login *bridgev2.UserLogin, portal *bridgev2.Portal) error {
	if login == nil || portal == nil {
		return errors.New("LinkedIn is not connected")
	}
	meta, ok := login.Metadata.(*linkedin.UserLoginMetadata)
	if !ok || meta == nil || meta.Cookies == nil {
		return errors.New("LinkedIn is not logged in")
	}
	urn := string(portal.ID)
	if !strings.HasPrefix(urn, "urn:li:msg_conversation:") {
		return errors.New("not a LinkedIn conversation")
	}
	var body linkedInStatePatch
	body.Patch.Set.State = linkedingo.ConversationStateAccepted
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, linkedInConversationsURL+"/"+url.QueryEscape(urn), bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header = linkedInHeaders(meta)
	req.Header.Set("Content-Type", "application/json")
	cli := &http.Client{Jar: meta.Cookies, Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := cli.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("LinkedIn answered %d", resp.StatusCode)
	}
	return nil
}

// linkedInHeaders are the headers the connector sends on its own messaging writes: the login's
// browser headers, the CSRF token from the session cookie, and the X-LI headers.
func linkedInHeaders(meta *linkedin.UserLoginMetadata) http.Header {
	h := http.Header{}
	for k, v := range meta.BrowserHeaders {
		h[k] = append([]string(nil), v...)
	}
	if h.Get("User-Agent") == "" {
		h.Set("User-Agent", LinkedInCookieUserAgent)
	}
	h.Set("Accept-Language", "en-US,en;q=0.9")
	h.Set("csrf-token", meta.Cookies.GetCookie(linkedingo.LinkedInCookieJSESSIONID))
	h.Set("Referer", "https://www.linkedin.com/messaging/")
	if meta.XLIPageInstance != "" {
		h.Set("X-LI-Page-Instance", meta.XLIPageInstance)
	}
	if meta.XLITrack != "" {
		h.Set("X-LI-Track", meta.XLITrack)
	}
	h.Set("X-RestLI-Protocol-Version", "2.0.0")
	return h
}
