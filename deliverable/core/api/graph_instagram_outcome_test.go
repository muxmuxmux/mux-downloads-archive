//go:build !no_instagram

package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"most/core/graph"
	"most/core/networks"
)

func TestInstagramTrayOnlyAuthorAppearsWithoutChatRoute(t *testing.T) {
	c, _ := newBareCore(t)
	const account = "instagram:7100"
	identity := instagramTrayIdentity("4101", "")
	if identity == "4101" || instagramTrayIdentity("4101", "5101") != "5101" {
		t.Fatal("tray author IDs must occupy a separate namespace")
	}
	if err := c.ensureInstagramStoryAuthor(c.ctx, account, identity, "Alice Example", "alice"); err != nil {
		t.Fatal(err)
	}
	var identityID int64
	if err := c.Store.DB.QueryRow("SELECT id FROM most_identity WHERE network='instagram' AND native_id=?", identity).Scan(&identityID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.startChat(identityID, account); err == nil || err.Error() != "This Instagram profile is only available for stories" {
		t.Fatalf("unexpected chat route result %v", err)
	}
	now := time.Now()
	item := instagramStory(account, "4101", "4101", "6101", now.Add(-time.Minute).Unix(), now.Add(time.Hour).Unix(), 0)
	item.Identity = identity
	if err := c.graph.SaveInstagramStories(c.ctx, account, []graph.InstagramStory{item}, true); err != nil {
		t.Fatal(err)
	}
	rings, err := c.graph.StoryPeopleInAccounts(c.ctx, map[string]bool{account: true})
	if err != nil || len(rings) != 1 || rings[0].Person.Name != "Alice Example" || rings[0].Preview.Key != item.Key {
		t.Fatalf("unexpected story projection %+v, %v", rings, err)
	}
}

func TestInstagramTrayOutcomeLogging(t *testing.T) {
	cases := []struct {
		stage         string
		status, trays int
		err           error
		want          string
		class         string
	}{
		{"preflight", 0, 0, errors.New("private fixture"), "error", "none"},
		{"request", 429, 0, networks.ErrInstagramStoryRateLimit, "rate_limited", "4xx"},
		{"parse", 200, 0, networks.ErrInstagramStorySession, "session_stopped", "2xx"},
		{"project", 200, 0, nil, "empty", "2xx"},
		{"project", 200, 1, nil, "success", "2xx"},
	}
	for _, tc := range cases {
		var sink bytes.Buffer
		c := &Core{log: zerolog.New(&sink)}
		instagramTrayOutcome{stage: tc.stage, status: tc.status, trays: tc.trays}.log(c, tc.err)
		var fields map[string]any
		if err := json.Unmarshal(sink.Bytes(), &fields); err != nil {
			t.Fatal(err)
		}
		if fields["result"] != tc.want || fields["http_class"] != tc.class || fields["stage"] != tc.stage {
			t.Fatalf("unexpected outcome fields %v", fields)
		}
		if bytes.Contains(sink.Bytes(), []byte("private fixture")) {
			t.Fatal("log exposed raw error")
		}
	}
}

func TestStoryLoadErrorClass(t *testing.T) {
	for text, want := range map[string]string{
		"Instagram story requests are spaced. Try again in a moment.": "spaced",
		"Instagram is already refreshing":                             "busy",
		"Instagram Stories is paused for this account":                "paused",
		"Instagram Stories session unavailable or challenged":         "session",
		"response unavailable":                                        "response_unavailable",
		"something else":                                              "error",
	} {
		if got := storyLoadErrorClass(errors.New(text)); got != want {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
	}
}
