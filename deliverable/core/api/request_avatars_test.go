package api

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"strings"
	"sync"
	"testing"
	"time"

	"most/core/store"
)

func requestAvatarPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for x := 0; x < 4; x++ {
		for y := 0; y < 4; y++ {
			img.Set(x, y, color.RGBA{R: 200, G: 40, B: 90, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// fakeRequestAvatars serves every request picture with one PNG and counts the downloads.
func fakeRequestAvatars(t *testing.T) func() []string {
	t.Helper()
	data := requestAvatarPNG(t)
	var mu sync.Mutex
	var fetched []string
	previous := fetchRequestAvatarURL
	fetchRequestAvatarURL = func(_ context.Context, raw string) ([]byte, error) {
		mu.Lock()
		fetched = append(fetched, raw)
		mu.Unlock()
		return data, nil
	}
	t.Cleanup(func() { fetchRequestAvatarURL = previous })
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), fetched...)
	}
}

func requestEvents(events func() []map[string]any) []map[string]any {
	var out []map[string]any
	for _, evt := range events() {
		if evt["type"] == "request.new" {
			out = append(out, evt)
		}
	}
	return out
}

func requestEventAvatar(evt map[string]any) string {
	r, _ := evt["request"].(map[string]any)
	avatar, _ := r["avatar"].(string)
	return avatar
}

func addPersonWithAvatar(t *testing.T, st *store.Store, personID, identityID int64, name, avatar string) {
	t.Helper()
	ctx := context.Background()
	if _, err := st.DB.ExecContext(ctx, `INSERT INTO most_person (id, display_name, avatar) VALUES (?, ?, ?)`, personID, name, avatar); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.ExecContext(ctx, `INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, personID, identityID); err != nil {
		t.Fatal(err)
	}
}

// TestMessageRequestNotificationShowsTheSendersPicture checks requests.md "Notifications": a message
// request's notification shows its sender's picture as a message notification would (the person's
// chosen or contact photo first, then the network's), else the chat's picture.
func TestMessageRequestNotificationShowsTheSendersPicture(t *testing.T) {
	ctx := context.Background()
	c, events := newBareCore(t)
	st := c.Store
	_ = st.UpsertAccount(ctx, &store.Account{ID: "instagram:1", Kind: "chat", Network: "instagram"})
	const contactPhoto = "mxc://most.local/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const networkPhoto = "mxc://most.local/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	const chatPhoto = "mxc://most.local/cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"

	alice, _, _ := st.EnsureIdentity(ctx, "instagram", "alice.example", "")
	_ = st.SetIdentityAvatar(ctx, alice, networkPhoto)
	addPersonWithAvatar(t, st, 501, alice, "Alice", contactPhoto)
	bob, _, _ := st.EnsureIdentity(ctx, "instagram", "bob.example", "")
	_ = st.SetIdentityAvatar(ctx, bob, networkPhoto)

	send := func(native string, sender *int64) {
		conv, _, _ := st.EnsureConversation(ctx, "!"+native+":most.local", "instagram:1", "dm")
		_ = st.SetConversationAvatar(ctx, conv, chatPhoto)
		_, _ = st.SetConversationRequest(ctx, conv, true)
		it := &store.Item{AccountID: "instagram:1", ConversationID: conv, Kind: "message", NativeID: "$" + native,
			TS: time.Now().UnixMilli(), Summary: "hi", SenderIdentityID: sender}
		_, _ = st.InsertItem(ctx, it, true)
		(*sink)(c).ItemAdded(ctx, it, true)
	}
	send("alice", &alice)
	send("bob", &bob)
	send("carol", nil)
	got := requestEvents(events)
	if len(got) != 3 {
		t.Fatalf("request.new events = %d, want 3", len(got))
	}
	for i, want := range []string{contactPhoto, networkPhoto, chatPhoto} {
		if avatar := requestEventAvatar(got[i]); avatar != want {
			t.Fatalf("request %d picture = %q, want %q", i, avatar, want)
		}
	}
}

// TestStoredRequestPicturesAreDownloadedOnce checks requests.md "Notifications": a Discord friend
// request's picture, given as a web address, is downloaded once into the blob store, kept with the
// request and carried by its notification; a request without a picture carries none, so the app
// draws the letter avatar.
func TestStoredRequestPicturesAreDownloadedOnce(t *testing.T) {
	ctx := context.Background()
	c, events := newBareCore(t)
	st := c.Store
	fetched := fakeRequestAvatars(t)
	_ = st.UpsertAccount(ctx, &store.Account{ID: "discord:1", Kind: "chat", Network: "discord"})
	const web = "https://cdn.discordapp.com/avatars/1001/abc.png?size=128"
	read := func() []*store.StoredRequest {
		reqs := []*store.StoredRequest{
			{Kind: store.RequestFriend, NativeID: "1001", Name: "Alice", Avatar: web, Context: "Friend request"},
			{Kind: store.RequestFriend, NativeID: "1002", Name: "Bob", Context: "Friend request"},
		}
		c.localRequestAvatars(ctx, "discord:1", reqs)
		fresh, _, err := st.ReplaceRequests(ctx, "discord:1", []string{store.RequestFriend}, reqs, false)
		if err != nil {
			t.Fatal(err)
		}
		return fresh
	}
	fresh := read()
	for _, f := range fresh {
		f.Network = "discord"
		c.announceStoredRequest(f)
	}
	stored, err := st.ListRequests(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var alice string
	for _, r := range stored {
		if r.NativeID == "1001" {
			alice = r.Avatar
		} else if r.Avatar != "" {
			t.Fatalf("Bob's request has a picture %q", r.Avatar)
		}
	}
	if !strings.HasPrefix(alice, "mxc://") || !c.blobs.HasLocalAvatar(alice) {
		t.Fatalf("Alice's stored picture = %q, want a local blob", alice)
	}
	read()
	if n := len(fetched()); n != 1 {
		t.Fatalf("downloads = %d, want 1", n)
	}
	got := requestEvents(events)
	if len(got) != 2 {
		t.Fatalf("request.new events = %d, want 2", len(got))
	}
	pictures := map[string]string{}
	for _, evt := range got {
		r := evt["request"].(map[string]any)
		pictures[r["name"].(string)] = requestEventAvatar(evt)
	}
	if pictures["Alice"] != alice || pictures["Bob"] != "" {
		t.Fatalf("notification pictures = %v", pictures)
	}
}

// TestKnownRequesterPictureWins checks that a GitHub invitation from someone mux already knows
// shows that person's picture, not the one sent with the invitation, and downloads nothing.
func TestKnownRequesterPictureWins(t *testing.T) {
	ctx := context.Background()
	c, events := newBareCore(t)
	st := c.Store
	fetched := fakeRequestAvatars(t)
	_ = st.UpsertAccount(ctx, &store.Account{ID: "github:1", Kind: "chat", Network: "github"})
	const contactPhoto = "mxc://most.local/dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	alice, _, _ := st.EnsureIdentity(ctx, "github", "alice-example", "")
	addPersonWithAvatar(t, st, 601, alice, "Alice", contactPhoto)
	fresh, _, err := st.ReplaceRequests(ctx, "github:1", []string{store.RequestRepoInvite}, []*store.StoredRequest{{
		Kind: store.RequestRepoInvite, NativeID: "77", Name: "alice-example", Handle: "alice-example",
		Avatar: "https://avatars.githubusercontent.com/u/77?v=4", Context: "Invited you to example/app",
	}}, false)
	if err != nil || len(fresh) != 1 {
		t.Fatalf("fresh = %v, %v", fresh, err)
	}
	fresh[0].Network = "github"
	c.announceStoredRequest(fresh[0])
	got := requestEvents(events)
	if len(got) != 1 || requestEventAvatar(got[0]) != contactPhoto {
		t.Fatalf("request.new = %v, want Alice's contact photo", got)
	}
	if n := len(fetched()); n != 0 {
		t.Fatalf("downloads = %d, want none", n)
	}
}

// TestSteamRequestPictureFromAvatarHash checks that a Steam friend request's avatar hash becomes
// its picture: Steam's avatar address, downloaded for the notification and kept with the request.
func TestSteamRequestPictureFromAvatarHash(t *testing.T) {
	if got := steamRequestAvatarURL(steamDefaultAvatar); got != "" {
		t.Fatalf("default avatar URL = %q", got)
	}
	ctx := context.Background()
	c, events := newBareCore(t)
	fetched := fakeRequestAvatars(t)
	account := &store.Account{ID: "steam/76561197960265770", Kind: "chat", Network: steamNetwork}
	_ = c.Store.UpsertAccount(ctx, account)
	_ = c.Store.SetSourceState(ctx, account.ID, requestsSeededKey, "1")
	hash := strings.Repeat("ab", 20)
	if err := c.replaceSteamRequests(account, []steamRosterFriend{{ID: "76561197960265771", Name: "Alice", AvatarHash: hash}}); err != nil {
		t.Fatal(err)
	}
	c.sourcesWG.Wait()
	if f := fetched(); len(f) != 1 || f[0] != steamAvatarCDN+hash+"_full.jpg" {
		t.Fatalf("downloads = %v", f)
	}
	got := requestEvents(events)
	if len(got) != 1 || !strings.HasPrefix(requestEventAvatar(got[0]), "mxc://") {
		t.Fatalf("request.new = %v, want a local picture", got)
	}
	stored, _ := c.Store.ListRequests(ctx)
	if len(stored) != 1 || stored[0].Avatar != requestEventAvatar(got[0]) {
		t.Fatalf("stored = %+v", stored)
	}
	// The next roster push maps the address to the kept picture without downloading.
	if err := c.replaceSteamRequests(account, []steamRosterFriend{{ID: "76561197960265771", Name: "Alice", AvatarHash: hash}}); err != nil {
		t.Fatal(err)
	}
	c.sourcesWG.Wait()
	stored, _ = c.Store.ListRequests(ctx)
	if len(fetched()) != 1 || len(stored) != 1 || !strings.HasPrefix(stored[0].Avatar, "mxc://") {
		t.Fatalf("after a second push: downloads %v, stored %+v", fetched(), stored)
	}
}

// TestRequestPictureHostsAreRestricted checks that only the networks' avatar hosts are contacted.
func TestRequestPictureHostsAreRestricted(t *testing.T) {
	for _, raw := range []string{"https://example.com/a.png", "http://cdn.discordapp.com/a.png", "file:///etc/hosts"} {
		if _, err := fetchRequestAvatarURL(context.Background(), raw); err == nil {
			t.Fatalf("%s was fetched", raw)
		}
	}
}
