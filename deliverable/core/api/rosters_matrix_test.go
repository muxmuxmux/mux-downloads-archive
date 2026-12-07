package api

import (
	"testing"

	"maunium.net/go/mautrix/bridgev2/networkid"
)

// A Matrix room's joined members become a complete roster without the user, in a stable order; a
// room the client knows to be larger keeps only its count.
func TestMatrixRosterGroup(t *testing.T) {
	var order []networkid.UserID
	ensure := func(u networkid.UserID, name string) (int64, error) {
		order = append(order, u)
		return int64(len(order)), nil
	}
	p := rosterPending{ID: "!room:example.com", Title: "Climbing"}
	members := map[string]string{"@me:example.com": "Me", "@bob:example.com": "Bob", "@alice:example.com": "Alice"}
	g, err := matrixRosterGroup(p, members, 3, "@me:example.com", ensure)
	if err != nil {
		t.Fatal(err)
	}
	if !g.Complete || g.Size != 3 || len(g.Members) != 2 || order[0] != "@alice:example.com" || order[1] != "@bob:example.com" {
		t.Fatalf("group %+v order %v", g, order)
	}
	large, _ := matrixRosterGroup(p, nil, 240, "@me:example.com", ensure)
	if large.Complete || large.Size != 240 || len(large.Members) != 0 {
		t.Fatalf("large %+v", large)
	}
}
