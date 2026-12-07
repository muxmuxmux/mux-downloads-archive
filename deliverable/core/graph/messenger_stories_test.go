package graph

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"
)

func TestMessengerStoryViewerScopesLoadAndKeepsHydratedMedia(t *testing.T) {
	f := newFixture(t)
	person := f.person("Alice", "engaged", "messenger/10001")
	f.on()
	const account = "messenger:20001"
	stub := ProviderStory{Author: "10001", Identity: "10001", Reel: "fixture-bucket", Media: "fixture-story", Story: Story{
		Key: "fb:fixture", Network: "messenger", Kind: "text", Stub: true,
		TS: f.now.Add(-time.Hour).UnixMilli(), Expire: f.now.Add(time.Hour).UnixMilli(),
	}}
	save := func(item ProviderStory) {
		t.Helper()
		if err := f.g.SaveMessengerStories(f.ctx, account, []ProviderStory{item}); err != nil {
			t.Fatal(err)
		}
	}
	save(stub)

	if _, _, err := f.g.MessengerStoryForLoad(f.ctx, person, stub.Key, map[string]bool{"messenger:20002": true}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("wrong account resolved story: %v", err)
	}
	scope := map[string]bool{account: true}
	if id, target, err := f.g.MessengerStoryForLoad(f.ctx, person, stub.Key, scope); err != nil || id != account || target.Media != stub.Media {
		t.Fatalf("story load unavailable: %v", err)
	}
	hydrated := stub
	hydrated.Stub, hydrated.Kind, hydrated.BlobRef = false, "image", "fixture-blob"
	save(hydrated)
	save(stub)
	items, err := f.g.PersonStoriesInAccounts(f.ctx, person, scope)
	if err != nil || len(items) != 1 || items[0].BlobRef != hydrated.BlobRef || !items[0].CanMarkSeen {
		t.Fatalf("story not retained locally: %+v, %v", items, err)
	}
	target, err := f.g.SeenTargetInAccounts(f.ctx, stub.Key, scope)
	if err != nil || target.MessengerBucketID != stub.Reel || target.MessengerStoryID != stub.Media {
		t.Fatalf("exact seen target missing: %+v, %v", target, err)
	}
	if _, err := f.g.SeenTargetInAccounts(f.ctx, stub.Key, map[string]bool{"messenger:20002": true}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("wrong account resolved seen target: %v", err)
	}
	for _, want := range []bool{true, false} {
		if got, err := f.g.ClaimStoryReceipt(f.ctx, stub.Key, target); err != nil || got != want {
			t.Fatalf("claim=%v, want %v, err=%v", got, want, err)
		}
	}
	if err := f.g.SetSourceOn(f.ctx, SourceMessengerStories, false); err != nil {
		t.Fatal(err)
	}
	items, err = f.g.PersonStoriesInAccounts(f.ctx, person, scope)
	if err != nil || len(items) != 0 {
		t.Fatalf("disabled source still visible: %+v, %v", items, err)
	}
}

func TestMessengerManualTrayReadSpacingAndStops(t *testing.T) {
	f := newFixture(t)
	start := f.now
	const account = "messenger:4001"
	check := func(after time.Duration, manual, want bool) {
		t.Helper()
		f.g.Now = func() time.Time { return start.Add(after) }
		start := f.g.MessengerStoryManualStart
		if !manual {
			start = func(ctx context.Context, account string) (bool, error) {
				return f.g.MessengerStoryReadStart(ctx, account, false)
			}
		}
		if due, err := start(f.ctx, account); err != nil || due != want {
			t.Fatalf("at %v, manual %v: due %v, want %v, err %v", after, manual, due, want, err)
		}
	}
	check(0, true, false)               // first sight only records the grace start
	check(30*time.Second, true, false)  // the first-minute grace holds for a pull too
	check(time.Minute, true, true)      // a pull reads the tray
	check(4*time.Minute, true, false)   // a second pull within five minutes waits
	check(6*time.Minute, true, true)    // after five minutes a pull reads again
	check(30*time.Minute, false, false) // the hourly poll still counts from the last read
	check(67*time.Minute, false, true)
	f.g.Now = func() time.Time { return start.Add(2 * time.Hour) }
	if err := f.g.MessengerStoryStop(f.ctx, account, time.Hour, false); err != nil {
		t.Fatal(err)
	}
	check(2*time.Hour+10*time.Minute, true, false) // backoff defers a pull
	if err := f.g.MessengerStoryStop(f.ctx, account, 0, true); err != nil {
		t.Fatal(err)
	}
	check(5*time.Hour, true, false) // a challenge stops pulls for good
}
