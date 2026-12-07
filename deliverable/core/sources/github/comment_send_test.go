package github

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"most/core/sources/github/githubtest"
	"most/core/store"
)

type commentRoundTrip func(*http.Request) (*http.Response, error)

func (fn commentRoundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

func commentThread(t *testing.T, f *fixture, kind string) *store.Conversation {
	t.Helper()
	past := f.now.Add(-time.Hour)
	f.gh.Add(&githubtest.Thread{Repo: "example/project", Number: 23, Type: kind, Title: "Example", User: "alice",
		Body: "Original post", Created: past, Updated: past})
	f.poll(t)
	return f.conv(t, store.GitHubThreadRef{AccountID: "github:matus", Owner: "example", Repo: "project", Type: strings.ToLower(kind), Number: 23})
}

func TestGitHubCommentRetentionBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, reply, want string
		status            int
		noRequest         bool
	}{
		{name: "local rate limit", want: "failed", noRequest: true},
		{name: "provider rejection", status: 422, reply: `{"message":"rejected"}`, want: "failed"},
		{name: "connection lost", want: "uncertain"},
		{name: "gateway response", status: 502, reply: `{"message":"gateway"}`, want: "uncertain"},
		{name: "truncated success body", status: 201, reply: `{"id":`, want: "uncertain"},
		{name: "exact response", status: 201, reply: `{"id":123,"body":"Agreed","html_url":"https://example.com/comment/123"}`, want: "sent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := store.WithNativeSendProfile(context.Background(), store.EverythingProfile)
			f := newFixture(t)
			conv := commentThread(t, f, "Issue")
			original, err := f.s.ConversationItems(ctx, conv.ID)
			if err != nil || len(original) != 1 {
				t.Fatalf("thread items: %d, %v", len(original), err)
			}
			requests := 0
			var pendingID int64
			const body = "> @alice wrote:\n> Original post\n\nAgreed"
			f.acc.client.HTTP.Transport = commentRoundTrip(func(req *http.Request) (*http.Response, error) {
				requests++
				current, err := f.s.ConversationItems(ctx, conv.ID)
				if err != nil || len(current) != 2 {
					t.Fatalf("comment was not saved before request: %d, %v", len(current), err)
				}
				pending := current[1]
				pendingID = pending.ID
				p, err := DecodePayload(pending.Payload)
				if err != nil || pending.SendStatus != "pending" || p.Body != body {
					t.Fatalf("pending comment: %+v, %+v, %v", pending, p, err)
				}
				data, err := io.ReadAll(req.Body)
				if err != nil || req.Method != http.MethodPost || req.URL.Path != "/repos/example/project/issues/23/comments" ||
					!strings.Contains(string(data), `Original post\n\nAgreed`) {
					t.Fatalf("request: %s %s %s %v", req.Method, req.URL.Path, data, err)
				}
				if tc.status == 0 {
					return nil, context.DeadlineExceeded
				}
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.reply)), Header: make(http.Header)}, nil
			})
			if tc.noRequest {
				f.acc.client.blockedUntil = f.now.Add(time.Minute)
			}
			got, err := f.acc.Reply(ctx, conv, "Agreed", original[0])
			if err != nil || got == nil || got.SendStatus != tc.want || !got.FromMe || got.ConversationID != conv.ID {
				t.Fatalf("retained comment: %+v, %v", got, err)
			}
			if tc.noRequest && requests != 0 || !tc.noRequest && (requests != 1 || got.ID != pendingID) {
				t.Fatalf("unexpected request count or replaced row: requests=%d pending=%d item=%d", requests, pendingID, got.ID)
			}
			saved, err := f.s.GetItem(ctx, got.ID)
			if err != nil || saved == nil || saved.SendStatus != tc.want || saved.NativeID != got.NativeID || saved.CanRetrySend != (tc.want == "failed") {
				t.Fatalf("persisted comment: %+v, %v", saved, err)
			}
			if tc.want == "uncertain" {
				before := requests
				retry, err := f.acc.RetrySend(ctx, conv, saved, store.EverythingProfile)
				if err != nil || retry.SendStatus != "uncertain" || requests != before {
					t.Fatalf("retried ambiguous post: %v", err)
				}
			}
			r, _ := store.ParseGitHubNativeID(conv.NativeID)
			if err = f.acc.storeItem(ctx, conv.ID, r, "comment/123", ghUser{Login: "matus"}, "",
				&Payload{Type: "comment", ID: 123, Body: body, UpdatedAt: "later"}, false, map[string]bool{}); err != nil {
				t.Fatal(err)
			}
			items, err := f.s.ConversationItems(ctx, conv.ID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "sent" {
				if len(items) != 2 || items[1].ID != got.ID || items[1].NativeID != r.NativeID()+"/comment/123" {
					t.Fatalf("sync did not reuse the confirmed row: %+v", items)
				}
			} else if len(items) != 3 {
				t.Fatalf("sync matched an unrelated exact-body comment: %d items", len(items))
			}
		})
	}
}

func TestGitHubCommentRecoveryInReopenedStore(t *testing.T) {
	ctx := store.WithNativeSendProfile(t.Context(), store.EverythingProfile)
	f := newFixture(t)
	conv := commentThread(t, f, "Issue")
	offline, err := f.acc.RetainOfflineReply(ctx, conv, "Retain offline", nil)
	if err != nil || offline == nil || offline.SendStatus != "failed" {
		t.Fatalf("offline comment: %+v, %v", offline, err)
	}
	pending, err := f.acc.RetainOfflineReply(ctx, conv, "Retain offline", nil)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := f.s.ClaimNativeSendRetry(ctx, pending, store.EverythingProfile); err != nil || !ok {
		t.Fatalf("interrupted retry claim: %v, %v", ok, err)
	}
	var seq int
	var name, file string
	if err = f.s.DB.QueryRowContext(ctx, "PRAGMA database_list").Scan(&seq, &name, &file); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", file)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	reopened := store.New(db)
	if err = reopened.RecoverInterruptedGitHubComments(ctx); err != nil {
		t.Fatal(err)
	}
	for id, status := range map[int64]string{offline.ID: "failed", pending.ID: "uncertain"} {
		item, err := reopened.GetItem(ctx, id)
		if err != nil || item == nil || item.SendStatus != status || item.CanRetrySend != (status == "failed") || string(item.Payload) != string(offline.Payload) {
			t.Fatalf("recovered %d: %+v, %v", id, item, err)
		}
	}
}

func TestGitHubCommentSyncUsesExactReceiptAfterPromotionFailure(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	conv := commentThread(t, f, "Issue")
	if _, err := f.s.DB.ExecContext(ctx, `CREATE TRIGGER fixture_block_comment_promotion
		BEFORE UPDATE OF native_id ON most_item
		WHEN NEW.native_id LIKE '%/comment/321'
		BEGIN SELECT RAISE(ABORT, 'fixture promotion failure'); END`); err != nil {
		t.Fatal(err)
	}
	f.acc.client.HTTP.Transport = commentRoundTrip(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 201, Body: io.NopCloser(strings.NewReader(`{"id":321}`)),
			Header: make(http.Header)}, nil
	})
	saved, err := f.acc.Reply(ctx, conv, "Exact receipt", nil)
	if err != nil || saved == nil || saved.SendStatus != "sent" || !strings.Contains(saved.NativeID, "/local-comment/") {
		t.Fatalf("recorded receipt: %+v, %v", saved, err)
	}
	r, _ := store.ParseGitHubNativeID(conv.NativeID)
	remoteID := r.NativeID() + "/comment/321"
	receipt, err := f.s.GitHubCommentReceipt(ctx, saved.AccountID, remoteID)
	if err != nil || receipt == nil || receipt.ID != saved.ID {
		t.Fatalf("durable receipt: %+v, %v", receipt, err)
	}
	if _, err = f.s.DB.ExecContext(ctx, "DROP TRIGGER fixture_block_comment_promotion"); err != nil {
		t.Fatal(err)
	}
	// A new account instance has no memory of the attempt and uses only the stored exact ID.
	resumed := New(f.acc.opts)
	if err = resumed.storeItem(ctx, conv.ID, r, "comment/321", ghUser{Login: "matus"}, "",
		&Payload{Type: "comment", ID: 321, Body: "Exact receipt"}, false, map[string]bool{}); err != nil {
		t.Fatal(err)
	}
	got, err := f.s.ItemByNativeID(ctx, remoteID)
	if err != nil || got == nil || got.ID != saved.ID || got.SendStatus != "sent" {
		t.Fatalf("reconciled comment: %+v, %v", got, err)
	}
	if receipt, err = f.s.GitHubCommentReceipt(ctx, saved.AccountID, remoteID); err != nil || receipt != nil {
		t.Fatalf("completed receipt: %+v, %v", receipt, err)
	}
}

func TestGitHubDiscussionCommentPartialReceipt(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"exact ID with GraphQL errors", `{"data":{"addDiscussionComment":{"comment":{"id":"example-comment","databaseId":321}}},"errors":[{"message":"partial response"}]}`, "sent"},
		{"ambiguous GraphQL failure", `{"data":{"addDiscussionComment":null},"errors":[{"message":"unknown effect"}]}`, "uncertain"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			f := newFixture(t)
			conv := commentThread(t, f, "Discussion")
			thread, _, err := f.acc.Thread(ctx, conv)
			if err != nil || thread.NodeID == "" {
				t.Fatalf("discussion target: %+v, %v", thread, err)
			}
			f.acc.client.HTTP.Transport = commentRoundTrip(func(req *http.Request) (*http.Response, error) {
				data, err := io.ReadAll(req.Body)
				if err != nil || req.URL.Path != "/graphql" || !strings.Contains(string(data), thread.NodeID) {
					t.Fatalf("discussion mutation: %s, %s, %v", req.URL.Path, data, err)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.body)), Header: make(http.Header)}, nil
			})
			got, err := f.acc.Reply(ctx, conv, "Discussion reply", nil)
			if err != nil || got == nil || got.SendStatus != tc.want {
				t.Fatalf("discussion outcome: %+v, %v", got, err)
			}
			if tc.want == "sent" && !strings.HasSuffix(got.NativeID, "/comment/example-comment") {
				t.Fatalf("discussion native ID: %q", got.NativeID)
			}
		})
	}
}

func TestGitHubCommentConcurrentSyncKeepsSameRow(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	conv := commentThread(t, f, "Issue")
	r, _ := store.ParseGitHubNativeID(conv.NativeID)
	replacement := New(f.acc.opts)
	syncStarted, syncDone := make(chan struct{}), make(chan error, 1)
	f.acc.client.HTTP.Transport = commentRoundTrip(func(req *http.Request) (*http.Response, error) {
		go func() {
			close(syncStarted)
			syncDone <- replacement.storeItem(ctx, conv.ID, r, "comment/456", ghUser{Login: "matus"}, "",
				&Payload{Type: "comment", ID: 456, Body: "Concurrent post"}, false, map[string]bool{})
		}()
		<-syncStarted
		return &http.Response{StatusCode: 201, Body: io.NopCloser(strings.NewReader(`{"id":456}`)),
			Header: make(http.Header)}, nil
	})
	sent, err := f.acc.Reply(ctx, conv, "Concurrent post", nil)
	if err != nil || sent == nil || sent.SendStatus != "sent" {
		t.Fatalf("sent item: %+v, %v", sent, err)
	}
	if err = <-syncDone; err != nil {
		t.Fatal(err)
	}
	items, err := f.s.ConversationItems(ctx, conv.ID)
	if err != nil || len(items) != 2 || items[1].ID != sent.ID {
		t.Fatalf("sync inserted a duplicate native comment: %+v, %v", items, err)
	}
}

func TestGitHubCommentRetryUsesSamePendingRowAndFrozenBody(t *testing.T) {
	ctx := store.WithNativeSendProfile(t.Context(), store.EverythingProfile)
	f := newFixture(t)
	conv := commentThread(t, f, "Issue")
	items, err := f.s.ConversationItems(ctx, conv.ID)
	if err != nil || len(items) != 1 {
		t.Fatalf("load opening post: %v", err)
	}
	item, err := f.acc.RetainOfflineReply(ctx, conv, "Retry this", items[0])
	if err != nil || !item.CanRetrySend {
		t.Fatalf("retain offline reply: %v", err)
	}

	entered := make(chan string, 1)
	finish := make(chan struct{})
	defer func() { close(finish) }()
	f.acc.client.HTTP.Transport = commentRoundTrip(func(req *http.Request) (*http.Response, error) {
		data, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		var body map[string]string
		if err := json.Unmarshal(data, &body); err != nil {
			return nil, err
		}
		entered <- req.URL.Path + " " + body["body"]
		<-finish
		return &http.Response{StatusCode: 201, Body: io.NopCloser(strings.NewReader(`{"id":456}`)), Header: make(http.Header)}, nil
	})
	type result struct {
		item *store.Item
		err  error
	}
	retry := make(chan result, 1)
	first := *item
	go func() {
		got, err := f.acc.RetrySend(ctx, conv, &first, store.EverythingProfile)
		retry <- result{got, err}
	}()
	select {
	case request := <-entered:
		if request != "/repos/example/project/issues/23/comments > @alice wrote:\n> Original post\n\nRetry this" {
			t.Fatalf("unexpected frozen GitHub request: %s", request)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("retry did not reach the fake provider")
	}
	duplicate, err := f.acc.RetrySend(ctx, conv, item, store.EverythingProfile)
	if err != nil || duplicate.ID != item.ID || duplicate.SendStatus != "pending" {
		t.Fatalf("duplicate retry did not observe the original claim: %v", err)
	}

	// Let the provider acknowledge and verify the original row acquires the remote ID.
	finish <- struct{}{}
	got := <-retry
	if got.err != nil || got.item.ID != item.ID || got.item.SendStatus != "sent" ||
		!strings.HasSuffix(got.item.NativeID, "/comment/456") {
		t.Fatalf("retry did not confirm the same item: %+v", got)
	}
}
