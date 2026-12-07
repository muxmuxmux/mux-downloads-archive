package outbound

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"most/core/store"
)

// fakeSender records sends; nothing reaches a network.
type fakeSender struct {
	sent    []string
	offline map[string]bool // network -> offline
	fail    map[string]bool // text -> fails
}

func (f *fakeSender) Ready(_ context.Context, conv *store.Conversation) error {
	if f.offline[conv.Network] {
		return fmt.Errorf("%s: %w", conv.Network, ErrOffline)
	}
	return nil
}

func (f *fakeSender) Send(_ context.Context, conv *store.Conversation, text string) (string, error) {
	if f.fail[text] {
		return "", errors.New("network said no")
	}
	f.sent = append(f.sent, text)
	return fmt.Sprintf("$sent-%d", len(f.sent)), nil
}

type fixture struct {
	st     *store.Store
	sender *fakeSender
	r      *Runner
	now    time.Time
	convs  map[string]int64
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "most.db")+"?_foreign_keys=on&_txlock=immediate&_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	st := store.New(db)
	ctx := context.Background()
	if err = st.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	f := &fixture{st: st, sender: &fakeSender{offline: map[string]bool{}, fail: map[string]bool{}}, now: time.Now(), convs: map[string]int64{}}
	for _, n := range []string{"whatsapp", "telegram"} {
		_ = st.UpsertAccount(ctx, &store.Account{ID: n + ":1", Kind: "chat", Network: n})
	}
	f.r = NewRunner(st, f.sender)
	f.r.Now = func() time.Time { return f.now }
	f.r.Delay = func() time.Duration { return 30 * time.Second }
	return f
}

func (f *fixture) conv(t *testing.T, network, name string) int64 {
	t.Helper()
	id, _, err := f.st.EnsureConversation(context.Background(), "!"+name+":"+network, network+":1", "dm")
	if err != nil {
		t.Fatal(err)
	}
	f.convs[name] = id
	return id
}

func (f *fixture) broadcast(t *testing.T, recipients ...[2]string) int64 {
	t.Helper()
	var rs []*store.BroadcastRecipient
	for _, r := range recipients {
		c, _ := f.st.GetConversation(context.Background(), f.convs[r[0]])
		rs = append(rs, &store.BroadcastRecipient{ConversationID: c.ID, Network: c.Network, Name: r[0], Text: r[1]})
	}
	id, err := f.st.CreateBroadcast(context.Background(), "Hi {first_name}", rs)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (f *fixture) step(t *testing.T) time.Time {
	t.Helper()
	next, err := f.r.Step(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return next
}

func TestThrottlePerNetwork(t *testing.T) {
	f := newFixture(t)
	f.conv(t, "whatsapp", "nadja")
	f.conv(t, "whatsapp", "eve")
	f.conv(t, "telegram", "adam")
	id := f.broadcast(t, [2]string{"nadja", "Hi Nadja"}, [2]string{"eve", "Hi Eve"}, [2]string{"adam", "Hi Adam"})

	// One send per network per step: Nadja on WhatsApp and Adam on Telegram go now; Eve waits.
	next := f.step(t)
	if len(f.sender.sent) != 2 || f.sender.sent[0] != "Hi Nadja" || f.sender.sent[1] != "Hi Adam" {
		t.Fatalf("sent = %v", f.sender.sent)
	}
	if want := f.now.Add(30 * time.Second); !next.Equal(want) {
		t.Fatalf("next = %v, want %v", next, want)
	}
	f.step(t)
	if len(f.sender.sent) != 2 {
		t.Fatal("sent before the throttle delay")
	}
	f.now = f.now.Add(31 * time.Second)
	if next = f.step(t); len(f.sender.sent) != 3 || f.sender.sent[2] != "Hi Eve" {
		t.Fatalf("sent = %v", f.sender.sent)
	}
	if next = f.step(t); !next.IsZero() {
		t.Fatalf("next = %v with an empty queue", next)
	}
	b, _ := f.st.GetBroadcast(context.Background(), id)
	if b.Sent != 3 || b.Queued != 0 || b.Status != "done" || b.Recipients[0].ItemNativeID != "$sent-1" {
		t.Fatalf("broadcast = %+v", b)
	}
}

func TestHourlyCap(t *testing.T) {
	f := newFixture(t)
	f.r.Delay = func() time.Duration { return 0 }
	var rs [][2]string
	for i := 0; i < MetaCap+2; i++ {
		name := fmt.Sprintf("p%d", i)
		f.conv(t, "whatsapp", name)
		rs = append(rs, [2]string{name, "hi " + name})
	}
	f.broadcast(t, rs...)
	for i := 0; i < MetaCap+5; i++ {
		f.step(t)
	}
	if len(f.sender.sent) != MetaCap {
		t.Fatalf("sent %d in an hour, cap is %d", len(f.sender.sent), MetaCap)
	}
	next := f.step(t)
	if next.Before(f.now.Add(59 * time.Minute)) {
		t.Fatalf("next = %v, want about an hour later", next)
	}
	f.now = f.now.Add(61 * time.Minute)
	f.step(t)
	f.step(t)
	if len(f.sender.sent) != MetaCap+2 {
		t.Fatalf("sent %d after the hour", len(f.sender.sent))
	}
}

func TestOfflineQueueRetryAndStop(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.conv(t, "telegram", "adam")
	f.conv(t, "whatsapp", "nadja")
	f.conv(t, "whatsapp", "eve")
	f.sender.offline["telegram"] = true
	f.sender.fail["Hi Nadja"] = true
	id := f.broadcast(t, [2]string{"adam", "Hi Adam"}, [2]string{"nadja", "Hi Nadja"}, [2]string{"eve", "Hi Eve"})

	f.step(t)
	b, _ := f.st.GetBroadcast(ctx, id)
	if b.Recipients[0].Status != "queued" || b.Recipients[1].Status != "failed" || b.Recipients[1].Error != "network said no" {
		t.Fatalf("after first step = %+v %+v", b.Recipients[0], b.Recipients[1])
	}
	// The offline account comes back: the waiting recipient is sent.
	f.sender.offline["telegram"] = false
	f.now = f.now.Add(time.Minute)
	f.step(t)
	b, _ = f.st.GetBroadcast(ctx, id)
	if b.Recipients[0].Status != "sent" || b.Recipients[2].Status != "sent" {
		t.Fatalf("after reconnect = %+v", b.Recipients)
	}
	// Retry re-queues only the failed one.
	f.sender.fail["Hi Nadja"] = false
	if n, _ := f.st.RetryFailed(ctx, id); n != 1 {
		t.Fatalf("retried %d", n)
	}
	f.now = f.now.Add(time.Minute)
	f.step(t)
	if len(f.sender.sent) != 3 {
		t.Fatalf("sent = %v; sent ones must never be resent", f.sender.sent)
	}

	// Stop cancels what is still queued.
	id2 := f.broadcast(t, [2]string{"adam", "Again"})
	if n, _ := f.st.StopBroadcast(ctx, id2); n != 1 {
		t.Fatalf("stopped %d", n)
	}
	f.now = f.now.Add(time.Minute)
	f.step(t)
	if len(f.sender.sent) != 3 {
		t.Fatal("a stopped broadcast sent")
	}
}

func TestInterruptedSendIsNeverRepeated(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.conv(t, "whatsapp", "nadja")
	id := f.broadcast(t, [2]string{"nadja", "Hi"})
	b, _ := f.st.GetBroadcast(ctx, id)
	if ok, _ := f.st.MarkRecipientSending(ctx, b.Recipients[0].ID); !ok {
		t.Fatal("not marked sending")
	}
	// The core stopped mid-send; on the next start the recipient is failed, not queued.
	r2 := NewRunner(f.st, f.sender)
	if n, _ := r2.Start(ctx); n != 1 {
		t.Fatalf("recovered %d", n)
	}
	if _, err := r2.Step(ctx); err != nil {
		t.Fatal(err)
	}
	b, _ = f.st.GetBroadcast(ctx, id)
	if len(f.sender.sent) != 0 || b.Recipients[0].Status != "failed" || b.Recipients[0].Error != store.InterruptedSendError {
		t.Fatalf("interrupted = %+v, sent %v", b.Recipients[0], f.sender.sent)
	}
}

// TestQueueResumesAfterRestart: a broadcast half sent when the core stopped carries on after the
// restart, throttled, and every recipient gets the message exactly once.
func TestQueueResumesAfterRestart(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.conv(t, "whatsapp", "alice")
	f.conv(t, "whatsapp", "bob")
	f.conv(t, "whatsapp", "carol")
	id := f.broadcast(t, [2]string{"alice", "a"}, [2]string{"bob", "b"}, [2]string{"carol", "c"})
	f.now = time.Now()
	f.step(t)
	if len(f.sender.sent) != 1 {
		t.Fatalf("sent %v before the stop", f.sender.sent)
	}

	// The core was off for ten minutes.
	now := f.now.Add(10 * time.Minute)
	r2 := NewRunner(f.st, f.sender)
	r2.Now = func() time.Time { return now }
	r2.Delay = func() time.Duration { return MinDelay }
	if n, err := r2.Start(ctx); err != nil || n != 0 {
		t.Fatalf("recovered %d, %v", n, err)
	}
	for i := 0; i < 10; i++ {
		if _, err := r2.Step(ctx); err != nil {
			t.Fatal(err)
		}
		now = now.Add(MinDelay)
	}
	if len(f.sender.sent) != 3 || f.sender.sent[0] != "a" || f.sender.sent[1] != "b" || f.sender.sent[2] != "c" {
		t.Fatalf("sent %v, want each recipient once", f.sender.sent)
	}
	b, _ := f.st.GetBroadcast(ctx, id)
	for _, rc := range b.Recipients {
		if rc.Status != "sent" {
			t.Errorf("%s = %s", rc.Name, rc.Status)
		}
	}
}

func TestThrottleContinuesAfterRestart(t *testing.T) {
	f := newFixture(t)
	f.conv(t, "whatsapp", "nadja")
	f.conv(t, "whatsapp", "eve")
	f.broadcast(t, [2]string{"nadja", "a"}, [2]string{"eve", "b"})
	f.now = time.Now()
	f.step(t)
	// A new runner (restart) right after must still wait at least MinDelay.
	r2 := NewRunner(f.st, f.sender)
	r2.Now = func() time.Time { return f.now.Add(time.Second) }
	next, err := r2.Step(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(f.sender.sent) != 1 || next.Before(f.now.Add(MinDelay-time.Second)) {
		t.Fatalf("sent %v, next %v", f.sender.sent, next)
	}
}

type fakeReviewedSender struct {
	*fakeSender
	st       *store.Store
	attempts int
}

func (f *fakeReviewedSender) ReadyReviewed(ctx context.Context, conv *store.Conversation, _ *store.BroadcastRecipient) error {
	return f.Ready(ctx, conv)
}

func (f *fakeReviewedSender) SendReviewed(ctx context.Context, conv *store.Conversation, lane *store.BroadcastRecipient) error {
	f.attempts++
	item := &store.Item{Kind: "message", FromMe: true, NativeID: fmt.Sprintf("$calendar-attempt-%d", f.attempts),
		ConversationID: conv.ID, AccountID: conv.AccountID, SendStatus: "pending", Summary: lane.Text, TS: time.Now().UnixMilli()}
	_, err := f.st.InsertItem(store.WithBlastRecipient(ctx, lane.ID), item, false)
	return err
}

func TestCalendarNoticeUsesReviewedQueueAndRetriesOnlyDefiniteFailure(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	convID := f.conv(t, "whatsapp", "alice")
	conv, err := f.st.GetConversation(ctx, convID)
	if err != nil {
		t.Fatal(err)
	}
	owner := &store.CalendarNotice{EventKey: "fixture-calendar-event", ProfileID: "everything", Proof: "{}", GroupID: 7, RoomID: 8}
	if err := f.st.RecordCalendarNoticeSave(ctx, *owner); err != nil {
		t.Fatal(err)
	}
	lanes := []*store.BroadcastRecipient{{
		ConversationID: conv.ID, Network: conv.Network, Text: "Event: Book club",
		FrozenAccountID: conv.AccountID, FrozenConversationNativeID: conv.NativeID,
	}}
	dispatch, err := f.st.CreateCalendarNoticeDispatch(ctx, owner, "fixture-review", lanes[0].Text, lanes)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.CreateCalendarNoticeDispatch(ctx, owner, "another-review", lanes[0].Text, lanes); err == nil {
		t.Fatal("queued a second dispatch for one event")
	}
	sender := &fakeReviewedSender{fakeSender: f.sender, st: f.st}
	f.r.Sender = sender
	f.sender.offline[conv.Network] = true
	f.step(t)
	if sender.attempts != 0 {
		t.Fatal("submitted while offline")
	}
	f.sender.offline[conv.Network] = false
	f.now = f.now.Add(time.Minute)
	f.step(t)
	load := func() *store.BroadcastRecipient {
		t.Helper()
		b, err := f.st.GetBroadcast(ctx, dispatch)
		if err != nil || b == nil || len(b.Recipients) != 1 {
			t.Fatalf("notice dispatch: %+v, %v", b, err)
		}
		return b.Recipients[0]
	}
	r := load()
	if !r.CalendarNotice || sender.attempts != 1 || len(f.sender.sent) != 0 || r.Status != "accepted" || r.ItemStatus != "pending" {
		t.Fatalf("pending reviewed attempt was not represented faithfully: %+v", r)
	}
	if _, err := f.st.SetItemSendStatus(ctx, r.ItemNativeID, "uncertain", "no acknowledgement"); err != nil {
		t.Fatal(err)
	}
	if err := f.st.RetryCalendarNoticeRecipient(ctx, dispatch, r.ID); err == nil || load().Status != "uncertain" {
		t.Fatal("an uncertain notice became retryable")
	}
	if _, err := f.st.SetItemSendStatus(ctx, r.ItemNativeID, "failed", "provider rejected the message"); err != nil {
		t.Fatal(err)
	}
	if err := f.st.RetryCalendarNoticeRecipient(ctx, dispatch, r.ID); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(time.Minute)
	f.step(t)
	retry := load()
	if retry.ItemNativeID == r.ItemNativeID || retry.ConversationID != conv.ID || sender.attempts != 2 {
		t.Fatalf("retry changed the route or reused the attempt: %+v", retry)
	}
	if _, err := f.st.SetItemSendStatus(ctx, retry.ItemNativeID, "sent", ""); err != nil {
		t.Fatal(err)
	}
	if got := load(); got.Status != "sent" || got.ItemStatus != "sent" {
		t.Fatalf("provider acknowledgement was not reflected exactly: %+v", got)
	}
}

func TestPersonMultiSendUsesReviewedQueueAndRetriesOnlyDefiniteFailure(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	convID := f.conv(t, "whatsapp", "alice")
	conv, err := f.st.GetConversation(ctx, convID)
	if err != nil {
		t.Fatal(err)
	}
	owner := store.PersonMultiSendOwner{PersonID: 1, ProfileID: "everything"}
	lanes := []*store.BroadcastRecipient{{
		ConversationID: conv.ID, Network: conv.Network, Text: "Event: Book club",
		FrozenAccountID: conv.AccountID, FrozenConversationNativeID: conv.NativeID,
	}}
	dispatch, err := f.st.CreatePersonMultiSend(ctx, owner, "fixture-review", lanes[0].Text, lanes)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.CreatePersonMultiSend(ctx, owner, "fixture-review", lanes[0].Text, lanes); err == nil {
		t.Fatal("queued a second dispatch for one review")
	}
	sender := &fakeReviewedSender{fakeSender: f.sender, st: f.st}
	f.r.Sender = sender
	f.sender.offline[conv.Network] = true
	f.step(t)
	if sender.attempts != 0 {
		t.Fatal("submitted while offline")
	}
	f.sender.offline[conv.Network] = false
	f.now = f.now.Add(time.Minute)
	f.step(t)
	load := func() *store.BroadcastRecipient {
		t.Helper()
		b, err := f.st.GetBroadcast(ctx, dispatch)
		if err != nil || b == nil || len(b.Recipients) != 1 {
			t.Fatalf("notice dispatch: %+v, %v", b, err)
		}
		return b.Recipients[0]
	}
	r := load()
	if !r.PersonMultiSend || sender.attempts != 1 || len(f.sender.sent) != 0 || r.Status != "accepted" || r.ItemStatus != "pending" {
		t.Fatalf("pending reviewed attempt was not represented faithfully: %+v", r)
	}
	if _, err := f.st.SetItemSendStatus(ctx, r.ItemNativeID, "uncertain", "no acknowledgement"); err != nil {
		t.Fatal(err)
	}
	if err := f.st.RetryPersonMultiSendRecipient(ctx, dispatch, r.ID, 0); err == nil || load().Status != "uncertain" {
		t.Fatal("an uncertain notice became retryable")
	}
	if _, err := f.st.SetItemSendStatus(ctx, r.ItemNativeID, "failed", "provider rejected the message"); err != nil {
		t.Fatal(err)
	}
	if err := f.st.RetryPersonMultiSendRecipient(ctx, dispatch, r.ID, 0); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(time.Minute)
	f.step(t)
	retry := load()
	if retry.ItemNativeID == r.ItemNativeID || retry.ConversationID != conv.ID || sender.attempts != 2 {
		t.Fatalf("retry changed the route or reused the attempt: %+v", retry)
	}
	if _, err := f.st.SetItemSendStatus(ctx, retry.ItemNativeID, "sent", ""); err != nil {
		t.Fatal(err)
	}
	if got := load(); got.Status != "sent" || got.ItemStatus != "sent" {
		t.Fatalf("provider acknowledgement was not reflected exactly: %+v", got)
	}
}

type disconnectingPersonSender struct {
	*fakeReviewedSender
	disconnectBeforeSubmission bool
	disconnectAfterSubmission  bool
}

func (s *disconnectingPersonSender) SendReviewed(ctx context.Context, conv *store.Conversation, lane *store.BroadcastRecipient) error {
	if s.disconnectBeforeSubmission {
		s.disconnectBeforeSubmission = false
		return ErrOffline
	}
	if err := s.fakeReviewedSender.SendReviewed(ctx, conv, lane); err != nil {
		return err
	}
	if s.disconnectAfterSubmission {
		return ErrOffline
	}
	return nil
}

func TestPersonMultiSendWaitsOnlyWhenDisconnectionPrecedesAllNativeAttempts(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	id := f.conv(t, "whatsapp", "alice")
	conv, err := f.st.GetConversation(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	owner := store.PersonMultiSendOwner{PersonID: 1, ProfileID: "everything"}
	lane := &store.BroadcastRecipient{
		ConversationID: id, Network: conv.Network, FrozenAccountID: conv.AccountID,
		FrozenConversationNativeID: conv.NativeID, Text: "Fixture message",
	}
	dispatch, err := f.st.CreatePersonMultiSend(ctx, owner, "fixture-before-submission", lane.Text, []*store.BroadcastRecipient{lane})
	if err != nil {
		t.Fatal(err)
	}
	load := func() *store.BroadcastRecipient {
		t.Helper()
		b, err := f.st.GetBroadcast(ctx, dispatch)
		if err != nil || b == nil || len(b.Recipients) != 1 {
			t.Fatalf("missing dispatch: %v", err)
		}
		return b.Recipients[0]
	}
	sender := &disconnectingPersonSender{
		fakeReviewedSender:         &fakeReviewedSender{fakeSender: f.sender, st: f.st},
		disconnectBeforeSubmission: true,
		disconnectAfterSubmission:  true,
	}
	f.r.Sender = sender

	f.step(t)
	waiting := load()
	if sender.attempts != 0 || waiting.Status != "waiting" || waiting.ItemNativeID != "" || waiting.Attempts != 0 {
		t.Fatalf("pre-submission disconnect created a terminal or recorded send: %+v", waiting)
	}
	f.now = f.now.Add(OfflineRetry)
	f.step(t)
	accepted := load()
	if sender.attempts != 1 || accepted.Status != "accepted" || accepted.ItemNativeID == "" || accepted.Attempts != 1 {
		t.Fatalf("recorded submission was automatically requeued: %+v", accepted)
	}
	f.now = f.now.Add(time.Minute)
	f.step(t)
	if sender.attempts != 1 {
		t.Fatal("an accepted route submitted again")
	}
}

// laneSender is a reviewed sender whose readiness is set per account.
type laneSender struct {
	*fakeReviewedSender
	offline  map[string]bool  // account -> offline
	readyErr map[string]error // account -> readiness error
	checks   map[string]int   // account -> readiness checks
}

func (f *laneSender) ReadyReviewed(_ context.Context, conv *store.Conversation, lane *store.BroadcastRecipient) error {
	f.checks[lane.FrozenAccountID]++
	if f.offline[lane.FrozenAccountID] {
		return fmt.Errorf("%s: %w", lane.FrozenAccountID, ErrOffline)
	}
	return f.readyErr[lane.FrozenAccountID]
}

func (f *laneSender) Ready(_ context.Context, conv *store.Conversation) error {
	if f.offline[conv.AccountID] {
		return fmt.Errorf("%s: %w", conv.AccountID, ErrOffline)
	}
	return nil
}

func newLaneFixture(t *testing.T) (*fixture, *laneSender) {
	t.Helper()
	f := newFixture(t)
	_ = f.st.UpsertAccount(context.Background(), &store.Account{ID: "whatsapp:2", Kind: "chat", Network: "whatsapp"})
	sender := &laneSender{fakeReviewedSender: &fakeReviewedSender{fakeSender: f.sender, st: f.st},
		offline: map[string]bool{}, readyErr: map[string]error{}, checks: map[string]int{}}
	f.r.Sender = sender
	return f, sender
}

func (f *fixture) accountConv(t *testing.T, account, name string) *store.Conversation {
	t.Helper()
	ctx := context.Background()
	id, _, err := f.st.EnsureConversation(ctx, "!"+name+":"+account, account, "dm")
	if err != nil {
		t.Fatal(err)
	}
	f.convs[name] = id
	conv, err := f.st.GetConversation(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return conv
}

// reviewedDispatch queues one reviewed lane per conversation, in order.
func (f *fixture) reviewedDispatch(t *testing.T, key string, convs ...*store.Conversation) int64 {
	t.Helper()
	ctx := context.Background()
	owner := &store.CalendarNotice{EventKey: key, ProfileID: "everything", Proof: "{}", GroupID: 7, RoomID: 8}
	if err := f.st.RecordCalendarNoticeSave(ctx, *owner); err != nil {
		t.Fatal(err)
	}
	var lanes []*store.BroadcastRecipient
	for _, conv := range convs {
		lanes = append(lanes, &store.BroadcastRecipient{ConversationID: conv.ID, Network: conv.Network, Text: "Event: Book club",
			FrozenAccountID: conv.AccountID, FrozenConversationNativeID: conv.NativeID})
	}
	id, err := f.st.CreateCalendarNoticeDispatch(ctx, owner, key+"-review", "Event: Book club", lanes)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (f *fixture) recipients(t *testing.T, id int64) []*store.BroadcastRecipient {
	t.Helper()
	b, err := f.st.GetBroadcast(context.Background(), id)
	if err != nil || b == nil {
		t.Fatalf("broadcast %d: %+v, %v", id, b, err)
	}
	return b.Recipients
}

func TestWaitingAccountDoesNotBlockAnotherAccountOnTheNetwork(t *testing.T) {
	f, sender := newLaneFixture(t)
	alice := f.accountConv(t, "whatsapp:1", "alice")
	bob := f.accountConv(t, "whatsapp:2", "bob")
	carol := f.accountConv(t, "whatsapp:2", "carol")
	sender.offline["whatsapp:1"] = true
	id := f.reviewedDispatch(t, "fixture-lanes", alice, bob, carol)

	f.step(t)
	r := f.recipients(t, id)
	if r[0].Status != "waiting" || r[1].Status != "accepted" || r[2].Status != "queued" || sender.attempts != 1 {
		t.Fatalf("a waiting account held back another account: %s %s %s, attempts %d", r[0].Status, r[1].Status, r[2].Status, sender.attempts)
	}
	// The network throttle still allows only one send at a time on WhatsApp.
	f.now = f.now.Add(10 * time.Second)
	f.step(t)
	if sender.attempts != 1 {
		t.Fatal("sent before the network throttle delay")
	}
	f.now = f.now.Add(31 * time.Second)
	f.step(t)
	if r = f.recipients(t, id); r[0].Status != "waiting" || r[2].Status != "accepted" || sender.attempts != 2 {
		t.Fatalf("after the delay: %s %s, attempts %d", r[0].Status, r[2].Status, sender.attempts)
	}
	sender.offline["whatsapp:1"] = false
	f.now = f.now.Add(time.Minute)
	f.step(t)
	if r = f.recipients(t, id); r[0].Status != "accepted" || sender.attempts != 3 {
		t.Fatalf("the reconnected account did not send: %s, attempts %d", r[0].Status, sender.attempts)
	}
}

func TestLegacyWaitingAccountDoesNotBlockAnotherAccount(t *testing.T) {
	f, sender := newLaneFixture(t)
	f.accountConv(t, "whatsapp:1", "alice")
	f.accountConv(t, "whatsapp:2", "bob")
	sender.offline["whatsapp:1"] = true
	id := f.broadcast(t, [2]string{"alice", "Hi Alice"}, [2]string{"bob", "Hi Bob"})
	f.step(t)
	if r := f.recipients(t, id); r[0].Status != "queued" || r[1].Status != "sent" || len(f.sender.sent) != 1 {
		t.Fatalf("legacy lanes: %s %s, sent %v", r[0].Status, r[1].Status, f.sender.sent)
	}
}

func TestTransientReadinessErrorKeepsLaneQueued(t *testing.T) {
	f, sender := newLaneFixture(t)
	alice := f.accountConv(t, "whatsapp:1", "alice")
	sender.readyErr["whatsapp:1"] = errors.New("database is locked")
	id := f.reviewedDispatch(t, "fixture-transient", alice)

	next := f.step(t)
	if r := f.recipients(t, id); r[0].Status != "waiting" || r[0].Error != WaitStorageBusy || sender.attempts != 0 {
		t.Fatalf("a transient readiness error did not wait with its reason: %+v, attempts %d", r[0], sender.attempts)
	}
	if want := f.now.Add(OfflineRetry); !next.Equal(want) {
		t.Fatalf("next = %v, want %v", next, want)
	}
	f.now = f.now.Add(OfflineRetry)
	next = f.step(t)
	if want := f.now.Add(2 * OfflineRetry); !next.Equal(want) || sender.checks["whatsapp:1"] != 2 {
		t.Fatalf("backoff next = %v, want %v, checks %d", next, want, sender.checks["whatsapp:1"])
	}
	f.now = f.now.Add(OfflineRetry)
	f.step(t)
	if sender.checks["whatsapp:1"] != 2 {
		t.Fatal("checked again before the backoff elapsed")
	}
	delete(sender.readyErr, "whatsapp:1")
	f.now = f.now.Add(OfflineRetry)
	f.step(t)
	if r := f.recipients(t, id); r[0].Status != "accepted" || sender.attempts != 1 {
		t.Fatalf("the lane did not send once the check passed: %+v, attempts %d", r[0], sender.attempts)
	}
}

func TestRouteValidationErrorFailsLane(t *testing.T) {
	f, sender := newLaneFixture(t)
	alice := f.accountConv(t, "whatsapp:1", "alice")
	sender.readyErr["whatsapp:1"] = fmt.Errorf("check: %w", RouteUnavailable("the reviewed chat is no longer in this profile"))
	id := f.reviewedDispatch(t, "fixture-route", alice)
	f.step(t)
	if r := f.recipients(t, id); r[0].Status != "failed" || r[0].Error != "the reviewed route is no longer available" || sender.attempts != 0 {
		t.Fatalf("a route-validation error did not fail the lane: %+v, attempts %d", r[0], sender.attempts)
	}
}

func TestCheckBackoffIsCapped(t *testing.T) {
	if checkBackoff(1) != OfflineRetry || checkBackoff(2) != 2*OfflineRetry || checkBackoff(100) != MaxCheckRetry {
		t.Fatal("unexpected backoff")
	}
}

func TestTransientReadinessWaitReasonIsUserFacing(t *testing.T) {
	f, sender := newLaneFixture(t)
	alice := f.accountConv(t, "whatsapp:1", "alice")
	sender.readyErr["whatsapp:1"] = errors.New("disk I/O error: /data/fixture/most.db")
	id := f.reviewedDispatch(t, "fixture-reason", alice)
	f.step(t)
	if r := f.recipients(t, id); r[0].Status != "waiting" || r[0].Error != WaitCheckRoute {
		t.Fatalf("waiting reason = %q (%s), want %q", r[0].Error, r[0].Status, WaitCheckRoute)
	}
	b, _ := f.st.GetBroadcast(context.Background(), id)
	if b.Queued != 1 || b.Status == "done" {
		t.Fatalf("a waiting lane is not pending: %+v", b)
	}
	// Going offline replaces the reason with the plain account wait.
	sender.offline["whatsapp:1"] = true
	f.now = f.now.Add(MaxCheckRetry)
	f.step(t)
	if r := f.recipients(t, id); r[0].Status != "waiting" || r[0].Error != "" {
		t.Fatalf("offline wait kept a stale reason: %+v", r[0])
	}
}

// stallLane runs readiness checks until the lane leaves the transient backoff.
func stallLane(t *testing.T, f *fixture, id int64, step time.Duration) int {
	t.Helper()
	for i := 1; i <= 50; i++ {
		f.step(t)
		if r := f.recipients(t, id); r[0].Status == "attention" {
			return i
		}
		f.now = f.now.Add(step)
	}
	t.Fatal("the lane never needed attention")
	return 0
}

func TestStalledReadinessNeedsAttentionAfterEightChecks(t *testing.T) {
	f, sender := newLaneFixture(t)
	alice := f.accountConv(t, "whatsapp:1", "alice")
	sender.readyErr["whatsapp:1"] = errors.New("database is locked")
	id := f.reviewedDispatch(t, "fixture-attention-count", alice)
	// Each check runs as soon as its backoff allows.
	for i := 0; i < 50; i++ {
		f.step(t)
		if r := f.recipients(t, id); r[0].Status == "attention" {
			break
		}
		f.now = f.now.Add(checkBackoff(sender.checks["whatsapp:1"]))
	}
	r := f.recipients(t, id)
	if r[0].Status != "attention" || sender.checks["whatsapp:1"] != AttentionChecks || r[0].Error != WaitStorageBusy || sender.attempts != 0 {
		t.Fatalf("after %d checks: %+v, attempts %d", sender.checks["whatsapp:1"], r[0], sender.attempts)
	}
	b, _ := f.st.GetBroadcast(context.Background(), id)
	if b.Attention != 1 || b.Failed != 0 || b.Queued != 0 || b.Status == "done" {
		t.Fatalf("a lane that needs attention is miscounted: %+v", b)
	}
	// It is out of the queue: no more checks run on their own.
	f.now = f.now.Add(time.Hour)
	f.step(t)
	if sender.checks["whatsapp:1"] != AttentionChecks {
		t.Fatal("a lane that needs attention was checked again without Retry")
	}
}

func TestStalledReadinessNeedsAttentionAfterThirtyMinutes(t *testing.T) {
	f, sender := newLaneFixture(t)
	alice := f.accountConv(t, "whatsapp:1", "alice")
	sender.readyErr["whatsapp:1"] = errors.New("database is locked")
	id := f.reviewedDispatch(t, "fixture-attention-time", alice)
	stallLane(t, f, id, MaxCheckRetry)
	if n := sender.checks["whatsapp:1"]; n >= AttentionChecks {
		t.Fatalf("the time cap did not apply first: %d checks", n)
	}
}

func TestNeedsAttentionRetryResumesAndCancelStops(t *testing.T) {
	ctx := context.Background()
	f, sender := newLaneFixture(t)
	alice := f.accountConv(t, "whatsapp:1", "alice")
	bob := f.accountConv(t, "whatsapp:2", "bob")
	sender.readyErr["whatsapp:1"] = errors.New("database is locked")
	sender.readyErr["whatsapp:2"] = errors.New("database is locked")
	id := f.reviewedDispatch(t, "fixture-attention-actions", alice, bob)
	for i := 0; i < 60; i++ {
		f.step(t)
		r := f.recipients(t, id)
		if r[0].Status == "attention" && r[1].Status == "attention" {
			break
		}
		f.now = f.now.Add(MaxCheckRetry)
	}
	r := f.recipients(t, id)
	if r[0].Status != "attention" || r[1].Status != "attention" {
		t.Fatalf("setup: %s %s", r[0].Status, r[1].Status)
	}
	if err := f.st.RecheckRecipient(ctx, id, r[1].ID+1000); err == nil {
		t.Fatal("rechecked a recipient outside the dispatch")
	}

	// Retry resets the backoff and reruns only the readiness check.
	delete(sender.readyErr, "whatsapp:1")
	if err := f.st.RecheckRecipient(ctx, id, r[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := f.st.RecheckRecipient(ctx, id, r[0].ID); err == nil {
		t.Fatal("a queued recipient was rechecked twice")
	}
	f.now = f.now.Add(time.Second)
	f.step(t)
	if r = f.recipients(t, id); r[0].Status != "accepted" || sender.attempts != 1 {
		t.Fatalf("retry did not resume the lane: %+v, attempts %d", r[0], sender.attempts)
	}

	// Retry while the check still fails starts a fresh backoff instead of needing attention at once.
	if err := f.st.RecheckRecipient(ctx, id, r[1].ID); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(time.Minute)
	f.step(t)
	if r = f.recipients(t, id); r[1].Status != "waiting" {
		t.Fatalf("retry did not reset the backoff: %+v", r[1])
	}
	for i := 0; i < 60 && r[1].Status != "attention"; i++ {
		f.now = f.now.Add(MaxCheckRetry)
		f.step(t)
		r = f.recipients(t, id)
	}

	// Cancel stops just that recipient; nothing is sent.
	if err := f.st.CancelAttentionRecipient(ctx, id, r[1].ID); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(time.Hour)
	f.step(t)
	if r = f.recipients(t, id); r[1].Status != "cancelled" || sender.attempts != 1 {
		t.Fatalf("cancel did not stop the lane: %+v, attempts %d", r[1], sender.attempts)
	}
	if err := f.st.RecheckRecipient(ctx, id, r[1].ID); err == nil {
		t.Fatal("a cancelled recipient was rechecked")
	}
}

func TestCheckBackoffSurvivesRestart(t *testing.T) {
	f, sender := newLaneFixture(t)
	alice := f.accountConv(t, "whatsapp:1", "alice")
	bob := f.accountConv(t, "whatsapp:2", "bob")
	sender.readyErr["whatsapp:1"] = errors.New("database is locked")
	sender.readyErr["whatsapp:2"] = errors.New("database is locked")
	id := f.reviewedDispatch(t, "fixture-restart", alice)
	for i := 0; i < 3; i++ {
		f.step(t)
		f.now = f.now.Add(checkBackoff(sender.checks["whatsapp:1"]))
	}
	if sender.checks["whatsapp:1"] != 3 {
		t.Fatalf("setup checks = %d", sender.checks["whatsapp:1"])
	}
	restart := func() {
		r := NewRunner(f.st, sender)
		r.Now = func() time.Time { return f.now }
		r.Delay = func() time.Duration { return 30 * time.Second }
		f.r = r
	}

	// A new runner keeps the count: five more checks reach the cap of eight.
	restart()
	for i := 0; i < 20 && f.recipients(t, id)[0].Status != "attention"; i++ {
		f.step(t)
		f.now = f.now.Add(checkBackoff(sender.checks["whatsapp:1"]))
		if i == 1 {
			restart()
		}
	}
	if r := f.recipients(t, id); r[0].Status != "attention" || sender.checks["whatsapp:1"] > AttentionChecks {
		t.Fatalf("the count restarted: %s after %d checks", r[0].Status, sender.checks["whatsapp:1"])
	}

	// A new runner keeps the first-failure time: past 30 minutes the next check needs attention.
	second := f.reviewedDispatch(t, "fixture-restart-time", bob)
	f.step(t)
	f.now = f.now.Add(AttentionAfter)
	restart()
	f.step(t)
	if r := f.recipients(t, second); r[0].Status != "attention" || sender.checks["whatsapp:2"] != 2 {
		t.Fatalf("the first-failure time restarted: %s after %d checks", r[0].Status, sender.checks["whatsapp:2"])
	}
	if saved, err := f.st.BlastChecks(context.Background()); err != nil || len(saved) != 0 {
		t.Fatalf("lanes that need attention kept saved backoff: %v, %v", saved, err)
	}
}

func TestRecheckClearsSavedBackoff(t *testing.T) {
	ctx := context.Background()
	f, sender := newLaneFixture(t)
	alice := f.accountConv(t, "whatsapp:1", "alice")
	sender.readyErr["whatsapp:1"] = errors.New("database is locked")
	id := f.reviewedDispatch(t, "fixture-recheck-saved", alice)
	f.step(t)
	lane := f.recipients(t, id)[0]
	if err := f.st.SetBlastCheck(ctx, lane.ID, store.BlastCheck{Failures: 7, FirstTS: f.now.UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.MarkRecipientNeedsAttention(ctx, lane.ID, WaitStorageBusy); err != nil {
		t.Fatal(err)
	}
	if err := f.st.RecheckRecipient(ctx, id, lane.ID); err != nil {
		t.Fatal(err)
	}
	if saved, _ := f.st.BlastChecks(ctx); len(saved) != 0 {
		t.Fatalf("Retry kept the old backoff: %v", saved)
	}
	f.r = NewRunner(f.st, sender)
	f.r.Now = func() time.Time { return f.now }
	f.step(t)
	if r := f.recipients(t, id); r[0].Status != "waiting" {
		t.Fatalf("a fresh check after Retry needed attention at once: %+v", r[0])
	}
}
