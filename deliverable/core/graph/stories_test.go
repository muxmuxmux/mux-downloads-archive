package graph

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"most/core/store"
)

// TestStoriesAndStatuses: a WhatsApp status (photo and text) of the last day and a Telegram story
// show for their person, with rings; an old status, the user's own and an expired story do not.
func TestStoriesAndStatuses(t *testing.T) {
	f := newFixture(t)
	ana := f.person("Ana", "engaged", "whatsapp/ana", "telegram/42")
	_ = f.st.UpsertAccount(f.ctx, &store.Account{ID: "whatsapp:1", Kind: "chat", Network: "whatsapp"})
	cid, _, _ := f.st.EnsureConversation(f.ctx, "whatsapp-story-feed", "whatsapp:1", store.KindStoryFeed)
	sender, _, _ := f.st.EnsureIdentity(f.ctx, "whatsapp", "ana", "")
	add := func(native, msgtype, body, blob string, ts time.Time, mine bool) {
		b, _ := json.Marshal(map[string]any{"msgtype": msgtype, "body": body, "info": map[string]string{"mimetype": "image/jpeg"}})
		it := &store.Item{AccountID: "whatsapp:1", ConversationID: cid, Kind: store.KindStory, NativeID: native, TS: ts.UnixMilli(),
			Summary: body, Payload: b, BlobRef: blob, FromMe: mine}
		if !mine {
			it.SenderIdentityID = &sender
		}
		if _, err := f.st.InsertItem(f.ctx, it, false); err != nil {
			t.Fatal(err)
		}
	}
	add("$s1", "m.image", "IMG-1.jpg", "abc123", f.now.Add(-2*time.Hour), false)
	add("$s2", "m.text", "Off to the mountains", "", f.now.Add(-time.Hour), false)
	add("$s0", "m.text", "Old", "", f.now.Add(-30*time.Hour), false)
	add("$s3", "m.text", "Mine", "", f.now.Add(-time.Hour), true)
	f.on()
	if _, err := f.g.IngestTelegramStories(f.ctx, "telegram:1", []TelegramStoryIn{
		{UserID: 42, AccessHash: 7, StoryID: 5, Date: f.now.Add(-30 * time.Minute).UnixMilli(), Expire: f.now.Add(10 * time.Hour).UnixMilli(),
			Caption: "Lisbon!", Mime: "video/mp4", BlobRef: "vid1"},
		{UserID: 42, StoryID: 4, Date: f.now.Add(-25 * time.Hour).UnixMilli(), Expire: f.now.Add(-time.Hour).UnixMilli(), Mime: "image/jpeg", BlobRef: "x"},
	}, true); err != nil {
		t.Fatal(err)
	}
	st, err := f.g.PersonStories(f.ctx, ana)
	if err != nil {
		t.Fatal(err)
	}
	if len(st) != 3 || st[0].Kind != "image" || st[0].BlobRef != "abc123" || st[0].Text != "" || st[1].Text != "Off to the mountains" ||
		st[2].Kind != "video" || st[2].Network != "telegram" || st[2].Text != "Lisbon!" {
		t.Fatalf("stories %+v", st)
	}
	rings, _ := f.g.StoryPeople(f.ctx)
	if len(rings) != 1 || rings[0].Person.ID != ana || rings[0].UnseenTS != st[2].TS ||
		strings.Join(rings[0].Networks, ",") != "telegram,whatsapp" {
		t.Fatalf("rings %+v", rings)
	}
	if rings[0].Preview.Key != st[2].Key || rings[0].Preview.Text != "Lisbon!" {
		t.Fatalf("latest story preview: %+v", rings[0].Preview)
	}
	waAccounts := map[string]bool{"whatsapp:1": true}
	if scoped, err := f.g.StoryPeopleInAccounts(f.ctx, waAccounts); err != nil || len(scoped) != 1 ||
		strings.Join(scoped[0].Networks, ",") != "whatsapp" || scoped[0].Preview.Text != "Off to the mountains" {
		t.Fatalf("scoped preview %+v: %v", scoped, err)
	}
	if scoped, err := f.g.PersonStoriesInAccounts(f.ctx, ana, waAccounts); err != nil || len(scoped) != 2 || scoped[1].Key != st[1].Key {
		t.Fatalf("scoped stories %+v: %v", scoped, err)
	}
	if scoped, err := f.g.StoryPeopleInAccounts(f.ctx, map[string]bool{}); err != nil || len(scoped) != 0 {
		t.Fatalf("empty profile received stories %+v: %v", scoped, err)
	}
	if changed, err := f.g.ViewStoryInAccounts(f.ctx, ana, st[2].Key, waAccounts); err != nil || changed {
		t.Fatal("a story from another account was marked viewed")
	}
	if _, err := f.g.SeenTargetInAccounts(f.ctx, st[2].Key, waAccounts); err == nil {
		t.Fatal("a story from another account could send a seen receipt")
	}
	if changed, err := f.g.ViewStory(f.ctx, ana+99, st[2].Key); err != nil || changed {
		t.Fatal("a different person could mark the story viewed")
	}
	lastKey := st[2].Key
	for _, s := range st {
		if changed, err := f.g.ViewStory(f.ctx, ana, s.Key); err != nil || !changed {
			t.Fatalf("could not record a local view: %v", err)
		}
	}
	if changed, err := f.g.ViewStory(f.ctx, ana, lastKey); err != nil || changed {
		t.Fatal("a duplicate view changed its state")
	}
	if rows, err := f.g.StoryPeople(f.ctx); err != nil || len(rows) != 1 || rows[0].UnseenTS != 0 || len(rows[0].Networks) != 2 {
		t.Fatalf("viewed stories did not keep their available sources: %+v %v", rows, err)
	}
	if viewed, err := f.g.PersonStories(f.ctx, ana); err != nil || len(viewed) != 3 || !viewed[0].Viewed || !viewed[2].Viewed {
		t.Fatalf("local view state missing: %+v %v", viewed, err)
	}
	tg, err := f.g.SeenTargetOf(f.ctx, st[2].Key)
	if err != nil || tg.UserID != 42 || tg.AccessHash != 7 || tg.StoryID != 5 || tg.AccountID != "telegram:1" {
		t.Fatalf("seen target %+v %v", tg, err)
	}
	if wa, err := f.g.SeenTargetOf(f.ctx, st[0].Key); err != nil || wa.ItemNativeID != "$s1" || wa.AccountID != "whatsapp:1" {
		t.Fatalf("wa target %+v", wa)
	}
	// The next poll without the story drops it.
	_, _ = f.g.IngestTelegramStories(f.ctx, "telegram:1", nil, true)
	if st, _ = f.g.PersonStories(f.ctx, ana); len(st) != 2 {
		t.Fatalf("after poll %+v", st)
	}
	if _, err := f.g.SeenTargetOf(f.ctx, "wa:$s0"); err == nil {
		t.Fatal("an expired status could send a seen receipt")
	}
	if err := f.st.UpsertAccount(f.ctx, &store.Account{ID: "whatsapp:2", Network: "whatsapp", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	preview, _, err := f.st.EnsureConversation(f.ctx, "story-preview-dm", "whatsapp:2", "dm")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.st.InsertItem(f.ctx, &store.Item{AccountID: "whatsapp:2", ConversationID: preview, Kind: "message",
		NativeID: "$fake-status", TS: f.now.UnixMilli(), Payload: json.RawMessage(`{"msgtype":"m.text","body":"Example"}`), SenderIdentityID: &sender}, false); err != nil {
		t.Fatal(err)
	}
	if _, err = f.g.SeenTargetOf(f.ctx, "wa:$fake-status"); err == nil {
		t.Fatal("an ordinary chat item could send a story receipt")
	}
	_ = f.g.SetSourceOn(f.ctx, SourceStatus, false)
	if st, _ = f.g.PersonStories(f.ctx, ana); len(st) != 0 {
		t.Fatal("statuses while the source is off")
	}
}

func TestTelegramPartialStoryPollPreservesOmittedStories(t *testing.T) {
	f := newFixture(t)
	personID := f.person("Alice", "engaged", "telegram/42")
	f.on()
	const account = "telegram:fixture"
	first := TelegramStoryIn{UserID: 42, AccessHash: 7, StoryID: 1, Date: f.now.Add(-time.Hour).UnixMilli(),
		Expire: f.now.Add(time.Hour).UnixMilli(), Caption: "First", Mime: "image/jpeg", BlobRef: "fixture-photo"}
	second := first
	second.StoryID, second.Caption, second.BlobRef = 2, "Second", ""
	ingest := func(stories []TelegramStoryIn, complete bool) {
		t.Helper()
		if _, err := f.g.IngestTelegramStories(f.ctx, account, stories, complete); err != nil {
			t.Fatal(err)
		}
	}
	ingest([]TelegramStoryIn{first, second}, true)
	known := f.g.KnownTelegramStories(f.ctx, account)
	if !known["42:1"] || known["42:2"] {
		t.Fatalf("media retry state = %v", known)
	}
	first.Caption, first.BlobRef = "Edited", ""
	ingest([]TelegramStoryIn{first}, false)
	rows, err := f.g.PersonStories(f.ctx, personID)
	if err != nil || len(rows) != 2 {
		t.Fatalf("partial poll removed or duplicated stories: %+v %v", rows, err)
	}
	for _, row := range rows {
		if strings.HasSuffix(row.Key, ":1") && (row.Text != "Edited" || row.BlobRef != "fixture-photo") {
			t.Fatalf("edit lost caption or cached media: %+v", row)
		}
	}
	second.Deleted = true
	ingest([]TelegramStoryIn{second}, false)
	rows, err = f.g.PersonStories(f.ctx, personID)
	if err != nil || len(rows) != 1 || !strings.HasSuffix(rows[0].Key, ":1") {
		t.Fatalf("tombstone failed or removed another story: %+v %v", rows, err)
	}
	f.now = f.now.Add(time.Hour)
	ingest(nil, false)
	if cached := f.g.KnownTelegramStories(f.ctx, account); len(cached) != 0 {
		t.Fatalf("partial poll kept expired data: %v", cached)
	}
}

func TestStoryPeopleOrderUsesNewestActivePostAfterViewing(t *testing.T) {
	f := newFixture(t)
	older := f.person("Alice", "engaged", "telegram/41")
	newer := f.person("Bob", "engaged", "telegram/42")
	tied := f.person("Carol", "engaged", "telegram/43")
	f.on()
	expire := f.now.Add(time.Hour).UnixMilli()
	if _, err := f.g.IngestTelegramStories(f.ctx, "telegram:fixture", []TelegramStoryIn{
		{UserID: 41, StoryID: 1, Date: f.now.Add(-2 * time.Hour).UnixMilli(), Expire: expire, Caption: "Older"},
		{UserID: 42, StoryID: 2, Date: f.now.Add(-3 * time.Hour).UnixMilli(), Expire: expire, Caption: "Earlier post"},
		{UserID: 42, StoryID: 3, Date: f.now.Add(-time.Hour).UnixMilli(), Expire: expire, Caption: "Newest"},
		{UserID: 43, StoryID: 4, Date: f.now.Add(-time.Hour).UnixMilli(), Expire: expire, Caption: "Same time"},
	}, true); err != nil {
		t.Fatal(err)
	}
	if changed, err := f.g.ViewStory(f.ctx, newer, "tg:telegram:fixture:42:3"); err != nil || !changed {
		t.Fatalf("could not view the newest story: changed=%t, err=%v", changed, err)
	}
	rings, err := f.g.StoryPeople(f.ctx)
	if err != nil || len(rings) != 3 || rings[0].Person.ID != newer || rings[1].Person.ID != tied || rings[2].Person.ID != older {
		t.Fatalf("incorrect post order after viewing: %+v %v", rings, err)
	}
	if rings[0].Preview.Text != "Newest" || rings[0].UnseenTS >= rings[2].UnseenTS {
		t.Fatalf("viewed state replaced the newest preview or its order: %+v", rings)
	}
}

func TestTelegramStoriesFollowProviderExpiryBeyondOneDay(t *testing.T) {
	f := newFixture(t)
	person := f.person("Alice", "engaged", "telegram/42")
	f.on()
	posted := f.now.Add(-25 * time.Hour).UnixMilli()
	longExpiry := posted + (48 * time.Hour).Milliseconds()
	shortExpiry := f.now.UnixMilli() + 1
	if _, err := f.g.IngestTelegramStories(f.ctx, "telegram:fixture", []TelegramStoryIn{
		{UserID: 42, AccessHash: 7, StoryID: 1, Date: posted, Expire: longExpiry, Caption: "Longer provider window"},
		{UserID: 42, AccessHash: 7, StoryID: 2, Date: f.now.Add(-time.Hour).UnixMilli(), Expire: shortExpiry, Caption: "Earlier provider expiry"},
	}, true); err != nil {
		t.Fatal(err)
	}
	stories, err := f.g.PersonStories(f.ctx, person)
	if err != nil || len(stories) != 2 || stories[0].Expire != longExpiry || stories[1].Expire != shortExpiry {
		t.Fatalf("the viewer did not preserve both provider expiries: %+v %v", stories, err)
	}
	f.now = f.now.Add(time.Millisecond)
	if rings, err := f.g.StoryPeople(f.ctx); err != nil || len(rings) != 1 || rings[0].Preview.TS != posted {
		t.Fatalf("the active story preview lost its publication time: %+v %v", rings, err)
	}
	if _, err := f.g.SeenTargetOf(f.ctx, stories[0].Key); err != nil {
		t.Fatalf("the longer story lost its receipt target before provider expiry: %v", err)
	}
	if _, err := f.g.SeenTargetOf(f.ctx, stories[1].Key); err == nil {
		t.Fatal("the shorter story still has a receipt target after provider expiry")
	}
	f.now = time.UnixMilli(longExpiry)
	if active, err := f.g.PersonStories(f.ctx, person); err != nil || len(active) != 0 {
		t.Fatalf("a story remained in the viewer after provider expiry: %+v %v", active, err)
	}
}

func TestStoryReceiptClaimSurvivesGraphReopenAndIsSeparateFromViewing(t *testing.T) {
	f := newFixture(t)
	person := f.person("Alice", "engaged", "telegram/42")
	f.on()
	if _, err := f.g.IngestTelegramStories(f.ctx, "telegram:fixture", []TelegramStoryIn{{
		UserID: 42, AccessHash: 7, StoryID: 8, Date: f.now.Add(-time.Minute).UnixMilli(),
		Expire: f.now.Add(time.Hour).UnixMilli(), Caption: "Fixture story",
	}}, true); err != nil {
		t.Fatal(err)
	}
	const key = "tg:telegram:fixture:42:8"
	target, err := f.g.SeenTargetOf(f.ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if claimed, err := f.g.ClaimStoryReceipt(f.ctx, key, target); err != nil || !claimed {
		t.Fatalf("could not reserve one receipt: claimed=%t, err=%v", claimed, err)
	}
	f.g.Close()
	reopened, err := New(f.dir, f.st.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	reopened.Now = func() time.Time { return f.now }
	if stories, err := reopened.PersonStories(f.ctx, person); err != nil || len(stories) != 1 || stories[0].Viewed || !stories[0].ReceiptRequested {
		t.Fatalf("receipt claim was lost or written as a local view: %+v %v", stories, err)
	}
	if claimed, err := reopened.ClaimStoryReceipt(f.ctx, key, target); err != nil || claimed {
		t.Fatalf("reopening Graph could repeat an uncertain receipt: claimed=%t, err=%v", claimed, err)
	}
}

func TestTelegramStoryStubRetainsFullStoryAfterHydration(t *testing.T) {
	f := newFixture(t)
	personID := f.person("Alice", "engaged", "telegram/42")
	f.on()
	const account = "telegram:fixture"
	stub := TelegramStoryIn{UserID: 42, AccessHash: 7, StoryID: 8, Stub: true,
		Date: f.now.Add(-time.Hour).UnixMilli(), Expire: f.now.Add(time.Hour).UnixMilli()}
	ingest := func(item TelegramStoryIn) Story {
		t.Helper()
		if _, err := f.g.IngestTelegramStories(f.ctx, account, []TelegramStoryIn{item}, false); err != nil {
			t.Fatal(err)
		}
		rows, err := f.g.PersonStories(f.ctx, personID)
		if err != nil || len(rows) != 1 {
			t.Fatalf("story lookup: %+v %v", rows, err)
		}
		return rows[0]
	}
	pending := ingest(stub)
	if !pending.Stub || pending.CanMarkSeen || pending.BlobRef != "" {
		t.Fatalf("stub offered a read receipt or media: %+v", pending)
	}
	target, err := f.g.SeenTargetOf(f.ctx, pending.Key)
	if err != nil || !target.Stub || target.UserID != 42 || target.StoryID != 8 || target.AccountID != account {
		t.Fatalf("stub target: %+v %v", target, err)
	}
	full := stub
	full.Stub, full.Caption, full.Mime, full.BlobRef = false, "Fictional photo", "image/jpeg", "fixture-media"
	hydrated := ingest(full)
	if hydrated.Key != pending.Key || hydrated.Stub || !hydrated.CanMarkSeen || hydrated.BlobRef != full.BlobRef {
		t.Fatalf("bad hydration: %+v", hydrated)
	}
	if again := ingest(stub); again != hydrated {
		t.Fatalf("a later stub erased hydrated content: %+v", again)
	}
}

func TestWhatsAppStoryMediaLifetimeAndAccount(t *testing.T) {
	f := newFixture(t)
	personID := f.person("Alice", "engaged", "whatsapp/alice")
	f.on()
	sender, _, err := f.st.EnsureIdentity(f.ctx, "whatsapp", "alice", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, account := range []string{"whatsapp:first", "whatsapp:second"} {
		if err := f.st.UpsertAccount(f.ctx, &store.Account{ID: account, Kind: "chat", Network: "whatsapp"}); err != nil {
			t.Fatal(err)
		}
		conversation, _, err := f.st.EnsureConversation(f.ctx, account+"-fixture-status", account, store.KindStoryFeed)
		if err != nil {
			t.Fatal(err)
		}
		id := "$" + account
		item := &store.Item{AccountID: account, ConversationID: conversation, Kind: store.KindPending,
			NativeID: id, TS: f.now.Add(-23 * time.Hour).UnixMilli(), SenderIdentityID: &sender}
		if _, err := f.st.InsertItem(f.ctx, item, false); err != nil {
			t.Fatal(err)
		}
		if _, err := f.st.ResolvePending(f.ctx, id, store.KindStory, "m.room.message", "Fictional photo",
			json.RawMessage(`{"msgtype":"m.image","body":"Fictional photo"}`), account+"-blob", false); err != nil {
			t.Fatal(err)
		}
	}
	visible, err := f.g.PersonStories(f.ctx, personID)
	if err != nil || len(visible) != 2 || visible[0].BlobRef == "" || visible[1].BlobRef == "" {
		t.Fatalf("resolved media did not reach the viewer: %+v %v", visible, err)
	}
	if err := f.st.DeleteAccountData(f.ctx, "whatsapp:first"); err != nil {
		t.Fatal(err)
	}
	visible, err = f.g.PersonStories(f.ctx, personID)
	if err != nil || len(visible) != 1 || visible[0].BlobRef != "whatsapp:second-blob" {
		t.Fatalf("incorrect media after removing one receiving account: %+v %v", visible, err)
	}
	if _, err := f.g.SeenTargetOf(f.ctx, "wa:$whatsapp:first"); err == nil {
		t.Fatal("removed account still has a receipt target")
	}
	f.now = f.now.Add(time.Hour)
	visible, err = f.g.PersonStories(f.ctx, personID)
	if err != nil || len(visible) != 0 {
		t.Fatalf("late media extended the original expiry: %+v %v", visible, err)
	}
	if rings, err := f.g.StoryPeople(f.ctx); err != nil || len(rings) != 0 {
		t.Fatalf("an expired WhatsApp Status stayed in the strip: %+v %v", rings, err)
	}
}

// TestTelegramBirthdays: a Telegram birthday reaches the birthday card and the notification.
func TestTelegramBirthdays(t *testing.T) {
	f := newFixture(t)
	ben := f.person("Ben", "engaged", "telegram/7")
	f.on()
	if _, err := f.g.IngestTelegramBirthdays(f.ctx, "telegram:1", []TelegramBirthdayIn{{UserID: 7, Day: 23, Month: 11, Year: 1990}}); err != nil {
		t.Fatal(err)
	}
	cards := f.cards(KindBirthday)
	if len(cards) != 1 || cards[0].Person.ID != ben || cards[0].Line != "Birthday · turns 36" {
		t.Fatalf("cards %+v", cards)
	}
	f.now = time.Date(2026, 11, 23, 9, 30, 0, 0, f.loc)
	n, _ := f.g.DueBirthdays(f.ctx)
	if len(n) != 1 || n[0].PersonID != ben || n[0].Kind != KindBirthday {
		t.Fatalf("notices %+v", n)
	}
}

// TestMapBands: people grouped by country, region, city and person.
func TestMapBands(t *testing.T) {
	f := newFixture(t)
	f.person("A", "card", "androidcontacts/device/a")
	f.person("B", "card", "androidcontacts/device/b")
	f.person("C", "card", "androidcontacts/device/c")
	f.person("D", "card", "androidcontacts/device/d")
	f.on()
	f.ingest(ContactCard{NativeID: "device/a", Addresses: []CardAddress{{City: "Bratislava", Country: "Slovakia"}}},
		ContactCard{NativeID: "device/b", Addresses: []CardAddress{{City: "Košice", Country: "Slovakia"}}},
		ContactCard{NativeID: "device/c", Addresses: []CardAddress{{City: "Bratislava", Country: "SK"}}},
		ContactCard{NativeID: "device/d", Addresses: []CardAddress{{City: "Nowhereville Xyz", Country: "Atlantis"}}})
	m, err := f.g.Map(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if c := m.Bands[BandCountry]; len(c) != 1 || c[0].Count != 3 || c[0].Label != "Slovakia" {
		t.Fatalf("countries %+v", c)
	}
	if c := m.Bands[BandRegion]; len(c) != 2 {
		t.Fatalf("regions %+v", c)
	}
	if c := m.Bands[BandCity]; len(c) != 2 || c[0].Label != "Bratislava" || c[0].Count != 2 {
		t.Fatalf("cities %+v", c)
	}
	if c := m.Bands[BandPerson]; len(c) != 3 {
		t.Fatalf("persons %+v", c)
	}
	if len(m.Unplaced) != 1 || m.Unplaced[0].Name != "D" {
		t.Fatalf("unplaced %+v", m.Unplaced)
	}
	if p, ok := SearchMap("Portugal"); !ok || p.Zoom != 4 || p.Country != "PT" {
		t.Fatalf("search country %+v", p)
	}
	if p, ok := SearchMap("Lisboa"); !ok || p.Name != "Lisbon" || p.Zoom != 9 {
		t.Fatalf("search city %+v", p)
	}
}

func TestSlackStatusStripUsesReceivingDMAndExpiry(t *testing.T) {
	f := newFixture(t)
	f.on()
	const native = "t0001-u0001"
	const receiving = "slack:receiving"
	const other = "slack:other"
	person := f.person("Alice", "engaged", "slack/"+native)
	for _, account := range []string{receiving, other} {
		if err := f.st.UpsertAccount(f.ctx, &store.Account{ID: account, Network: "slack", Kind: "chat"}); err != nil {
			t.Fatal(err)
		}
	}
	identity, _, err := f.st.EnsureIdentity(f.ctx, "slack", native, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, room := range []struct{ account, kind string }{{receiving, "dm"}, {other, "group"}} {
		conv, _, err := f.st.EnsureConversation(f.ctx, room.account+"-room", room.account, room.kind)
		if err != nil {
			t.Fatal(err)
		}
		if err = f.st.AddConversationIdentity(f.ctx, conv, identity); err != nil {
			t.Fatal(err)
		}
	}
	ts := f.now.Add(-time.Minute).UnixMilli()
	expire := f.now.Add(time.Minute).UnixMilli()
	record := func(account, body string, updated int64, want bool) {
		t.Helper()
		if changed, err := f.st.RecordProfileAbout(f.ctx, account, "slack", []string{native}, body, updated, expire); err != nil || changed != want {
			t.Fatalf("status changed=%v, want %v: %v", changed, want, err)
		}
	}
	record(other, "Channel-only", ts, false)
	record(receiving, "On the train", ts, true)
	rings, err := f.g.StoryPeopleInAccounts(f.ctx, map[string]bool{receiving: true})
	if err != nil || len(rings) != 1 || rings[0].Person.ID != person || rings[0].Preview.Expires != expire ||
		!rings[0].Preview.Status || rings[0].Preview.Network != "slack" {
		t.Fatalf("rings %+v: %v", rings, err)
	}
	stories, err := f.g.PersonStoriesInAccounts(f.ctx, person, map[string]bool{receiving: true})
	if err != nil || len(stories) != 1 || stories[0].Text != "On the train" || stories[0].CanMarkSeen {
		t.Fatalf("stories %+v: %v", stories, err)
	}
	if scoped, err := f.g.StoryPeopleInAccounts(f.ctx, map[string]bool{other: true}); err != nil || len(scoped) != 0 {
		t.Fatalf("status leaked across accounts: %+v, %v", scoped, err)
	}
	record(receiving, "", ts+2, true)
	record(receiving, "Late event", ts+1, false)
	assertEmpty := func() {
		t.Helper()
		if rings, err := f.g.StoryPeople(f.ctx); err != nil || len(rings) != 0 {
			t.Fatalf("expected no active Slack status: %+v, %v", rings, err)
		}
	}
	assertEmpty()
	record(receiving, "Back soon", ts+3, true)
	f.now = time.UnixMilli(expire)
	assertEmpty()
}

func TestTelegramStoryReadWatermarkIsScopedAndMonotonic(t *testing.T) {
	f := newFixture(t)
	alice := f.person("Alice", "engaged", "telegram/42")
	f.on()
	const first, second = "telegram:first", "telegram:second"
	if advanced, err := f.g.ApplyTelegramStoryRead(f.ctx, first, 42, 8); err != nil || !advanced {
		t.Fatalf("apply read before story: %t, %v", advanced, err)
	}
	if advanced, err := f.g.ApplyTelegramStoryRead(f.ctx, first, 42, 7); err != nil || advanced {
		t.Fatalf("apply older read: %t, %v", advanced, err)
	}
	for _, account := range []string{first, second} {
		items := []TelegramStoryIn{
			{UserID: 42, StoryID: 8, Date: f.now.Add(-time.Minute).UnixMilli(), Expire: f.now.Add(time.Hour).UnixMilli()},
			{UserID: 42, StoryID: 9, Date: f.now.UnixMilli(), Expire: f.now.Add(time.Hour).UnixMilli()},
		}
		if _, err := f.g.IngestTelegramStories(f.ctx, account, items, false); err != nil {
			t.Fatal(err)
		}
		rows, err := f.g.PersonStoriesInAccounts(f.ctx, alice, map[string]bool{account: true})
		if err != nil || len(rows) != 2 {
			t.Fatalf("story lookup: %+v, %v", rows, err)
		}
		if rows[0].Viewed != (account == first) || rows[1].Viewed {
			t.Fatalf("read state leaked or regressed: %+v", rows)
		}
	}
}

func TestDiscordStatusPreviewFollowsAccountExpiryAndClear(t *testing.T) {
	f := newFixture(t)
	person := f.person("Alice", "engaged", "discord/22")
	f.on()
	const account = "discord:fixture"
	if err := f.st.UpsertAccount(f.ctx, &store.Account{ID: account, Kind: "chat", Network: "discord"}); err != nil {
		t.Fatal(err)
	}
	expiry := f.now.Add(time.Minute)
	body, err := json.Marshal(map[string]any{
		"custom": "📚 Reading", "expires": expiry, "presence": "Online", "activity": "Playing Chess",
	})
	if err != nil {
		t.Fatal(err)
	}
	record := func(value string) {
		t.Helper()
		if changed, err := f.st.RecordProfileAbout(f.ctx, account, "discord", []string{"22"}, value, f.now.UnixMilli(), 0); err != nil || !changed {
			t.Fatalf("record = %t, %v", changed, err)
		}
	}
	record(string(body))
	if rows, err := f.g.StoryPeopleInAccounts(f.ctx, map[string]bool{"discord:other": true}); err != nil || len(rows) != 0 {
		t.Fatalf("the other account saw the snapshot: %+v, %v", rows, err)
	}
	// The strip preview is the status alone; the profile also names the presence.
	read := func(strip, profile string) {
		t.Helper()
		rows, err := f.g.StoryPeopleInAccounts(f.ctx, map[string]bool{account: true})
		if err != nil || len(rows) != 1 || rows[0].Person.ID != person || rows[0].Preview.Text != strip ||
			rows[0].UnseenTS != 0 || rows[0].Preview.Key != "" || !rows[0].Preview.Status || rows[0].Preview.Network != "discord" {
			t.Fatalf("status preview = %+v, %v", rows, err)
		}
		about, err := f.st.ProfileAboutInAccounts(f.ctx, person, 0, f.now.UnixMilli(), map[string]bool{account: true})
		if err != nil || about.Text != profile {
			t.Fatalf("profile status = %+v, %v", about, err)
		}
	}
	read("📚 Reading · Playing Chess", "📚 Reading · Online · Playing Chess")
	f.now = expiry
	read("Playing Chess", "Online · Playing Chess")
	for _, presence := range []string{"Online", "Idle", "Do not disturb", "Offline"} {
		f.now = f.now.Add(time.Second)
		bare, _ := json.Marshal(map[string]any{"presence": presence})
		if changed, err := f.st.RecordProfileAbout(f.ctx, account, "discord", []string{"22"}, string(bare), f.now.UnixMilli(), 0); err != nil || !changed {
			t.Fatalf("record %s = %t, %v", presence, changed, err)
		}
		if rows, err := f.g.StoryPeopleInAccounts(f.ctx, map[string]bool{account: true}); err != nil || len(rows) != 0 {
			t.Fatalf("presence %q became a strip status: %+v, %v", presence, rows, err)
		}
	}
	record("")
	if rows, err := f.g.StoryPeople(f.ctx); err != nil || len(rows) != 0 {
		t.Fatalf("cleared status remained visible: %+v, %v", rows, err)
	}
}

func TestLineStatusPreviewIsAStatusInTheReceivingAccount(t *testing.T) {
	f := newFixture(t)
	person := f.person("Bob", "engaged", "line/u-bob")
	f.on()
	const account = "line:fixture"
	if err := f.st.UpsertAccount(f.ctx, &store.Account{ID: account, Kind: "chat", Network: "line"}); err != nil {
		t.Fatal(err)
	}
	if changed, err := f.st.RecordProfileAbout(f.ctx, account, "line", []string{"u-bob"}, "At the beach", f.now.UnixMilli(), 0); err != nil || !changed {
		t.Fatalf("record = %t, %v", changed, err)
	}
	rows, err := f.g.StoryPeopleInAccounts(f.ctx, map[string]bool{account: true})
	if err != nil || len(rows) != 1 || rows[0].Person.ID != person || rows[0].Preview.Text != "At the beach" ||
		rows[0].Preview.Kind != "line_status" || !rows[0].Preview.Status || rows[0].Preview.Network != "line" ||
		len(rows[0].Networks) != 1 || rows[0].Networks[0] != "line" {
		t.Fatalf("line status = %+v, %v", rows, err)
	}
	if rows, err := f.g.StoryPeopleInAccounts(f.ctx, map[string]bool{"line:other": true}); err != nil || len(rows) != 0 {
		t.Fatalf("another account saw the status: %+v, %v", rows, err)
	}
	f.now = f.now.Add(storyWindow + time.Minute)
	if rows, err := f.g.StoryPeopleInAccounts(f.ctx, map[string]bool{account: true}); err != nil || len(rows) != 0 {
		t.Fatalf("a day-old status stayed: %+v, %v", rows, err)
	}
}

func TestPreviewStoryPrefersAStoryOverANewerStatus(t *testing.T) {
	story := Story{Key: "wa:1", Network: "whatsapp", TS: 10}
	older := Story{Key: "tg:1", Network: "telegram", TS: 5}
	status := Story{Key: "slack:1", Network: "slack", TS: 20}
	if got, isStatus := previewStory([]Story{status, older, story}); got.Key != story.Key || isStatus {
		t.Fatalf("preview = %+v, status %v", got, isStatus)
	}
	newer := Story{Key: "slack:2", Network: "slack", TS: 30}
	if got, isStatus := previewStory([]Story{status, newer}); got.Key != newer.Key || !isStatus {
		t.Fatalf("status-only preview = %+v, status %v", got, isStatus)
	}
}

func TestGitHubStatusStripFollowsAccountSourceAndExpiry(t *testing.T) {
	f := newFixture(t)
	f.on()
	const account = "github:alice"
	person := f.person("Bob", "engaged", "github/bob")
	if err := f.st.UpsertAccount(f.ctx, &store.Account{ID: account, Network: "github", Kind: "code", LoginID: "alice"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.st.EnsureIdentity(f.ctx, "github", "bob", ""); err != nil {
		t.Fatal(err)
	}
	ts := f.now.Add(-time.Hour).UnixMilli()
	expire := f.now.Add(time.Hour).UnixMilli()
	// An empty status with nothing stored writes nothing.
	if changed, err := f.st.RecordProfileAbout(f.ctx, account, "github", []string{"bob"}, "", ts, 0); err != nil || changed {
		t.Fatalf("empty status changed=%v: %v", changed, err)
	}
	if changed, err := f.st.RecordProfileAbout(f.ctx, account, "github", []string{"bob"}, "🌴 On vacation", ts, expire); err != nil || !changed {
		t.Fatalf("status changed=%v: %v", changed, err)
	}
	rings, err := f.g.StoryPeopleInAccounts(f.ctx, map[string]bool{account: true})
	if err != nil || len(rings) != 1 || rings[0].Person.ID != person || rings[0].Preview.Expires != expire || rings[0].Networks[0] != "github" {
		t.Fatalf("rings %+v: %v", rings, err)
	}
	stories, err := f.g.PersonStoriesInAccounts(f.ctx, person, map[string]bool{account: true})
	if err != nil || len(stories) != 1 || stories[0].Text != "🌴 On vacation" || stories[0].CanMarkSeen {
		t.Fatalf("stories %+v: %v", stories, err)
	}
	if _, err := f.g.SeenTargetOf(f.ctx, stories[0].Key); err == nil {
		t.Fatal("a GitHub status has a seen receipt target")
	}
	if scoped, err := f.g.StoryPeopleInAccounts(f.ctx, map[string]bool{"github:other": true}); err != nil || len(scoped) != 0 {
		t.Fatalf("status leaked across accounts: %+v, %v", scoped, err)
	}
	if err := f.g.SetSourceOn(f.ctx, SourceGitHub, false); err != nil {
		t.Fatal(err)
	}
	if rings, err := f.g.StoryPeople(f.ctx); err != nil || len(rings) != 0 {
		t.Fatalf("status shown with the GitHub source off: %+v, %v", rings, err)
	}
	if err := f.g.SetSourceOn(f.ctx, SourceGitHub, true); err != nil {
		t.Fatal(err)
	}
	f.now = time.UnixMilli(expire)
	if rings, err := f.g.StoryPeople(f.ctx); err != nil || len(rings) != 0 {
		t.Fatalf("expired status shown: %+v, %v", rings, err)
	}
}
