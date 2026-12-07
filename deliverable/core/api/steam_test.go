package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"os"
	"strings"

	"slices"
	"strconv"
	"testing"
	"time"

	"most/core/graph"
	"most/core/knowledge"
	"most/core/secrets"
	"most/core/store"
)

func TestSteamAccountAndMessageCopies(t *testing.T) {
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))

	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	c, err := New(Config{DataDir: t.TempDir(), Networks: []string{"none"}, SteamAndroid: true, SecretsKey: key})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Shutdown)

	const account = "steam/76561197960265770"
	const peer = "76561197960265771"
	creds := steamCredentials{AccountName: "alice-fixture", Token: "synthetic-token"}
	call(t, c, "steam.register", map[string]any{"id": account, "account": creds})
	var got steamCredentials
	if err = json.Unmarshal(call(t, c, "steam.credentials", map[string]string{"id": account}), &got); err != nil || got != creds {
		t.Fatalf("credential round trip failed: %v", err)
	}
	history := steamMessage{Peer: peer, Timestamp: 1700000000, Ordinal: 7, Text: "Hello", Backfill: true}
	var saved []*store.Item
	ingest := func(method string, message steamMessage) *store.Item {
		t.Helper()
		saved = nil
		if err := json.Unmarshal(call(t, c, method, map[string]any{"id": account, "messages": []steamMessage{message}}), &saved); err != nil ||
			len(saved) != 1 || saved[0] == nil {
			t.Fatalf("message ingestion failed: %v", err)
		}
		return saved[0]
	}
	first := ingest("steam.ingest", history)
	history.Backfill = false
	if dup := ingest("steam.ingest", history); dup.ID != first.ID {
		t.Fatal("live event duplicated history")
	}
	reply := steamMessage{Peer: peer, Timestamp: history.Timestamp, Ordinal: 8, Text: "Hi", Outgoing: true}
	sent := ingest("steam.sent", reply)
	if echo := ingest("steam.ingest", reply); echo.ID != sent.ID || !echo.FromMe {
		t.Fatal("echo duplicated sent item")
	}
	if target := call(t, c, "steam.target", map[string]int64{"conversation_id": first.ConversationID}); !json.Valid(target) ||
		string(target) != `{"id":"steam/76561197960265770","peer":"76561197960265771"}` {
		t.Fatalf("wrong target: %s", target)
	}
	if features, err := c.features(first.ConversationID); err != nil || !features.Chat || features.ReadReceipts {
		t.Fatalf("Steam text features: %+v, %v", features, err)
	}
	call(t, c, "account.remove", map[string]string{"account_id": account})
	if _, err := c.secrets.Get(steamSecretKey(account)); !errors.Is(err, secrets.ErrNotFound) {
		t.Fatalf("refresh token survived account removal: %v", err)
	}
}

func TestSteamRosterUpdatesGraphWithoutCreatingChats(t *testing.T) {
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))

	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	ready := make(chan struct{}, 1)
	directoryChanges := make(chan struct{}, 1)
	c, err := New(Config{DataDir: t.TempDir(), Networks: []string{"none"}, SteamAndroid: true, SecretsKey: key,
		OnEvent: func(raw []byte) {
			var evt struct{ Type string }
			if json.Unmarshal(raw, &evt) != nil {
				return
			}
			switch evt.Type {
			case "core.ready":
				ready <- struct{}{}
			case "directory.changed":
				select {
				case directoryChanges <- struct{}{}:
				default:
				}
			}
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Shutdown)
	select {
	case <-ready:
	case <-time.After(10 * time.Second):
		t.Fatal("core did not become ready")
	}

	const account = "steam/76561197960265770"
	const first = "76561197960265771"
	const second = "76561197960265772"
	call(t, c, "steam.register", map[string]any{"id": account, "account": steamCredentials{"fixture", "fixture-only"}})
	roster := func(friends ...steamRosterFriend) {
		if friends == nil {
			friends = []steamRosterFriend{}
		}
		call(t, c, "steam.roster", map[string]any{"id": account, "friends": friends})
	}
	steamNodes := func() map[string]graph.NetworkNode {
		var result graph.NetworkResult
		if err := json.Unmarshal(call(t, c, "graph.network", nil), &result); err != nil {
			t.Fatal(err)
		}
		nodes := map[string]graph.NetworkNode{}
		for _, node := range result.Nodes {
			if node.SteamFriend && slices.Contains(node.Networks, "steam") {
				nodes[node.Person.Name] = node
			}
		}
		return nodes
	}
	waitFor := func(check func(map[string]graph.NetworkNode) bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			nodes := steamNodes()
			if check(nodes) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("unexpected Steam Graph nodes: %+v", nodes)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	roster(steamRosterFriend{ID: first, Name: "Alice"}, steamRosterFriend{ID: second, Name: "Bob"}, steamRosterFriend{ID: "76561197960265770", Name: "Self"})
	select {
	case <-directoryChanges:
	case <-time.After(5 * time.Second):
		t.Fatal("Steam roster change did not notify directory readers")
	}
	waitFor(func(nodes map[string]graph.NetworkNode) bool {
		return len(nodes) == 2 && nodes["Alice"].Tier == "directory" && nodes["Bob"].Tier == "directory"
	})
	steamEvidence := func() knowledge.RecordPage {
		t.Helper()
		var page knowledge.RecordPage
		if err := json.Unmarshal(call(t, c, "data.source_records", knowledge.RecordQuery{
			AccountID: account, Collection: store.SteamRosterCollection,
		}), &page); err != nil {
			t.Fatal(err)
		}
		return page
	}
	beforePresence := steamEvidence()
	roster(steamRosterFriend{ID: first, Name: "Alice", Status: "online", Game: "Fixture Game"}, steamRosterFriend{ID: second, Name: "Bob"})
	if afterPresence := steamEvidence(); beforePresence.Revision != 1 || len(beforePresence.Records) != 2 ||
		afterPresence.Revision != beforePresence.Revision || !json.Valid(call(t, c, "data.source_coverage", map[string]string{"account_id": account})) {
		t.Fatalf("session presence refreshed persistent evidence: before=%+v after=%+v", beforePresence, afterPresence)
	}
	// Cache the graph before applying an avatar as the background Android worker would.
	avatarHash := strings.Repeat("a", 40)
	roster(steamRosterFriend{ID: first, Name: "Alice", AvatarHash: avatarHash}, steamRosterFriend{ID: second, Name: "Bob"})
	var photo bytes.Buffer
	if err := jpeg.Encode(&photo, image.NewGray(image.Rect(0, 0, 4, 4)), nil); err != nil {
		t.Fatal(err)
	}
	downloads := 0
	fetch := func(_ context.Context, hash string) ([]byte, error) {
		downloads++
		if hash != avatarHash {
			t.Fatalf("unexpected avatar download: %s", hash)
		}
		return photo.Bytes(), nil
	}
	refresh := func(hash string) {
		t.Helper()
		if err := c.refreshSteamAvatar(account, first, hash, fetch); err != nil {
			t.Fatal(err)
		}
	}
	refresh(avatarHash)
	waitFor(func(nodes map[string]graph.NetworkNode) bool {
		return strings.HasPrefix(nodes["Alice"].Person.Avatar, "mxc://most.local/")
	})
	refresh(avatarHash)
	roster(steamRosterFriend{ID: first, Name: "Alice", AvatarHash: "bad"}, steamRosterFriend{ID: second, Name: "Bob"})
	waitFor(func(nodes map[string]graph.NetworkNode) bool {
		return strings.HasPrefix(nodes["Alice"].Person.Avatar, "mxc://most.local/")
	})
	roster(steamRosterFriend{ID: first, Name: "Alice", AvatarHash: steamDefaultAvatar}, steamRosterFriend{ID: second, Name: "Bob"})
	refresh(avatarHash) // An older queued download cannot replace the new hash.
	refresh(steamDefaultAvatar)
	waitFor(func(nodes map[string]graph.NetworkNode) bool {
		return len(nodes) == 2 && nodes["Alice"].Person.Avatar == ""
	})
	if downloads != 1 {
		t.Fatalf("downloaded %d times", downloads)
	}

	var chats int
	if err := c.Store.DB.QueryRowContext(c.ctx, "SELECT COUNT(*) FROM most_conversation WHERE account_id = ?", account).Scan(&chats); err != nil || chats != 0 {
		t.Fatalf("directory made %d chats: %v", chats, err)
	}
	r, _ := json.Marshal(map[string]any{"method": "steam.roster", "params": map[string]any{"id": account}})
	var invalid Response
	_ = json.Unmarshal(c.Call(r), &invalid)
	if invalid.OK || len(steamNodes()) != 2 {
		t.Fatal("missing snapshot cleared the prior roster")
	}
	call(t, c, "steam.ingest", map[string]any{"id": account, "messages": []steamMessage{{
		Peer: first, Timestamp: 1700000000, Ordinal: 1, Text: "Existing chat",
	}}})
	roster(steamRosterFriend{ID: second, Name: "Bob Updated"})
	waitFor(func(nodes map[string]graph.NetworkNode) bool {
		return len(nodes) == 1 && nodes["Bob Updated"].SteamFriend
	})
	roster()
	waitFor(func(nodes map[string]graph.NetworkNode) bool { return len(nodes) == 0 })
	if conv, _, err := c.Store.ConversationIDByNativeID(c.ctx, account+"/"+first); err != nil || conv == 0 {
		t.Fatalf("chat went away with the friend relation: %v", err)
	}
}

func TestSteamIncomingFriendRequests(t *testing.T) {
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	c, err := New(Config{DataDir: t.TempDir(), Networks: []string{"none"}, SteamAndroid: true, SecretsKey: key})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Shutdown)
	const account = "steam/76561197960265770"
	const requester = "76561197960265771"
	call(t, c, "steam.register", map[string]any{"id": account, "account": steamCredentials{"fixture", "fixture-only"}})
	payload := map[string]any{"id": account, "friends": []steamRosterFriend{}}
	list := func() []RequestView {
		t.Helper()
		var response struct{ Requests []RequestView }
		if err := json.Unmarshal(call(t, c, "requests.list", nil), &response); err != nil {
			t.Fatal(err)
		}
		return response.Requests
	}
	payload["incoming"] = []steamRosterFriend{{ID: requester, Name: "Alice"}, {ID: "76561197960265770", Name: "Self"}}
	call(t, c, "steam.roster", payload)
	rows := list()
	if len(rows) != 1 || rows[0].Name != "Alice" || rows[0].Kind != store.RequestFriend ||
		rows[0].Network != steamNetwork || rows[0].OpenURL == "" || rows[0].Accept != "" || rows[0].Decline != "" {
		t.Fatalf("unexpected request rows: %+v", rows)
	}
	id := rows[0].ID
	delete(payload, "incoming")
	call(t, c, "steam.roster", payload)
	if len(list()) != 1 {
		t.Fatal("an omitted request snapshot cleared the stored request")
	}
	payload["incoming"] = []steamRosterFriend{{ID: requester, Name: "Alice Updated"}}
	call(t, c, "steam.roster", payload)
	if rows := list(); len(rows) != 1 || rows[0].ID != id || rows[0].Name != "Alice Updated" {
		t.Fatalf("persona update failed: %+v", rows)
	}
	payload["incoming"] = []steamRosterFriend{}
	call(t, c, "steam.roster", payload)
	if len(list()) != 0 {
		t.Fatal("request survived an empty complete snapshot")
	}
}

func TestSteamFirstMessageTargetUsesExactAccountAndProfile(t *testing.T) {
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	c, err := New(Config{DataDir: t.TempDir(), Networks: []string{"none"}, SteamAndroid: true, SecretsKey: key})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Shutdown)
	const left = "steam/76561197960265770"
	const right = "steam/76561197960265771"
	const peer = "76561197960265772"
	for _, account := range []string{left, right} {
		call(t, c, "steam.register", map[string]any{"id": account, "account": steamCredentials{"fixture", "fixture-only"}})
	}
	roster := func(account string, friends ...steamRosterFriend) {
		if friends == nil {
			friends = []steamRosterFriend{}
		}
		call(t, c, "steam.roster", map[string]any{"id": account, "friends": friends})
	}
	friend := steamRosterFriend{ID: peer, Name: "Alice", Status: "Online", Game: "Fixture Game", RichPresence: "In the lobby"}
	roster(left, friend)
	if _, err := c.people.Recompute(c.ctx); err != nil {
		t.Fatal(err)
	}
	var person, identity int64
	err = c.Store.DB.QueryRowContext(c.ctx, `SELECT pi.person_id, i.id FROM most_identity i
		JOIN most_person_identity pi ON pi.identity_id = i.id WHERE i.network = 'steam' AND i.native_id = ?`, peer).Scan(&person, &identity)
	if err != nil {
		t.Fatal(err)
	}
	var work store.Profile
	if err = json.Unmarshal(call(t, c, "profiles.create", map[string]any{"name": "Work"}), &work); err != nil {
		t.Fatal(err)
	}
	call(t, c, "profiles.set_account", map[string]any{"profile_id": work.ID, "account_id": right, "member": true})
	target := func(account, profile string) Response {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"method": "steam.friend_target", "params": map[string]any{
			"id": account, "person_id": person, "identity_id": identity, "profile_id": profile,
		}})
		var result Response
		if err := json.Unmarshal(c.Call(raw), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	if !target(left, "").OK || target(right, "").OK || target(left, work.ID).OK {
		t.Fatal("resolve ignored the account's roster or active profile")
	}
	readPlaying := func(profileID string) []steamPlayingContact {
		t.Helper()
		var playing []steamPlayingContact
		if err := json.Unmarshal(call(t, c, "steam.playing", map[string]any{"profile_id": profileID}), &playing); err != nil {
			t.Fatal(err)
		}
		return playing
	}
	if playing := readPlaying(work.ID); len(playing) != 0 {
		t.Fatalf("activity leaked from another profile: %+v", playing)
	}
	roster(right, friend)
	if !target(right, work.ID).OK {
		t.Fatal("confirmed friend unavailable on the selected account")
	}
	for _, profileID := range []string{"", work.ID} {
		if playing := readPlaying(profileID); len(playing) != 1 || playing[0].PersonID != person ||
			playing[0].Name != "Alice" || playing[0].Game != "Fixture Game" {
			t.Fatalf("incorrect strip activity: %+v", playing)
		}
	}
	readOption := func() *NewChatOption {
		t.Helper()
		var options personView
		if err := json.Unmarshal(call(t, c, "person.get", map[string]any{"person_id": person, "profile_id": work.ID}), &options); err != nil {
			t.Fatal(err)
		}
		if len(options.NewChats) != 1 || options.NewChats[0].AccountID != right {
			t.Fatalf("incorrect scoped channels: %+v", options.NewChats)
		}
		return options.NewChats[0]
	}
	if option := readOption(); !option.Available || option.SteamStatus != "Online" ||
		option.SteamGame != "Fixture Game" || !option.SteamInGame || option.SteamRichPresence != "In the lobby" {
		t.Fatalf("incorrect scoped presence: %+v", option)
	}
	roster(right, steamRosterFriend{ID: peer, Name: "Alice", Status: "Away", InGame: true})
	if option := readOption(); option.SteamStatus != "Away" || !option.SteamInGame || option.SteamGame != "" {
		t.Fatalf("unnamed game status: %+v", option)
	}
	roster(right, steamRosterFriend{ID: peer, Name: "Alice", Status: "Online"})
	if option := readOption(); option.SteamInGame || option.SteamGame != "" || option.SteamRichPresence != "" {
		t.Fatalf("stopped game stayed visible: %+v", option)
	}
	if playing := readPlaying(work.ID); len(playing) != 0 {
		t.Fatalf("stopped game stayed in the strip: %+v", playing)
	}
	roster(right, friend)
	call(t, c, "steam.state", map[string]any{"id": right, "state": "TRANSIENT_DISCONNECT"})
	if playing := readPlaying(work.ID); len(playing) != 0 {
		t.Fatalf("disconnected game stayed in the strip: %+v", playing)
	}
	call(t, c, "steam.state", map[string]any{"id": right, "state": "CONNECTED"})
	lastOnline := c.now().UnixMilli() - 60_000
	roster(right, steamRosterFriend{ID: peer, Name: "Alice", Status: "Offline", LastOnline: lastOnline,
		InGame: true, Game: "Stale game", RichPresence: "Stale presence"})
	if option := readOption(); option.SteamStatus != "Offline" || option.SteamLastOnline != lastOnline ||
		option.SteamInGame || option.SteamGame != "" || option.SteamRichPresence != "" {
		t.Fatalf("incorrect offline presence: %+v", option)
	}
	call(t, c, "steam.state", map[string]any{"id": right, "state": "TRANSIENT_DISCONNECT"})
	if option := readOption(); option.SteamStatus != "" || option.SteamLastOnline != 0 {
		t.Fatalf("disconnected presence stayed visible: %+v", option)
	}
	call(t, c, "steam.state", map[string]any{"id": right, "state": "CONNECTED"})
	roster(right, friend)
	var count int
	if err = c.Store.DB.QueryRowContext(c.ctx, "SELECT COUNT(*) FROM most_conversation WHERE account_id LIKE 'steam/%'").Scan(&count); err != nil || count != 0 {
		t.Fatalf("target lookup created %d chats: %v", count, err)
	}
	var sent []*store.Item
	if err = json.Unmarshal(call(t, c, "steam.sent", map[string]any{"id": right, "messages": []steamMessage{{
		Peer: peer, Text: "Fixture message", Timestamp: 1700000000, Ordinal: 7, Outgoing: true,
	}}}), &sent); err != nil || len(sent) != 1 || sent[0].ConversationID == 0 {
		t.Fatalf("confirmed send did not create a conversation: %+v, %v", sent, err)
	}
	if err = c.Store.DB.QueryRowContext(c.ctx, "SELECT COUNT(*) FROM most_conversation WHERE account_id = ?", left).Scan(&count); err != nil || count != 0 {
		t.Fatalf("confirmation leaked to another Steam account: %d, %v", count, err)
	}
	roster(right)
	if target(right, work.ID).OK || !target(left, "").OK {
		t.Fatal("revocation did not respect the individual account")
	}
}

func TestSteamPassiveFriendEvents(t *testing.T) {
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))

	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	typing := make(chan map[string]any, 8)
	c, err := New(Config{DataDir: t.TempDir(), Networks: []string{"none"}, SteamAndroid: true, SecretsKey: key,
		OnEvent: func(raw []byte) {
			var evt map[string]any
			if json.Unmarshal(raw, &evt) == nil && evt["type"] == "typing" {
				select {
				case typing <- evt:
				default:
				}
			}
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Shutdown)

	const account = "steam/76561197960265770"
	const own = "76561197960265770"
	const peer = "76561197960265771"
	const stranger = "76561197960265779"
	call(t, c, "steam.register", map[string]any{"id": account, "account": steamCredentials{"fixture", "fixture-only"}})
	ingest := func(message steamMessage) *store.Item {
		t.Helper()
		var saved []*store.Item
		if err := json.Unmarshal(call(t, c, "steam.ingest", map[string]any{"id": account, "messages": []steamMessage{message}}), &saved); err != nil ||
			len(saved) != 1 || saved[0] == nil {
			t.Fatalf("message ingestion failed: %v", err)
		}
		return saved[0]
	}
	unread := func(conv int64) int {
		t.Helper()
		got, err := c.Store.GetConversation(c.ctx, conv)
		if err != nil || got == nil {
			t.Fatal(err)
		}
		return got.UnreadCount
	}

	// Typing on a chat mux does not hold creates nothing.
	call(t, c, "steam.typing", map[string]any{"id": account, "peer": peer})
	var chats int
	if err := c.Store.DB.QueryRowContext(c.ctx, "SELECT COUNT(*) FROM most_conversation").Scan(&chats); err != nil || chats != 0 {
		t.Fatalf("typing created %d chats: %v", chats, err)
	}
	first := ingest(steamMessage{Peer: peer, PeerName: "Bob", Timestamp: 1700000000, Ordinal: 1, Text: "Hello", Backfill: true})
	conv := first.ConversationID
	for len(typing) > 0 {
		<-typing
	}
	call(t, c, "steam.typing", map[string]any{"id": account, "peer": peer})
	select {
	case evt := <-typing:
		if evt["conversation_id"] != float64(conv) || evt["typing"] != true || evt["timeout_ms"] != float64(10000) || evt["sender_name"] != "Bob" {
			t.Fatalf("typing event: %+v", evt)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("typing notice was not shown")
	}
	ingest(steamMessage{Peer: peer, Timestamp: 1700000010, Ordinal: 1, Text: "Are you there?"})
	select {
	case evt := <-typing:
		if evt["typing"] != false {
			t.Fatalf("message did not clear typing: %+v", evt)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("message did not clear typing")
	}

	invite := ingest(steamMessage{Peer: peer, Timestamp: 1700000020, Ordinal: 1, Kind: "game_invite", Game: "Fixture Quest"})
	var payload map[string]string
	if err := json.Unmarshal(invite.Payload, &payload); err != nil || payload["msgtype"] != "m.notice" ||
		invite.Summary != "Invited you to play Fixture Quest" {
		t.Fatalf("game invite notice: %q %s %v", invite.Summary, invite.Payload, err)
	}
	// The two live messages are unread; the history copy is not.
	if got := unread(conv); got != 2 {
		t.Fatalf("unread before read sync = %d", got)
	}

	// The user's other client read through the second message; the invite stays unread.
	call(t, c, "steam.read", map[string]any{"id": account, "peer": peer, "timestamp": 1700000010})
	if got := unread(conv); got != 1 {
		t.Fatalf("unread after read sync = %d", got)
	}
	call(t, c, "steam.read", map[string]any{"id": account, "peer": stranger, "timestamp": 1700000010})
	if err := c.Store.SetPref(c.ctx, store.UnreadFromScope, strconv.FormatInt(conv, 10), invite.NativeID); err != nil {
		t.Fatal(err)
	}
	call(t, c, "steam.read", map[string]any{"id": account, "peer": peer, "timestamp": 1700000030})
	if got := unread(conv); got != 1 {
		t.Fatalf("read sync cleared a chat marked unread in mux: %d", got)
	}
	if err := c.Store.ClearUnreadStart(c.ctx, conv); err != nil {
		t.Fatal(err)
	}
	call(t, c, "steam.read", map[string]any{"id": account, "peer": peer, "timestamp": 1700000030})
	if got := unread(conv); got != 0 {
		t.Fatalf("unread after full read sync = %d", got)
	}

	if own := ingest(steamMessage{Peer: peer, Timestamp: 1700000021, Ordinal: 1, Kind: "game_invite", Outgoing: true}); own.Summary != "You sent an invite to play a game" {
		t.Fatalf("own invite notice: %q", own.Summary)
	}

	var sent []*store.Item
	if err := json.Unmarshal(call(t, c, "steam.sent", map[string]any{"id": account, "messages": []steamMessage{{
		Peer: peer, Timestamp: 1700000040, Ordinal: 2, Text: "Yes", Outgoing: true,
	}}}), &sent); err != nil || len(sent) != 1 {
		t.Fatal(err)
	}
	react := func(reactor, reaction string, add bool) {
		t.Helper()
		call(t, c, "steam.reaction", map[string]any{"id": account, "reaction": steamReaction{
			Peer: peer, Timestamp: 1700000040, Ordinal: 2, Reactor: reactor, Type: "emoticon", Key: reaction, Add: add,
		}})
	}
	reactions := func() []store.Reaction {
		t.Helper()
		var items []store.Item
		if err := json.Unmarshal(call(t, c, "channel.items", map[string]any{"conversation_id": conv}), &items); err != nil {
			t.Fatal(err)
		}
		for _, it := range items {
			if it.NativeID == sent[0].NativeID {
				return it.Reactions
			}
		}
		t.Fatalf("sent message missing: %+v", items)
		return nil
	}
	react(peer, ":steamhappy:", true)
	react(peer, ":steamhappy:", true)
	react(own, ":steamhappy:", true)
	if got := reactions(); len(got) != 1 || got[0].Key != ":steamhappy:" || got[0].Count != 2 || !got[0].FromMe {
		t.Fatalf("reactions after add: %+v", got)
	}
	react(peer, ":steamhappy:", false)
	if got := reactions(); len(got) != 1 || got[0].Count != 1 || !got[0].FromMe {
		t.Fatalf("reactions after friend removal: %+v", got)
	}
	react(peer, ":steamhappy:", true)
	if got := reactions(); len(got) != 1 || got[0].Count != 2 {
		t.Fatalf("reaction could not be added again: %+v", got)
	}
	// Reactions to unknown messages and from a third account are ignored or rejected.
	call(t, c, "steam.reaction", map[string]any{"id": account, "reaction": steamReaction{
		Peer: peer, Timestamp: 1600000000, Ordinal: 9, Reactor: peer, Type: "emoticon", Key: ":steamsad:", Add: true,
	}})
	r, _ := json.Marshal(map[string]any{"method": "steam.reaction", "params": map[string]any{"id": account, "reaction": steamReaction{
		Peer: peer, Timestamp: 1700000040, Ordinal: 2, Reactor: stranger, Type: "emoticon", Key: ":steamsad:", Add: true,
	}}})
	var rejected Response
	if _ = json.Unmarshal(c.Call(r), &rejected); rejected.OK {
		t.Fatal("a third account's reaction was accepted")
	}

	// Nicknames follow confirmed friends and disappear when Steam removes them.
	roster := func(nicknames map[string]string) {
		t.Helper()
		params := map[string]any{"id": account, "friends": []steamRosterFriend{{ID: peer, Name: "Bob"}}}
		if nicknames != nil {
			params["nicknames"] = nicknames
		}
		call(t, c, "steam.roster", params)
	}
	nickname := func() string {
		t.Helper()
		var person int64
		if err := c.Store.DB.QueryRowContext(c.ctx, `SELECT pi.person_id FROM most_person_identity pi
			JOIN most_identity i ON i.id = pi.identity_id WHERE i.network = 'steam' AND i.native_id = ?`, peer).Scan(&person); err != nil {
			t.Fatal(err)
		}
		var details contactDetails
		if err := json.Unmarshal(call(t, c, "person.details", map[string]any{"person_id": person, "profile_id": store.EverythingProfile}), &details); err != nil {
			t.Fatal(err)
		}
		for _, row := range details.Rows {
			if row.Kind == "nickname" {
				return row.Value
			}
		}
		return ""
	}
	roster(map[string]string{peer: "Bobby", stranger: "Not a friend"})
	if got := nickname(); got != "Bobby" {
		t.Fatalf("nickname = %q", got)
	}
	revision := func() int64 {
		t.Helper()
		var page knowledge.RecordPage
		if err := json.Unmarshal(call(t, c, "data.source_records", knowledge.RecordQuery{
			AccountID: account, Collection: store.SteamNicknamesCollection,
		}), &page); err != nil {
			t.Fatal(err)
		}
		if len(page.Records) > 1 {
			t.Fatalf("nickname kept for a non-friend: %+v", page.Records)
		}
		return page.Revision
	}
	before := revision()
	roster(nil)
	roster(map[string]string{peer: "Bobby"})
	if after := revision(); after != before || nickname() != "Bobby" {
		t.Fatalf("unchanged nicknames rewrote evidence: %d -> %d", before, after)
	}
	roster(map[string]string{})
	if got := nickname(); got != "" {
		t.Fatalf("removed nickname still shown: %q", got)
	}
}

// TestSteamLiveMessagesUnreadAndNotify checks that a friend's live message counts as unread and
// notifies, while history fetched at connect and the user's own messages do neither (steam.md).
func TestSteamLiveMessagesUnreadAndNotify(t *testing.T) {
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	added := make(chan map[string]any, 16)
	c, err := New(Config{DataDir: t.TempDir(), Networks: []string{"none"}, SteamAndroid: true, SecretsKey: key,
		OnEvent: func(raw []byte) {
			var evt map[string]any
			if json.Unmarshal(raw, &evt) == nil && evt["type"] == "item.added" {
				select {
				case added <- evt:
				default:
				}
			}
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Shutdown)
	const account = "steam/76561197960265770"
	const peer = "76561197960265771"
	call(t, c, "steam.register", map[string]any{"id": account, "account": steamCredentials{"fixture", "fixture-only"}})
	now := time.Now().Unix()
	ingest := func(message steamMessage) (*store.Item, bool) {
		t.Helper()
		var saved []*store.Item
		if err := json.Unmarshal(call(t, c, "steam.ingest", map[string]any{"id": account, "messages": []steamMessage{message}}), &saved); err != nil ||
			len(saved) != 1 || saved[0] == nil {
			t.Fatalf("message ingestion failed: %v", err)
		}
		select {
		case evt := <-added:
			return saved[0], evt["notify"] == true
		case <-time.After(5 * time.Second):
			t.Fatal("no item.added event")
		}
		return nil, false
	}
	unread := func(conv int64) int {
		t.Helper()
		got, err := c.Store.GetConversation(c.ctx, conv)
		if err != nil || got == nil {
			t.Fatal(err)
		}
		return got.UnreadCount
	}
	history, notified := ingest(steamMessage{Peer: peer, PeerName: "Bob", Timestamp: now - 60, Ordinal: 1, Text: "Earlier", Backfill: true})
	if notified || unread(history.ConversationID) != 0 {
		t.Fatalf("history: notify=%v unread=%d", notified, unread(history.ConversationID))
	}
	if _, notified = ingest(steamMessage{Peer: peer, Timestamp: now, Ordinal: 1, Text: "Hi", Outgoing: true}); notified ||
		unread(history.ConversationID) != 0 {
		t.Fatalf("own message: notify=%v unread=%d", notified, unread(history.ConversationID))
	}
	if _, notified = ingest(steamMessage{Peer: peer, Timestamp: now + 1, Ordinal: 1, Text: "Are you there?"}); !notified ||
		unread(history.ConversationID) != 1 {
		t.Fatalf("live message: notify=%v unread=%d", notified, unread(history.ConversationID))
	}
}
