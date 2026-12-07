package directory

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"sync/atomic"
	"testing"
	"time"
)

type avatarTarget struct {
	*fakeTarget
	fetch func(context.Context) ([]byte, error)
}

func (t avatarTarget) Search(ctx context.Context, q string) ([]Entry, error) {
	entries, err := t.fakeTarget.Search(ctx, q)
	for i := range entries {
		entries[i].SearchAvatar = t.fetch
	}
	return entries, err
}

func nextLiveResult(t *testing.T, results chan Result) Result {
	t.Helper()
	select {
	case result := <-results:
		return result
	case <-time.After(4 * time.Second):
		t.Fatal("no search result")
		return Result{}
	}
}

func TestLivePhotoPreviewFollowsRowsWithoutChangingSavedPhotos(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st := openStore(t)
	results := make(chan Result, 8)
	live := &Live{Store: st, Context: ctx, Emit: func(r Result) { results <- r }}
	var calls atomic.Int32
	var data bytes.Buffer
	if err := jpeg.Encode(&data, image.NewRGBA(image.Rect(0, 0, 216, 108)), nil); err != nil {
		t.Fatal(err)
	}
	target := avatarTarget{
		fakeTarget: &fakeTarget{network: "whatsapp", account: "whatsapp:one", search: true,
			people: []string{"Alex A", "Alex B", "Alex C", "Alex D", "Alex E"}},
		fetch: func(_ context.Context) ([]byte, error) { calls.Add(1); return data.Bytes(), nil },
	}
	live.Start("current", "Alex", []Target{target}, nil)
	first := nextLiveResult(t, results)
	if first.State != "done" || len(first.Hits) != 5 || len(first.Hits[0].AvatarPreview) != 0 {
		t.Fatalf("initial results: %+v", first)
	}
	updated := nextLiveResult(t, results)
	if updated.State != "done" || updated.SearchID != first.SearchID || updated.Query != first.Query ||
		updated.AccountID != first.AccountID || len(updated.Hits) != len(first.Hits) || calls.Load() != searchAvatarPerQuery {
		t.Fatalf("updated results: %+v, %d photo calls", updated, calls.Load())
	}
	for i, hit := range updated.Hits {
		if hit.UserID != first.Hits[i].UserID || len(first.Hits[i].AvatarPreview) != 0 || hit.Avatar != "" {
			t.Fatal("preview crossed an identity or mutated the initial result")
		}
		if i < searchAvatarPerQuery {
			img, err := jpeg.DecodeConfig(bytes.NewReader(hit.AvatarPreview))
			if err != nil || img.Width != 108 || img.Height != 54 {
				t.Fatalf("invalid thumbnail dimensions: %v %v", img, err)
			}
		} else if len(hit.AvatarPreview) != 0 {
			t.Fatal("query cap exceeded")
		}
	}
	var avatar string
	if err := st.DB.QueryRowContext(ctx, `SELECT avatar FROM most_identity WHERE id = ?`, first.Hits[0].IdentityID).Scan(&avatar); err != nil || avatar != "" {
		t.Fatalf("preview changed the saved avatar: %q %v", avatar, err)
	}
}

func TestLivePhotoPreviewCancelsPreviousQuery(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	results := make(chan Result, 8)
	started, stopped := make(chan struct{}), make(chan struct{})
	live := &Live{Store: openStore(t), Context: ctx, Emit: func(r Result) { results <- r }}
	target := avatarTarget{
		fakeTarget: &fakeTarget{network: "whatsapp", account: "whatsapp:one", people: []string{"Alex"}, search: true},
		fetch: func(ctx context.Context) ([]byte, error) {
			close(started)
			<-ctx.Done()
			close(stopped)
			return nil, ctx.Err()
		},
	}
	live.Start("old", "Alex", []Target{target}, nil)
	if first := nextLiveResult(t, results); first.SearchID != "old" {
		t.Fatalf("wrong initial result: %+v", first)
	}
	select {
	case <-started:
	case <-time.After(4 * time.Second):
		t.Fatal("thumbnail did not start")
	}
	live.Start("new", "Nadja", []Target{target}, nil)
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("old thumbnail was not cancelled")
	}
	if next := nextLiveResult(t, results); next.SearchID != "new" || len(next.Hits) != 0 {
		t.Fatalf("old search leaked into new results: %+v", next)
	}
}

func TestSearchAvatarBudgetIsPersistentAndAccountScoped(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	clock := newClock()
	live := &Live{Store: st, Now: clock.now}
	for i := 0; i < searchAvatarPerDay; i++ {
		if !live.claimSearchAvatar(ctx, "telegram:one", "telegram") {
			t.Fatalf("attempt %d denied early", i+1)
		}
	}
	reopened := &Live{Store: st, Now: clock.now}
	if reopened.claimSearchAvatar(ctx, "telegram:one", "telegram") || !reopened.claimSearchAvatar(ctx, "telegram:two", "telegram") {
		t.Fatal("daily budget was not durable and account scoped")
	}
	clock.add(24 * time.Hour)
	if !reopened.claimSearchAvatar(ctx, "telegram:one", "telegram") {
		t.Fatal("the next day did not restore the budget")
	}
}
