package api

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"most/core/sources/localsend"
	"most/core/store"
)

// phoneDevice is a second LocalSend peer standing in for a phone running the LocalSend app, on
// loopback, with the multicast group in memory (localsend.md "Tests").
type phoneDevice struct {
	*localsend.Peer
	mu     sync.Mutex
	files  map[string][]byte
	texts  []string
	accept bool
	hold   chan localsend.Offer
}

func (p *phoneDevice) DevicesChanged() {}
func (p *phoneDevice) Offer(o localsend.Offer) {
	p.mu.Lock()
	accept, hold := p.accept, p.hold
	p.mu.Unlock()
	if hold != nil {
		hold <- o
		return
	}
	go func() { _ = p.Respond(o.ID, accept) }()
}
func (p *phoneDevice) OfferEnded(string, string) {}
func (p *phoneDevice) FileReceived(_ localsend.Offer, f localsend.FileMeta, path string) error {
	data, err := os.ReadFile(path)
	os.Remove(path)
	p.mu.Lock()
	p.files[f.FileName] = data
	p.mu.Unlock()
	return err
}
func (p *phoneDevice) TextReceived(_ localsend.Offer, _ localsend.FileMeta, text string) error {
	p.mu.Lock()
	p.texts = append(p.texts, text)
	p.mu.Unlock()
	return nil
}

func localsendStatusOf(t *testing.T, c *Core) LocalSendStatus {
	t.Helper()
	var st LocalSendStatus
	if err := json.Unmarshal(call(t, c, "localsend.status", nil), &st); err != nil {
		t.Fatal(err)
	}
	return st
}

func until(t *testing.T, what string, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if f() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func tinyPNG(t *testing.T) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 3, 2))
	img.Set(1, 1, color.RGBA{R: 200, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "beach.png")
	if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLocalSendThroughTheCore(t *testing.T) {
	c, events := newBareCore(t)
	if st := localsendStatusOf(t, c); st.Enabled || st.Running {
		t.Fatalf("LocalSend is on by default: %+v", st)
	}
	bus := localsend.NewMemoryBus()
	c.localsend.mu.Lock()
	c.localsend.options = func(o *localsend.Options) {
		o.ListenAddr = "127.0.0.1:0"
		o.Multicast = bus.Join("127.0.0.1")
	}
	c.localsend.mu.Unlock()

	// The default mode runs only while the app is on screen.
	var st LocalSendStatus
	_ = json.Unmarshal(call(t, c, "localsend.configure", map[string]any{"enabled": true, "alias": "Alice's most"}), &st)
	if !st.Enabled || st.Running || st.Mode != "open" || len(st.Fingerprint) != 64 {
		t.Fatalf("on, app in the background: %+v", st)
	}
	call(t, c, "app.visible", map[string]any{"visible": true})
	if st = localsendStatusOf(t, c); !st.Running || st.Port == 0 || st.Alias != "Alice's most" {
		t.Fatalf("on, app on screen: %+v", st)
	}

	// The phone joins the group; the two find each other.
	id, err := localsend.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	phone := &phoneDevice{files: map[string][]byte{}, accept: true}
	phone.Peer, err = localsend.NewPeer(localsend.Options{Identity: id, Alias: "Bob's phone", ListenAddr: "127.0.0.1:0",
		Multicast: bus.Join("127.0.0.1"), Events: phone, Log: zerolog.Nop()})
	if err != nil {
		t.Fatal(err)
	}
	if err = phone.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(phone.Stop)
	until(t, "the core to see the phone", func() bool {
		var res struct {
			Devices []LocalSendDevice `json:"devices"`
		}
		_ = json.Unmarshal(call(t, c, "localsend.devices", nil), &res)
		return len(res.Devices) == 1 && res.Devices[0].Fingerprint == phone.Fingerprint() && res.Devices[0].Alias == "Bob's phone"
	})
	core := localsend.Device{Fingerprint: st.Fingerprint, IP: "127.0.0.1", Port: st.Port, Protocol: "https"}

	// The phone sends a photo: nothing lands before the user's Accept.
	sent := make(chan error, 1)
	go func() {
		_, err := phone.Send(context.Background(), core, []localsend.OutFile{{ID: "p", Name: "beach.png", Mime: "image/png", Path: tinyPNG(t)}}, "", nil)
		sent <- err
	}()
	var offerID string
	var offeredConversation int64
	until(t, "the offer event", func() bool {
		for _, e := range events() {
			if e["type"] == "localsend.offer" {
				o := e["offer"].(map[string]any)
				offerID, _ = o["id"].(string)
				if id, ok := o["conversation_id"].(float64); ok {
					offeredConversation = int64(id)
				}
				return o["device"].(map[string]any)["alias"] == "Bob's phone" && offeredConversation > 0 && o["files"] == nil
			}
		}
		return false
	})
	chatState := func(id int64, profile string) localsendChatState {
		t.Helper()
		var state localsendChatState
		if err := json.Unmarshal(call(t, c, "localsend.chat_state", map[string]any{
			"conversation_id": id, "profile_id": profile,
		}), &state); err != nil {
			t.Fatal(err)
		}
		return state
	}
	offer := chatState(offeredConversation, store.EverythingProfile).Offer
	if offer == nil || offer.ID != offerID || !offer.Verified || len(offer.Files) != 1 || offer.Files[0].Name != "beach.png" {
		t.Fatalf("waiting offer: %+v", offer)
	}
	reply := func(conversation int64, profile, id string, accept bool) map[string]any {
		return map[string]any{"conversation_id": conversation, "profile_id": profile, "offer_id": id, "accept": accept}
	}
	if msg := callErr(c, "localsend.respond", reply(offeredConversation, "other-profile", offerID, true)); msg == "" {
		t.Fatal("an out-of-profile offer was accepted")
	}
	_, scopedInbox := c.localsendPeer()
	otherConversation, _, err := scopedInbox.Conversation(c.ctx, localsend.Device{Fingerprint: "ANOTHER", Alias: "Another device"})
	if err != nil {
		t.Fatal(err)
	}
	if chatState(otherConversation, store.EverythingProfile).Offer != nil ||
		callErr(c, "localsend.respond", reply(otherConversation, store.EverythingProfile, offerID, true)) == "" {
		t.Fatal("an unrelated LocalSend chat had access to the offer")
	}
	var n int
	_ = c.Store.DB.QueryRow(`SELECT COUNT(*) FROM most_item WHERE account_id = ?`, st.AccountID).Scan(&n)
	if n != 0 {
		t.Fatal("an item landed before Accept")
	}
	call(t, c, "localsend.respond", reply(offeredConversation, store.EverythingProfile, offerID, true))
	if callErr(c, "localsend.respond", reply(offeredConversation, store.EverythingProfile, offerID, false)) == "" {
		t.Fatal("a second decision was accepted for the same offer")
	}
	if err = <-sent; err != nil {
		t.Fatal(err)
	}

	// The photo is a file bubble in the phone's own thread, with its blob.
	var convID int64
	var title, payload, blob string
	err = c.Store.DB.QueryRow(`SELECT c.id, c.title, i.payload, i.blob_ref FROM most_item i JOIN most_conversation c ON c.id = i.conversation_id
		WHERE i.account_id = ? AND i.from_me = 0`, st.AccountID).Scan(&convID, &title, &payload, &blob)
	if err != nil {
		t.Fatal(err)
	}
	var content struct {
		MsgType string `json:"msgtype"`
		URL     string `json:"url"`
		Info    struct {
			Mime string `json:"mimetype"`
			W    int    `json:"w"`
			H    int    `json:"h"`
		} `json:"info"`
	}
	_ = json.Unmarshal([]byte(payload), &content)
	if conv, err := c.Store.GetConversation(c.ctx, convID); err == nil && conv != nil {
		title = conv.Title
	}
	if title != "Bob's phone" || content.MsgType != "m.image" || content.Info.W != 3 || content.Info.H != 2 || blob == "" {
		t.Fatalf("thread %q, content %s", title, payload)
	}
	if path, err := c.blobs.PathFor(c.blobs.URI(blob)); err != nil || path == "" {
		t.Fatalf("blob: %v", err)
	}

	// A declined offer leaves nothing behind.
	go func() {
		_, err := phone.Send(context.Background(), core, []localsend.OutFile{{ID: "q", Name: "other.png", Mime: "image/png", Path: tinyPNG(t)}}, "", nil)
		sent <- err
	}()
	until(t, "the second offer", func() bool {
		offer = chatState(convID, store.EverythingProfile).Offer
		return offer != nil && offer.ID != offerID
	})
	call(t, c, "localsend.respond", reply(convID, store.EverythingProfile, offer.ID, false))
	if err = <-sent; err == nil {
		t.Fatal("a declined send succeeded")
	}
	_ = c.Store.DB.QueryRow(`SELECT COUNT(*) FROM most_item WHERE account_id = ?`, st.AccountID).Scan(&n)
	if n != 1 {
		t.Fatalf("%d items after a decline", n)
	}

	// The composer sends a file and a line of text back to the phone's thread.
	var f struct {
		Media *struct {
			Kinds map[string]any `json:"kinds"`
		} `json:"media"`
		Unavailable string `json:"unavailable_reason"`
	}
	_ = json.Unmarshal(call(t, c, "channel.features", map[string]any{"conversation_id": convID}), &f)
	if f.Media == nil || f.Media.Kinds["file"] == nil || f.Media.Kinds["image"] == nil || f.Unavailable != "" {
		t.Fatalf("features of a device's thread: %+v", f)
	}
	doc := filepath.Join(t.TempDir(), "plan.txt")
	_ = os.WriteFile(doc, []byte("meet at noon"), 0o600)
	call(t, c, "channel.send_media", map[string]any{"conversation_id": convID, "kind": "file", "path": doc, "mime": "text/plain", "name": "plan.txt"})
	until(t, "the phone to get the file", func() bool {
		phone.mu.Lock()
		defer phone.mu.Unlock()
		return string(phone.files["plan.txt"]) == "meet at noon"
	})
	until(t, "the send to finish", func() bool {
		c.localsend.mu.Lock()
		defer c.localsend.mu.Unlock()
		for _, send := range c.localsend.sends {
			return len(c.localsend.sends) == 1 && send.info.State == "sent"
		}
		return false
	})
	call(t, c, "channel.send", map[string]any{"conversation_id": convID, "text": "On my way"})
	until(t, "the phone to get the text", func() bool {
		phone.mu.Lock()
		defer phone.mu.Unlock()
		return len(phone.texts) == 1 && phone.texts[0] == "On my way"
	})
	// The phone is mux, whose Accept is its user's tap: both items are Seen (localsend.md
	// "Acknowledgement").
	until(t, "both sent items to be marked seen", func() bool {
		var pending int
		_ = c.Store.DB.QueryRow(`SELECT COUNT(*) FROM most_item WHERE conversation_id = ? AND from_me = 1 AND send_status <> 'read'`, convID).Scan(&pending)
		var mine int
		_ = c.Store.DB.QueryRow(`SELECT COUNT(*) FROM most_item WHERE conversation_id = ? AND from_me = 1`, convID).Scan(&mine)
		return mine == 2 && pending == 0
	})

	// Occupy the receiver independently of the Core's queue, so the first send
	// gets the same explicit prepare-upload conflict as a stock LocalSend peer.
	held := make(chan localsend.Offer, 4)
	phone.mu.Lock()
	phone.hold = held
	phone.mu.Unlock()
	nextOffer := func() localsend.Offer {
		t.Helper()
		select {
		case offer := <-held:
			return offer
		case <-time.After(15 * time.Second):
			t.Fatal("no offer reached the receiver")
			return localsend.Offer{}
		}
	}
	thirdID, err := localsend.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	third, err := localsend.NewPeer(localsend.Options{Identity: thirdID, Alias: "Charlie", Log: zerolog.Nop()})
	if err != nil {
		t.Fatal(err)
	}
	block := "occupied"
	blockCtx, blockCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer blockCancel()
	blocked := make(chan error, 1)
	go func() {
		_, err := third.Send(blockCtx, localsend.Device{Fingerprint: phone.Fingerprint(), IP: "127.0.0.1", Port: phone.Port(), Protocol: "https"},
			[]localsend.OutFile{{ID: "1", Name: "block.txt", Text: &block}}, "", nil)
		blocked <- err
	}()
	blocker := nextOffer()
	sendText := func(text string) LocalSendTransfer {
		t.Helper()
		var transfer LocalSendTransfer
		if err := json.Unmarshal(call(t, c, "localsend.send", map[string]any{"conversation_id": convID, "text": text}), &transfer); err != nil {
			t.Fatal(err)
		}
		return transfer
	}
	waitState := func(id, state string) {
		t.Helper()
		until(t, state, func() bool {
			c.localsend.mu.Lock()
			defer c.localsend.mu.Unlock()
			return c.localsend.sends[id].info.State == state
		})
	}
	first := sendText("first")
	waitState(first.ID, "receiver_busy")
	skipped := sendText("cancel this")
	second := sendText("second")
	waitState(second.ID, "queued")
	call(t, c, "localsend.cancel", map[string]any{"transfer_id": skipped.ID, "conversation_id": convID, "profile_id": store.EverythingProfile})
	waitState(skipped.ID, "cancelled")
	if err := phone.Respond(blocker.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := <-blocked; err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"first", "second"} {
		offer := nextOffer()
		if got := offer.Files[0].Preview; got == nil || *got != want {
			t.Fatalf("expected next offer %q, got %+v", want, offer.Files)
		}
		if err := phone.Respond(offer.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	waitState(first.ID, "sent")
	waitState(second.ID, "sent")
	phone.mu.Lock()
	gotTexts := append([]string(nil), phone.texts...)
	phone.hold = nil
	phone.mu.Unlock()
	wantTexts := []string{"On my way", "occupied", "first", "second"}
	if !slices.Equal(gotTexts, wantTexts) {
		t.Fatalf("received %q, want %q", gotTexts, wantTexts)
	}

	// A declined send marks the item failed with the reason.
	phone.mu.Lock()
	phone.accept = false
	phone.mu.Unlock()
	call(t, c, "channel.send", map[string]any{"conversation_id": convID, "text": "Still there?"})
	until(t, "the declined item", func() bool {
		var errMsg string
		_ = c.Store.DB.QueryRow(`SELECT send_error FROM most_item WHERE conversation_id = ? AND summary = 'Still there?' AND send_status = 'failed'`, convID).Scan(&errMsg)
		return errMsg == "Declined on Bob's phone"
	})

	// Off with the app in the background in the default mode, once the nearby grace ends (here Off);
	// the account stays.
	call(t, c, "battery.set", map[string]any{"nearby_minutes": 0})
	call(t, c, "app.visible", map[string]any{"visible": false})
	if st = localsendStatusOf(t, c); st.Running || !st.Enabled {
		t.Fatalf("app in the background: %+v", st)
	}
	offline := chatSendItem(t, c, "channel.send", map[string]any{"conversation_id": convID, "text": "Saved while offline"})
	if offline.SendStatus != "failed" || !offline.CanRetrySend || offline.Summary != "Saved while offline" {
		t.Fatalf("offline send was not saved: %+v", offline)
	}
	chatSendItem(t, c, "channel.send", map[string]any{"conversation_id": convID, "text": "Next offline message"})
	item, err := c.Store.GetItem(c.ctx, offline.ID)
	if err != nil || item == nil || item.Summary != offline.Summary || !item.CanRetrySend {
		t.Fatalf("a later send replaced the failure: %+v, %v", item, err)
	}
	phone.mu.Lock()
	phone.accept = true
	phone.mu.Unlock()
	call(t, c, "app.visible", map[string]any{"visible": true})
	until(t, "the local peer after reconnect", func() bool {
		peer, _ := c.localsendPeer()
		if peer == nil {
			return false
		}
		_, ok := peer.Device(phone.Fingerprint())
		return ok
	})
	retry := map[string]any{"conversation_id": convID, "item_id": offline.ID}
	chatSendItem(t, c, "channel.retry_send", retry)
	chatSendItem(t, c, "channel.retry_send", retry)
	until(t, "the same LocalSend row succeeds", func() bool {
		got, err := c.Store.GetItem(c.ctx, offline.ID)
		return err == nil && got != nil && got.SendStatus == "read" && got.NativeID != offline.NativeID
	})

	// A new, certificate-authenticated alias updates the same chat and contact, while its
	// independently reviewed alias and previous transfer remain intact.
	if err := c.Store.SetLocalSendTrust(c.ctx, st.Fingerprint, phone.Fingerprint(), "Reviewed phone"); err != nil {
		t.Fatal(err)
	}
	phone.SetAlias("Renamed phone")
	phone.Announce()
	until(t, "renamed LocalSend chat and automatic contact", func() bool {
		conv, _ := c.Store.GetConversation(c.ctx, convID)
		return conv != nil && conv.Title == "Renamed phone" && conv.ThreadPersonID != nil &&
			personDisplayName(t, c, *conv.ThreadPersonID) == "Renamed phone"
	})
	conv, _ := c.Store.GetConversation(c.ctx, convID)
	if _, err := c.people.SetPersonName(c.ctx, *conv.ThreadPersonID, "Custom name", 0); err != nil {
		t.Fatal(err)
	}
	phone.SetAlias("New phone alias")
	phone.Announce()
	until(t, "second LocalSend rename", func() bool {
		conv, _ := c.Store.GetConversation(c.ctx, convID)
		return conv != nil && conv.Title == "New phone alias"
	})
	if name := personDisplayName(t, c, *conv.ThreadPersonID); name != "Custom name" {
		t.Fatalf("renamed custom contact to %q", name)
	}
	routes := c.nearbyRoutes(nil, true)
	if len(routes) != 1 || routes[0].Label != "New phone alias" || routes[0].nativeID != conv.NativeID {
		t.Fatalf("renamed endpoint lost exact route: %+v", routes)
	}
	if reviewed, err := c.Store.LocalSendTrust(c.ctx, st.Fingerprint, phone.Fingerprint()); err != nil || reviewed != "Reviewed phone" {
		t.Fatalf("stored reviewed alias changed: %q, %v", reviewed, err)
	}
	if item, err := c.Store.GetItem(c.ctx, offline.ID); err != nil || item == nil || item.ConversationID != convID {
		t.Fatalf("existing history changed: %v, %v", item, err)
	}

	// A persisted pending item from an interrupted Core is failed on startup, never replayed.
	_, inbox := c.localsendPeer()
	native := inbox.ItemID("interrupted", "text")
	if _, err := inbox.Outgoing(c.ctx, convID, native, localsendTextContent("interrupted"), time.Now(), "pending"); err != nil {
		t.Fatal(err)
	}
	c.startLocalSend()
	var status, sendError string
	err = c.Store.DB.QueryRow(`SELECT send_status, send_error FROM most_item WHERE native_id = ?`, native).Scan(&status, &sendError)
	if err != nil || status != "failed" || sendError != "Interrupted; check the chat before retrying" {
		t.Fatalf("interrupted send status: %s, %s, %v", status, sendError, err)
	}
}

func personDisplayName(t *testing.T, c *Core, personID int64) string {
	t.Helper()
	var name string
	if err := c.Store.DB.QueryRowContext(c.ctx, `SELECT display_name FROM most_person WHERE id = ?`, personID).Scan(&name); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestLocalSendNeedsTheDeviceNearby(t *testing.T) {
	c, _ := newBareCore(t)
	bus := localsend.NewMemoryBus()
	c.localsend.mu.Lock()
	c.localsend.options = func(o *localsend.Options) {
		o.ListenAddr = "127.0.0.1:0"
		o.Multicast = bus.Join("127.0.0.1")
	}
	c.localsend.mu.Unlock()
	call(t, c, "localsend.configure", map[string]any{"enabled": true, "mode": "always"})
	if st := localsendStatusOf(t, c); !st.Running || st.Alias == "" {
		t.Fatalf("always mode: %+v", st)
	}
	if msg := callErr(c, "localsend.send", map[string]any{"fingerprint": "00", "text": "hi"}); msg != "The device is not nearby right now" {
		t.Fatalf("send to an unknown device: %q", msg)
	}
	// A recipient that was selected in the share picker can go offline before confirmation.
	fingerprint := strings.Repeat("AB", 32)
	var transfer LocalSendTransfer
	if err := json.Unmarshal(call(t, c, "localsend.send", map[string]any{
		"fingerprint": fingerprint, "picked_alias": "Laptop", "text": "share to an offline peer",
	}), &transfer); err != nil {
		t.Fatal(err)
	}
	items, err := c.Store.ListItems(c.ctx, transfer.ConversationID, 0, 5)
	if err != nil || transfer.State != "failed" || len(items) != 1 || !items[0].CanRetrySend ||
		items[0].SendStatus != "failed" || !strings.Contains(items[0].SendError, "not nearby") {
		t.Fatalf("offline share did not open a failed conversation row: %+v, %+v, %v", transfer, items, err)
	}
	if route, err := c.Store.ChatSendRoute(c.ctx, items[0].ID); err != nil || route == nil || route.TargetKey != fingerprint {
		t.Fatalf("offline share lost its exact destination: %+v, %v", route, err)
	}
	if msg := callErr(c, "localsend.respond", map[string]any{"offer_id": "nope", "accept": true}); msg == "" {
		t.Fatal("an unknown offer took an answer")
	}
}

func TestLocalSendChatPINScope(t *testing.T) {
	c, _ := newBareCore(t)
	bus := localsend.NewMemoryBus()
	c.localsend.options = func(o *localsend.Options) {
		o.ListenAddr = "127.0.0.1:0"
		o.Multicast = bus.Join("127.0.0.1")
	}
	call(t, c, "localsend.configure", map[string]any{"enabled": true, "mode": "always"})
	id, err := localsend.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	phone := &phoneDevice{accept: true}
	phone.Peer, err = localsend.NewPeer(localsend.Options{
		Identity: id, Alias: "Bob", ListenAddr: "127.0.0.1:0", Multicast: bus.Join("127.0.0.1"),
		Events: phone, Log: zerolog.Nop(), PIN: "1234",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := phone.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(phone.Stop)
	peer, inbox := c.localsendPeer()
	var device localsend.Device
	until(t, "the PIN-protected peer to be discovered", func() bool {
		var ok bool
		device, ok = peer.Device(id.Fingerprint())
		return ok
	})
	chat, _, err := inbox.Conversation(c.ctx, device)
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := inbox.Conversation(c.ctx, localsend.Device{Fingerprint: "ANOTHER", Alias: "Another device"})
	if err != nil {
		t.Fatal(err)
	}
	var transfer LocalSendTransfer
	raw := call(t, c, "localsend.send", map[string]any{"conversation_id": chat, "text": "synthetic PIN transfer"})
	if err := json.Unmarshal(raw, &transfer); err != nil {
		t.Fatal(err)
	}
	pinState := func(generation int) LocalSendTransfer {
		t.Helper()
		var out localsendChatState
		until(t, "scoped PIN request", func() bool {
			raw := call(t, c, "localsend.chat_state", map[string]any{"conversation_id": chat, "profile_id": store.EverythingProfile})
			if err := json.Unmarshal(raw, &out); err != nil {
				t.Fatal(err)
			}
			return len(out.Transfers) == 1 && out.Transfers[0].State == "pin_required" && out.Transfers[0].PINGeneration == generation
		})
		return out.Transfers[0]
	}
	answer := func(conversation int64, profile string, generation int, pin string) map[string]any {
		return map[string]any{"conversation_id": conversation, "profile_id": profile, "transfer_id": transfer.ID, "pin_generation": generation, "pin": pin}
	}
	pinState(1)
	if callErr(c, "localsend.pin", answer(other, store.EverythingProfile, 1, "1234")) == "" ||
		callErr(c, "localsend.pin", answer(chat, "other-profile", 1, "1234")) == "" {
		t.Fatal("PIN submitted outside the exact chat or profile")
	}
	call(t, c, "localsend.pin", answer(chat, store.EverythingProfile, 1, "9999"))
	if next := pinState(2); !next.WrongPIN {
		t.Fatal("wrong-PIN feedback missing")
	}
	if callErr(c, "localsend.pin", answer(chat, store.EverythingProfile, 1, "1234")) == "" {
		t.Fatal("an old PIN prompt submitted a new answer")
	}
	call(t, c, "localsend.pin", answer(chat, store.EverythingProfile, 2, "1234"))
	until(t, "the PIN transfer to complete", func() bool {
		phone.mu.Lock()
		defer phone.mu.Unlock()
		return slices.Equal(phone.texts, []string{"synthetic PIN transfer"})
	})
}

func TestLocalSendRefusedConnectionIsARetryableFailure(t *testing.T) {
	c, _ := newBareCore(t)
	bus := localsend.NewMemoryBus()
	c.localsend.mu.Lock()
	c.localsend.options = func(o *localsend.Options) {
		o.ListenAddr = "127.0.0.1:0"
		o.Multicast = bus.Join("127.0.0.1")
	}
	c.localsend.mu.Unlock()
	call(t, c, "localsend.configure", map[string]any{"enabled": true, "mode": "always"})
	id, err := localsend.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	phone := &phoneDevice{files: map[string][]byte{}, accept: true}
	phone.Peer, err = localsend.NewPeer(localsend.Options{Identity: id, Alias: "Bob's phone", ListenAddr: "127.0.0.1:0",
		Multicast: bus.Join("127.0.0.1"), Events: phone, Log: zerolog.Nop()})
	if err != nil {
		t.Fatal(err)
	}
	if err = phone.Start(); err != nil {
		t.Fatal(err)
	}
	running, _ := c.localsendPeer()
	until(t, "the core to see the phone", func() bool {
		_, ok := running.Device(phone.Fingerprint())
		return ok
	})
	// LocalSend closes on the phone; the core still lists it until discovery expires.
	phone.Stop()
	if _, ok := running.Device(phone.Fingerprint()); !ok {
		t.Skip("the stopped phone left the device list at once")
	}
	var transfer LocalSendTransfer
	if err := json.Unmarshal(call(t, c, "localsend.send", map[string]any{"fingerprint": phone.Fingerprint(), "text": "hello"}), &transfer); err != nil {
		t.Fatal(err)
	}
	var item *store.Item
	until(t, "the refused send to fail", func() bool {
		items, err := c.Store.ListItems(c.ctx, transfer.ConversationID, 0, 5)
		if err != nil || len(items) != 1 || items[0].SendStatus == "pending" {
			return false
		}
		item = items[0]
		return true
	})
	if item.SendStatus != "failed" || !item.CanRetrySend ||
		item.SendError != "Device not reachable — LocalSend isn’t running or is on another network" {
		t.Fatalf("refused send: status %q, retry %v, error %q", item.SendStatus, item.CanRetrySend, item.SendError)
	}
}

// A peer restarted after the app left and returned the screen keeps the Wi-Fi link Android
// already reported, even if Android does not send it again (localsend.md "Self-healing").
func TestLocalSendRestartReusesAndroidLink(t *testing.T) {
	c, _ := newBareCore(t)
	bus := localsend.NewMemoryBus()
	c.localsend.mu.Lock()
	c.localsend.options = func(o *localsend.Options) {
		o.ListenAddr = "127.0.0.1:0"
		o.Multicast = bus.Join("127.0.0.1")
		o.ManagedLink = true
		o.ScanHosts = func() []string { return nil }
	}
	c.localsend.mu.Unlock()
	call(t, c, "localsend.configure", map[string]any{"enabled": true, "alias": "Alice's most"})
	call(t, c, "app.visible", map[string]any{"visible": true})
	if st := localsendStatusOf(t, c); !st.Running || st.Link {
		t.Fatalf("running without a link: %+v", st)
	}
	call(t, c, "localsend.link", map[string]any{"interface": "fixture0", "index": 1, "network": 7, "ipv4": "192.0.2.10/24"})
	if st := localsendStatusOf(t, c); !st.Link {
		t.Fatalf("link not applied: %+v", st)
	}
	c.localsendSetVisible(false)
	if st := localsendStatusOf(t, c); st.Running {
		t.Fatalf("still running off screen: %+v", st)
	}
	c.localsendSetVisible(true)
	st := localsendStatusOf(t, c)
	if !st.Running || !st.Link {
		t.Fatalf("restarted peer lost the Wi-Fi link: %+v", st)
	}
	var disc localsend.DiscoveryStatus
	_ = json.Unmarshal(call(t, c, "localsend.discovery", nil), &disc)
	if disc.Interface != "fixture0" {
		t.Fatalf("restarted peer discovery: %+v", disc)
	}
	// Losing Wi-Fi is remembered too, so a later start waits for the next link.
	call(t, c, "localsend.link", map[string]any{})
	c.localsendSetVisible(false)
	c.localsendSetVisible(true)
	if st := localsendStatusOf(t, c); st.Link {
		t.Fatalf("restarted with a lost link: %+v", st)
	}
}
