package api

import (
	"context"
	"testing"
)

func TestStoryPrefetchKeepsAnExactReadWhenItBecomesCurrent(t *testing.T) {
	var f storyPrefetch
	p := storyPrefetchRequest{Viewer: "viewer-a", ProfileID: "profile-a", PersonID: 3, Key: "fb:account-a:story-a"}
	job, ctx := f.update(context.Background(), p)
	if job == nil || ctx.Err() != nil {
		t.Fatal("prefetch did not start")
	}
	t.Cleanup(job.cancel)
	if duplicate, _ := f.update(context.Background(), p); duplicate != nil {
		t.Fatal("duplicate exact read started")
	}
	next := p
	next.Key, next.CurrentKey = "ig:account-a:story-b", p.Key
	if duplicate, _ := f.update(context.Background(), next); duplicate != nil || ctx.Err() != nil {
		t.Fatal("advance interrupted the read for the story becoming current")
	}
	job.loaded = true
	close(job.done)
	if f.wait(context.Background(), "profile-b", p.PersonID, p.Key) ||
		f.wait(context.Background(), p.ProfileID, 4, p.Key) ||
		f.wait(context.Background(), p.ProfileID, p.PersonID, "fb:account-b:story-a") ||
		!f.wait(context.Background(), p.ProfileID, p.PersonID, p.Key) {
		t.Fatal("foreground did not reuse only the matching scope and story")
	}
	nextJob, nextCtx := f.update(context.Background(), next)
	if nextJob == nil {
		t.Fatal("upcoming read did not start after the current one finished")
	}
	t.Cleanup(nextJob.cancel)
	f.cancel("viewer-b")
	if nextCtx.Err() != nil {
		t.Fatal("closing a different viewer canceled the read")
	}
	f.cancel("viewer-a")
	if nextCtx.Err() != context.Canceled {
		t.Fatal("closing the active viewer left the read running")
	}
}

func TestStoryPrefetchOnlyStartsKnownMediaReadRoutes(t *testing.T) {
	for _, key := range []string{"", "tg:account:story", "wa:account:status", "sg:account:story"} {
		var f storyPrefetch
		if job, _ := f.update(context.Background(), storyPrefetchRequest{Viewer: "viewer", PersonID: 2, Key: key}); job != nil {
			job.cancel()
			t.Fatal("started an unsupported provider read")
		}
	}
}
