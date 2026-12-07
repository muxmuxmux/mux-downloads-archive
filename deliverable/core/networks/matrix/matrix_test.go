//go:build goolm

package matrix

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/dbutil"
	_ "go.mau.fi/util/dbutil/litestream"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/bridgeconfig"
	"maunium.net/go/mautrix/bridgev2/commands"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/crypto/attachment"
	"maunium.net/go/mautrix/crypto/backup"
	"maunium.net/go/mautrix/crypto/cryptohelper"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"most/core/localmx"
	"most/core/store"
)

const (
	me       = "@me:" + fakeServer
	alice    = "@alice:" + fakeServer
	dmRoom   = "!dm:" + fakeServer
	oldRoom  = "!old:" + fakeServer
	bigRoom  = "!big:" + fakeServer
	spaceRm  = "!space:" + fakeServer
	password = "correct horse"
)

func mustJSON(t *testing.T, v any) json.RawMessage {
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func encryption() map[string]any {
	return map[string]any{"type": "m.room.encryption", "state_key": "", "sender": alice, "content": map[string]any{"algorithm": "m.megolm.v1.aes-sha2"}}
}

func TestResolveHomeserver(t *testing.T) {
	mc := New("", nil)
	ctx := context.Background()
	if _, err := mc.resolveHomeserver(ctx, "http://example.org", ""); err == nil {
		t.Fatal("a plain http homeserver was accepted")
	}
	if hs, err := mc.resolveHomeserver(ctx, "https://matrix.example.org/", ""); err != nil || hs != "https://matrix.example.org" {
		t.Fatalf("full address = %q, %v", hs, err)
	}
	mc.HTTPClient = nil
	if got := guessUserID("@name:example.org", "", ""); got != "@name:example.org" {
		t.Fatalf("full Matrix ID = %q", got)
	}
	if got := guessUserID("Name", "", ""); got != "@name:matrix.org" {
		t.Fatalf("username = %q", got)
	}
	if got := guessUserID("name", "", "https://hs.example.org"); got != "@name:hs.example.org" {
		t.Fatalf("username on a server address = %q", got)
	}
}

func TestSSORedirectURL(t *testing.T) {
	u, err := url.Parse(SSORedirectURL("https://matrix.example.org"))
	if err != nil || u.Path != "/_matrix/client/v3/login/sso/redirect" {
		t.Fatalf("SSO URL = %v, %v", u, err)
	}
	back := u.Query().Get("redirectUrl")
	if back != "https://matrix.example.org/_matrix/client/versions?io.most.sso=1" {
		t.Fatalf("redirect = %q", back)
	}
	if !strings.Contains(SSOExtractJS, "loginToken") || !strings.Contains(SSOExtractJS, "login_token") {
		t.Fatal("the SSO script doesn't read the login token")
	}
}

type testEnv struct {
	blobs *localmx.Blobs
	br    *bridgev2.Bridge
	st    *store.Store
	mc    *MatrixConnector
	fake  *fakeHS
}

// startEnv starts a bridge on localmx; wrap, when given, stands between the bridge and localmx.
func startEnv(t *testing.T, wrap ...func(*localmx.Connector) bridgev2.MatrixConnector) *testEnv {
	t.Helper()
	ctx := context.Background()
	log := zerolog.Nop()
	if testing.Verbose() {
		log = zerolog.New(zerolog.NewTestWriter(t)).Level(zerolog.InfoLevel)
	}
	db, err := dbutil.NewFromConfig("most", dbutil.Config{PoolConfig: dbutil.PoolConfig{
		Type: "sqlite3-fk-wal", URI: "file:" + filepath.Join(t.TempDir(), "most.db") + "?_txlock=immediate", MaxOpenConns: 5, MaxIdleConns: 1,
	}}, dbutil.ZeroLogger(log))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st := store.New(db.RawDB)
	if err = st.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	blobs, _ := localmx.NewBlobs(filepath.Join(t.TempDir(), "blobs"))
	mx := localmx.New("matrix", "matrix", st, blobs, localmx.NopSink{}, log)
	fake := newFakeHS(t)
	pickle := bytes.Repeat([]byte{7}, 32)
	mc := New("Test phone", func() ([]byte, error) { return pickle, nil })
	mc.AllowHTTP, mc.SyncTimeout, mc.KeyWait = true, 100*time.Millisecond, 200*time.Millisecond
	cfg := &bridgeconfig.BridgeConfig{
		CommandPrefix: "!matrix", SplitPortals: true, PrivateChatPortalMeta: true, BridgeStatusNotices: "none",
		Permissions: bridgeconfig.PermissionConfig{"*": {SendEvents: true, Login: true, DoublePuppet: true}},
		Backfill:    bridgeconfig.BackfillConfig{Enabled: true, MaxInitialMessages: 50, MaxCatchupMessages: 500},
	}
	var matrixSide bridgev2.MatrixConnector = mx
	for _, w := range wrap {
		matrixSide = w(mx)
	}
	br := bridgev2.NewBridge("matrix", db, log, cfg, matrixSide, mc, commands.NewProcessor)
	if err = br.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { br.StopWithTimeout(testBridgeStopTimeout) })
	return &testEnv{blobs: blobs, br: br, st: st, mc: mc, fake: fake}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// conversation waits until the room's conversation exists with the expected title.
func (e *testEnv) conversation(t *testing.T, room, title string) *store.Conversation {
	t.Helper()
	ctx := context.Background()
	native := localmx.RoomIDFor("matrix", networkid.PortalKey{ID: networkid.PortalID(room), Receiver: LoginID(me)})
	var conv *store.Conversation
	waitFor(t, "conversation "+room, func() bool {
		convID, _, _ := e.st.ConversationIDByNativeID(ctx, string(native))
		if convID == 0 {
			return false
		}
		conv, _ = e.st.GetConversation(ctx, convID)
		return conv != nil && conv.Title == title
	})
	return conv
}

func (e *testEnv) item(t *testing.T, convID int64, what string, match func(*store.Item) bool) *store.Item {
	t.Helper()
	var found *store.Item
	waitFor(t, what, func() bool {
		items, _ := e.st.ListItems(context.Background(), convID, 0, 50)
		for _, it := range items {
			if match(it) {
				found = it
				return true
			}
		}
		return false
	})
	return found
}

// peer is another Matrix client with real end-to-end encryption against the fake server: Alice, or
// the user's own other device (Element).
type peer struct {
	cli    *mautrix.Client
	helper *cryptohelper.CryptoHelper
}

func newPeer(t *testing.T, f *fakeHS, user, device string) *peer {
	t.Helper()
	ctx := context.Background()
	token := f.addToken(user, device, password)
	cli, err := mautrix.NewClient(f.srv.URL, id.UserID(user), token)
	if err != nil {
		t.Fatal(err)
	}
	cli.DeviceID = id.DeviceID(device)
	cli.Log = zerolog.Nop()
	helper, err := cryptohelper.NewCryptoHelper(cli, []byte("peer pickle"), filepath.Join(t.TempDir(), device+".db"))
	if err != nil {
		t.Fatal(err)
	}
	if err = helper.Init(ctx); err != nil {
		t.Fatal(err)
	}
	cli.Crypto = helper
	return &peer{cli: cli, helper: helper}
}

// joinEncrypted tells the peer's state store that a room is encrypted, with these members.
func (p *peer) joinEncrypted(t *testing.T, room string, members ...string) {
	ctx := context.Background()
	if err := p.cli.StateStore.SetEncryptionEvent(ctx, id.RoomID(room), &event.EncryptionEventContent{Algorithm: id.AlgorithmMegolmV1}); err != nil {
		t.Fatal(err)
	}
	for _, m := range members {
		if err := p.cli.StateStore.SetMembership(ctx, id.RoomID(room), id.UserID(m), event.MembershipJoin); err != nil {
			t.Fatal(err)
		}
	}
}

func (p *peer) send(t *testing.T, room, body string) id.EventID {
	t.Helper()
	resp, err := p.cli.SendMessageEvent(context.Background(), id.RoomID(room), event.EventMessage, &event.MessageEventContent{MsgType: event.MsgText, Body: body})
	if err != nil {
		t.Fatal(err)
	}
	return resp.EventID
}

// TestEncryptedChats logs in with a password on a server where the user's other device set up
// cross-signing, secret storage and a key backup. A message from before this device existed waits
// for its key; a live encrypted message decrypts; a message sent from most reaches Alice encrypted;
// and the recovery key verifies the device and restores the backup, which fills the waiting message.
func TestEncryptedChats(t *testing.T) {
	ctx := context.Background()
	e := startEnv(t)
	f := e.fake
	var members []string
	for i := 0; i < LargeRoom+2; i++ {
		members = append(members, "@u"+string(rune('a'+i))+":"+fakeServer)
	}
	f.addRoom(dmRoom, []string{me, alice}, encryption())
	f.addRoom(oldRoom, []string{me, alice}, encryption(),
		map[string]any{"type": "m.room.name", "state_key": "", "sender": alice, "content": map[string]any{"name": "Old room"}})
	f.addRoom(bigRoom, append([]string{me}, members...),
		map[string]any{"type": "m.room.name", "state_key": "", "sender": me, "content": map[string]any{"name": "Big room"}})
	f.addRoom(spaceRm, []string{me, alice}, map[string]any{"type": "m.room.create", "state_key": "", "sender": me, "content": map[string]any{"type": "m.space"}})
	_ = f.addToken(alice, "ALICEDEV0", password)

	// The user's other device sets up cross-signing and secret storage, and a key backup whose key
	// it keeps in secret storage.
	element := newPeer(t, f, me, "ELEMENT")
	emach := element.helper.Machine()
	recoveryKey, err := emach.GenerateAndVerifyWithRecoveryKey(ctx)
	if err != nil {
		t.Fatal(err)
	}
	keyID, keyData, err := emach.SSSS.GetDefaultKeyData(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ssssKey, err := keyData.VerifyRecoveryKey(keyID, recoveryKey)
	if err != nil {
		t.Fatal(err)
	}
	bk, err := backup.NewMegolmBackupKey()
	if err != nil {
		t.Fatal(err)
	}
	if err = emach.SSSS.SetEncryptedAccountData(ctx, event.AccountDataMegolmBackupKey, bk.Bytes(), ssssKey); err != nil {
		t.Fatal(err)
	}
	version, err := element.cli.CreateKeyBackupVersion(ctx, &mautrix.ReqRoomKeysVersionCreate[backup.MegolmAuthData]{
		Algorithm: id.KeyBackupAlgorithmMegolmBackupV1,
		AuthData:  backup.MegolmAuthData{PublicKey: id.Ed25519(base64.RawStdEncoding.EncodeToString(bk.PublicKey().Bytes()))},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = element.cli.SetAccountData(ctx, "m.direct", map[string][]string{alice: {dmRoom}}); err != nil {
		t.Fatal(err)
	}

	// Alice wrote in the old room before this device existed; its key reaches only the backup.
	a := newPeer(t, f, alice, "ALICEDEV")
	a.joinEncrypted(t, oldRoom, alice, me)
	a.joinEncrypted(t, dmRoom, alice, me)
	a.send(t, oldRoom, "from before")
	out, err := a.helper.Machine().CryptoStore.GetOutboundGroupSession(ctx, oldRoom)
	if err != nil || out == nil {
		t.Fatal("no outbound session", err)
	}
	igs, err := a.helper.Machine().CryptoStore.GetGroupSession(ctx, oldRoom, out.ID())
	if err != nil || igs == nil {
		t.Fatal("no inbound session", err)
	}
	exported, err := igs.Internal.Export(igs.Internal.FirstKnownIndex())
	if err != nil {
		t.Fatal(err)
	}
	enc, err := backup.EncryptSessionData(bk, backup.MegolmSessionData{
		Algorithm: id.AlgorithmMegolmV1, SenderKey: igs.SenderKey, SessionKey: string(exported),
		SenderClaimedKeys: backup.SenderClaimedKeys{Ed25519: igs.SigningKey},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = element.cli.PutKeysInBackupForRoomAndSession(ctx, version.Version, oldRoom, out.ID(), &mautrix.ReqKeyBackupData{SessionData: mustJSON(t, enc)}); err != nil {
		t.Fatal(err)
	}

	// most logs in with the password; the server has secure backup, so the recovery step follows.
	user, err := e.br.GetUserByMXID(ctx, localmx.OwnerMXID)
	if err != nil {
		t.Fatal(err)
	}
	proc, err := e.mc.CreateLogin(ctx, user, LoginFlowIDPassword)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = proc.Start(ctx); err != nil {
		t.Fatal(err)
	}
	in := proc.(bridgev2.LoginProcessUserInput)
	if _, err = in.SubmitUserInput(ctx, map[string]string{FieldHomeserver: f.srv.URL, FieldUsername: "me", FieldPassword: "wrong"}); err == nil {
		t.Fatal("a wrong password was accepted")
	}
	step, err := in.SubmitUserInput(ctx, map[string]string{FieldHomeserver: f.srv.URL, FieldUsername: "me", FieldPassword: password})
	if err != nil {
		t.Fatal(err)
	}
	if step.Type != bridgev2.LoginStepTypeUserInput || step.StepID != LoginStepIDRecovery || !step.UserInputParams.Fields[0].Optional {
		t.Fatalf("after the password = %+v", step)
	}
	ul := e.br.GetCachedUserLoginByID(LoginID(me))
	if ul == nil || ul.RemoteName != me {
		t.Fatalf("login = %+v", ul)
	}
	meta := ul.Metadata.(*UserLoginMetadata)
	if meta.HomeserverURL != f.srv.URL || meta.DeviceID == "" || meta.AccessToken == "" {
		t.Fatalf("metadata = %+v", meta)
	}

	dm := e.conversation(t, dmRoom, "alice")
	if dm.Kind != "dm" {
		t.Fatalf("DM = %+v", dm)
	}
	old := e.conversation(t, oldRoom, "Old room")
	pending := e.item(t, old.ID, "the placeholder", func(it *store.Item) bool { return it.Kind == store.KindPending })
	if pending.Summary != localmx.PendingKeySummary {
		t.Fatalf("placeholder = %+v", pending)
	}
	big := e.conversation(t, bigRoom, "Big room")
	waitFor(t, "the big room muted", func() bool {
		big, _ = e.st.GetConversation(ctx, big.ID)
		return big.Muted
	})
	if conv, _, _ := e.st.ConversationIDByNativeID(ctx, string(localmx.RoomIDFor("matrix", networkid.PortalKey{ID: spaceRm, Receiver: LoginID(me)}))); conv != 0 {
		t.Fatal("a space became a conversation")
	}

	// A live message from Alice is encrypted for this device too and decrypts.
	if _, err = a.helper.Machine().FetchKeys(ctx, []id.UserID{me}, true); err != nil {
		t.Fatal(err)
	}
	a.send(t, dmRoom, "hello encrypted")
	e.item(t, dm.ID, "the live encrypted message", func(it *store.Item) bool { return it.Summary == "hello encrypted" && !it.FromMe })

	// A message typed in most goes out encrypted, and Alice can read it.
	portal, err := e.br.GetExistingPortalByKey(ctx, networkid.PortalKey{ID: dmRoom, Receiver: LoginID(me)})
	if err != nil || portal == nil {
		t.Fatal("no DM portal", err)
	}
	res := e.br.QueueMatrixEvent(ctx, &event.Event{
		ID: localmx.RandomEventID(), RoomID: portal.MXID, Sender: localmx.OwnerMXID, Type: event.EventMessage, Timestamp: time.Now().UnixMilli(),
		Content: event.Content{Parsed: &event.MessageEventContent{MsgType: event.MsgText, Body: "reply from most"}},
	})
	if res.Error != nil {
		t.Fatal(res.Error)
	}
	waitFor(t, "the encrypted send", func() bool { return len(f.sentOfType("m.room.encrypted")) >= 3 })
	if plain := f.sentOfType("m.room.message"); len(plain) != 0 {
		t.Fatalf("a message went out in the clear: %+v", plain)
	}
	var decrypted string
	waitFor(t, "Alice decrypting the reply", func() bool {
		// The fake homeserver fails any sync that announces presence, peers included.
		resp, err := a.cli.FullSyncRequest(ctx, mautrix.ReqSync{Timeout: 0, SetPresence: event.PresenceOffline})
		if err != nil {
			return false
		}
		a.helper.Machine().ProcessSyncResponse(ctx, resp, "")
		for _, room := range resp.Rooms.Join {
			for _, evt := range room.Timeline.Events {
				if evt.Type.Type != event.EventEncrypted.Type || evt.Sender != me {
					continue
				}
				evt.RoomID = dmRoom
				evt.Type.Class = event.MessageEventType
				_ = evt.Content.ParseRaw(evt.Type)
				if dec, err := a.helper.Decrypt(ctx, evt); err == nil {
					decrypted = dec.Content.AsMessage().Body
				}
			}
		}
		return decrypted == "reply from most"
	})

	// An encrypted image from Alice is decrypted into most's own store.
	picture := []byte("\x89PNG\r\n\x1a\nnot really a picture")
	file := attachment.NewEncryptedFile()
	cipher := file.Encrypt(picture)
	up, err := a.cli.UploadBytes(ctx, cipher, "application/octet-stream")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.cli.SendMessageEvent(ctx, dmRoom, event.EventMessage, &event.MessageEventContent{
		MsgType: event.MsgImage, Body: "pic.png", Info: &event.FileInfo{MimeType: "image/png"},
		File: &event.EncryptedFileInfo{EncryptedFile: *file, URL: up.ContentURI.CUString()},
	}); err != nil {
		t.Fatal(err)
	}
	img := e.item(t, dm.ID, "the encrypted image", func(it *store.Item) bool { return it.BlobRef != "" && !it.FromMe })
	if path, err := e.blobs.PathFor(e.blobs.URI(img.BlobRef)); err != nil {
		t.Fatal(err)
	} else if data, _ := os.ReadFile(path); !bytes.Equal(data, picture) {
		t.Fatalf("stored image = %q", data)
	}

	// An image sent from most is uploaded encrypted.
	hash, err := e.blobs.Put([]byte("\x89PNG\r\n\x1a\nmost's own picture"))
	if err != nil {
		t.Fatal(err)
	}
	if res = e.br.QueueMatrixEvent(ctx, &event.Event{
		ID: localmx.RandomEventID(), RoomID: portal.MXID, Sender: localmx.OwnerMXID, Type: event.EventMessage, Timestamp: time.Now().UnixMilli(),
		Content: event.Content{Parsed: &event.MessageEventContent{MsgType: event.MsgImage, Body: "mine.png", URL: e.blobs.URI(hash), Info: &event.FileInfo{MimeType: "image/png"}}},
	}); res.Error != nil {
		t.Fatal(res.Error)
	}
	waitFor(t, "the encrypted upload", func() bool {
		var n int
		f.locked(func() {
			for _, data := range f.media {
				if bytes.Contains(data, []byte("most's own picture")) {
					t.Error("the picture was uploaded in the clear")
				}
				n++
			}
		})
		return n >= 2
	})

	// Alice edits her message and reacts to most's reply; the edit and the reaction arrive.
	hello := e.item(t, dm.ID, "hello", func(it *store.Item) bool { return it.Summary == "hello encrypted" })
	var helloID id.EventID
	f.locked(func() {
		for _, s := range f.sent {
			if s["sender"] == alice && s["room_id"] == dmRoom && helloID == "" {
				helloID = id.EventID(s["event_id"].(string))
			}
		}
	})
	edit := &event.MessageEventContent{MsgType: event.MsgText, Body: "hello, edited"}
	edit.SetEdit(helloID)
	if _, err = a.cli.SendMessageEvent(ctx, dmRoom, event.EventMessage, edit); err != nil {
		t.Fatal(err)
	}
	e.item(t, dm.ID, "the edit", func(it *store.Item) bool { return it.ID == hello.ID && it.Summary == "hello, edited" && it.Edited })

	// A wrong recovery key changes nothing; the right one verifies and restores the backup, and the
	// waiting message appears in place.
	mcli := ul.Client.(*MatrixClient)
	if _, err = mcli.VerifyRecoveryKey(ctx, "EsTj 3yST y93F SLpB jJsz eAXc 2XzA ygD3 w69H fGaN TKBj jXEd"); !errors.Is(err, ErrWrongRecoveryKey) {
		t.Fatalf("wrong key: %v", err)
	}
	done, err := in.SubmitUserInput(ctx, map[string]string{FieldRecoveryKey: recoveryKey})
	if err != nil {
		t.Fatal(err)
	}
	if done.Type != bridgev2.LoginStepTypeComplete || !strings.Contains(done.Instructions, "restored 1 keys") {
		t.Fatalf("last step = %+v", done)
	}
	resolved := e.item(t, old.ID, "the restored message", func(it *store.Item) bool { return it.Summary == "from before" })
	if resolved.Kind != "message" || resolved.ID != pending.ID {
		t.Fatalf("restored = %+v, placeholder was %d", resolved, pending.ID)
	}
	info, err := mcli.Encryption(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Verified || !info.SecretStorage || info.BackupKeys != 1 || info.DeviceID != meta.DeviceID || info.Fingerprint == "" {
		t.Fatalf("encryption info = %+v", info)
	}

	// Marking read sends a public receipt unless private receipts are on.
	last, _ := e.br.DB.Message.GetLastPartAtOrBeforeTime(ctx, portal.PortalKey, time.Now())
	if res = e.br.QueueMatrixEvent(ctx, localmx.ReadReceiptEvent(portal.MXID, last.MXID)); res.Error != nil {
		t.Fatal(res.Error)
	}
	waitFor(t, "the read marker", func() bool {
		var ok bool
		f.locked(func() {
			for _, m := range f.readMarks {
				ok = ok || (m["m.read"] == string(last.ID) && m["m.fully_read"] == string(last.ID) && m["m.read.private"] == nil)
			}
		})
		return ok
	})

	// The wake check interrupts the long-poll and sees the next sync answered.
	wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if checked, unanswered := mcli.Wake(wctx); !checked || unanswered {
		t.Fatalf("wake = %v, %v", checked, unanswered)
	}
}

// TestSSOLogin takes the server's login token from the redirect page.
func TestSSOLogin(t *testing.T) {
	ctx := context.Background()
	e := startEnv(t)
	e.fake.addToken(me, "OTHER", password)
	user, _ := e.br.GetUserByMXID(ctx, localmx.OwnerMXID)
	proc, err := e.mc.CreateLogin(ctx, user, LoginFlowIDSSO)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = proc.Start(ctx); err != nil {
		t.Fatal(err)
	}
	step, err := proc.(bridgev2.LoginProcessUserInput).SubmitUserInput(ctx, map[string]string{FieldHomeserver: e.fake.srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if step.Type != bridgev2.LoginStepTypeCookies || step.CookiesParams.URL != SSORedirectURL(e.fake.srv.URL) {
		t.Fatalf("SSO step = %+v", step)
	}
	done, err := proc.(bridgev2.LoginProcessCookies).SubmitCookies(ctx, map[string]string{FieldLoginToken: "logintoken-" + me})
	if err != nil {
		t.Fatal(err)
	}
	// No secure backup on this account: the login completes at once.
	if done.Type != bridgev2.LoginStepTypeComplete || done.CompleteParams.UserLogin.ID != LoginID(me) {
		t.Fatalf("last step = %+v", done)
	}
}

func TestMatrixFullRoomStateProofUsesOnlyJoinedPeers(t *testing.T) {
	const owner, bob, charlie = "@owner:example.com", "@bob:example.com", "@charlie:example.com"
	makeMember := func(membership event.Membership) *event.Event {
		return &event.Event{Type: event.StateMember, Content: event.Content{Parsed: &event.MemberEventContent{
			Membership: membership,
		}}}
	}
	state := map[string]*event.Event{
		owner: makeMember(event.MembershipJoin), bob: makeMember(event.MembershipJoin), charlie: makeMember(event.MembershipInvite),
	}
	if got := completeMatrixPeers(state, owner); !slices.Equal(got, []string{bob}) {
		t.Fatalf("non-joined or self seat counted: %v", got)
	}
	state[owner] = makeMember(event.MembershipLeave)
	if got := completeMatrixPeers(state, owner); len(got) != 0 {
		t.Fatal("accepted proof without a joined owner")
	}
	state[owner] = makeMember(event.MembershipJoin)
	state[charlie] = makeMember("unrecognized")
	if got := completeMatrixPeers(state, owner); len(got) != 0 {
		t.Fatal("accepted unreadable membership")
	}
}
