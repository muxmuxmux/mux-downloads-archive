package api

import (
	"context"
	"testing"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
)

type selfOnlyClient struct{ bridgev2.NetworkAPI }

func (selfOnlyClient) IsThisUser(context.Context, networkid.UserID) bool { return false }

// TestLinkedInSearchKeepsPublicSlug checks that a LinkedIn search result's public profile slug
// becomes the identity's handle, so it can join the imported connection (data-exports.md "File
// imports"), and that only LinkedIn reads that scheme.
func TestLinkedInSearchKeepsPublicSlug(t *testing.T) {
	name := "Erin Example"
	resp := []*bridgev2.ResolveIdentifierResponse{{UserID: "ACoAAErin1", UserInfo: &bridgev2.UserInfo{
		Name: &name, Identifiers: []string{"linkedin:ACoAAErin1", "linkedin-public:erin-example"}}}}
	login := &bridgev2.UserLogin{Client: selfOnlyClient{}}
	es := (&bridgeTarget{network: "linkedin", bridgeID: "linkedin", login: login}).entries(resp, "search")
	if len(es) != 1 || es[0].Extra["handle"] != "erin-example" {
		t.Fatalf("entries = %+v", es)
	}
	es = (&bridgeTarget{network: "other", bridgeID: "other", login: login}).entries(resp, "search")
	if len(es) != 1 || es[0].Extra["handle"] != "" {
		t.Fatalf("other network handle = %q", es[0].Extra["handle"])
	}
}
