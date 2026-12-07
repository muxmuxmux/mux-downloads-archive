package github

import (
	"context"
	"testing"
)

// Follow goes out only where the token already grants user:follow (people.md "Connect and add").
func TestFollowNeedsTheScopeTheTokenGranted(t *testing.T) {
	ctx := context.Background()
	f := newAliceFixture(t)
	f.gh.Scopes = "notifications, repo, read:org, read:user"
	if _, err := f.acc.Following(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	if f.acc.CanFollow() {
		t.Fatal("a token without user:follow can follow")
	}
	if err := f.acc.Follow(ctx, "bob"); err == nil {
		t.Fatal("followed without the scope")
	}
	f.gh.Scopes = "notifications, repo, read:org, read:user, user:follow"
	if following, err := f.acc.Following(ctx, "bob"); err != nil || following {
		t.Fatalf("following before = %v, %v", following, err)
	}
	if !f.acc.CanFollow() {
		t.Fatal("user:follow not recognised")
	}
	if err := f.acc.Follow(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	if following, err := f.acc.Following(ctx, "bob"); err != nil || !following {
		t.Fatalf("following after = %v, %v", following, err)
	}
	if err := f.acc.Follow(ctx, "../admin"); err == nil {
		t.Fatal("followed a path, not a login")
	}
}
