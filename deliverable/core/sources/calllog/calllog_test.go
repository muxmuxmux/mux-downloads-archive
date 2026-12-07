package calllog

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"most/core/localmx"
	"most/core/people"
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

// fakeCallLog is the platform's call log: rows with growing IDs, some deleted later.
type fakeCallLog struct{ rows []Call }

func (f *fakeCallLog) newerThan(id int64) []Call {
	var out []Call
	for _, r := range f.rows {
		if r.ID > id {
			out = append(out, r)
		}
	}
	return out
}

func personOf(t *testing.T, s *store.Store, identity int64) int64 {
	t.Helper()
	var p int64
	if err := s.DB.QueryRow(`SELECT person_id FROM most_person_identity WHERE identity_id = ?`, identity).Scan(&p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSyncCallLog(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	people.SetDefaultRegion("")
	now := time.UnixMilli(1_800_000_000_000)
	sink := &recSink{}
	o := Options{Store: s, Sink: sink, Region: "CA", Now: func() time.Time { return now }}

	// Sofia is on WhatsApp with this number already.
	wa, _, _ := s.EnsureIdentity(ctx, "whatsapp", "16135550401", "")
	_ = s.SetIdentityName(ctx, wa, "Sofia")
	_ = s.AddIdentityKey(ctx, wa, "phone", "+16135550401")
	if _, err := people.Resolve(ctx, s, wa); err != nil {
		t.Fatal(err)
	}

	log := &fakeCallLog{rows: []Call{
		{ID: 10, Number: "(613) 555-0401", Type: TypeIncoming, Date: now.Add(-2 * time.Hour).UnixMilli(), Duration: 252, Name: "Sofia", SIM: "Work"},
		{ID: 11, Number: "+16135550401", Type: TypeOutgoing, Date: now.Add(-time.Hour).UnixMilli(), Duration: 35},
		{ID: 12, Number: "613 555 0100", Type: TypeMissed, Date: now.Add(-10 * time.Minute).UnixMilli()},
		{ID: 13, Number: "", Type: TypeIncoming, Date: now.Add(-5 * time.Minute).UnixMilli(), Duration: 3},
	}}
	last, _ := LastID(ctx, s)
	res, err := Sync(ctx, o, log.newerThan(last), false)
	if err != nil || res.Added != 4 || res.LastID != 13 {
		t.Fatalf("first sync: %+v, %v", res, err)
	}
	// The same rows again add nothing.
	if res, err = Sync(ctx, o, log.rows, false); err != nil || res.Added != 0 {
		t.Fatalf("second sync: %+v, %v", res, err)
	}
	if last, _ = LastID(ctx, s); last != 13 || len(log.newerThan(last)) != 0 {
		t.Errorf("high-water mark = %d", last)
	}

	// Sofia's calls are in one conversation whose identity groups with her WhatsApp identity.
	convID, _, _ := s.ConversationIDByNativeID(ctx, "androidcalllog/+16135550401")
	items, _ := s.ListItems(ctx, convID, 0, 10)
	if len(items) != 2 {
		t.Fatalf("Sofia's calls: %d", len(items))
	}
	var in, out *store.Item
	for _, it := range items {
		if it.FromMe {
			out = it
		} else {
			in = it
		}
	}
	if in == nil || out == nil || in.Summary != "Incoming call · 4:12" || out.Summary != "Outgoing call · 0:35" || in.Kind != "call" {
		t.Fatalf("items: %+v / %+v", in, out)
	}
	info := localmx.CallInfoOf(in.EventType, in.Payload)
	if info == nil || info.Direction != "incoming" || info.State != "ended" || info.DurationSec != 252 || info.SIM != "Work" || info.Number != "(613) 555-0401" {
		t.Errorf("call info: %+v", info)
	}
	if in.SenderIdentityID == nil || personOf(t, s, *in.SenderIdentityID) != personOf(t, s, wa) {
		t.Error("the call's number did not group with Sofia's WhatsApp")
	}

	// An unknown number is its own conversation, titled with the number; a hidden one goes to
	// "Private number".
	unknown, _, _ := s.ConversationIDByNativeID(ctx, "androidcalllog/+16135550100")
	conv, _ := s.GetConversation(ctx, unknown)
	if conv == nil || conv.Title != "+1 613-555-0100" || conv.UnreadCount != 1 {
		t.Fatalf("unknown number conversation: %+v", conv)
	}
	priv, _, _ := s.ConversationIDByNativeID(ctx, "androidcalllog/private")
	if c, _ := s.GetConversation(ctx, priv); c == nil || c.Title != "Private number" {
		t.Errorf("private number conversation: %+v", c)
	}

	// Missed calls do not notify unless the user turned it on.
	for i, n := range sink.notify {
		if n {
			t.Errorf("item %d notified with notifications off", i)
		}
	}
	o.NotifyMissed = true
	log.rows = append(log.rows,
		Call{ID: 14, Number: "613 555 0100", Type: TypeMissed, Date: now.Add(-time.Minute).UnixMilli()},
		Call{ID: 15, Number: "613 555 0100", Type: TypeMissed, Date: now.Add(-3 * time.Hour).UnixMilli()})
	sink.notify = nil
	if res, err = Sync(ctx, o, log.newerThan(13), false); err != nil || res.Added != 2 {
		t.Fatalf("third sync: %+v, %v", res, err)
	}
	if len(sink.notify) != 2 || !sink.notify[0] || sink.notify[1] {
		t.Errorf("only a recent missed call notifies: %v", sink.notify)
	}

	// A full reconcile drops calls deleted on the phone, and a conversation left empty.
	log.rows = log.rows[:2] // only Sofia's calls remain
	if res, err = Sync(ctx, o, log.rows, true); err != nil || res.Removed != 4 {
		t.Fatalf("full sync: %+v, %v", res, err)
	}
	if c, _ := s.GetConversation(ctx, unknown); c != nil {
		t.Error("the empty unknown-number conversation is still there")
	}
	if LastFull(ctx, s) != now.UnixMilli() {
		t.Error("the full reconcile time was not kept")
	}
	if acc, _ := s.GetAccount(ctx, AccountID); acc == nil || acc.Kind != "calls" || acc.StateMessage != "2 calls" {
		t.Errorf("account: %+v", acc)
	}
}
