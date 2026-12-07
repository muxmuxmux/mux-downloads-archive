package api

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/rs/zerolog"

	"most/core/sources/kdeconnect"
	"most/core/sources/localsend"
	"most/core/store"
)

func TestMeMultiSendRetainsExactNearbyRoutes(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	me := canonicalNearbyTestSelf(t, c)
	bus := localsend.NewMemoryBus()
	c.localsend.options = func(o *localsend.Options) {
		o.ListenAddr = "127.0.0.1:0"
		o.Multicast = bus.Join("127.0.0.1")
	}
	call(t, c, "localsend.configure", map[string]any{"enabled": true})
	call(t, c, "app.visible", map[string]any{"visible": true})
	identity, err := localsend.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	phone := &phoneDevice{files: map[string][]byte{}, accept: true}
	phone.Peer, err = localsend.NewPeer(localsend.Options{Identity: identity, Alias: "Example phone", ListenAddr: "127.0.0.1:0",
		Multicast: bus.Join("127.0.0.1"), Events: phone, Log: zerolog.Nop()})
	if err != nil {
		t.Fatal(err)
	}
	if err := phone.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(phone.Stop)
	running, localInbox := c.localsendPeer()
	until(t, "the selected LocalSend device to be visible", func() bool {
		_, found := running.Device(phone.Fingerprint())
		return found
	})
	localChat, localPeer, err := localInbox.Conversation(ctx, localsend.Device{Fingerprint: phone.Fingerprint(), Alias: "Example phone"})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Store.SetLocalSendTrust(ctx, running.Fingerprint(), phone.Fingerprint(), "Example phone"); err != nil {
		t.Fatal(err)
	}
	localKDE, err := kdeconnect.NewIdentity(nil)
	if err != nil {
		t.Fatal(err)
	}
	laptopIdentity, err := kdeconnect.NewIdentity(nil)
	if err != nil {
		t.Fatal(err)
	}
	kdeAccount := kdeconnect.AccountID(localKDE.DeviceID)
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: kdeAccount, Kind: "chat", Network: kdeconnect.Network, LoginID: localKDE.DeviceID}); err != nil {
		t.Fatal(err)
	}
	c.kdeconnect.mu.Lock()
	c.kdeconnect.id = localKDE
	c.kdeconnect.cfg.Trusted = []kdeconnect.TrustedDevice{{ID: laptopIdentity.DeviceID, Name: "Example laptop", Cert: laptopIdentity.CertDER()}}
	err = c.kdeconnectSaveLocked()
	c.kdeconnect.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	c.kdeconnect.loopback = true
	call(t, c, "kdeconnect.configure", map[string]any{"enabled": true})
	laptop := &laptop{files: map[string][]byte{}}
	laptop.Node, err = kdeconnect.NewNode(kdeconnect.Options{
		Identity: laptopIdentity, Name: "Example laptop", DeviceType: "laptop", Events: laptop, Log: zerolog.Nop(), Loopback: true,
		Trusted: []kdeconnect.TrustedDevice{{ID: localKDE.DeviceID, Name: "Example local", Cert: localKDE.CertDER()}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := laptop.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(laptop.Stop)
	kdeNode, _ := c.kdeconnectNode()
	if err := kdeNode.AnnounceTo(laptop.UDPAddr()); err != nil {
		t.Fatal(err)
	}
	until(t, "the exact paired laptop to be reachable", func() bool {
		device, ok := kdeNode.Device(laptopIdentity.DeviceID)
		return ok && device.Paired && device.Reachable
	})
	kdeInbox := kdeconnect.Inbox{AccountID: kdeAccount, Store: c.Store}
	kdeDevice := kdeconnect.Device{ID: laptopIdentity.DeviceID, Name: "Example laptop", Paired: true, Fingerprint: kdeconnect.CertFingerprint(laptopIdentity.CertDER())}
	kdeChat, err := kdeInbox.Conversation(ctx, kdeDevice)
	if err != nil {
		t.Fatal(err)
	}
	kdePeer, err := kdeInbox.Identity(ctx, kdeDevice)
	if err != nil {
		t.Fatal(err)
	}
	for _, route := range [][2]int64{{localChat, localPeer}, {kdeChat, kdePeer}} {
		call(t, c, "nearby.contact_self", map[string]any{"conversation_id": route[0], "identity_id": route[1], "mine": true})
	}
	p := personMultiSendParams{PersonID: me, ProfileID: store.EverythingProfile, Text: "Synthetic multi-send", RequestID: uuid.NewString()}
	var options personMultiSendPreview
	if err := json.Unmarshal(call(t, c, "person.multi_send_routes", p), &options); err != nil || len(options.Routes) != 2 {
		t.Fatalf("Me routes: %+v, %v", options, err)
	}
	for _, r := range options.Routes {
		if (r.ConversationID != localChat || r.AccountID != localInbox.AccountID) &&
			(r.ConversationID != kdeChat || r.AccountID != kdeAccount) {
			t.Fatalf("wrong exact route: %+v", r)
		}
		p.RouteIDs = append(p.RouteIDs, r.RouteID)
	}
	meThread := store.PersonThreadID(me)
	call(t, c, "draft.set", map[string]any{"thread_id": meThread, "text": p.Text + "\n"})
	var result store.PersonMultiSend
	if err := json.Unmarshal(call(t, c, "person.multi_send_send", p), &result); err != nil || result.ID == 0 {
		t.Fatalf("could not send from Me: %+v, %v", result, err)
	}
	// The Inbox shows the send, not its text as a draft, while the routes are still in flight.
	if got := string(call(t, c, "draft.get", map[string]any{"thread_id": meThread})); got != `{"text":""}` {
		t.Fatalf("Me draft after submitting = %s", got)
	}
	until(t, "text on only the selected LocalSend peer", func() bool {
		phone.mu.Lock()
		defer phone.mu.Unlock()
		return slices.Equal(phone.texts, []string{p.Text})
	})
	until(t, "text on the selected KDE Connect peer", func() bool {
		return laptop.has(func() bool { return slices.Equal(laptop.texts, []string{p.Text}) })
	})
	until(t, "both accepted source items on their original conversations", func() bool {
		dispatch, err := c.Store.GetBroadcast(ctx, result.ID)
		if err != nil {
			t.Fatal(err)
		}
		sent := func(conversation int64, account, status string) bool {
			return slices.ContainsFunc(dispatch.Recipients, func(r *store.BroadcastRecipient) bool {
				return r.ConversationID == conversation && r.FrozenAccountID == account && r.ItemNativeID != "" && r.ItemStatus == status
			})
		}
		// The LocalSend peer is mux, whose Accept is its user's tap (localsend.md "Acknowledgement");
		// KDE Connect text has no acknowledgement (kdeconnect.md "What the user sees").
		return sent(localChat, localInbox.AccountID, "read") && sent(kdeChat, kdeAccount, "sent")
	})
	call(t, c, "nearby.contact_self", map[string]any{"conversation_id": kdeChat, "identity_id": kdePeer, "mine": false})
	p.RequestID = uuid.NewString()
	if msg := callErr(c, "person.multi_send_send", p); msg == "" {
		t.Fatal("stale selection still offered the device after unmarking")
	}
}
