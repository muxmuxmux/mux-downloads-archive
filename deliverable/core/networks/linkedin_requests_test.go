//go:build !no_linkedin

package networks

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	linkedin "go.mau.fi/mautrix-linkedin/pkg/connector"
	"go.mau.fi/mautrix-linkedin/pkg/linkedingo"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
)

// TestLinkedInAcceptMessageRequest checks the accept's request (requests.md): a partial update of
// the conversation to state ACCEPTED, on the connector's conversations endpoint, with the session's
// CSRF token and the login's browser and X-LI headers.
func TestLinkedInAcceptMessageRequest(t *testing.T) {
	const urn = "urn:li:msg_conversation:(urn:li:fsd_profile:ACoAAself,2-dGhyZWFk==)"
	var got struct {
		method, path, csrf, ua, track, page, restli, ctype string
		body                                               map[string]any
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.method, got.path = r.Method, r.URL.EscapedPath()
		got.csrf, got.ua = r.Header.Get("csrf-token"), r.Header.Get("User-Agent")
		got.track, got.page = r.Header.Get("X-LI-Track"), r.Header.Get("X-LI-Page-Instance")
		got.restli, got.ctype = r.Header.Get("X-RestLI-Protocol-Version"), r.Header.Get("Content-Type")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &got.body)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	old := linkedInConversationsURL
	linkedInConversationsURL = srv.URL + "/voyager/api/voyagerMessagingDashMessengerConversations"
	t.Cleanup(func() { linkedInConversationsURL = old })

	jar, err := linkedingo.NewJarFromCookieHeader(`JSESSIONID="ajax:0000000000000000000"; li_at=fake`)
	if err != nil {
		t.Fatal(err)
	}
	login := &bridgev2.UserLogin{UserLogin: &database.UserLogin{Metadata: &linkedin.UserLoginMetadata{
		Cookies: jar, XLITrack: `{"clientVersion":"1"}`, XLIPageInstance: "urn:li:page:messaging;x",
		BrowserHeaders: http.Header{"User-Agent": {"Mozilla/5.0 test"}}}}}
	portal := &bridgev2.Portal{Portal: &database.Portal{PortalKey: networkid.PortalKey{ID: urn}}}
	if err = LinkedInAcceptMessageRequest(context.Background(), login, portal); err != nil {
		t.Fatal(err)
	}
	if got.method != http.MethodPost || got.path != "/voyager/api/voyagerMessagingDashMessengerConversations/"+url.QueryEscape(urn) {
		t.Fatalf("request = %s %s", got.method, got.path)
	}
	patch, _ := got.body["patch"].(map[string]any)
	set, _ := patch["$set"].(map[string]any)
	if len(got.body) != 1 || len(patch) != 1 || len(set) != 1 || set["state"] != "ACCEPTED" {
		t.Fatalf("body = %v, want {patch: {$set: {state: ACCEPTED}}}", got.body)
	}
	if got.csrf != "ajax:0000000000000000000" || got.ua != "Mozilla/5.0 test" || got.track == "" || got.page == "" ||
		got.restli != "2.0.0" || got.ctype != "application/json" {
		t.Fatalf("headers = %+v", got)
	}

	// Not a LinkedIn conversation, or no session: nothing is sent.
	got.method = ""
	bad := &bridgev2.Portal{Portal: &database.Portal{PortalKey: networkid.PortalKey{ID: "123"}}}
	if err = LinkedInAcceptMessageRequest(context.Background(), login, bad); err == nil || got.method != "" {
		t.Fatalf("a non-conversation portal was sent: %v", err)
	}
	if err = LinkedInAcceptMessageRequest(context.Background(), &bridgev2.UserLogin{UserLogin: &database.UserLogin{}}, portal); err == nil {
		t.Fatal("accepted without a session")
	}
}
