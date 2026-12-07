package arrivals

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"most/core/store"
)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "most.db")+"?_foreign_keys=on&_txlock=immediate&_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s := store.New(db)
	if err = s.Upgrade(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s
}

type recSink struct {
	mu     sync.Mutex
	items  []*store.Item
	notify []bool
}

func (r *recSink) ItemAdded(_ context.Context, it *store.Item, notify bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.items = append(r.items, it)
	r.notify = append(r.notify, notify)
}
func (r *recSink) ConversationChanged(context.Context, int64) {}

// fakeFolder is the granted Quick Share folder: files appear as transfers finish.
type fakeFolder struct{ files []File }

func (f *fakeFolder) add(name, mime string, at time.Time) File {
	file := File{URI: "content://media/external/file/" + name, Name: name, Mime: mime, Size: 1024, Modified: at.UnixMilli()}
	f.files = append(f.files, file)
	return file
}

func (f *fakeFolder) remove(name string) {
	out := f.files[:0]
	for _, x := range f.files {
		if x.Name != name {
			out = append(out, x)
		}
	}
	f.files = out
}

const samsung = "com.samsung.android.app.sharelive"

func received(at time.Time, text string) Hint {
	return Hint{TS: at.UnixMilli(), Package: samsung, Title: "Quick Share", Text: text}
}

func TestParseHint(t *testing.T) {
	cases := []struct {
		h      Hint
		device string
		count  int
		ok     bool
	}{
		{Hint{Package: samsung, Title: "Quick Share", Text: "Received 3 files from Test Tablet"}, "Test Tablet", 3, true},
		{Hint{Package: samsung, Title: "Received from Test Phone", Text: "2 photos"}, "Test Phone", 2, true},
		{Hint{Package: samsung, Title: "Quick Share", Text: "File received from “Test iPhone”."}, "Test iPhone", 1, true},
		{Hint{Package: "com.google.android.gms", Title: "Quick Share", Text: "1 file received from Test Laptop"}, "Test Laptop", 1, true},
		{Hint{Package: samsung, Title: "Quick Share", Text: "Test Phone wants to share 2 files"}, "", 0, false},
		{Hint{Package: samsung, Title: "Quick Share", Text: "Receiving 2 files from Test Phone"}, "", 0, false},
		{Hint{Package: samsung, Title: "Quick Share", Text: "Couldn't receive files from Test Phone"}, "", 0, false},
		{Hint{Package: samsung, Title: "Quick Share", Text: "Sent to Test Phone"}, "", 0, false},
		{Hint{Package: "com.example.chat", Title: "Chat", Text: "Received a file from Test Phone"}, "", 0, false},
	}
	for i, c := range cases {
		r, ok := ParseHint(c.h)
		if ok != c.ok || r.Device != c.device || (ok && r.Count != c.count) {
			t.Errorf("case %d (%q / %q): got %+v %v", i, c.h.Title, c.h.Text, r, ok)
		}
	}
}

func convTitle(t *testing.T, st *store.Store, id int64) string {
	t.Helper()
	var title string
	if err := st.DB.QueryRow(`SELECT COALESCE(title, '') FROM most_conversation WHERE id = ?`, id).Scan(&title); err != nil {
		t.Fatal(err)
	}
	return title
}

func TestSync(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	sink := &recSink{}
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	o := Options{Store: st, Sink: sink, Names: true, Now: func() time.Time { return now }}
	folder := &fakeFolder{}

	// The first scan brings in what was already in the folder, read, under Unknown device.
	folder.add("old.pdf", "application/pdf", now.Add(-48*time.Hour))
	res, err := Sync(ctx, o, folder.files, nil, true)
	if err != nil || res.Added != 1 || res.Deferred != 0 {
		t.Fatalf("backfill: %+v %v", res, err)
	}
	old := sink.items[0]
	if old.Kind != "message" || old.AccountID != AccountID || old.BlobRef != folder.files[0].URI || old.Summary != "File: old.pdf" {
		t.Fatalf("backfill item: %+v", old)
	}
	if got := convTitle(t, st, old.ConversationID); got != "Quick Share · Unknown device" {
		t.Fatalf("backfill title %q", got)
	}
	var unread int
	_ = st.DB.QueryRow(`SELECT unread_count FROM most_conversation WHERE id = ?`, old.ConversationID).Scan(&unread)
	if unread != 0 {
		t.Fatalf("backfill unread %d", unread)
	}

	// A new photo with no notification yet is held back, then named by the notification.
	now = now.Add(time.Hour)
	folder.add("IMG_0001.jpg", "image/jpeg", now.Add(-10*time.Second))
	if res, _ = Sync(ctx, o, folder.files, nil, true); res.Added != 0 || res.Deferred != 1 {
		t.Fatalf("held back: %+v", res)
	}
	now = now.Add(30 * time.Second)
	if res, _ = Sync(ctx, o, folder.files, []Hint{received(now, "Received 1 file from Test Tablet")}, true); res.Added != 1 {
		t.Fatalf("named: %+v", res)
	}
	photo := sink.items[1]
	if got := convTitle(t, st, photo.ConversationID); got != "Quick Share · Test Tablet" {
		t.Fatalf("device title %q", got)
	}
	var p map[string]any
	_ = json.Unmarshal(photo.Payload, &p)
	if p["msgtype"] != "m.image" || p["most.content_uri"] != folder.files[1].URI || photo.Summary != "Photo" || photo.TS != now.UnixMilli() {
		t.Fatalf("photo: %s %+v", photo.Payload, photo)
	}
	_ = st.DB.QueryRow(`SELECT unread_count FROM most_conversation WHERE id = ?`, photo.ConversationID).Scan(&unread)
	if unread != 1 {
		t.Fatalf("arrival unread %d", unread)
	}

	// A second transfer from the same device, the notification first, joins its conversation.
	now = now.Add(time.Hour)
	hint := received(now, "Received 2 files from test  tablet")
	folder.add("notes.txt", "text/plain", now.Add(-20*time.Second))
	folder.add("clip.mp4", "video/mp4", now.Add(-5*time.Second))
	if res, _ = Sync(ctx, o, folder.files, []Hint{hint}, true); res.Added != 2 {
		t.Fatalf("second transfer: %+v", res)
	}
	for _, it := range sink.items[2:] {
		if it.ConversationID != photo.ConversationID {
			t.Fatalf("not in the device's conversation: %+v", it)
		}
	}

	// Without a notification after the hold, a file goes to Unknown device.
	now = now.Add(time.Hour)
	folder.add("mystery.zip", "application/zip", now.Add(-5*time.Second))
	_, _ = Sync(ctx, o, folder.files, nil, true)
	now = now.Add(3 * time.Minute)
	if res, _ = Sync(ctx, o, folder.files, nil, true); res.Added != 1 || sink.items[4].ConversationID != old.ConversationID {
		t.Fatalf("unknown after hold: %+v", res)
	}

	// A file still being written is skipped; a scan again adds nothing new.
	folder.files = append(folder.files, File{URI: "content://x/partial", Name: "big.mov.part", Size: 10})
	if res, _ = Sync(ctx, o, folder.files, nil, true); res.Added != 0 {
		t.Fatalf("rescan: %+v", res)
	}

	// A deleted file leaves the timeline; an incomplete listing removes nothing.
	folder.remove("notes.txt")
	if res, _ = Sync(ctx, o, folder.files[:1], nil, false); res.Removed != 0 {
		t.Fatalf("incomplete: %+v", res)
	}
	if res, _ = Sync(ctx, o, folder.files, nil, true); res.Removed != 1 {
		t.Fatalf("removed: %+v", res)
	}
	for i, n := range sink.notify {
		if n {
			t.Errorf("item %d notified", i)
		}
	}
	acc, _ := st.GetAccount(ctx, AccountID)
	if acc == nil || acc.Network != Network || acc.State != "CONNECTED" {
		t.Fatalf("account: %+v", acc)
	}
}

// Without notification access, new files are stored at once under Unknown device.
func TestSyncWithoutNames(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	sink := &recSink{}
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	o := Options{Store: st, Sink: sink, Now: func() time.Time { return now }}
	_, _ = Sync(ctx, o, nil, nil, true)
	folder := &fakeFolder{}
	folder.add("scan.pdf", "application/pdf", now.Add(time.Hour)) // a file time in the future
	res, err := Sync(ctx, o, folder.files, nil, true)
	if err != nil || res.Added != 1 || res.Deferred != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	if sink.items[0].TS != now.UnixMilli() {
		t.Fatalf("ts %d", sink.items[0].TS)
	}
}
