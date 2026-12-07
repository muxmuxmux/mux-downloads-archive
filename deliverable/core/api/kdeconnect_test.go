package api

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"most/core/sources/kdeconnect"
	"most/core/store"
)

// laptop is a KDE Connect node standing in for a computer, over loopback.
type laptop struct {
	*kdeconnect.Node
	mu    sync.Mutex
	texts []string
	pings []string
	files map[string][]byte
	asked []kdeconnect.Device
}

func (l *laptop) DevicesChanged() {}
func (l *laptop) PairRequested(d kdeconnect.Device) {
	l.mu.Lock()
	l.asked = append(l.asked, d)
	l.mu.Unlock()
}
func (l *laptop) Paired(kdeconnect.TrustedDevice)                             {}
func (l *laptop) Unpaired(kdeconnect.Device)                                  {}
func (l *laptop) PairFailed(kdeconnect.Device, string)                        {}
func (l *laptop) URL(kdeconnect.Device, string)                               {}
func (l *laptop) Notification(kdeconnect.Device, kdeconnect.NotificationBody) {}
func (l *laptop) Notice(kdeconnect.Device, string)                            {}
func (l *laptop) Ping(_ kdeconnect.Device, m string) {
	l.mu.Lock()
	l.pings = append(l.pings, m)
	l.mu.Unlock()
}
func (l *laptop) Text(_ kdeconnect.Device, t string) {
	l.mu.Lock()
	l.texts = append(l.texts, t)
	l.mu.Unlock()
}
func (l *laptop) File(_ kdeconnect.Device, f kdeconnect.IncomingFile, r io.Reader) error {
	b, err := io.ReadAll(r)
	l.mu.Lock()
	l.files[f.Name] = b
	l.mu.Unlock()
	return err
}

func (l *laptop) has(f func() bool) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return f()
}

func kdeconnectStatusOf(t *testing.T, c *Core) KDEConnectStatus {
	t.Helper()
	var st KDEConnectStatus
	if err := json.Unmarshal(call(t, c, "kdeconnect.status", nil), &st); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestKDEConnectThroughTheCore(t *testing.T) {
	c, events := newBareCore(t)
	c.kdeconnect.loopback = true
	if st := kdeconnectStatusOf(t, c); st.Enabled || st.Running || st.Mode != "open" || st.Name != "mux" {
		t.Fatalf("KDE Connect is on by default: %+v", st)
	}
	if msg := callErr(c, "kdeconnect.configure", map[string]any{"name": "..."}); msg == "" {
		t.Fatal("a name of stripped characters was accepted")
	}

	// Only while open: on, but listening only once the app is on screen.
	var st KDEConnectStatus
	_ = json.Unmarshal(call(t, c, "kdeconnect.configure", map[string]any{"enabled": true, "name": "Phone most"}), &st)
	if !st.Enabled || st.Running {
		t.Fatalf("status before the app is visible: %+v", st)
	}
	call(t, c, "app.visible", map[string]bool{"visible": true})
	if st = kdeconnectStatusOf(t, c); !st.Running || len(st.DeviceID) != 32 {
		t.Fatalf("not running on screen: %+v", st)
	}
	acc, err := c.Store.GetAccount(c.ctx, kdeconnect.AccountID(st.DeviceID))
	if err != nil || acc == nil || acc.Network != "kdeconnect" || acc.RemoteName != "Phone most" || acc.Kind != "chat" {
		t.Fatalf("account %+v, %v", acc, err)
	}

	// The laptop hears the phone's announcement and connects; it asks to pair.
	id, _ := kdeconnect.NewIdentity(nil)
	lap := &laptop{files: map[string][]byte{}}
	lap.Node, err = kdeconnect.NewNode(kdeconnect.Options{Identity: id, Name: "Laptop", DeviceType: "laptop", Events: lap,
		Log: zerolog.Nop(), Loopback: true})
	if err != nil {
		t.Fatal(err)
	}
	if err = lap.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lap.Stop)
	node, _ := c.kdeconnectNode()
	if err = node.AnnounceTo(lap.UDPAddr()); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { d, ok := lap.Device(st.DeviceID); return ok && d.Reachable })
	if err = lap.RequestPair(st.DeviceID); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool {
		for _, e := range events() {
			if e["type"] == "item.added" {
				if item, ok := e["item"].(map[string]any); ok && item["event_type"] == kdeconnect.PairRequestEvent {
					return true
				}
			}
		}
		return false
	})
	st = kdeconnectStatusOf(t, c)
	lapView, _ := lap.Device(st.DeviceID)
	if len(st.Devices) != 1 || st.Devices[0].State != kdeconnect.PairRequestedByPeer ||
		st.Devices[0].VerificationKey != lapView.VerificationKey || st.Devices[0].Name != "Laptop" {
		t.Fatalf("devices %+v, laptop key %q", st.Devices, lapView.VerificationKey)
	}
	// The unpaired device has a request item, but has not gained an identity or send route.
	in := &kdeconnect.Inbox{AccountID: acc.ID, Store: c.Store}
	convID, _, err := c.Store.ConversationIDByNativeID(c.ctx, in.ConversationID(id.DeviceID))
	if err != nil || convID == 0 {
		t.Fatalf("request conversation: %d, %v", convID, err)
	}
	pending, _ := c.Store.GetConversation(c.ctx, convID)
	items, _ := c.Store.ListItems(c.ctx, convID, 0, 10)
	if pending.ThreadPersonID != nil || len(items) != 1 || items[0].SenderIdentityID != nil || items[0].EventType != kdeconnect.PairRequestEvent {
		t.Fatalf("request attached unverified identity or lost its item: %+v", pending)
	}
	request, ok := in.RequestForItem(items[0], pending, st.Devices[0].RequestID)
	if !ok || request.Key != lapView.VerificationKey || request.ExpiresAt <= c.now().UnixMilli() {
		t.Fatal("missing exact live request")
	}
	var unrelated store.Profile
	_ = json.Unmarshal(call(t, c, "profiles.create", map[string]any{"name": "Unrelated"}), &unrelated)
	args := map[string]any{"item_id": items[0].ID, "conversation_id": convID, "profile_id": unrelated.ID, "request_id": request.RequestID, "answer": "accept"}
	if callErr(c, "kdeconnect.pair.respond", args) == "" {
		t.Fatal("accepted in an unrelated profile")
	}
	args["profile_id"] = ""
	if result := call(t, c, "kdeconnect.pair.respond", args); string(result) != `"accepted"` {
		t.Fatalf("response %s", result)
	}
	if callErr(c, "kdeconnect.pair.respond", args) == "" {
		t.Fatal("accepted the same recorded request twice")
	}
	settled, _ := c.Store.GetItem(c.ctx, items[0].ID)
	if err := json.Unmarshal(settled.Payload, &request); err != nil || request.State != "accepted" {
		t.Fatalf("request state %q, %v", request.State, err)
	}
	waitUntil(t, func() bool { d, _ := lap.Device(st.DeviceID); return d.Paired })

	// The pairing is kept, and the original conversation links to the verified person.
	conv, _ := c.Store.GetConversation(c.ctx, convID)
	if conv.Kind != "dm" || conv.Title != "Laptop" || conv.ThreadPersonID == nil {
		t.Fatalf("conversation %+v", conv)
	}
	c.kdeconnect.mu.Lock()
	trusted := len(c.kdeconnect.cfg.Trusted) == 1 && bytes.Equal(c.kdeconnect.cfg.Trusted[0].Cert, id.CertDER())
	c.kdeconnect.mu.Unlock()
	if !trusted {
		t.Fatal("the pairing was not saved")
	}

	// The laptop shares text, pings and a file: messages and a file bubble.
	if err = lap.SendText(st.DeviceID, "from the laptop"); err != nil {
		t.Fatal(err)
	}
	if err = lap.Node.Ping(st.DeviceID, ""); err != nil {
		t.Fatal(err)
	}
	photo := bytes.Repeat([]byte{0xff, 0xd8, 1, 2, 3}, 1000)
	if err = lap.SendFile(st.DeviceID, "holiday.jpg", int64(len(photo)), time.Now(), bytes.NewReader(photo)); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool {
		items, _ := c.Store.ListItems(c.ctx, convID, 0, 10)
		return len(items) == 4
	})
	items, _ = c.Store.ListItems(c.ctx, convID, 0, 10)
	got := map[string]bool{}
	for _, it := range items {
		if it.EventType == kdeconnect.PairRequestEvent {
			continue
		}
		got[it.Summary] = true
		if it.Summary == "Photo" {
			var content kdeconnect.Content
			_ = json.Unmarshal(it.Payload, &content)
			path, err := c.blobs.PathFor(c.blobs.URI(it.BlobRef))
			if err != nil || content.MsgType != "m.image" || content.Info.Size != int64(len(photo)) {
				t.Fatalf("file item %+v %v", content, err)
			}
			if b, _ := os.ReadFile(path); !bytes.Equal(b, photo) {
				t.Fatal("the stored file differs")
			}
		}
		if it.SenderIdentityID == nil || it.FromMe {
			t.Fatalf("item without the device as sender: %+v", it)
		}
	}
	if !got["from the laptop"] || !got["Ping"] || !got["Photo"] {
		t.Fatalf("items %v", got)
	}

	// The user's text and file go to the laptop, only on Send.
	call(t, c, "channel.send", map[string]any{"conversation_id": convID, "text": "hi laptop"})
	waitUntil(t, func() bool { return lap.has(func() bool { return len(lap.texts) == 1 && lap.texts[0] == "hi laptop" }) })
	doc := filepath.Join(t.TempDir(), "notes.txt")
	_ = os.WriteFile(doc, []byte("my notes"), 0o600)
	call(t, c, "channel.send_media", map[string]any{"conversation_id": convID, "kind": "file", "path": doc, "name": "notes.txt"})
	waitUntil(t, func() bool { return lap.has(func() bool { return string(lap.files["notes.txt"]) == "my notes" }) })
	waitUntil(t, func() bool {
		items, _ := c.Store.ListItems(c.ctx, convID, 0, 10)
		for _, it := range items {
			if it.FromMe && it.Summary == "File: notes.txt" && it.SendStatus == "delivered" {
				return true
			}
		}
		return false
	})
	// Text has no acknowledgement in KDE Connect: it stays Sent (kdeconnect.md "What the user sees").
	items, _ = c.Store.ListItems(c.ctx, convID, 0, 10)
	for _, it := range items {
		if it.FromMe && it.Summary == "hi laptop" && it.SendStatus != "sent" {
			t.Fatalf("text to the laptop is %q", it.SendStatus)
		}
	}
	call(t, c, "kdeconnect.ping", map[string]any{"device_id": id.DeviceID})
	waitUntil(t, func() bool { return lap.has(func() bool { return len(lap.pings) == 1 }) })

	// The app leaving the screen stops it in Only while open mode once the nearby grace ends (here
	lap.SetName("Renamed laptop")
	if err := lap.AnnounceTo(node.UDPAddr()); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool {
		conv, _ := c.Store.GetConversation(c.ctx, convID)
		return conv != nil && conv.Title == "Renamed laptop" && conv.ThreadPersonID != nil &&
			personDisplayName(t, c, *conv.ThreadPersonID) == "Renamed laptop"
	})

	var deviceProfile nearbyContactProfile
	if err := json.Unmarshal(call(t, c, "nearby.contact_profile", map[string]any{"conversation_id": convID}), &deviceProfile); err != nil ||
		deviceProfile.Name != "Renamed laptop" || deviceProfile.DeviceType != "laptop" ||
		deviceProfile.Fingerprint != kdeconnect.CertFingerprint(id.CertDER()) || deviceProfile.PersonID == 0 {
		t.Fatalf("renamed device profile: %+v, %v", deviceProfile, err)
	}

	// A paired peer goes offline while the local node is still running.
	lap.Stop()
	waitUntil(t, func() bool {
		d, ok := node.Device(id.DeviceID)
		return ok && d.Paired && !d.Reachable
	})
	disconnected := chatSendItem(t, c, "channel.send", map[string]any{"conversation_id": convID, "text": "disconnected peer"})
	if disconnected.SendStatus != "failed" || !disconnected.CanRetrySend || !strings.Contains(disconnected.SendError, "not connected") {
		t.Fatalf("disconnected text did not fail inline: %+v", disconnected)
	}
	disconnectedFile := chatSendItem(t, c, "channel.send_media", map[string]any{
		"conversation_id": convID, "kind": "file", "path": doc, "name": "offline.txt",
	})
	if disconnectedFile.SendStatus != "failed" || !disconnectedFile.CanRetrySend || disconnectedFile.BlobRef == "" {
		t.Fatalf("disconnected file did not fail inline: %+v", disconnectedFile)
	}

	call(t, c, "kdeconnect.ping", map[string]any{"device_id": id.DeviceID})
	pingRows, err := c.Store.ListItems(c.ctx, convID, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	var ping *store.Item
	for _, row := range pingRows {
		if row.FromMe && row.Summary == "Ping" && row.SendStatus == "failed" {
			ping = row
			break
		}
	}
	if ping == nil || !ping.CanRetrySend || !strings.Contains(ping.SendError, "not connected") {
		t.Fatalf("offline ping did not fail inline: %+v", ping)
	}
	scheduled, err := c.scheduleAdd(convID, "scheduled while disconnected", "", "", c.now().UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	if count := c.runScheduled("test"); count != 0 {
		t.Fatalf("recorded offline scheduled send as sent: %d", count)
	}
	scheduled, err = c.Store.GetScheduled(c.ctx, scheduled.ID)
	if err != nil || scheduled.Status != "failed" || scheduled.ItemID == nil {
		t.Fatalf("scheduled send did not link its failed row: %+v, %v", scheduled, err)
	}
	if err = lap.Start(); err != nil {
		t.Fatal(err)
	}
	if err = node.AnnounceTo(lap.UDPAddr()); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { d, _ := node.Device(id.DeviceID); return d.Paired && d.Reachable })
	recoveredPing := chatSendItem(t, c, "channel.retry_send", map[string]any{"conversation_id": convID, "item_id": ping.ID})
	if recoveredPing.ID != ping.ID || recoveredPing.SendStatus != "sent" {
		t.Fatalf("retry did not update the original ping: %+v", recoveredPing)
	}
	waitUntil(t, func() bool { return lap.has(func() bool { return len(lap.pings) == 2 }) })

	recoveredScheduled, err := c.scheduleSendNow(scheduled.ID)
	if err != nil || recoveredScheduled.ItemID == nil || *recoveredScheduled.ItemID != *scheduled.ItemID ||
		recoveredScheduled.Status != "sent_late" {
		t.Fatalf("scheduled retry did not reuse the original row: %+v, %v", recoveredScheduled, err)
	}

	// Off, so at once; battery.md "Nearby features after leaving the app"); a send then fails at once.
	call(t, c, "battery.set", map[string]any{"nearby_minutes": 0})
	call(t, c, "app.visible", map[string]bool{"visible": false})
	if st = kdeconnectStatusOf(t, c); st.Running || !st.Enabled || len(st.Devices) != 1 || !st.Devices[0].Paired {
		t.Fatalf("status off screen: %+v", st)
	}
	offline := chatSendItem(t, c, "channel.send", map[string]any{"conversation_id": convID, "text": "saved offline"})
	if offline.SendStatus != "failed" || !offline.CanRetrySend || offline.Summary != "saved offline" {
		t.Fatalf("offline send is not recoverable: %+v", offline)
	}

	// Always mode runs off screen; the laptop reconnects with the pinned certificate.
	call(t, c, "kdeconnect.configure", map[string]any{"mode": "always"})
	node, _ = c.kdeconnectNode()
	if node == nil {
		t.Fatal("not running in Always mode")
	}
	_ = node.AnnounceTo(lap.UDPAddr())
	waitUntil(t, func() bool {
		st := kdeconnectStatusOf(t, c)
		return len(st.Devices) == 1 && st.Devices[0].Reachable && st.Devices[0].Paired
	})

	// Sending another message must not replace a failed row. Retry uses that original row.
	chatSendItem(t, c, "channel.send", map[string]any{"conversation_id": convID, "text": "later message"})
	saved, err := c.Store.GetItem(c.ctx, offline.ID)
	if err != nil || saved == nil || saved.SendStatus != "failed" || !saved.CanRetrySend {
		t.Fatalf("failed row was lost after a later message: %+v, %v", saved, err)
	}
	retry := map[string]any{"conversation_id": convID, "item_id": offline.ID}
	retried := chatSendItem(t, c, "channel.retry_send", retry)
	chatSendItem(t, c, "channel.retry_send", retry)
	if retried.ID != offline.ID || retried.SendStatus != "sent" || retried.NativeID == offline.NativeID {
		t.Fatalf("retry did not update the original row: %+v", retried)
	}
	waitUntil(t, func() bool {
		return lap.has(func() bool {
			n := 0
			for _, text := range lap.texts {
				if text == "saved offline" {
					n++
				}
			}
			return n == 1
		})
	})

	// Unpairing tells the laptop and forgets the certificate; the conversation stays.
	unpair := map[string]any{"conversation_id": convID, "identity_id": deviceProfile.IdentityID, "fingerprint": "stale"}
	if msg := callErr(c, "nearby.contact_unpair", unpair); msg == "" {
		t.Fatal("stale device fingerprint was allowed to unpair")
	}
	unpair["fingerprint"] = deviceProfile.Fingerprint
	call(t, c, "nearby.contact_unpair", unpair)
	waitUntil(t, func() bool { d, _ := lap.Device(st.DeviceID); return !d.Paired })
	c.kdeconnect.mu.Lock()
	left := len(c.kdeconnect.cfg.Trusted)
	c.kdeconnect.mu.Unlock()
	if left != 0 {
		t.Fatal("the pairing was kept after unpairing")
	}
	if id2, _, _ := c.Store.ConversationIDByNativeID(c.ctx, in.ConversationID(id.DeviceID)); id2 != convID {
		t.Fatal("the conversation went with the pairing")
	}
	newRequest := func() map[string]any {
		t.Helper()
		if err := lap.RequestPair(st.DeviceID); err != nil {
			t.Fatal(err)
		}
		var item *store.Item
		var response kdeconnect.PairMessage
		waitUntil(t, func() bool {
			items, _ := c.Store.ListItems(c.ctx, convID, 0, 10)
			for _, found := range items {
				if found.EventType == kdeconnect.PairRequestEvent && json.Unmarshal(found.Payload, &response) == nil && response.State == "pending" {
					item = found
					return true
				}
			}
			return false
		})
		return map[string]any{"item_id": item.ID, "conversation_id": convID, "request_id": response.RequestID, "answer": "decline"}
	}
	decline := newRequest()
	if result := call(t, c, "kdeconnect.pair.respond", decline); string(result) != `"declined"` {
		t.Fatalf("response %s", result)
	}
	waitUntil(t, func() bool { d, _ := lap.Device(st.DeviceID); return d.State == kdeconnect.PairNone })
	item, _ := c.Store.GetItem(c.ctx, decline["item_id"].(int64))
	var declined kdeconnect.PairMessage
	if err := json.Unmarshal(item.Payload, &declined); err != nil || declined.State != "declined" {
		t.Fatalf("declined request did not settle: %v, %q", err, declined.State)
	}
	retired := newRequest()
	call(t, c, "kdeconnect.configure", map[string]any{"enabled": false})
	call(t, c, "kdeconnect.configure", map[string]any{"enabled": true})
	item, _ = c.Store.GetItem(c.ctx, retired["item_id"].(int64))
	var expired kdeconnect.PairMessage
	if err := json.Unmarshal(item.Payload, &expired); err != nil || expired.State != "expired" || callErr(c, "kdeconnect.pair.respond", retired) == "" {
		t.Fatalf("old request survived connector restart: %v, %q", err, expired.State)
	}

	// Forget identity: off, and the next start has a new device ID.
	call(t, c, "kdeconnect.forget", nil)
	_ = json.Unmarshal(call(t, c, "kdeconnect.configure", map[string]any{"enabled": true}), &st)
	if st.DeviceID == acc.LoginID || len(st.DeviceID) != 32 {
		t.Fatalf("identity not replaced: %+v", st)
	}
}
