package api

import (
	"context"
	"testing"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
)

func TestSearchAvatarOfferStaysScopedAndUnfetchedUntilChosen(t *testing.T) {
	now := time.Date(2026, time.November, 28, 0, 0, 0, 0, time.UTC)
	c := &Core{cfg: Config{Now: func() time.Time { return now }}}
	work := &bridgeTarget{network: "linkedin", accountID: "linkedin:work", login: &bridgev2.UserLogin{}}
	personal := &bridgeTarget{network: "linkedin", accountID: "linkedin:personal", login: &bridgev2.UserLogin{}}
	reconnected := &bridgeTarget{network: "linkedin", accountID: work.accountID, login: &bridgev2.UserLogin{}}
	photo := &bridgev2.Avatar{ID: "fixture", Get: func(context.Context) ([]byte, error) {
		t.Fatal("keeping or choosing a descriptor made an unbudgeted request")
		return nil, nil
	}}
	c.rememberSearchAvatar(work, "alice", photo)
	if c.takeSearchAvatar(personal, "alice") != nil || c.takeSearchAvatar(work, "bob") != nil {
		t.Fatal("a descriptor crossed its account or identity")
	}
	if got := c.takeSearchAvatar(work, "alice"); got == nil || got.ID != photo.ID || c.takeSearchAvatar(work, "alice") != nil {
		t.Fatal("a chosen descriptor was missing or reusable")
	}
	c.rememberSearchAvatar(work, "alice", photo)
	if c.takeSearchAvatar(reconnected, "alice") != nil {
		t.Fatal("a descriptor from another login instance survived reconnect")
	}
	c.rememberSearchAvatar(work, "alice", photo)
	now = now.Add(searchAvatarLifetime)
	if c.takeSearchAvatar(work, "alice") != nil {
		t.Fatal("an expired search descriptor was accepted")
	}
}

// Every network keeps the avatar its search returned for the result the user opens, not only
// LinkedIn (directory.md "Live search").
func TestSearchAvatarOfferAppliesToEveryNetwork(t *testing.T) {
	now := time.Date(2026, time.November, 28, 0, 0, 0, 0, time.UTC)
	c := &Core{cfg: Config{Now: func() time.Time { return now }}}
	for _, network := range []string{"messenger", "instagram", "linkedin", "slack"} {
		target := &bridgeTarget{network: network, accountID: network + ":fixture", login: &bridgev2.UserLogin{}}
		photo := &bridgev2.Avatar{ID: networkid.AvatarID("fixture-" + network), Get: func(context.Context) ([]byte, error) { return nil, nil }}
		c.rememberSearchAvatar(target, "bob", photo)
		if got := c.takeSearchAvatar(target, "bob"); got == nil || got.ID != photo.ID {
			t.Errorf("%s search avatar was not kept for the opened result", network)
		}
	}
}
