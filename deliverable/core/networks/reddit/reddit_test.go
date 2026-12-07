package reddit

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/dbutil"
	_ "go.mau.fi/util/dbutil/litestream"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/bridgeconfig"
	"maunium.net/go/mautrix/bridgev2/commands"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"

	"most/core/localmx"
	"most/core/store"
)

// fakeJWT makes an unsigned JWT with a subject and an expiry, like Reddit's chat tokens.
func fakeJWT(sub string, exp time.Time) string {
	enc := base64.RawURLEncoding.EncodeToString
	claims, _ := json.Marshal(map[string]any{"sub": sub, "exp": exp.Unix()})
	return enc([]byte(`{"alg":"RS256"}`)) + "." + enc(claims) + ".sig"
}

func chatPage(token string, exp time.Time) string {
	blob, _ := json.Marshal(map[string]any{"token": token, "expires": exp.UnixMilli()})
	return `<html><body><rs-app id="app" token="` + html.EscapeString(string(blob)) + `"></rs-app></body></html>`
}

func TestParseChatPage(t *testing.T) {
	exp := time.Now().Add(24 * time.Hour).Truncate(time.Millisecond)
	tok, err := parseChatPage([]byte(chatPage("a.b.c", exp)))
	if err != nil || tok.Token != "a.b.c" || !tok.Expires.Equal(exp) {
		t.Fatalf("token = %+v, %v", tok, err)
	}
	if _, err = parseChatPage([]byte(`<html><rs-app></rs-app></html>`)); err == nil {
		t.Fatal("a page without a token parsed")
	}
}

func TestTokenFromPage(t *testing.T) {
	exp := time.Now().Add(20 * time.Hour)
	jwt := fakeJWT("t2_me", exp)
	if tok := tokenFromPage(jwt); tok.Token != jwt || tok.Expires.Unix() != exp.Unix() || !tok.usable(time.Now()) {
		t.Fatalf("bare JWT = %+v", tok)
	}
	blob, _ := json.Marshal(map[string]any{"token": jwt, "expires": exp.UnixMilli()})
	if tok := tokenFromPage(string(blob)); tok.Token != jwt || !tok.usable(time.Now()) {
		t.Fatalf("rs-app JSON = %+v", tok)
	}
	if tok := tokenFromPage(fakeJWT("t2_me", time.Now().Add(30*time.Minute))); tok.usable(time.Now()) {
		t.Fatal("a token with half an hour left is usable")
	}
	if tok := tokenFromPage(""); tok.usable(time.Now()) {
		t.Fatal("no token is usable")
	}
	if jwtSubject(jwt) != "t2_me" {
		t.Fatal("subject not read")
	}
}

func TestCookieHeaderLeavesOutTokenV2(t *testing.T) {
	got := cookieHeader(map[string]string{"reddit_session": "s", "token_v2": "old", "loid": "l", "empty": ""})
	if got != "loid=l; reddit_session=s" {
		t.Fatalf("cookie header = %q", got)
	}
}

func TestIsChannel(t *testing.T) {
	typ := event.Type{Type: "com.reddit.chat.type", Class: event.StateEventType}
	state := map[event.Type]map[string]*event.Event{typ: {"": {Type: typ, Content: event.Content{Raw: map[string]any{"type": "subreddit_channel"}}}}}
	if !isChannel(state) {
		t.Fatal("a subreddit channel isn't a channel")
	}
	state[typ][""].Content.Raw = map[string]any{"type": "direct"}
	if isChannel(state) {
		t.Fatal("a direct chat is a channel")
	}
}

// fakeReddit is Reddit's web site and chat homeserver for tests.
type fakeReddit struct {
	t   *testing.T
	srv *httptest.Server

	mu         sync.Mutex
	token      string // the chat token the chat page mints and the homeserver accepts
	minted     int
	logins     []map[string]any
	syncs      int
	pending    []map[string]any // joined rooms of the next incremental syncs
	sent       []map[string]any
	readMarks  []map[string]any
	rejectNext bool // the next authenticated request gets M_UNKNOWN_TOKEN
}

const (
	dmRoom      = "!dm:reddit.com"
	channelRoom = "!chan:reddit.com"
	me          = "@t2_me:reddit.com"
	alice       = "@t2_alice:reddit.com"
	bob         = "@t2_bob:reddit.com"
)

func newFakeReddit(t *testing.T) *fakeReddit {
	f := &fakeReddit{t: t}
	f.token = fakeJWT("t2_me", time.Now().Add(24*time.Hour))
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func member(user, name string) map[string]any {
	return map[string]any{"type": "m.room.member", "state_key": user, "sender": user, "event_id": "$m-" + user, "origin_server_ts": 1,
		"content": map[string]any{"membership": "join", "displayname": name}}
}

func message(evtID, sender, body string, ts int64, extra map[string]any) map[string]any {
	content := map[string]any{"msgtype": "m.text", "body": body}
	for k, v := range extra {
		content[k] = v
	}
	return map[string]any{"type": "m.room.message", "event_id": evtID, "sender": sender, "origin_server_ts": ts, "content": content}
}

func (f *fakeReddit) state(room string) []map[string]any {
	switch room {
	case dmRoom:
		return []map[string]any{member(me, "matus"), member(alice, "alice_r")}
	case channelRoom:
		return []map[string]any{member(me, "matus"), member(alice, "alice_r"), member(bob, "bob_r"),
			{"type": "m.room.name", "state_key": "", "sender": alice, "event_id": "$n", "origin_server_ts": 1, "content": map[string]any{"name": "r/golang chat"}},
			{"type": "com.reddit.chat.type", "state_key": "", "sender": alice, "event_id": "$t", "origin_server_ts": 1, "content": map[string]any{"type": "subreddit_channel"}}}
	}
	return nil
}

func (f *fakeReddit) writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeReddit) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := r.URL.Path
	if p == "/chat/" {
		cookie := r.Header.Get("Cookie")
		if !strings.Contains(cookie, "reddit_session=good") || strings.Contains(cookie, "token_v2") {
			http.Redirect(w, r, "/login/?dest=%2Fchat%2F", http.StatusFound)
			return
		}
		f.minted++
		f.token = fakeJWT("t2_me", time.Now().Add(24*time.Hour))
		http.SetCookie(w, &http.Cookie{Name: "session_tracker", Value: fmt.Sprint(f.minted)})
		_, _ = io.WriteString(w, chatPage(f.token, time.Now().Add(24*time.Hour)))
		return
	}
	if strings.HasPrefix(p, "/login") {
		_, _ = io.WriteString(w, "<html>Log in</html>")
		return
	}
	if p == "/_matrix/client/v3/login" && r.Method == http.MethodPost {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.logins = append(f.logins, body)
		if body["type"] != "com.reddit.token" || body["token"] != f.token {
			f.writeJSON(w, http.StatusForbidden, map[string]any{"errcode": "M_FORBIDDEN", "error": "bad token"})
			return
		}
		if _, has := body["identifier"]; has {
			f.t.Error("login sent an identifier")
		}
		f.writeJSON(w, 200, map[string]any{"user_id": me, "access_token": f.token, "device_id": "DEV1"})
		return
	}
	if strings.HasPrefix(p, "/_matrix/") && r.Header.Get("Authorization") != "Bearer "+f.token || f.rejectNext {
		f.rejectNext = false
		f.writeJSON(w, http.StatusUnauthorized, map[string]any{"errcode": "M_UNKNOWN_TOKEN", "error": "expired"})
		return
	}
	switch {
	case strings.HasPrefix(p, "/_matrix/client/v3/profile/"):
		user, _ := strings.CutPrefix(p, "/_matrix/client/v3/profile/")
		names := map[string]string{me: "matus", alice: "alice_r", bob: "bob_r"}
		f.writeJSON(w, 200, map[string]any{"displayname": names[user]})
	case p == "/_matrix/client/v3/sync":
		f.syncs++
		// A sync without set_presence marks the user online (safety.md "Incognito and presence").
		if got := r.URL.Query().Get("set_presence"); got != "offline" {
			f.t.Errorf("sync announced presence: set_presence=%q", got)
		}
		if r.URL.Query().Get("since") == "" {
			f.writeJSON(w, 200, map[string]any{"next_batch": "b1", "rooms": map[string]any{
				"join": map[string]any{
					dmRoom: map[string]any{"timeline": map[string]any{"events": []any{
						message("$a1", alice, "hi from reddit", time.Now().Add(-2*time.Hour).UnixMilli(), nil),
						message("$a2", me, "hello alice", time.Now().Add(-90*time.Minute).UnixMilli(), nil),
					}}},
					channelRoom: map[string]any{"timeline": map[string]any{"events": []any{
						message("$c1", bob, "welcome to the channel", time.Now().Add(-3*time.Hour).UnixMilli(), nil),
					}}},
				},
				"invite": map[string]any{"!req:reddit.com": map[string]any{"invite_state": map[string]any{"events": []any{}}}},
			}})
			return
		}
		if len(f.pending) > 0 {
			next := f.pending[0]
			f.pending = f.pending[1:]
			f.writeJSON(w, 200, map[string]any{"next_batch": fmt.Sprintf("b%d", f.syncs), "rooms": map[string]any{"join": next}})
			return
		}
		f.mu.Unlock()
		time.Sleep(50 * time.Millisecond)
		f.mu.Lock()
		f.writeJSON(w, 200, map[string]any{"next_batch": r.URL.Query().Get("since")})
	case strings.HasSuffix(p, "/state") && strings.HasPrefix(p, "/_matrix/client/v3/rooms/"):
		room := strings.TrimSuffix(strings.TrimPrefix(p, "/_matrix/client/v3/rooms/"), "/state")
		f.writeJSON(w, 200, f.state(room))
	case strings.Contains(p, "/send/m.room.message/"):
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.sent = append(f.sent, body)
		f.writeJSON(w, 200, map[string]any{"event_id": fmt.Sprintf("$sent%d", len(f.sent))})
	case strings.HasSuffix(p, "/read_markers"):
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.readMarks = append(f.readMarks, body)
		f.writeJSON(w, 200, map[string]any{})
	case strings.Contains(p, "/typing/"):
		f.writeJSON(w, 200, map[string]any{})
	default:
		f.writeJSON(w, 404, map[string]any{"errcode": "M_UNRECOGNIZED", "error": p})
	}
}

func (f *fakeReddit) locked(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

type testSink struct{ localmx.NopSink }

type testEnv struct {
	br   *bridgev2.Bridge
	st   *store.Store
	rc   *RedditConnector
	fake *fakeReddit
}

func startEnv(t *testing.T) *testEnv {
	t.Helper()
	ctx := context.Background()
	log := zerolog.Nop()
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
	mx := localmx.New("reddit", "reddit", st, blobs, testSink{}, log)
	fake := newFakeReddit(t)
	rc := New("TestBrowser/1.0")
	rc.HomeserverURL, rc.WebURL, rc.SyncTimeout = fake.srv.URL, fake.srv.URL, 100*time.Millisecond
	cfg := &bridgeconfig.BridgeConfig{
		CommandPrefix: "!reddit", SplitPortals: true, PrivateChatPortalMeta: true, BridgeStatusNotices: "none",
		Permissions: bridgeconfig.PermissionConfig{"*": {SendEvents: true, Login: true, DoublePuppet: true}},
		Backfill:    bridgeconfig.BackfillConfig{Enabled: true, MaxInitialMessages: 50, MaxCatchupMessages: 500},
	}
	br := bridgev2.NewBridge("reddit", db, log, cfg, mx, rc, commands.NewProcessor)
	if err = br.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { br.StopWithTimeout(testBridgeStopTimeout) })
	return &testEnv{br: br, st: st, rc: rc, fake: fake}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// conversation waits until the room's conversation exists and has the expected title.
func (e *testEnv) conversation(t *testing.T, room, title string) *store.Conversation {
	t.Helper()
	ctx := context.Background()
	native := localmx.RoomIDFor("reddit", networkid.PortalKey{ID: networkid.PortalID(room), Receiver: "t2_me"})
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

func (e *testEnv) login(t *testing.T, cookies map[string]string) (*bridgev2.UserLogin, error) {
	t.Helper()
	ctx := context.Background()
	user, err := e.br.GetUserByMXID(ctx, localmx.OwnerMXID)
	if err != nil {
		t.Fatal(err)
	}
	proc, err := e.rc.CreateLogin(ctx, user, LoginFlowIDBrowser)
	if err != nil {
		t.Fatal(err)
	}
	step, err := proc.Start(ctx)
	if err != nil || step.Type != bridgev2.LoginStepTypeCookies || step.CookiesParams.UserAgent != "TestBrowser/1.0" ||
		step.CookiesParams.URL != e.fake.srv.URL+"/chat/" {
		t.Fatalf("first step = %+v, %v", step, err)
	}
	done, err := proc.(bridgev2.LoginProcessCookies).SubmitCookies(ctx, cookies)
	if err != nil {
		return nil, err
	}
	if done.Type != bridgev2.LoginStepTypeComplete || done.CompleteParams.UserLogin == nil {
		t.Fatalf("last step = %+v", done)
	}
	return done.CompleteParams.UserLogin, nil
}

// TestLoginSyncAndSend logs in with the chat page's cookies, syncs a DM and a subreddit channel,
// receives a live reply, sends one, and renews the session when the homeserver drops the token.
func TestLoginSyncAndSend(t *testing.T) {
	ctx := context.Background()
	e := startEnv(t)
	ul, err := e.login(t, map[string]string{FieldSession: "good", FieldLoid: "l1"})
	if err != nil {
		t.Fatal(err)
	}
	if ul.ID != "t2_me" || ul.RemoteName != "u/matus" {
		t.Fatalf("login = %s %q", ul.ID, ul.RemoteName)
	}
	meta := ul.Metadata.(*UserLoginMetadata)
	if meta.Cookies["reddit_session"] != "good" || meta.Cookies["session_tracker"] == "" || meta.DeviceID != "DEV1" || meta.Username != "matus" {
		t.Fatalf("metadata = %+v", meta)
	}

	dm := e.conversation(t, dmRoom, "alice_r")
	if dm.Kind != "dm" || dm.Muted {
		t.Fatalf("DM = %+v", dm)
	}
	waitFor(t, "the DM's history", func() bool {
		items, _ := e.st.ListItems(ctx, dm.ID, 0, 10)
		return len(items) == 2
	})
	items, _ := e.st.ListItems(ctx, dm.ID, 0, 10)
	var mine, theirs int
	for _, it := range items {
		if it.FromMe && it.Summary == "hello alice" {
			mine++
		}
		if !it.FromMe && it.Summary == "hi from reddit" {
			theirs++
		}
	}
	if mine != 1 || theirs != 1 {
		t.Fatalf("DM items = %+v", items)
	}
	ch := e.conversation(t, channelRoom, "r/golang chat")
	waitFor(t, "the channel muted", func() bool {
		ch, _ = e.st.GetConversation(ctx, ch.ID)
		return ch.Muted
	})
	if ch.Kind == "dm" {
		t.Fatalf("channel = %+v", ch)
	}
	if conv, _, _ := e.st.ConversationIDByNativeID(ctx, string(localmx.RoomIDFor("reddit", networkid.PortalKey{ID: "!req:reddit.com", Receiver: "t2_me"}))); conv != 0 {
		t.Fatal("a chat request became a conversation")
	}

	// A live reply arrives with a reply relation and becomes a reply item.
	e.fake.locked(func() {
		e.fake.pending = append(e.fake.pending, map[string]any{dmRoom: map[string]any{"timeline": map[string]any{"events": []any{
			message("$a3", alice, "> <@t2_me:reddit.com> hello alice\n\nhow are you?", time.Now().UnixMilli(),
				map[string]any{"m.relates_to": map[string]any{"m.in_reply_to": map[string]any{"event_id": "$a2"}}}),
		}}}})
	})
	waitFor(t, "the live reply", func() bool {
		items, _ := e.st.ListItems(ctx, dm.ID, 0, 10)
		for _, it := range items {
			if it.Summary == "how are you?" {
				return it.Reply != nil && it.Reply.Summary == "hello alice"
			}
		}
		return false
	})

	// A message typed in most goes to Reddit as a reply.
	portal, err := e.br.GetExistingPortalByKey(ctx, networkid.PortalKey{ID: dmRoom, Receiver: "t2_me"})
	if err != nil || portal == nil {
		t.Fatal("no DM portal", err)
	}
	var replyTo *database.Message
	waitFor(t, "the live reply in the bridge", func() bool {
		replyTo, _ = e.br.DB.Message.GetFirstPartByID(ctx, "t2_me", "$a3")
		return replyTo != nil
	})
	res := e.br.QueueMatrixEvent(ctx, &event.Event{
		ID: localmx.RandomEventID(), RoomID: portal.MXID, Sender: localmx.OwnerMXID, Type: event.EventMessage, Timestamp: time.Now().UnixMilli(),
		Content: event.Content{Parsed: &event.MessageEventContent{MsgType: event.MsgText, Body: "fine, thanks",
			RelatesTo: (&event.RelatesTo{}).SetReplyTo(replyTo.MXID)}},
	})
	if res.Error != nil {
		t.Fatal(res.Error)
	}
	waitFor(t, "the sent message", func() bool {
		var ok bool
		e.fake.locked(func() {
			for _, s := range e.fake.sent {
				rel, _ := s["m.relates_to"].(map[string]any)
				reply, _ := rel["m.in_reply_to"].(map[string]any)
				ok = ok || (s["body"] == "fine, thanks" && reply["event_id"] == "$a3")
			}
		})
		return ok
	})

	// Alice reacts to the first message, then takes the reaction back; then deletes her reply.
	reactionsOf := func(summary string) (n int, redacted bool) {
		items, _ := e.st.ListItems(ctx, dm.ID, 0, 20)
		for _, it := range items {
			if it.Summary == summary {
				return len(it.Reactions), it.Redacted
			}
		}
		return -1, false
	}
	e.fake.locked(func() {
		e.fake.pending = append(e.fake.pending, map[string]any{dmRoom: map[string]any{"timeline": map[string]any{"events": []any{
			map[string]any{"type": "m.reaction", "event_id": "$r1", "sender": alice, "origin_server_ts": time.Now().UnixMilli(),
				"content": map[string]any{"m.relates_to": map[string]any{"rel_type": "m.annotation", "event_id": "$a2", "key": "👍"}}},
		}}}})
	})
	waitFor(t, "the reaction", func() bool { n, _ := reactionsOf("hello alice"); return n == 1 })
	e.fake.locked(func() {
		e.fake.pending = append(e.fake.pending, map[string]any{dmRoom: map[string]any{"timeline": map[string]any{"events": []any{
			map[string]any{"type": "m.room.redaction", "event_id": "$x1", "sender": alice, "redacts": "$r1", "origin_server_ts": time.Now().UnixMilli(), "content": map[string]any{}},
			map[string]any{"type": "m.room.redaction", "event_id": "$x2", "sender": alice, "redacts": "$a3", "origin_server_ts": time.Now().UnixMilli(), "content": map[string]any{}},
		}}}})
	})
	waitFor(t, "the reaction's removal", func() bool { n, _ := reactionsOf("hello alice"); return n == 0 })
	waitFor(t, "the reply's deletion", func() bool {
		items, _ := e.st.ListItems(ctx, dm.ID, 0, 20)
		for _, it := range items {
			if it.NativeID == string(replyTo.MXID) {
				return it.Redacted
			}
		}
		return false
	})

	// Marking the chat read sends the private receipt and the read marker.
	last, _ := e.br.DB.Message.GetFirstPartByID(ctx, "t2_me", "$a2")
	res = e.br.QueueMatrixEvent(ctx, localmx.ReadReceiptEvent(portal.MXID, last.MXID))
	if res.Error != nil {
		t.Fatal(res.Error)
	}
	waitFor(t, "the read marker", func() bool {
		var ok bool
		e.fake.locked(func() {
			for _, m := range e.fake.readMarks {
				ok = ok || (m["m.read.private"] == "$a2" && m["m.fully_read"] == "$a2" && m["m.read"] == nil)
			}
		})
		return ok
	})

	// The homeserver drops the token: the client mints a new one from the cookies and carries on,
	// on the same device.
	var mintedBefore int
	e.fake.locked(func() { mintedBefore = e.fake.minted; e.fake.rejectNext = true })
	waitFor(t, "a renewed session", func() bool {
		var ok bool
		e.fake.locked(func() {
			ok = e.fake.minted > mintedBefore && e.fake.logins[len(e.fake.logins)-1]["device_id"] == "DEV1"
		})
		return ok
	})
	e.fake.locked(func() {
		e.fake.pending = append(e.fake.pending, map[string]any{dmRoom: map[string]any{"timeline": map[string]any{"events": []any{
			message("$a4", alice, "still there?", time.Now().UnixMilli(), nil),
		}}}})
	})
	waitFor(t, "a message after renewal", func() bool {
		items, _ := e.st.ListItems(ctx, dm.ID, 0, 10)
		for _, it := range items {
			if it.Summary == "still there?" {
				return true
			}
		}
		return false
	})
}

// TestLoginRejectedCookies refuses a login whose cookies Reddit no longer accepts.
func TestLoginRejectedCookies(t *testing.T) {
	e := startEnv(t)
	_, err := e.login(t, map[string]string{FieldSession: "expired"})
	if !errors.Is(err, ErrSessionRejected) {
		t.Fatalf("err = %v", err)
	}
}

// TestLoginUsesPageToken takes the chat token the page's script read, without minting one.
func TestLoginUsesPageToken(t *testing.T) {
	e := startEnv(t)
	var tok string
	e.fake.locked(func() { tok = e.fake.token })
	if _, err := e.login(t, map[string]string{FieldSession: "good", FieldChatToken: tok}); err != nil {
		t.Fatal(err)
	}
	e.fake.locked(func() {
		if e.fake.minted != 0 {
			t.Fatalf("minted %d tokens", e.fake.minted)
		}
	})
}
