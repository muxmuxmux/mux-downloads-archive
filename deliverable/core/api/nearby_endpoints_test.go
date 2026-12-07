package api

import (
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"most/core/sources/bitchat"
	"most/core/store"
)

func TestNearbyEndpointsUseTheLiveExactProfileRoute(t *testing.T) {
	c, _ := newBareCore(t)
	read := func(profile string) []nearbyEndpoint {
		t.Helper()
		var endpoints []nearbyEndpoint
		if err := json.Unmarshal(call(t, c, "nearby.endpoints", map[string]any{"profile_id": profile}), &endpoints); err != nil {
			t.Fatal(err)
		}
		return endpoints
	}
	if got := read(""); len(got) != 0 {
		t.Fatalf("disabled connectors supplied endpoints: %+v", got)
	}
	call(t, c, "bitchat.configure", map[string]any{"enabled": true, "nickname": "Alice Fixture"})
	local := bitchatStatusOf(t, c)
	identity, err := bitchat.NewIdentity(nil)
	if err != nil {
		t.Fatal(err)
	}
	peer := &phonePeer{status: map[string]string{}}
	peer.Node = bitchat.NewNode(bitchat.Options{
		Identity: identity, Nickname: "Bob Fixture", Events: peer, Log: zerolog.Nop(),
		JitterMin: time.Millisecond, JitterMax: 3 * time.Millisecond,
		Send: func(_ string, frame []byte) {
			request, _ := json.Marshal(map[string]any{"method": "bitchat.rx", "params": map[string]any{
				"link": "fixture", "data": base64.StdEncoding.EncodeToString(frame),
			}})
			c.Call(request)
		},
	})
	peer.Start()
	t.Cleanup(peer.Stop)
	call(t, c, "bitchat.link_up", map[string]any{"link": "fixture", "max_frame": 512})
	peer.LinkUp("mux", 512)
	waitUntil(t, func() bool { return len(read("")) == 1 })

	key := nearbyEndpointKey{"bitchat", local.AccountID, identity.PeerID().String()}
	if got := read("")[0]; got.nearbyEndpointKey != key || got.Label != "Bob Fixture" || got.ConversationID != 0 {
		t.Fatalf("expected an exact live endpoint without a conversation: %+v", got)
	}
	var profile store.Profile
	if err := json.Unmarshal(call(t, c, "profiles.create", map[string]any{"name": "Work"}), &profile); err != nil {
		t.Fatal(err)
	}
	target := map[string]any{"profile_id": profile.ID, "network": key.Network, "account_id": key.AccountID, "id": key.ID}
	if len(read(profile.ID)) != 0 || callErr(c, "nearby.endpoint.open", target) == "" {
		t.Fatal("an account outside the active profile supplied an endpoint")
	}
	call(t, c, "profiles.set_account", map[string]any{"profile_id": profile.ID, "account_id": key.AccountID, "member": true})
	if len(read(store.GlobalProfile)) != 0 || len(read(profile.ID)) != 1 {
		t.Fatal("profile assignment did not move the live endpoint")
	}
	var firstID int64
	for range 2 {
		var conv store.Conversation
		if err := json.Unmarshal(call(t, c, "nearby.endpoint.open", target), &conv); err != nil {
			t.Fatal(err)
		}
		if conv.ID == 0 || conv.AccountID != key.AccountID || conv.Kind != "dm" || read(profile.ID)[0].ConversationID != conv.ID {
			t.Fatalf("the selected endpoint did not open its exact DM: %+v", conv)
		}
		if firstID != 0 && firstID != conv.ID {
			t.Fatal("opening the same endpoint created a second DM")
		}
		firstID = conv.ID
		if items, err := c.Store.ListItems(c.ctx, conv.ID, 0, 10); err != nil || len(items) != 0 {
			t.Fatalf("opening a nearby endpoint generated messages: %+v %v", items, err)
		}
	}
	call(t, c, "bitchat.configure", map[string]any{"enabled": false})
	if len(read(profile.ID)) != 0 || callErr(c, "nearby.endpoint.open", target) == "" {
		t.Fatal("an expired endpoint stayed available through its saved conversation")
	}
}
