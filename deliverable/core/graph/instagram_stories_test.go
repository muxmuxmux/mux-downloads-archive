package graph

import (
	"testing"
	"time"
)

func TestInstagramStoryViewerUsesExactReceivingAccount(t *testing.T) {
	f := newFixture(t)
	person := f.person("Alice", "engaged", "instagram/4101")
	f.on()
	const account = "instagram:3001"
	story := InstagramStory{Author: "4101", Identity: "4101", Reel: "4101", Media: "5101", Story: Story{
		Key: "ig:instagram:3001:4101:4101:5101", Network: "instagram", Kind: "image",
		TS: f.now.Add(-time.Hour).UnixMilli(), Expire: f.now.Add(time.Hour).UnixMilli(),
		Viewed: true, BlobRef: "fictional-blob", Mime: "image/jpeg",
	}}
	if err := f.g.SaveInstagramStories(f.ctx, account, []InstagramStory{story}, true); err != nil {
		t.Fatal(err)
	}
	stub := story
	stub.Stub, stub.BlobRef = true, ""
	if err := f.g.SaveInstagramStories(f.ctx, account, []InstagramStory{stub}, true); err != nil {
		t.Fatal(err)
	}
	scope := map[string]bool{account: true}
	got, err := f.g.PersonStoriesInAccounts(f.ctx, person, scope)
	if err != nil || len(got) != 1 || got[0].BlobRef != story.BlobRef || !got[0].Viewed || got[0].Stub || got[0].CanMarkSeen {
		t.Fatalf("story result %+v, %v", got, err)
	}
	got, err = f.g.PersonStoriesInAccounts(f.ctx, person, map[string]bool{"instagram:3002": true})
	if err != nil || len(got) != 0 {
		t.Fatalf("story leaked across profiles %+v, %v", got, err)
	}
	rings, err := f.g.StoryPeopleInAccounts(f.ctx, scope)
	if err != nil || len(rings) != 1 || rings[0].UnseenTS != 0 {
		t.Fatalf("provider seen state missing %+v, %v", rings, err)
	}
	if err := f.g.SaveInstagramStories(f.ctx, account, nil, true); err != nil {
		t.Fatal(err)
	}
	got, err = f.g.PersonStoriesInAccounts(f.ctx, person, scope)
	if err != nil || len(got) != 0 {
		t.Fatalf("removed story remained visible %+v, %v", got, err)
	}
}

func TestInstagramRefreshWaitAndStop(t *testing.T) {
	f := newFixture(t)
	f.on()
	const account = "instagram:3001"
	if due, err := f.g.InstagramRefreshStart(f.ctx, account, false); err != nil || due {
		t.Fatalf("periodic refresh started on first sight: %v %v", due, err)
	}
	if due, err := f.g.InstagramRefreshStart(f.ctx, "instagram:3002", true); err != nil || !due {
		t.Fatalf("manual refresh should start: %v %v", due, err)
	}
	if due, err := f.g.InstagramRefreshStart(f.ctx, "instagram:3002", true); err != nil || due {
		t.Fatalf("manual refresh was not spaced: %v %v", due, err)
	}
	if due, err := f.g.InstagramMediaReadStart(f.ctx, account); err != nil || !due {
		t.Fatalf("first media read should start: %v %v", due, err)
	}
	if due, err := f.g.InstagramMediaReadStart(f.ctx, account); err != nil || due {
		t.Fatalf("media reads were not spaced: %v %v", due, err)
	}
	if err := f.g.InstagramStop(f.ctx, account, time.Hour); err != nil {
		t.Fatal(err)
	}
	if f.g.InstagramReadAllowed(f.ctx, account) {
		t.Fatal("lazy load ignored provider backoff")
	}
	for _, manual := range []bool{false, true} {
		if due, err := f.g.InstagramRefreshStart(f.ctx, account, manual); err != nil || due {
			t.Fatalf("refresh ignored backoff, manual %v: %v %v", manual, due, err)
		}
	}
}

func TestInstagramFirstRefreshKeepsNormalSpacing(t *testing.T) {
	f := newFixture(t)
	start := f.now
	const account = "instagram:3001"
	check := func(after time.Duration, manual, want bool) {
		t.Helper()
		f.g.Now = func() time.Time { return start.Add(after) }
		if due, err := f.g.InstagramRefreshStart(f.ctx, account, manual); err != nil || due != want {
			t.Fatalf("at %v, manual %v: due %v, want %v, err %v", after, manual, due, want, err)
		}
	}
	check(0, false, false)
	check(59*time.Second, false, false)
	check(time.Minute, false, true)
	check(2*time.Minute, false, false)
	check(time.Hour, false, false)
	check(time.Hour+time.Minute, false, true)
}

func TestStorySourceDefaultsPreserveExplicitOff(t *testing.T) {
	f := newFixture(t)
	for _, id := range []string{SourceStatus, SourceTGStories, SourceSignalStories, SourceInstagramStories} {
		if !f.g.SourceOn(f.ctx, id) {
			t.Errorf("unset source %s should default on", id)
		}
		if err := f.g.SetSourceOn(f.ctx, id, false); err != nil {
			t.Fatal(err)
		}
	}
	f.g.Close()
	reopened, err := New(f.dir, f.st.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	db, err := reopened.conn(false)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{SourceStatus, SourceTGStories, SourceSignalStories, SourceInstagramStories} {
		value, err := metaGet(f.ctx, db, "source/"+id)
		if err != nil || value != "off" || reopened.SourceOn(f.ctx, id) {
			t.Errorf("source %s did not persist an explicit off: %q, %v", id, value, err)
		}
	}
}

func TestInstagramLegacyMarkerAllowsOneEarlyRefresh(t *testing.T) {
	f := newFixture(t)
	start := f.now
	const account = "instagram:3001"
	if err := f.g.setMetaTime(f.ctx, "ig/refresh/"+account, start.Add(-3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	check := func(after time.Duration, want bool) {
		t.Helper()
		f.g.Now = func() time.Time { return start.Add(after) }
		if got, err := f.g.InstagramRefreshStart(f.ctx, account, false); err != nil || got != want {
			t.Fatalf("at %v: due %v, want %v, err %v", after, got, want, err)
		}
	}
	check(0, false)
	check(time.Minute, false)
	check(2*time.Minute, true)
	check(8*time.Minute, false)
	check(62*time.Minute, true)
}

func TestInstagramManualFirstRefreshPreventsEarlyBackgroundRetry(t *testing.T) {
	f := newFixture(t)
	start := f.now
	const account = "instagram:3001"
	if due, err := f.g.InstagramRefreshStart(f.ctx, account, true); err != nil || !due {
		t.Fatalf("manual attempt: %v %v", due, err)
	}
	f.g.Now = func() time.Time { return start.Add(6 * time.Minute) }
	if due, err := f.g.InstagramRefreshStart(f.ctx, account, false); err != nil || due {
		t.Fatalf("premature background attempt: %v %v", due, err)
	}
}

func TestInstagramSeenTargetUsesLoadedItemAndReceivingAccount(t *testing.T) {
	f := newFixture(t)
	f.person("Alice", "engaged", "instagram/4101")
	const account = "instagram:3001"
	item := InstagramStory{Author: "4101", Identity: "4101", Reel: "4101", Media: "5101", Story: Story{
		Key: "ig:instagram:3001:4101:4101:5101", Network: "instagram",
		TS: f.now.Add(-time.Minute).UnixMilli(), Expire: f.now.Add(time.Hour).UnixMilli(), Stub: true,
	}}
	save := func() {
		t.Helper()
		if err := f.g.SaveInstagramStories(f.ctx, account, []InstagramStory{item}, false); err != nil {
			t.Fatal(err)
		}
	}
	save()
	scope := map[string]bool{account: true}
	if _, err := f.g.SeenTargetInAccounts(f.ctx, item.Key, scope); err == nil {
		t.Fatal("stub was eligible for a provider receipt")
	}
	item.Stub, item.BlobRef = false, "fixture"
	save()
	if _, err := f.g.SeenTargetInAccounts(f.ctx, item.Key, map[string]bool{"instagram:3002": true}); err == nil {
		t.Fatal("receipt crossed profile scope")
	}
	target, err := f.g.SeenTargetInAccounts(f.ctx, item.Key, scope)
	if err != nil || target.ItemNativeID != item.Media || target.InstagramOwner != item.Author || target.InstagramReel != item.Reel || target.InstagramTaken != item.TS {
		t.Fatalf("wrong seen target %+v, %v", target, err)
	}
	for _, want := range []bool{true, false} {
		got, err := f.g.ClaimStoryReceipt(f.ctx, item.Key, target)
		if err != nil || got != want {
			t.Fatalf("claim returned %v, wanted %v: %v", got, want, err)
		}
	}
}
