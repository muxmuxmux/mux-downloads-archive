package dedup

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"most/core/store"
)

const invite = "BEGIN:VCALENDAR\r\nMETHOD:REQUEST\r\nBEGIN:VEVENT\r\nUID:abc123@google.com\r\n" +
	"SUMMARY:Coffee with Nadja\r\nDTSTART;TZID=America/Toronto:20261201T100000\r\n" +
	"LOCATION:https://us02web.zoom.us/j/81234567890?pwd=x\r\nDESCRIPTION:Join: https://meet.google\r\n" +
	" .com/abc-defg-hij\\nSee you\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"

func TestKeysFromICS(t *testing.T) {
	keys := KeysFromICS([]byte(invite))
	start := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	want := []Key{
		{TypeICalUID, "abc123@google.com"},
		ZoomKey("81234567890", start),
		{TypeMeet, "abc-defg-hij"},
	}
	if fmt.Sprint(keys) != fmt.Sprint(want) {
		t.Fatalf("keys = %v\nwant %v", keys, want)
	}
	evs := ParseICS([]byte(invite))
	if len(evs) != 1 || evs[0].Summary != "Coffee with Nadja" || evs[0].Method != "REQUEST" {
		t.Fatalf("events: %+v", evs)
	}
	cancel := "BEGIN:VCALENDAR\nMETHOD:CANCEL\nBEGIN:VEVENT\nUID:abc123@google.com\nRECURRENCE-ID:20261208T150000Z\nEND:VEVENT\nEND:VCALENDAR\n"
	evs = ParseICS([]byte(cancel))
	if len(evs) != 1 || !evs[0].Cancelled {
		t.Fatalf("cancel: %+v", evs)
	}
	if k := KeysFromICS([]byte(cancel)); k[0].Value != "abc123@google.com@20261208T150000Z" {
		t.Fatalf("recurrence key: %v", k)
	}
}

func TestZoom(t *testing.T) {
	ids := ZoomIDsFromText("zoom.us/j/123456789 and zoommtg://zoom.us/join?action=join&confno=987654321 and zoom.us/j/123456789")
	if fmt.Sprint(ids) != "[123456789 987654321]" {
		t.Fatalf("ids: %v", ids)
	}
	a := ZoomKey("812 3456 7890", time.Date(2026, 12, 1, 15, 0, 20, 0, time.UTC))
	b := ZoomKey("81234567890", time.Date(2026, 12, 1, 14, 59, 50, 0, time.UTC))
	c := ZoomKey("81234567890", time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC))
	if a != b || a == c {
		t.Fatalf("zoom keys: %v %v %v", a, b, c)
	}
}

func TestAttachClustersAndMerges(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "most.db")+"?_foreign_keys=on&_txlock=immediate&_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := store.New(db)
	if err = s.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	conv, _, _ := s.EnsureConversation(ctx, "gmail:thread1", "gmail:me", "email_thread")
	item := func(native string) int64 {
		it := &store.Item{AccountID: "gmail:me", ConversationID: conv, Kind: "email", NativeID: native, TS: 1, Summary: native}
		if _, err := s.InsertItem(ctx, it, false); err != nil {
			t.Fatal(err)
		}
		return it.ID
	}
	start := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	ical, zoom := ICalKey("abc", time.Time{}), ZoomKey("81234567890", start)

	a1, err := Attach(ctx, s, item("invite"), "Coffee", start.UnixMilli(), []Key{ical})
	if err != nil || a1 == 0 {
		t.Fatal(err)
	}
	a2, _ := Attach(ctx, s, item("update"), "Coffee", 0, []Key{ical})
	if a2 != a1 {
		t.Fatalf("same ical uid should attach: %d %d", a1, a2)
	}
	a3, _ := Attach(ctx, s, item("zoom-mail"), "Zoom", 0, []Key{zoom})
	if a3 == a1 {
		t.Fatal("different keys should not attach")
	}
	// A calendar event carrying both keys merges the two activities into the oldest.
	a4, _ := Attach(ctx, s, item("event"), "Coffee", 0, []Key{ical, zoom})
	if a4 != a1 {
		t.Fatalf("merge target = %d, want %d", a4, a1)
	}
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM most_activity`).Scan(&n)
	if n != 1 {
		t.Fatalf("activities = %d", n)
	}
	_ = db.QueryRow(`SELECT COUNT(*) FROM most_item WHERE activity_id = ?`, a1).Scan(&n)
	if n != 4 {
		t.Fatalf("items in activity = %d", n)
	}
	keys, _ := ActivityKeys(ctx, s, a1)
	if len(keys) != 2 {
		t.Fatalf("keys: %v", keys)
	}
	if id, _ := Attach(ctx, s, item("plain"), "x", 0, nil); id != 0 {
		t.Fatal("no keys, no activity")
	}
	if err = MarkCancelled(ctx, s, a1); err != nil {
		t.Fatal(err)
	}
}
