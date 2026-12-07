//go:build !no_messenger

package networks

import (
	"errors"
	"net/http"
	"testing"
)

func TestMessengerStoryTrayShape(t *testing.T) {
	body := []byte(`{"data":{"me":{"unified_stories_buckets":{"edges":[{"node":{
		"id":"fixture-bucket","story_bucket_owner":{"id":"10001","name":"Alice","__typename":"User"},
		"unified_stories_with_notes":{"edges":[{"node":{"id":"fixture-story",
			"expiration_time":1796260000,"creation_time":1796173600,
			"story_card_info":{"story_card_type":"PHOTO"},
			"story_card_seen_state":{"is_seen_by_viewer":true}}}]}}}]}}}}`)
	var tray messengerStoryTrayData
	if err := decodeMessengerStoryResponse(http.StatusOK, body, &tray); err != nil {
		t.Fatal(err)
	}
	bucket := tray.Me.Buckets.Edges[0].Node
	item := bucket.Items.Edges[0].Node
	if bucket.ID != "fixture-bucket" || bucket.Owner.ID != "10001" || item.ID != "fixture-story" ||
		item.Created != 1796173600 || item.Expires != 1796260000 || !item.Seen.Viewed {
		t.Fatalf("unexpected tray fixture: %+v, %+v", bucket, item)
	}
}

func TestMessengerStoryReadStopsOnChallengeOrRateLimit(t *testing.T) {
	for _, tt := range []struct {
		status int
		body   string
		want   error
	}{
		{302, "", ErrMessengerStorySession},
		{403, "", ErrMessengerStorySession},
		{429, "", ErrMessengerStoryRateLimit},
		{200, `{"errors":[{"message":"Checkpoint required for fixture"}]}`, ErrMessengerStoryChallenge},
		{200, `{"errors":[{"message":"unrelated fixture detail"}]}`, ErrMessengerStoryResponse},
	} {
		err := decodeMessengerStoryResponse(tt.status, []byte(tt.body), nil)
		if !errors.Is(err, tt.want) {
			t.Errorf("status %d: got %v, want %v", tt.status, err, tt.want)
		}
	}
}

func TestMessengerStoryMediaNeedsExactBucketAndItem(t *testing.T) {
	body := []byte(`{"data":{"nodes":[{"id":"fixture-bucket","unified_stories":{"edges":[{"node":{
		"id":"fixture-story","attachments":[{"media":{"videoDeliveryResponseFragment":{"videoDeliveryResponseResult":{
		"progressive_urls":[{"progressive_url":"https://fixture.fbcdn.net/story.mp4"}]}}}}]}}]}}]}}`)
	var media messengerStoryMediaData
	if err := decodeMessengerStoryResponse(http.StatusOK, body, &media); err != nil {
		t.Fatal(err)
	}
	if url, kind := media.find("fixture-bucket", "fixture-story"); url != "https://fixture.fbcdn.net/story.mp4" || kind != "video" {
		t.Fatalf("unexpected fixture media: %q %q", url, kind)
	}
	if url, _ := media.find("fixture-bucket", "fixture"); url != "" {
		t.Fatal("partial item ID matched")
	}
	if url, _ := media.find("other-bucket", "fixture-story"); url != "" {
		t.Fatal("wrong bucket matched")
	}
}

func TestMessengerStoryDiagnosticsKeepOnlySafeEnvelopeShape(t *testing.T) {
	for _, tt := range []struct {
		body, reason, class string
		code                int
	}{
		{`{"errors":[{"message":"Missing variable fixture","code":123}],"fixtureSecret":"example"}`, "graphql_errors", "variable", 123},
		{`{"data":null}`, "null_data", "", 0},
		{`{"data":{"viewer":{}}}`, "missing_path_at_me", "", 0},
		{`{"data":{"me":{}}}`, "missing_path_at_unified_stories_buckets", "", 0},
		{`{"data":{"me":{"unified_stories_buckets":{}}}}`, "missing_path_at_edges", "", 0},
		{`{"data":{"me":123}}`, "parse_error", "", 0},
		{`<html>fixture</html>`, "not_json", "", 0},
	} {
		var tray messengerStoryTrayData
		err := decodeMessengerStoryResponse(http.StatusOK, []byte(tt.body), &tray)
		var diag MessengerStoryDiagnostic
		if !errors.As(err, &diag) || diag.Reason != tt.reason || diag.Class != tt.class || diag.Code != tt.code {
			t.Errorf("expected %s/%s/%d, got %+v", tt.reason, tt.class, tt.code, diag)
		}
		for _, key := range diag.Keys {
			if key != "data" && key != "errors" {
				t.Errorf("unexpected envelope key %q", key)
			}
		}
	}
}

func TestMessengerRelayMergesDeferredDataAndStreamItems(t *testing.T) {
	body := []byte(`for (;;);{"data":{"me":{"unified_stories_buckets":{"edges":[]}}}}
{"incremental":[{"path":["me","unified_stories_buckets","edges",0],"items":[{"node":{"id":"fixture-bucket"}}]}]}
{"path":["me","unified_stories_buckets","edges",0,"node"],"data":{"story_bucket_owner":{"id":"10001"}}}
{"extensions":{"is_final":true}}`)
	var tray messengerStoryTrayData
	if err := decodeMessengerStoryResponse(http.StatusOK, body, &tray); err != nil {
		t.Fatal(err)
	}
	edges := tray.Me.Buckets.Edges
	if len(edges) != 1 || edges[0].Node.ID != "fixture-bucket" || edges[0].Node.Owner.ID != "10001" {
		t.Fatalf("unexpected merged response: %+v", edges)
	}
}

func TestMessengerRelayClassifiesErrorsAfterPartialData(t *testing.T) {
	body := []byte(`{"data":{"me":{"unified_stories_buckets":{"edges":[]}}}}
{"incremental":[{"path":["me"],"errors":[{"code":123,"message":"Missing variable"}]}]}`)
	var tray messengerStoryTrayData
	err := decodeMessengerStoryResponse(http.StatusOK, body, &tray)
	var diag MessengerStoryDiagnostic
	if !errors.As(err, &diag) || diag.Reason != "graphql_errors" || diag.Code != 123 || diag.Class != "variable" {
		t.Fatalf("unexpected stream diagnostic: %+v", diag)
	}
}

func TestMessengerRelayDistinguishesNullFromEmptyEdges(t *testing.T) {
	var tray messengerStoryTrayData
	if err := decodeMessengerStoryResponse(http.StatusOK, []byte(`{"data":{"me":null}}`), &tray); err == nil || err.Error() != "null_path_at_me" {
		t.Fatalf("null root: %v", err)
	}
	if err := decodeMessengerStoryResponse(http.StatusOK, []byte(`{"data":{"me":{"unified_stories_buckets":{"edges":[]}}}}`), &tray); err != nil || len(tray.Me.Buckets.Edges) != 0 {
		t.Fatalf("empty tray: %v", err)
	}
}

func TestMessengerStorySeenRequiresExactProviderAcknowledgement(t *testing.T) {
	body := []byte(`{"data":{"direct_message_thread_update_seen_state":{"bucket":{"id":"fixture-bucket"},"story":{"id":"fixture-story"}}}}`)
	var data messengerStorySeenData
	if err := decodeMessengerStoryResponse(http.StatusOK, body, &data); err != nil {
		t.Fatal(err)
	}
	if !data.matches("fixture-bucket", "fixture-story") || data.matches("fixture-other", "fixture-story") ||
		data.matches("fixture-bucket", "fixture-other") {
		t.Fatal("seen acknowledgement must identify both the requested bucket and item")
	}
}

func TestMessengerMediaToleratesNonCriticalErrorsWithData(t *testing.T) {
	body := []byte(`{"data":{"nodes":[{"id":"fixture-bucket","unified_stories":{"edges":[{"node":{"id":"fixture-story","attachments":[{"media":{"image":{"uri":"https://scontent.example.fbcdn.net/a.jpg"}}}]}}]}}]},"errors":[{"message":"A sticker field failed","severity":"WARNING","code":1675030}],"extensions":{}}`)
	var media messengerStoryMediaData
	if err := decodeMessengerStoryResponse(http.StatusOK, body, &media); err != nil {
		t.Fatalf("usable data rejected: %v", err)
	}
	if url, kind := media.find("fixture-bucket", "fixture-story"); url == "" || kind != "image" {
		t.Fatalf("media not found: %q %q", url, kind)
	}
	missing := []byte(`{"data":{"nodes":null},"errors":[{"message":"Field failed","severity":"CRITICAL","code":1675030}]}`)
	var empty messengerStoryMediaData
	var diag MessengerStoryDiagnostic
	if err := decodeMessengerStoryResponse(http.StatusOK, missing, &empty); !errors.As(err, &diag) || diag.Reason != "graphql_errors" || diag.Class != "unclassified" || diag.Code != 1675030 {
		t.Fatalf("missing data should report the provider errors, got %+v", diag)
	}
}
