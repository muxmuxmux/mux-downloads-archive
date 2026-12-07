// Package tracking is the Tracking source (tracking.md): it reads stored emails and Google Messages
// texts, keeps one conversation per delivery, flight or booking with its status card, polls the
// user's optional live-update services and fires the check-in reminders. Detection itself is the
// pure package most/core/tracking.
//
// Logs and errors never carry numbers, codes, names or message text (safety.md).
package tracking

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"most/core/sources/gmail"
	"most/core/store"
	trk "most/core/tracking"
)

// Network and account of the Tracking source.
const (
	Network   = "tracking"
	AccountID = Network + ":device"
	prefScope = "tracking"
	// backfillVersion is bumped when detection improves enough to read the window again.
	backfillVersion = "17"
	scanBatch       = 400
)

// Sink receives the source's changes.
type Sink interface {
	ItemAdded(ctx context.Context, it *store.Item, notify bool)
	ConversationChanged(ctx context.Context, conversationID int64)
}

// Blobs reads a cached raw MIME by its blob ref; an error when it is not on the device.
type Blobs func(ref string) ([]byte, error)

// Secrets keeps the services' API keys.
type Secrets interface {
	Get(key string) (string, error)
	Put(key, value string) error
	Delete(key string) error
}

// Options configure the engine.
type Options struct {
	Store   *store.Store
	Sink    Sink
	Blobs   Blobs
	Secrets Secrets
	HTTP    *http.Client
	Now     func() time.Time
	Loc     func() *time.Location
	// Bases overrides service base URLs, for tests.
	Bases map[string]string
	// PutBlob stores a picture and returns its URI; ReadBlob reads one back (shopping.md "Chat
	// pictures"). Logo is a store domain's logo URI, "" for none.
	PutBlob  func(data []byte) (string, error)
	ReadBlob func(uri string) ([]byte, error)
	Logo     func(ctx context.Context, domain string) string
}

// Engine is the Tracking source.
type Engine struct {
	o  Options
	mu sync.Mutex
	// backfilling is set while the backfill runs.
	backfilling bool
}

// New makes the engine.
func New(o Options) *Engine {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Loc == nil {
		o.Loc = func() *time.Location { return time.Local }
	}
	if o.HTTP == nil {
		o.HTTP = &http.Client{Timeout: 30 * time.Second}
	}
	return &Engine{o: o}
}

func (e *Engine) st() *store.Store { return e.o.Store }

// Settings are the user's Tracking settings (tracking.md "What the user sees").
type Settings struct {
	Enabled         bool           `json:"enabled"`
	DeliveryService string         `json:"delivery_service"`
	FlightService   string         `json:"flight_service"`
	CheckinReminder bool           `json:"checkin_reminder"`
	LeaveReminder   bool           `json:"leave_reminder"`
	LeaveMinutes    int            `json:"leave_minutes"`
	Budgets         map[string]int `json:"budgets"`
	// LookbackDays is how far back the server lookback and the backfill read (tracking.md "Lookback").
	LookbackDays int `json:"lookback_days"`
	// PickupReminder and ReturnReminder remind of a car rental's pick-up and return, off by default.
	PickupReminder bool `json:"pickup_reminder"`
	ReturnReminder bool `json:"return_reminder"`
	// ShowTrackedSeparately lists the emails and texts of tracking chats in the hub as well; off by
	// default, so they fold into the tracking chat (tracking.md "Folded in the hub").
	ShowTrackedSeparately bool `json:"show_tracked_separately"`
	// RideReminder reminds 15 minutes before a scheduled ride, off by default.
	RideReminder bool `json:"ride_reminder"`
	// ReturnWindowReminder reminds three days before an order's return window closes; PriceWatch
	// keeps price-drop alerts as items (shopping.md). Both off by default.
	ReturnWindowReminder bool `json:"return_window_reminder"`
	PriceWatch           bool `json:"price_watch"`
	// ProductPictures fetches the remote product pictures of shop emails for their chats' pictures;
	// off by default, when only embedded pictures and approved senders' count (shopping.md).
	ProductPictures bool `json:"product_pictures"`
	// The Android Live Update switches (tracking.md "Android Live Updates"): on, deliveries and
	// flights on, rides off by default.
	LiveSettings
}

// Settings reads the settings; Tracking is on by default.
func (e *Engine) Settings(ctx context.Context) Settings {
	p, _ := e.st().Prefs(ctx, prefScope)
	s := Settings{Enabled: p["enabled"] != "0", DeliveryService: p["delivery_service"], FlightService: p["flight_service"],
		CheckinReminder: p["checkin_reminder"] != "0", LeaveReminder: p["leave_reminder"] == "1", LeaveMinutes: 180, Budgets: map[string]int{}}
	if s.DeliveryService == "" {
		s.DeliveryService = "off"
	}
	if s.FlightService == "" {
		s.FlightService = "off"
	}
	if n, err := strconv.Atoi(p["leave_minutes"]); err == nil && n > 0 {
		s.LeaveMinutes = n
	}
	s.PickupReminder, s.ReturnReminder = p["pickup_reminder"] == "1", p["return_reminder"] == "1"
	s.ShowTrackedSeparately = p["show_tracked_separately"] == "1"
	s.RideReminder = p["ride_reminder"] == "1"
	s.ReturnWindowReminder, s.PriceWatch = p["return_window_reminder"] == "1", p["price_watch"] == "1"
	s.ProductPictures = p["product_pictures"] == "1"
	s.LiveUpdates, s.LiveDeliveries, s.LiveFlights = p["live_updates"] != "0", p["live_deliveries"] != "0", p["live_flights"] != "0"
	s.LiveRides = p["live_rides"] == "1"
	s.LookbackDays = LookbackDays
	if n, err := strconv.Atoi(p["lookback_days"]); err == nil && n >= 30 && n <= 3*365 {
		s.LookbackDays = n
	}
	for _, svc := range Services {
		s.Budgets[svc.ID] = svc.Budget
		if n, err := strconv.Atoi(p["budget."+svc.ID]); err == nil && n >= 0 {
			s.Budgets[svc.ID] = n
		}
	}
	return s
}

// Change is a settings change; nil fields stay.
type Change struct {
	Enabled               *bool          `json:"enabled"`
	DeliveryService       *string        `json:"delivery_service"`
	FlightService         *string        `json:"flight_service"`
	CheckinReminder       *bool          `json:"checkin_reminder"`
	LeaveReminder         *bool          `json:"leave_reminder"`
	LeaveMinutes          *int           `json:"leave_minutes"`
	Budgets               map[string]int `json:"budgets"`
	LookbackDays          *int           `json:"lookback_days"`
	PickupReminder        *bool          `json:"pickup_reminder"`
	ReturnReminder        *bool          `json:"return_reminder"`
	ShowTrackedSeparately *bool          `json:"show_tracked_separately"`
	RideReminder          *bool          `json:"ride_reminder"`
	ReturnWindowReminder  *bool          `json:"return_window_reminder"`
	PriceWatch            *bool          `json:"price_watch"`
	ProductPictures       *bool          `json:"product_pictures"`
	LiveUpdates           *bool          `json:"live_updates"`
	LiveDeliveries        *bool          `json:"live_deliveries"`
	LiveFlights           *bool          `json:"live_flights"`
	LiveRides             *bool          `json:"live_rides"`
}

// Set applies a settings change.
func (e *Engine) Set(ctx context.Context, c Change) error {
	st := e.st()
	b := func(v bool) string {
		if v {
			return "1"
		}
		return "0"
	}
	if c.Enabled != nil {
		if err := st.SetPref(ctx, prefScope, "enabled", b(*c.Enabled)); err != nil {
			return err
		}
		if *c.Enabled {
			if err := EnsureAccount(ctx, st); err != nil {
				return err
			}
		}
	}
	if c.DeliveryService != nil {
		switch *c.DeliveryService {
		case "off", "aftership", "ship24":
		default:
			return fmt.Errorf("unknown delivery service %q", *c.DeliveryService)
		}
		_ = st.SetPref(ctx, prefScope, "delivery_service", *c.DeliveryService)
		e.reschedule(ctx)
	}
	if c.FlightService != nil {
		switch *c.FlightService {
		case "off", "aviationstack", "aeroapi":
		default:
			return fmt.Errorf("unknown flight service %q", *c.FlightService)
		}
		_ = st.SetPref(ctx, prefScope, "flight_service", *c.FlightService)
		e.reschedule(ctx)
	}
	if c.CheckinReminder != nil {
		_ = st.SetPref(ctx, prefScope, "checkin_reminder", b(*c.CheckinReminder))
	}
	if c.ReturnWindowReminder != nil {
		_ = st.SetPref(ctx, prefScope, "return_window_reminder", b(*c.ReturnWindowReminder))
	}
	if c.ProductPictures != nil {
		_ = st.SetPref(ctx, prefScope, "product_pictures", b(*c.ProductPictures))
	}
	if c.PriceWatch != nil {
		_ = st.SetPref(ctx, prefScope, "price_watch", b(*c.PriceWatch))
	}
	if c.RideReminder != nil {
		_ = st.SetPref(ctx, prefScope, "ride_reminder", b(*c.RideReminder))
	}
	for key, v := range map[string]*bool{"live_updates": c.LiveUpdates, "live_deliveries": c.LiveDeliveries,
		"live_flights": c.LiveFlights, "live_rides": c.LiveRides} {
		if v != nil {
			_ = st.SetPref(ctx, prefScope, key, b(*v))
		}
	}
	if c.ShowTrackedSeparately != nil {
		_ = st.SetPref(ctx, prefScope, "show_tracked_separately", b(*c.ShowTrackedSeparately))
		_ = e.syncFolded(ctx)
	}
	if c.PickupReminder != nil {
		_ = st.SetPref(ctx, prefScope, "pickup_reminder", b(*c.PickupReminder))
	}
	if c.ReturnReminder != nil {
		_ = st.SetPref(ctx, prefScope, "return_reminder", b(*c.ReturnReminder))
	}
	if c.LeaveReminder != nil {
		_ = st.SetPref(ctx, prefScope, "leave_reminder", b(*c.LeaveReminder))
	}
	if c.LeaveMinutes != nil && *c.LeaveMinutes > 0 && *c.LeaveMinutes <= 24*60 {
		_ = st.SetPref(ctx, prefScope, "leave_minutes", strconv.Itoa(*c.LeaveMinutes))
	}
	if c.LookbackDays != nil {
		if *c.LookbackDays < 30 || *c.LookbackDays > 3*365 {
			return fmt.Errorf("lookback must be 30 to %d days", 3*365)
		}
		_ = st.SetPref(ctx, prefScope, "lookback_days", strconv.Itoa(*c.LookbackDays))
	}
	for id, n := range c.Budgets {
		if serviceByID(id) == nil || n < 0 {
			return fmt.Errorf("unknown service %q", id)
		}
		_ = st.SetPref(ctx, prefScope, "budget."+id, strconv.Itoa(n))
	}
	return nil
}

// EnsureAccount creates the Tracking account.
func EnsureAccount(ctx context.Context, st *store.Store) error {
	if a, err := st.GetAccount(ctx, AccountID); err == nil && a != nil {
		return nil
	}
	if err := st.UpsertAccount(ctx, &store.Account{ID: AccountID, Kind: "tracking", Network: Network, LoginID: "device", RemoteName: "Tracking"}); err != nil {
		return err
	}
	_, err := st.SetAccountState(ctx, AccountID, "CONNECTED", "", "", "")
	return err
}

// Remove turns Tracking off after its account was removed: its keys go too.
func (e *Engine) Remove(ctx context.Context) {
	_ = e.st().SetPref(ctx, prefScope, "enabled", "0")
	for _, s := range Services {
		if e.o.Secrets != nil {
			_ = e.o.Secrets.Delete(secretKey(s.ID))
		}
	}
}

// Start creates the account while Tracking is on, so the backfill and the rail entry follow.
func (e *Engine) Start(ctx context.Context) error {
	if !e.Settings(ctx).Enabled {
		return nil
	}
	return EnsureAccount(ctx, e.st())
}

// Active counts the chats that are not archived, by kind.
type Active struct {
	Total      int `json:"active"`
	Deliveries int `json:"deliveries"`
	Flights    int `json:"flights"`
	Rides      int `json:"rides"`
	Other      int `json:"other"`
}

// CountActive counts active chats.
func (e *Engine) CountActive(ctx context.Context) (Active, error) {
	var a Active
	rows, err := e.st().DB.QueryContext(ctx, `SELECT t.kind, COUNT(*) FROM most_tracking t JOIN most_conversation c ON c.id = t.conversation_id
		WHERE c.archived = 0 GROUP BY t.kind`)
	if err != nil {
		return a, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var n int
		if err = rows.Scan(&k, &n); err != nil {
			return a, err
		}
		a.Total += n
		switch k {
		case trk.KindDelivery:
			a.Deliveries += n
		case trk.KindFlight:
			a.Flights += n
		case trk.KindRide:
			a.Rides += n
		default:
			a.Other += n
		}
	}
	return a, rows.Err()
}

// source is one email or text to read.
type source struct {
	itemID   int64
	native   string
	kind     string
	ts       int64
	payload  string
	summary  string
	blobRef  string
	convID   int64
	network  string
	sender   string // SMS: the sender's name or short code
	phone    string // SMS: the sender's phone number
	subject  string
	authed   bool
	fromName string
	// An email's product pictures, its embedded ones by Content-ID, its sender's address and its
	// authenticated domain (shopping.md "Chat pictures").
	pics     []trk.ImageRef
	inline   map[string][]byte
	fromAddr string
	domain   string
}

// candidates reads the emails and 1:1 texts after the cursor, up to through, since a time.
func (e *Engine) candidates(ctx context.Context, after, through, since int64, limit int) ([]source, int64, error) {
	rows, err := e.st().DB.QueryContext(ctx, `SELECT it.id, it.native_id, it.kind, it.ts, it.payload, it.summary, it.blob_ref, it.conversation_id, a.network,
			COALESCE(si.display_name, ''),
			COALESCE((SELECT k.value FROM most_identity_key k WHERE k.identity_id = si.id AND k.type = 'phone' LIMIT 1), '')
		FROM most_item it JOIN most_conversation c ON c.id = it.conversation_id JOIN most_account a ON a.id = c.account_id
		LEFT JOIN most_identity si ON si.id = it.sender_identity_id
		WHERE it.id > ? AND it.id <= ? AND it.from_me = 0 AND it.relation_type = '' AND it.ts >= ?
			AND ((it.kind = 'email' AND a.network IN ('gmail', 'outlook', 'imap', 'pop3')) OR (it.kind = 'message' AND a.network = 'gmessages' AND c.kind = 'dm'))
		ORDER BY it.id LIMIT ?`, after, through, since, limit)
	if err != nil {
		return nil, after, err
	}
	defer rows.Close()
	var out []source
	last := after
	for rows.Next() {
		var s source
		if err = rows.Scan(&s.itemID, &s.native, &s.kind, &s.ts, &s.payload, &s.summary, &s.blobRef, &s.convID, &s.network, &s.sender, &s.phone); err != nil {
			return nil, after, err
		}
		last = s.itemID
		out = append(out, s)
	}
	return out, last, rows.Err()
}

// Read is the outcome of reading one source.
type Read struct {
	Findings []trk.Finding
	Authed   bool
	Email    bool
	Parsed   bool // read in full (passed the quick check)
}

// read detects what one source says.
func (e *Engine) read(s *source) Read {
	loc := e.o.Loc()
	if s.kind != "email" {
		var m struct {
			Body string `json:"body"`
		}
		_ = json.Unmarshal([]byte(s.payload), &m)
		body := m.Body
		if body == "" {
			body = s.summary
		}
		if !trk.Candidate("", body, "") {
			return Read{}
		}
		s.authed = trk.SMSSenderTrusted(s.sender, s.phone)
		s.subject = firstLine(body)
		s.fromName = s.sender
		fs := trk.Detect(trk.Input{Network: "gmessages", TS: time.UnixMilli(s.ts), From: s.sender, FromName: s.sender, Text: body, Zone: loc})
		return Read{Findings: fs, Authed: s.authed, Parsed: true}
	}
	p, err := gmail.DecodePayload(json.RawMessage(s.payload))
	if err != nil {
		return Read{Email: true}
	}
	s.subject, s.fromName = p.Subject, firstNonEmpty(p.From.Name, p.From.Addr)
	if !trk.Candidate(p.Subject, p.Text, p.From.Addr) {
		return Read{Email: true}
	}
	in := trk.Input{Network: s.network, TS: time.UnixMilli(s.ts), From: p.From.Addr, FromName: p.From.Name, Subject: p.Subject, Text: p.Text, Zone: loc}
	var auth gmail.AuthResult
	if p.Auth != nil {
		auth = *p.Auth
	}
	var parsed *gmail.Parsed
	if s.blobRef != "" && e.o.Blobs != nil {
		if raw, err := e.o.Blobs(s.blobRef); err == nil {
			if parsed, err = gmail.Parse(raw); err == nil && parsed != nil {
				in.HTML = parsed.HTML
				if p.Auth == nil {
					auth = parsed.Auth
				}
				// Detection reads the whole message: the stored text drops what looks like a
				// signature or quoted history, where shops often put the tracking number.
				full := strings.TrimSpace(parsed.PlainText)
				htmlText := func() string {
					text, quoted := gmail.Strip("", parsed.HTML)
					return strings.TrimSpace(text + "\n" + quoted)
				}
				if full == "" || looksHTML(full) {
					// No plain part, or one that is the HTML source again (a shop's template
					// sending its markup as text/plain): the HTML part's text.
					full = htmlText()
				} else if parsed.HTML != "" {
					// A plain part that is only a teaser of the HTML page ("Your shipment is out
					// for delivery with UPS. https://…"): the tracking number is in the HTML.
					if ht := htmlText(); teaser(full, ht) {
						full = full + "\n\n" + ht
					}
				}
				if full != "" && !strings.Contains(in.Text, full) {
					in.Text = strings.TrimSpace(in.Text + "\n\n" + full)
				}
			}
		}
	}
	s.authed = auth.Authenticated(s.network, p.From.Addr)
	if s.authed {
		in.Domain = auth.Domain
	}
	fs := trk.Detect(in)
	if s.authed && parsed != nil {
		e.readPictures(s, &in, parsed, fs)
	}
	return Read{Findings: fs, Authed: s.authed, Email: true, Parsed: true}
}

// readPictures keeps an authenticated shop email's product pictures on its source, with the
// embedded parts they name.
func (e *Engine) readPictures(s *source, in *trk.Input, parsed *gmail.Parsed, fs []trk.Finding) {
	var items []string
	want := false
	for _, f := range fs {
		if !pictureKind(f.Kind) {
			continue
		}
		want = true
		if f.Item != "" {
			items = append(items, f.Item)
		}
		for _, it := range f.Items {
			items = append(items, it.Name)
		}
	}
	if !want {
		return
	}
	s.fromAddr, s.domain = in.From, in.Domain
	var to []string
	for _, a := range append(append([]gmail.Address{}, parsed.To...), parsed.Cc...) {
		to = append(to, a.Addr)
	}
	s.pics = trk.ProductImages(in, items, to)
	for _, ref := range s.pics {
		if part, ok := parsed.Inline[ref.CID]; ok && ref.CID != "" {
			if s.inline == nil {
				s.inline = map[string][]byte{}
			}
			s.inline[ref.CID] = part.Data
		}
	}
}

// teaser reports whether a plain part is a short teaser of the HTML part's text: under a third of
// its length (tracking.md "Bodies").
func teaser(plain, htmlText string) bool {
	return len(htmlText) > 0 && len(plain)*3 < len(htmlText)
}

// looksHTML reports whether a text/plain body is HTML markup: a document or table tags early on.
func looksHTML(s string) bool {
	head := strings.ToLower(s[:min(len(s), 2000)])
	return strings.Contains(head, "<html") || strings.Contains(head, "<!doctype html") ||
		strings.Count(head, "<td")+strings.Count(head, "<table")+strings.Count(head, "<div") >= 3
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len([]rune(s)) > 100 {
		s = string([]rune(s)[:99]) + "…"
	}
	return s
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

// ScanNew reads the emails and texts that arrived since the last scan and applies their findings
// at once. Before the backfill has run it does nothing: the backfill reads them.
func (e *Engine) ScanNew(ctx context.Context) (changed bool, err error) {
	if !e.Settings(ctx).Enabled {
		return false, nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	st := e.st()
	cur, _ := st.SourceState(ctx, AccountID, "cursor")
	if cur == "" {
		return false, nil
	}
	cursor, _ := strconv.ParseInt(cur, 10, 64)
	now := e.o.Now()
	for {
		batch, last, err := e.candidates(ctx, cursor, 1<<62, now.AddDate(0, 0, -e.Settings(ctx).LookbackDays).UnixMilli(), scanBatch)
		if err != nil {
			return changed, err
		}
		for i := range batch {
			r := e.read(&batch[i])
			for _, f := range r.Findings {
				c, err := e.apply(ctx, &batch[i], f, r.Authed, applyOpts{notify: true, create: true})
				if err != nil {
					return changed, err
				}
				changed = changed || c
			}
		}
		if last == cursor {
			break
		}
		cursor = last
		_ = st.SetSourceState(ctx, AccountID, "cursor", strconv.FormatInt(cursor, 10))
		if len(batch) < scanBatch {
			break
		}
	}
	if changed {
		e.archivePass(ctx)
		_ = e.SyncTrips(ctx)
	}
	return changed, nil
}

// BackfillResult is what the last backfill did (tracking.md "Backfill").
type BackfillResult struct {
	State      string `json:"state"` // pending, running, done or off
	Emails     int    `json:"emails"`
	Texts      int    `json:"texts"`
	Parsed     int    `json:"parsed"`
	Created    int    `json:"created"`
	Linked     int    `json:"linked"`
	Skipped    int    `json:"skipped"`
	FinishedTS int64  `json:"finished_ts"`
	// What the server lookback found and stored (tracking.md "Lookback").
	LookbackMatched int `json:"lookback_matched"`
	LookbackStored  int `json:"lookback_stored"`
	// Counts for the read-only check, never shown with data: by carrier, airline and method.
	Deliveries int            `json:"deliveries"`
	Flights    int            `json:"flights"`
	Others     int            `json:"others"`
	Markup     int            `json:"markup"`
	Rules      int            `json:"rules"`
	FailedAuth int            `json:"failed_auth"`
	ByCarrier  map[string]int `json:"by_carrier,omitempty"`
	ByService  map[string]int `json:"by_service,omitempty"`
	ByAirline  map[string]int `json:"by_airline,omitempty"`
	ByStore    map[string]int `json:"-"`
	// Past trips kept as archived chats (tracking.md "Past trips"), by kind and year, by airline,
	// and the trips they form.
	PastByYear    map[string]int `json:"past_by_year,omitempty"`
	PastByAirline map[string]int `json:"past_by_airline,omitempty"`
	PastTrips     int            `json:"past_trips"`
	UpcomingTrips int            `json:"upcoming_trips"`
	SkippedByWhy  map[string]int `json:"skipped_by_why,omitempty"`
}

// BackfillDue reports whether the backfill has not run at this version.
func (e *Engine) BackfillDue(ctx context.Context) bool {
	if !e.Settings(ctx).Enabled {
		return false
	}
	v, _ := e.st().SourceState(ctx, AccountID, "backfill")
	return v != backfillVersion
}

// Rescan makes the backfill run again.
func (e *Engine) Rescan(ctx context.Context) error {
	e.resetLookback(ctx)
	return e.RescanStored(ctx)
}

// RescanStored reads the stored window again, without searching the servers again.
func (e *Engine) RescanStored(ctx context.Context) error {
	return e.st().SetSourceState(ctx, AccountID, "backfill", "")
}

// Backfilling reports whether the backfill runs now.
func (e *Engine) Backfilling() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.backfilling
}

// LastBackfill is the last backfill's result.
func (e *Engine) LastBackfill(ctx context.Context) BackfillResult {
	var r BackfillResult
	_, _ = e.st().SourceStateJSON(ctx, AccountID, "backfill_result", &r)
	var lb BackfillResult
	if ok, _ := e.st().SourceStateJSON(ctx, AccountID, "lookback_result", &lb); ok {
		r.LookbackMatched, r.LookbackStored = lb.LookbackMatched, lb.LookbackStored
	}
	switch {
	case !e.Settings(ctx).Enabled:
		r.State = "off"
	case e.Backfilling():
		r.State = "running"
	case e.BackfillDue(ctx):
		r.State = "pending"
	default:
		r.State = "done"
	}
	return r
}

type pending struct {
	src    *source
	f      trk.Finding
	authed bool
	keep   bool
}

// Backfill reads the window's emails and texts, groups the findings by their keys, drops the groups
// that are already over, and applies the rest in time order, silently (tracking.md "Backfill"). It
// is idempotent: each source is linked once, and chats are found again by their keys.
func (e *Engine) Backfill(ctx context.Context) (*BackfillResult, error) {
	e.mu.Lock()
	if e.backfilling {
		e.mu.Unlock()
		return nil, errors.New("backfill already running")
	}
	e.backfilling = true
	e.mu.Unlock()
	defer func() { e.mu.Lock(); e.backfilling = false; e.mu.Unlock() }()
	if err := EnsureAccount(ctx, e.st()); err != nil {
		return nil, err
	}
	st := e.st()
	now := e.o.Now()
	var maxID int64
	// The cursor is set to this id once the backfill is done; without it the scan would start over.
	if err := st.DB.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM most_item`).Scan(&maxID); err != nil {
		return nil, fmt.Errorf("read newest item: %w", err)
	}
	res := &BackfillResult{ByCarrier: map[string]int{}, ByAirline: map[string]int{}, ByStore: map[string]int{}, SkippedByWhy: map[string]int{}}
	var all []pending
	cursor := int64(0)
	since := now.AddDate(0, 0, -e.Settings(ctx).LookbackDays).UnixMilli()
	for {
		batch, last, err := e.candidates(ctx, cursor, maxID, since, scanBatch)
		if err != nil {
			return nil, err
		}
		for i := range batch {
			s := &batch[i]
			if s.kind == "email" {
				res.Emails++
			} else {
				res.Texts++
			}
			r := e.read(s)
			if r.Parsed {
				res.Parsed++
			}
			for _, f := range r.Findings {
				all = append(all, pending{src: s, f: f, authed: r.Authed})
			}
		}
		if last == cursor || len(batch) < scanBatch {
			break
		}
		cursor = last
	}
	// Group by shared strong keys (union-find over keys).
	parent := make([]int, len(all))
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	byKey := map[string]int{}
	// Each group's tracking numbers, so two deliveries with different known numbers never join.
	numbers := map[int]map[string]bool{}
	for i, p := range all {
		numbers[i] = map[string]bool{}
		for _, pc := range p.f.Parcels {
			numbers[i][pc.Number] = true
		}
	}
	join := func(i, j int) {
		ri, rj := find(i), find(j)
		if ri == rj {
			return
		}
		if len(numbers[ri]) > 0 && len(numbers[rj]) > 0 {
			shared := false
			for n := range numbers[ri] {
				if numbers[rj][n] {
					shared = true
				}
			}
			if !shared {
				return
			}
		}
		parent[ri] = rj
		for n := range numbers[ri] {
			numbers[rj][n] = true
		}
	}
	for i, p := range all {
		for _, k := range p.f.Keys() {
			if !k.Strong() {
				continue
			}
			// A shop's order number and a carrier's reference meet as the same number.
			for _, c := range trk.Counterparts(k) {
				if j, ok := byKey[c.String()]; ok {
					join(j, i)
				}
			}
			if _, ok := byKey[k.String()]; !ok {
				byKey[k.String()] = i
			}
		}
	}
	groups := map[int][]int{}
	for i := range all {
		groups[find(i)] = append(groups[find(i)], i)
	}
	keep := map[int]bool{}
	for root, members := range groups {
		if len(members) == 1 && all[members[0]].f.Hint != nil {
			// A text's stage without a number only links: it is no group of its own.
			continue
		}
		var ev []trk.Evidence
		authed := false
		var newest int64
		for _, i := range members {
			if all[i].authed {
				ev = append(ev, trk.Evidence{TS: all[i].src.ts, Finding: all[i].f})
				authed = true
			}
			newest = max(newest, all[i].src.ts)
		}
		if !authed {
			res.SkippedByWhy["unauthenticated"]++
			continue
		}
		sort.SliceStable(ev, func(a, b int) bool { return ev[a].TS < ev[b].TS })
		d := trk.Fold(ev)
		if why := over(&d, newest, now); why != "" && !pastTrip(&d, why) {
			res.SkippedByWhy[d.Kind+":"+why]++
			res.Skipped++
			continue
		}
		keep[root] = true
	}
	for i := range all {
		all[i].keep = keptByKeys(all[i].f, keep, byKey, find)
	}
	sort.SliceStable(all, func(a, b int) bool { return all[a].src.ts < all[b].src.ts })
	for _, p := range all {
		if p.f.Method == trk.MethodMarkup {
			res.Markup++
		} else {
			res.Rules++
		}
		if !p.authed {
			res.FailedAuth++
		}
	}
	if err := e.refreshStored(ctx, all); err != nil {
		return nil, err
	}
	// Kept groups may create chats; the others only link into chats that exist.
	for i := range all {
		p := &all[i]
		before, _ := e.countTrackings(ctx)
		if _, err := e.apply(ctx, p.src, p.f, p.authed, applyOpts{notify: false, create: p.keep, backfill: true}); err != nil {
			return nil, err
		}
		if after, _ := e.countTrackings(ctx); after > before {
			res.Created += after - before
		}
	}
	res.Linked = 0
	_ = st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_tracking_source WHERE method <> 'service'`).Scan(&res.Linked)
	e.archivePass(ctx)
	_ = e.SyncTrips(ctx)
	e.tally(ctx, res)
	res.FinishedTS = e.o.Now().UnixMilli()
	_ = st.SetSourceStateJSON(ctx, AccountID, "backfill_result", res)
	// From here on, new items are read as they arrive. The cursor is set before the backfill counts
	// as done, so an item that arrives in between is never left unread.
	cur, err := st.SourceState(ctx, AccountID, "cursor")
	if err != nil {
		return nil, fmt.Errorf("read tracking cursor: %w", err)
	}
	if cur == "" {
		if err := st.SetSourceState(ctx, AccountID, "cursor", strconv.FormatInt(maxID, 10)); err != nil {
			return nil, fmt.Errorf("save tracking cursor: %w", err)
		}
	}
	_ = st.SetSourceState(ctx, AccountID, "backfill", backfillVersion)
	e.updateAccountMessage(ctx)
	return res, nil
}

// refreshStored stores what each source reads as now in the chats it is already in, before the
// findings are matched (tracking.md "Re-reading after an update"): a chat an earlier misreading made
// (a parcel with a wrong number) then shares the right keys and merges into the right chat, and its
// numbers no source states any more are dropped. A stored finding is replaced only when the source
// now reads as exactly one finding of that kind; a text's stage without a number is left as it is.
func (e *Engine) refreshStored(ctx context.Context, all []pending) error {
	type reading struct {
		byKind map[string][]trk.Finding
		authed bool
	}
	reads := map[string]*reading{}
	for _, p := range all {
		r := reads[p.src.native]
		if r == nil {
			r = &reading{byKind: map[string][]trk.Finding{}, authed: p.authed}
			reads[p.src.native] = r
		}
		r.byKind[p.f.Kind] = append(r.byKind[p.f.Kind], p.f)
	}
	db := e.st().DB
	for native, r := range reads {
		rows, err := db.QueryContext(ctx, `SELECT s.tracking_id, t.kind, s.finding FROM most_tracking_source s
			JOIN most_tracking t ON t.id = s.tracking_id WHERE s.item_native_id = ?`, native)
		if err != nil {
			return err
		}
		type stored struct {
			id      int64
			kind    string
			finding string
		}
		var got []stored
		for rows.Next() {
			var s stored
			if rows.Scan(&s.id, &s.kind, &s.finding) == nil {
				got = append(got, s)
			}
		}
		rows.Close()
		for _, s := range got {
			fs := r.byKind[s.kind]
			if len(fs) != 1 || fs[0].Hint != nil {
				continue
			}
			var old trk.Finding
			if json.Unmarshal([]byte(s.finding), &old) != nil || old.Hint != nil {
				continue
			}
			fj, _ := json.Marshal(fs[0])
			if string(fj) == s.finding {
				continue
			}
			if _, err := db.ExecContext(ctx, `UPDATE most_tracking_source SET finding = ?, authenticated = ? WHERE tracking_id = ? AND item_native_id = ?`,
				string(fj), r.authed, s.id, native); err != nil {
				return err
			}
			if err := e.pruneNumbers(ctx, s.id); err != nil {
				return err
			}
			if _, _, err := e.recompute(ctx, s.id); err != nil {
				return err
			}
		}
	}
	return nil
}

// pruneNumbers drops the tracking numbers of a chat that none of its sources states any more.
func (e *Engine) pruneNumbers(ctx context.Context, id int64) error {
	db := e.st().DB
	rows, err := db.QueryContext(ctx, `SELECT finding FROM most_tracking_source WHERE tracking_id = ?`, id)
	if err != nil {
		return err
	}
	stated := map[string]bool{}
	for rows.Next() {
		var fj string
		var f trk.Finding
		if rows.Scan(&fj) == nil && json.Unmarshal([]byte(fj), &f) == nil {
			for _, k := range f.Keys() {
				if k.Type == "tn" {
					stated[k.Value] = true
				}
			}
		}
	}
	rows.Close()
	krows, err := db.QueryContext(ctx, `SELECT value FROM most_tracking_key WHERE tracking_id = ? AND type = 'tn'`, id)
	if err != nil {
		return err
	}
	var drop []string
	for krows.Next() {
		var v string
		if krows.Scan(&v) == nil && !stated[v] {
			drop = append(drop, v)
		}
	}
	krows.Close()
	for _, v := range drop {
		if _, err := db.ExecContext(ctx, `DELETE FROM most_tracking_key WHERE tracking_id = ? AND type = 'tn' AND value = ?`, id, v); err != nil {
			return err
		}
	}
	return nil
}

// keptByKeys reports whether a finding belongs to a group the backfill keeps.
func keptByKeys(f trk.Finding, keep map[int]bool, byKey map[string]int, find func(int) int) bool {
	for _, k := range f.Keys() {
		if !k.Strong() {
			continue
		}
		if j, ok := byKey[k.String()]; ok && keep[find(j)] {
			return true
		}
	}
	return false
}

func (e *Engine) countTrackings(ctx context.Context) (int, error) {
	var n int
	err := e.st().DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_tracking`).Scan(&n)
	return n, err
}

// tally fills the result's counts of what exists now, by kind, carrier and airline.
func (e *Engine) tally(ctx context.Context, res *BackfillResult) {
	res.PastByYear, res.PastByAirline, res.ByService = map[string]int{}, map[string]int{}, map[string]int{}
	for _, g := range e.TripGroups(ctx) {
		if g.Past {
			res.PastTrips++
		} else {
			res.UpcomingTrips++
		}
	}
	rows, err := e.st().DB.QueryContext(ctx, `SELECT kind, card, archived_ts > 0, start_ts FROM most_tracking`)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var kind, card string
		var archived bool
		var start int64
		if rows.Scan(&kind, &card, &archived, &start) != nil {
			continue
		}
		var d trk.Details
		_ = json.Unmarshal([]byte(card), &d)
		if archived && kind != trk.KindDelivery {
			year := "undated"
			if start > 0 {
				year = time.UnixMilli(start).In(e.o.Loc()).Format("2006")
			}
			res.PastByYear[kind+":"+year]++
			if kind == trk.KindFlight {
				res.PastByAirline[firstNonEmpty(d.Airline, "unknown")]++
			}
		}
		switch kind {
		case trk.KindDelivery:
			res.Deliveries++
			c := "unknown"
			if len(d.Parcels) > 0 && d.Parcels[0].Carrier != "" {
				c = d.Parcels[0].Carrier
			}
			res.ByCarrier[c]++
		case trk.KindFlight:
			res.Flights++
			res.ByAirline[firstNonEmpty(d.Airline, "unknown")]++
		case trk.KindRide:
			res.Others++
			res.ByService[firstNonEmpty(d.Company, "unknown")]++
		default:
			res.Others++
		}
	}
}

// over says why a tracked thing is already over and is not created (tracking.md "Backfill"), or "".
func over(d *trk.Details, newest int64, now time.Time) string {
	n := now.UnixMilli()
	day := int64(24 * time.Hour / time.Millisecond)
	switch d.Kind {
	case trk.KindDelivery:
		if d.Status == trk.StageDelivered {
			at := d.DeliveredTS
			if at == 0 {
				at = newest
			}
			if at < n-7*day {
				return "delivered"
			}
			return ""
		}
		if d.Status == trk.StatusCancelled {
			return "cancelled"
		}
		if newest < n-21*day {
			return "stale"
		}
	default:
		start, end := trk.Window(d)
		if end == 0 {
			end = start
		}
		if end == 0 {
			if newest < n-21*day {
				return "stale"
			}
			return ""
		}
		if end < n-day {
			return "past"
		}
	}
	return ""
}

// pastTrip reports a flight, stay, rental, event or booking that is over but dated: it is kept as
// an archived chat, so past trips stay visible (tracking.md "Past trips"). Deliveries are not.
func pastTrip(d *trk.Details, why string) bool {
	return why == "past" && d.Kind != trk.KindDelivery
}

type applyOpts struct {
	notify   bool
	create   bool
	backfill bool
}

// row is a stored tracking.
type row struct {
	id     int64
	convID int64
	kind   string
	card   trk.Details
	svc    string
	ref    string
}

func (e *Engine) loadRow(ctx context.Context, id int64) (*row, error) {
	r := &row{id: id}
	var card string
	err := e.st().DB.QueryRowContext(ctx, `SELECT conversation_id, kind, card, service, service_ref FROM most_tracking WHERE id = ?`, id).
		Scan(&r.convID, &r.kind, &card, &r.svc, &r.ref)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(card), &r.card)
	return r, nil
}

// RowOfConversation is the tracking row of a conversation, or 0.
func (e *Engine) RowOfConversation(ctx context.Context, convID int64) int64 {
	var id int64
	_ = e.st().DB.QueryRowContext(ctx, `SELECT id FROM most_tracking WHERE conversation_id = ?`, convID).Scan(&id)
	return id
}

// match finds the trackings that hold any of the keys, oldest first.
func (e *Engine) match(ctx context.Context, kind string, keys []trk.Key) ([]int64, error) {
	seen := map[int64]bool{}
	var out []int64
	var all []trk.Key
	for _, k := range keys {
		all = append(all, trk.Counterparts(k)...)
	}
	for _, k := range all {
		rows, err := e.st().DB.QueryContext(ctx, `SELECT k.tracking_id FROM most_tracking_key k JOIN most_tracking t ON t.id = k.tracking_id
			WHERE k.type = ? AND k.value = ? AND t.kind = ? ORDER BY k.tracking_id`, k.Type, k.Value, kind)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id int64
			if err = rows.Scan(&id); err == nil && !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
		rows.Close()
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, nil
}

// apply links one finding of one source (tracking.md "Merging"). It reports whether anything changed.
func (e *Engine) apply(ctx context.Context, s *source, f trk.Finding, authed bool, o applyOpts) (bool, error) {
	if f.Hint != nil && f.Kind == trk.KindDelivery && len(f.Parcels) == 0 {
		return e.applyHint(ctx, s, f, authed, o)
	}
	keys := f.Keys()
	if len(keys) == 0 {
		return false, nil
	}
	var strong, weak []trk.Key
	for _, k := range keys {
		if k.Strong() {
			strong = append(strong, k)
		} else {
			weak = append(weak, k)
		}
	}
	var ids []int64
	var err error
	if len(strong) > 0 {
		if ids, err = e.match(ctx, f.Kind, strong); err != nil {
			return false, err
		}
	}
	if len(ids) == 0 && len(strong) == 0 {
		// A booking code alone links into every chat with it, a flight number without its date
		// into that flight departing around the message's time; neither creates one.
		var pnrs []trk.Key
		for _, k := range weak {
			if k.Type == "fnum" {
				ids = append(ids, e.matchFlightNumber(ctx, k.Value, s.ts)...)
			} else {
				pnrs = append(pnrs, k)
			}
		}
		if len(pnrs) > 0 {
			more, err := e.match(ctx, f.Kind, pnrs)
			if err != nil {
				return false, err
			}
			for _, id := range more {
				if !containsID(ids, id) {
					ids = append(ids, id)
				}
			}
		}
		if len(ids) == 0 {
			return false, nil
		}
		changed := false
		for _, id := range ids {
			c, err := e.link(ctx, id, s, f, authed, o, false)
			if err != nil {
				return changed, err
			}
			changed = changed || c
		}
		return changed, nil
	}
	// Never join or merge two deliveries that both know tracking numbers and share none.
	if f.Kind == trk.KindDelivery && len(ids) > 0 {
		kept := ids[:0]
		for _, id := range ids {
			if r, err := e.loadRow(ctx, id); err == nil && r != nil && !trk.Conflict(&r.card, &f.Details) {
				kept = append(kept, id)
			}
		}
		ids = kept
	}
	if f.Kind == trk.KindPriceWatch && !e.Settings(ctx).PriceWatch {
		return false, nil
	}
	if len(ids) == 0 && authed && f.Kind == trk.KindOrder && f.Payment != "" {
		// A PayPal or Klarna receipt joins the order it pays for, when one fits.
		if id := e.weakPaymentMatch(ctx, s.ts, &f.Details); id != 0 {
			ids = []int64{id}
		}
	}
	var autoOrder int64
	if len(ids) == 0 && authed && f.Kind == trk.KindDelivery {
		// Weak signals, only together: a carrier's notice that names the shop as shipper, within
		// five days after the shop's shipping notice, for the same expected day (tracking.md
		// "Merging"). Grouped automatically, with Split to undo.
		if order := e.weakMatch(ctx, s.ts, &f.Details); order != 0 {
			autoOrder = order
		}
	}
	if len(ids) == 0 {
		if !authed || !o.create {
			return false, nil
		}
		if !o.backfill {
			d := trk.Fold([]trk.Evidence{{TS: s.ts, Finding: f}})
			if why := over(&d, s.ts, e.o.Now()); why != "" && !pastTrip(&d, why) {
				return false, nil
			}
		}
		id, err := e.create(ctx, f, keys, s.ts)
		if err != nil {
			return false, err
		}
		if autoOrder != 0 {
			e.autoLink(ctx, id, autoOrder)
		}
		_, err = e.link(ctx, id, s, f, authed, o, true)
		return true, err
	}
	keep := ids[0]
	if authed && len(ids) > 1 {
		kr, _ := e.loadRow(ctx, keep)
		for _, other := range ids[1:] {
			if or, _ := e.loadRow(ctx, other); kr != nil && or != nil && trk.Conflict(&kr.card, &or.card) {
				continue
			}
			if err = e.merge(ctx, keep, other); err != nil {
				return false, err
			}
		}
		ids = ids[:1]
	}
	changed := false
	for _, id := range ids {
		if authed {
			if err = e.addKeys(ctx, id, keys); err != nil {
				return changed, err
			}
		}
		c, err := e.link(ctx, id, s, f, authed, o, false)
		if err != nil {
			return changed, err
		}
		changed = changed || c
	}
	return changed, nil
}

// applyHint links a text that states a delivery stage without a tracking number into the one
// delivery it fits, and otherwise leaves it where it is (tracking.md "Texts"): first by a link
// token equal to a tracking number or, with the link's store, to that store's order number; else,
// authenticated only, by the carrier and the day. It never creates, merges or adds keys.
func (e *Engine) applyHint(ctx context.Context, s *source, f trk.Finding, authed bool, o applyOpts) (bool, error) {
	h := f.Hint
	var keys []trk.Key
	for _, t := range h.Tokens {
		if len(t) >= 10 {
			keys = append(keys, trk.Key{Type: "tn", Value: t})
		}
		if h.StoreKey != "" {
			keys = append(keys, trk.Key{Type: "order", Value: h.StoreKey + ":" + t})
		}
	}
	var ids []int64
	if len(keys) > 0 {
		var err error
		if ids, err = e.match(ctx, trk.KindDelivery, keys); err != nil {
			return false, err
		}
	}
	if len(ids) > 1 {
		// An order shipped in several parcels: only the named carrier's parcels still on their way.
		var kept []int64
		for _, id := range ids {
			r, err := e.loadRow(ctx, id)
			if err != nil || r == nil || r.card.Status == trk.StageDelivered || r.card.Status == trk.StatusCancelled {
				continue
			}
			if h.Carrier != "" && !hasCarrier(&r.card, h.Carrier) {
				continue
			}
			kept = append(kept, id)
		}
		if len(kept) != 1 {
			return false, nil
		}
		ids = kept
	}
	if len(ids) == 0 && authed && h.Carrier != "" {
		ids = e.matchCarrierDay(ctx, h, s.ts)
	}
	if len(ids) != 1 {
		return false, nil
	}
	return e.link(ctx, ids[0], s, f, authed, o, false)
}

func hasCarrier(d *trk.Details, carrier string) bool {
	for _, p := range d.Parcels {
		if p.Carrier == carrier {
			return true
		}
	}
	return false
}

// matchCarrierDay finds the deliveries by a carrier, and by the hint's store when it names one,
// expected or delivered on the message's own day; it answers only when exactly one fits.
func (e *Engine) matchCarrierDay(ctx context.Context, h *trk.TextHint, ts int64) []int64 {
	loc := e.o.Loc()
	if loc == nil {
		loc = time.Local
	}
	day := func(ms int64) string { return time.UnixMilli(ms).In(loc).Format("2006-01-02") }
	on := day(ts)
	rows, err := e.st().DB.QueryContext(ctx, `SELECT id, card FROM most_tracking WHERE kind = ?`, trk.KindDelivery)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		var cj string
		if rows.Scan(&id, &cj) != nil {
			continue
		}
		var d trk.Details
		if json.Unmarshal([]byte(cj), &d) != nil || d.Status == trk.StatusCancelled || !hasCarrier(&d, h.Carrier) {
			continue
		}
		if h.StoreKey != "" && d.StoreKey != h.StoreKey {
			continue
		}
		fits := d.DeliveredTS > 0 && day(d.DeliveredTS) == on
		if d.ExpectedTS > 0 {
			end := max(d.ExpectedEnd, d.ExpectedTS)
			fits = fits || day(d.ExpectedTS) <= on && on <= day(end)
		}
		if fits {
			out = append(out, id)
		}
	}
	if len(out) != 1 {
		return nil
	}
	return out
}

// matchFlightNumber finds the flights with a number that depart from a day before to three days
// after a message.
func (e *Engine) matchFlightNumber(ctx context.Context, fnum string, ts int64) []int64 {
	rows, err := e.st().DB.QueryContext(ctx, `SELECT tracking_id, value FROM most_tracking_key WHERE type = 'flight' AND value LIKE ? ESCAPE '\'`,
		strings.NewReplacer(`%`, `\%`, `_`, `\_`).Replace(fnum)+":%")
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []int64
	at := time.UnixMilli(ts)
	for rows.Next() {
		var id int64
		var v string
		if rows.Scan(&id, &v) != nil {
			continue
		}
		_, date, _ := strings.Cut(v, ":")
		d, err := time.Parse("2006-01-02", date)
		if err != nil {
			continue
		}
		if !d.Before(at.AddDate(0, 0, -2)) && !d.After(at.AddDate(0, 0, 3)) && !containsID(out, id) {
			out = append(out, id)
		}
	}
	return out
}

func containsID(l []int64, id int64) bool {
	for _, v := range l {
		if v == id {
			return true
		}
	}
	return false
}

func (e *Engine) create(ctx context.Context, f trk.Finding, keys []trk.Key, ts int64) (int64, error) {
	st := e.st()
	native := "tracking/" + f.Kind + "/" + keys[0].String()
	convID, _, err := st.EnsureConversation(ctx, native, AccountID, "thread")
	if err != nil {
		return 0, err
	}
	now := e.o.Now().UnixMilli()
	// The row is born with its card, so no reader ever sees a chat without one.
	d := trk.Fold([]trk.Evidence{{TS: ts, Finding: f}})
	trk.Settle(&d, e.o.Now())
	start, end := trk.Window(&d)
	cj, _ := json.Marshal(d)
	res, err := st.DB.ExecContext(ctx, `INSERT INTO most_tracking (conversation_id, kind, status, start_ts, end_ts, card, created_ts, updated_ts)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (conversation_id) DO NOTHING`, convID, f.Kind, d.Status, start, end, string(cj), now, now)
	if err != nil {
		return 0, err
	}
	var id int64
	if n, _ := res.RowsAffected(); n > 0 {
		id, _ = res.LastInsertId()
	} else if err = st.DB.QueryRowContext(ctx, `SELECT id FROM most_tracking WHERE conversation_id = ?`, convID).Scan(&id); err != nil {
		return 0, err
	}
	_ = st.SetConversationTitle(ctx, convID, trk.Title(&f.Details))
	return id, e.addKeys(ctx, id, keys)
}

func (e *Engine) addKeys(ctx context.Context, id int64, keys []trk.Key) error {
	for _, k := range keys {
		if _, err := e.st().DB.ExecContext(ctx, `INSERT OR IGNORE INTO most_tracking_key (tracking_id, type, value) VALUES (?, ?, ?)`, id, k.Type, k.Value); err != nil {
			return err
		}
	}
	return nil
}

// merge moves another tracking into keep: keys, sources and items; the other chat is removed.
func (e *Engine) merge(ctx context.Context, keep, other int64) error {
	k, err := e.loadRow(ctx, keep)
	if err != nil || k == nil {
		return err
	}
	o, err := e.loadRow(ctx, other)
	if err != nil || o == nil {
		return err
	}
	db := e.st().DB
	for _, q := range []string{
		`INSERT OR IGNORE INTO most_tracking_key (tracking_id, type, value) SELECT ?, type, value FROM most_tracking_key WHERE tracking_id = ?`,
		`INSERT OR IGNORE INTO most_tracking_source (tracking_id, item_native_id, ts, authenticated, method, finding)
			SELECT ?, item_native_id, ts, authenticated, method, finding FROM most_tracking_source WHERE tracking_id = ?`,
	} {
		if _, err = db.ExecContext(ctx, q, keep, other); err != nil {
			return err
		}
	}
	if _, err = db.ExecContext(ctx, `UPDATE most_item SET conversation_id = ? WHERE conversation_id = ?`, k.convID, o.convID); err != nil {
		return err
	}
	if _, err = db.ExecContext(ctx, `UPDATE most_conversation SET last_activity_ts = MAX(last_activity_ts, (SELECT last_activity_ts FROM most_conversation WHERE id = ?)),
		unread_count = unread_count + (SELECT unread_count FROM most_conversation WHERE id = ?) WHERE id = ?`, o.convID, o.convID, k.convID); err != nil {
		return err
	}
	if _, err = db.ExecContext(ctx, `DELETE FROM most_conversation WHERE id = ?`, o.convID); err != nil {
		return err
	}
	if o.ref != "" {
		e.unregister(ctx, o.svc, o.ref)
	}
	return nil
}

// link records one source on a tracking, adds its item, and folds the card again.
func (e *Engine) link(ctx context.Context, id int64, s *source, f trk.Finding, authed bool, o applyOpts, created bool) (bool, error) {
	st := e.st()
	fj, _ := json.Marshal(f)
	res, err := st.DB.ExecContext(ctx, `INSERT OR IGNORE INTO most_tracking_source (tracking_id, item_native_id, ts, authenticated, method, finding)
		VALUES (?, ?, ?, ?, ?, ?)`, id, s.native, s.ts, authed, f.Method, string(fj))
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		// Seen before: a finding read again (a rescan) only refreshes its stored form and whether
		// it passes the authentication gate as it reads now.
		var was bool
		_ = st.DB.QueryRowContext(ctx, `SELECT authenticated FROM most_tracking_source WHERE tracking_id = ? AND item_native_id = ?`, id, s.native).Scan(&was)
		_, err = st.DB.ExecContext(ctx, `UPDATE most_tracking_source SET finding = ?, authenticated = ? WHERE tracking_id = ? AND item_native_id = ?`,
			string(fj), authed, id, s.native)
		if err == nil && authed != was {
			// Its item in the chat drops or gains the "Not verified" chip.
			_, err = st.DB.ExecContext(ctx, `UPDATE most_item SET payload = json_set(payload, '$.authenticated', json(?)) WHERE native_id = ?`,
				strconv.FormatBool(authed), fmt.Sprintf("trk/%d/%s", id, s.native))
		}
		if err == nil && (authed || was) {
			_, _, err = e.recompute(ctx, id)
		}
		if err == nil && authed && pictureKind(f.Kind) {
			e.notePictures(ctx, id, s)
		}
		return false, err
	}
	before, after, err := e.recompute(ctx, id)
	if err != nil {
		return false, err
	}
	if authed && pictureKind(f.Kind) {
		e.notePictures(ctx, id, s)
	}
	r, err := e.loadRow(ctx, id)
	if err != nil || r == nil {
		return false, err
	}
	// Only news notifies: an old email that arrives now (the lookback, a late sync) is added silently.
	fresh := s.ts > e.o.Now().Add(-24*time.Hour).UnixMilli()
	notify := o.notify && authed && fresh && meaningful(before, after, created, e.o.Now())
	src := "email"
	if s.kind != "email" {
		src = "sms"
	}
	line := f.Line
	if line == "" {
		line = trk.StatusLabel(f.Kind, f.Status)
	}
	summary := strings.TrimSpace(strings.Trim(line+" · "+s.subject, " ·"))
	payload, _ := json.Marshal(map[string]any{
		"source": src, "source_item_id": s.itemID, "source_conversation_id": s.convID, "source_native_id": s.native,
		"network": s.network, "sender": s.fromName, "subject": s.subject, "authenticated": authed, "method": f.Method,
		"status": f.Status, "status_label": trk.StatusLabel(f.Kind, f.Status),
	})
	it := &store.Item{AccountID: AccountID, ConversationID: r.convID, Kind: "tracking", NativeID: fmt.Sprintf("trk/%d/%s", id, s.native),
		EventType: "most.tracking", TS: s.ts, Summary: summary, Payload: payload}
	inserted, err := st.InsertItem(ctx, it, notify)
	if err != nil || !inserted {
		return false, err
	}
	if e.o.Sink != nil && !o.backfill {
		if full, err := st.GetItem(ctx, it.ID); err == nil && full != nil {
			it = full
		}
		e.o.Sink.ItemAdded(ctx, it, notify)
		e.o.Sink.ConversationChanged(ctx, r.convID)
	}
	return true, nil
}

// recompute folds a tracking's card from its authenticated sources and stores it with its title.
func (e *Engine) recompute(ctx context.Context, id int64) (before, after trk.Details, err error) {
	st := e.st()
	r, err := e.loadRow(ctx, id)
	if err != nil || r == nil {
		return before, after, err
	}
	before = r.card
	rows, err := st.DB.QueryContext(ctx, `SELECT ts, finding FROM most_tracking_source WHERE tracking_id = ? AND authenticated = 1 ORDER BY ts, item_native_id`, id)
	if err != nil {
		return before, after, err
	}
	var ev []trk.Evidence
	for rows.Next() {
		var ts int64
		var fj string
		if rows.Scan(&ts, &fj) != nil {
			continue
		}
		var f trk.Finding
		if json.Unmarshal([]byte(fj), &f) == nil {
			ev = append(ev, trk.Evidence{TS: ts, Finding: f})
		}
	}
	rows.Close()
	if len(ev) == 0 {
		// Only unauthenticated sources: keep the card as it is.
		return before, before, nil
	}
	after = trk.Fold(ev)
	if after.Kind == "" {
		after.Kind = r.kind
	}
	trk.Settle(&after, e.o.Now())
	start, end := trk.Window(&after)
	done := after.DeliveredTS
	if after.Kind != trk.KindDelivery && after.Arrive.ActTS > 0 {
		done = after.Arrive.ActTS
	}
	cj, _ := json.Marshal(after)
	next := e.nextPoll(ctx, &after, r)
	if _, err = st.DB.ExecContext(ctx, `UPDATE most_tracking SET card = ?, status = ?, start_ts = ?, end_ts = ?, done_ts = ?, next_poll_ts = ?, updated_ts = ? WHERE id = ?`,
		string(cj), after.Status, start, end, done, next, e.o.Now().UnixMilli(), id); err != nil {
		return before, after, err
	}
	if t := trk.Title(&after); t != trk.Title(&before) || before.Kind == "" {
		_ = st.SetConversationTitle(ctx, r.convID, t)
	}
	return before, after, nil
}

// meaningful reports whether a change notifies (tracking.md "Reminders and notifications").
func meaningful(before, after trk.Details, created bool, now time.Time) bool {
	if after.Kind == trk.KindDelivery {
		if after.Status != before.Status || created {
			switch after.Status {
			case trk.StageOutForDelivery, trk.StageDelivered, trk.StageException:
				return true
			}
		}
		return false
	}
	if after.Kind != trk.KindFlight {
		return !created && after.Status == trk.StatusCancelled && before.Status != after.Status
	}
	if after.Status != before.Status && (after.Status == trk.StatusCancelled || after.Status == trk.FlightDelayed) {
		return true
	}
	if after.DelayMin >= 15 && after.DelayMin-before.DelayMin >= 15 {
		return true
	}
	if after.From.Gate != "" && before.From.Gate != "" && after.From.Gate != before.From.Gate {
		return true
	}
	if after.From.Terminal != "" && before.From.Terminal != "" && after.From.Terminal != before.From.Terminal {
		return true
	}
	return false
}

// ArchivePass archives what is over (tracking.md "Archiving"); it reports how many.
func (e *Engine) ArchivePass(ctx context.Context) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.archivePass(ctx)
}

func (e *Engine) archivePass(ctx context.Context) int {
	st := e.st()
	now := e.o.Now().UnixMilli()
	day := int64(24 * time.Hour / time.Millisecond)
	rows, err := st.DB.QueryContext(ctx, `SELECT t.id, t.conversation_id, t.kind, t.status, t.start_ts, t.end_ts, t.done_ts, t.service, t.service_ref,
			(SELECT MAX(ts) FROM most_tracking_source s WHERE s.tracking_id = t.id), COALESCE(json_extract(t.card, '$.food'), 0)
		FROM most_tracking t WHERE t.archived_ts = 0`)
	if err != nil {
		return 0
	}
	type cand struct {
		id, conv            int64
		svc, ref            string
		kind, status        string
		start, end, done, l int64
		food                bool
	}
	var cs []cand
	for rows.Next() {
		var c cand
		var last sql.NullInt64
		if rows.Scan(&c.id, &c.conv, &c.kind, &c.status, &c.start, &c.end, &c.done, &c.svc, &c.ref, &last, &c.food) == nil {
			c.l = last.Int64
			cs = append(cs, c)
		}
	}
	rows.Close()
	n := 0
	for _, c := range cs {
		due := int64(0)
		switch c.kind {
		case trk.KindDelivery:
			switch {
			case c.l == 0 && c.done == 0:
				// No dated source yet: nothing to measure from.
				continue
			case c.status == trk.StageDelivered:
				due = max(c.done, c.l) + 2*day
			case c.status == trk.StatusCancelled:
				due = c.l + 2*day
			default:
				due = c.l + 30*day
			}
		case trk.KindFlight:
			switch {
			case c.status == trk.StatusCancelled:
				due = c.start + day
			case c.done > 0:
				due = c.done + day
			case c.end > 0:
				due = c.end + day
			case c.start > 0:
				due = c.start + day
			}
		case trk.KindOrder, trk.KindPriceWatch, trk.KindListing:
			due = orderArchiveDue(c.kind, c.status, c.food, c.l, c.done)
		default:
			if c.end > 0 {
				due = c.end + day
			} else if c.start > 0 {
				due = c.start + day
			}
		}
		if due == 0 || due > now {
			continue
		}
		if err := st.SetConversationArchived(ctx, c.conv, true); err != nil {
			continue
		}
		_, _ = st.DB.ExecContext(ctx, `UPDATE most_tracking SET archived_ts = ?, next_poll_ts = 0 WHERE id = ?`, now, c.id)
		if c.ref != "" {
			e.unregister(ctx, c.svc, c.ref)
		}
		if e.o.Sink != nil {
			e.o.Sink.ConversationChanged(ctx, c.conv)
		}
		n++
	}
	if n > 0 {
		e.updateAccountMessage(ctx)
		_ = e.SyncTrips(ctx)
	}
	return n
}

func (e *Engine) updateAccountMessage(ctx context.Context) {
	a, err := e.CountActive(ctx)
	if err != nil {
		return
	}
	_, _ = e.st().SetAccountState(ctx, AccountID, "CONNECTED", "", fmt.Sprintf("%d active", a.Total), "")
}

// UpdateAccountMessage refreshes the account's "N active" line.
func (e *Engine) UpdateAccountMessage(ctx context.Context) { e.updateAccountMessage(ctx) }

// Card is a conversation's status card, with its trip and service note; nil when the conversation
// is not a tracking chat.
func (e *Engine) Card(ctx context.Context, convID int64) (*trk.Card, error) {
	if e.IsTrip(ctx, convID) {
		return e.tripCard(ctx, convID)
	}
	id := e.RowOfConversation(ctx, convID)
	if id == 0 {
		return nil, nil
	}
	r, err := e.loadRow(ctx, id)
	if err != nil || r == nil {
		return nil, err
	}
	if r.card.Kind == "" {
		r.card.Kind = r.kind
	}
	c := trk.BuildCard(convID, &r.card, e.o.Loc())
	c.TripTitle, c.TripConversationID, c.Trip = e.trip(ctx, id)
	c.GroupedAutomatically = len(e.autoSources(ctx, id)) > 0
	c.CanMarkDelivered = e.canMarkDelivered(ctx, r)
	e.decorateOrder(ctx, id, r, c)
	set := e.Settings(ctx)
	svc := set.DeliveryService
	if r.kind == trk.KindFlight {
		svc = set.FlightService
	} else if r.kind != trk.KindDelivery {
		svc = "off"
	}
	if s := serviceByID(svc); s != nil && e.hasKey(s.ID) {
		c.CanRefresh = true
		var last int64
		_ = e.st().DB.QueryRowContext(ctx, `SELECT COALESCE(MAX(ts), 0) FROM most_tracking_source WHERE tracking_id = ? AND method = 'service'`, id).Scan(&last)
		c.ServiceNote = "Live updates: " + s.Name
		var polled int64
		if v, _ := e.st().SourceState(ctx, AccountID, fmt.Sprintf("polled/%d", id)); v != "" {
			polled, _ = strconv.ParseInt(v, 10, 64)
		}
		if polled > 0 {
			c.ServiceNote += " · checked " + ago(e.o.Now().Sub(time.UnixMilli(polled)))
		}
		var perr string
		_ = e.st().DB.QueryRowContext(ctx, `SELECT poll_error FROM most_tracking WHERE id = ?`, id).Scan(&perr)
		if perr != "" {
			c.ServiceNote += " · " + perr
		}
	}
	return c, nil
}

func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%d days ago", int(d.Hours()/24))
}

// RemoveData deletes every tracking row (the account removal deletes the chats).
func (e *Engine) RemoveData(ctx context.Context) {
	_, _ = e.st().DB.ExecContext(ctx, `DELETE FROM most_tracking`)
}

// weakMatch finds the one order a carrier's notice belongs to by weak signals together: the
// shipper it names is the shop, it comes within five days after the shop's last notice, the expected
// days agree (or one is missing), and the order has no parcel yet. 0 when none or several
// (tracking.md "Merging").
func (e *Engine) weakMatch(ctx context.Context, ts int64, f *trk.Details) int64 {
	if f.Shipper == "" || f.StoreKey != "" || len(f.Parcels) == 0 {
		return 0
	}
	day := int64(24 * time.Hour / time.Millisecond)
	rows, err := e.st().DB.QueryContext(ctx, `SELECT t.id, c.native_id, t.card,
			(SELECT MAX(s.ts) FROM most_tracking_source s WHERE s.tracking_id = t.id AND s.authenticated = 1)
		FROM most_tracking t JOIN most_conversation c ON c.id = t.conversation_id
		WHERE t.kind = 'order' AND t.archived_ts = 0`)
	if err != nil {
		return 0
	}
	type cand struct {
		id     int64
		native string
		d      trk.Details
		last   int64
	}
	var cs []cand
	for rows.Next() {
		var c cand
		var card string
		var last sql.NullInt64
		if rows.Scan(&c.id, &c.native, &card, &last) == nil {
			_ = json.Unmarshal([]byte(card), &c.d)
			c.last = last.Int64
			cs = append(cs, c)
		}
	}
	rows.Close()
	prefs := mustPrefs(ctx, e.st())
	var found int64
	n := 0
	for _, c := range cs {
		d := c.d
		if d.StoreKey == "" || prefs["noauto."+c.native] == "1" || !trk.SameStore(f.Shipper, &d) || len(e.orderParcels(ctx, c.id)) > 0 {
			continue
		}
		if c.last == 0 || ts < c.last-day || ts > c.last+5*day {
			continue
		}
		if d.ExpectedTS > 0 && f.ExpectedTS > 0 && time.UnixMilli(d.ExpectedTS).Format("2006-01-02") != time.UnixMilli(f.ExpectedTS).Format("2006-01-02") {
			continue
		}
		found, n = c.id, n+1
	}
	if n != 1 {
		return 0
	}
	return found
}

// autoLink makes a delivery one of an order's parcels by weak signals: it takes the order's order
// keys, remembered so Split can take them back.
func (e *Engine) autoLink(ctx context.Context, delivery, order int64) {
	rows, err := e.st().DB.QueryContext(ctx, `SELECT value FROM most_tracking_key WHERE tracking_id = ? AND type = 'order'`, order)
	if err != nil {
		return
	}
	var keys []trk.Key
	for rows.Next() {
		var v string
		if rows.Scan(&v) == nil {
			keys = append(keys, trk.Key{Type: "order", Value: v})
		}
	}
	rows.Close()
	_ = e.addKeys(ctx, delivery, keys)
	_ = e.st().SetSourceStateJSON(ctx, AccountID, fmt.Sprintf("autolink/%d", delivery), map[string]any{"order": order, "keys": keys})
}

type autoLinkState struct {
	Order int64     `json:"order"`
	Keys  []trk.Key `json:"keys"`
}

func (e *Engine) autoLinkOf(ctx context.Context, delivery int64) *autoLinkState {
	var a autoLinkState
	if ok, _ := e.st().SourceStateJSON(ctx, AccountID, fmt.Sprintf("autolink/%d", delivery), &a); !ok || a.Order == 0 {
		return nil
	}
	return &a
}

// autoSources reports whether a tracking was grouped automatically: a delivery linked to its order
// by weak signals, or an order holding such a delivery.
func (e *Engine) autoSources(ctx context.Context, id int64) []string {
	if a := e.autoLinkOf(ctx, id); a != nil {
		return []string{fmt.Sprint(a.Order)}
	}
	var out []string
	states, _ := e.st().SourceStatesWithPrefix(ctx, AccountID, "autolink/")
	for k, v := range states {
		var a autoLinkState
		if json.Unmarshal([]byte(v), &a) == nil && a.Order == id {
			out = append(out, strings.TrimPrefix(k, "autolink/"))
		}
	}
	return out
}

// SplitAuto undoes an automatic grouping: the carrier's delivery is no longer one of the order's
// parcels, and the order is never grouped automatically again.
func (e *Engine) SplitAuto(ctx context.Context, convID int64) error {
	id := e.RowOfConversation(ctx, convID)
	if id == 0 {
		return errors.New("not a tracking chat")
	}
	var deliveries []int64
	if a := e.autoLinkOf(ctx, id); a != nil {
		deliveries = append(deliveries, id)
	} else {
		for _, d := range e.autoSources(ctx, id) {
			var n int64
			if _, err := fmt.Sscan(d, &n); err == nil {
				deliveries = append(deliveries, n)
			}
		}
	}
	if len(deliveries) == 0 {
		return errors.New("nothing was grouped automatically")
	}
	st := e.st()
	for _, d := range deliveries {
		a := e.autoLinkOf(ctx, d)
		if a == nil {
			continue
		}
		for _, k := range a.Keys {
			_, _ = st.DB.ExecContext(ctx, `DELETE FROM most_tracking_key WHERE tracking_id = ? AND type = ? AND value = ?`, d, k.Type, k.Value)
		}
		var orderConv int64
		_ = st.DB.QueryRowContext(ctx, `SELECT conversation_id FROM most_tracking WHERE id = ?`, a.Order).Scan(&orderConv)
		if native, err := e.nativeOf(ctx, orderConv); err == nil {
			_ = st.SetPref(ctx, prefScope, "noauto."+native, "1")
		}
		_ = st.SetSourceState(ctx, AccountID, fmt.Sprintf("autolink/%d", d), "")
	}
	return e.SyncTrips(ctx)
}

// sourcesByNative reads one stored item as a source.
func (e *Engine) sourcesByNative(ctx context.Context, native string) ([]source, error) {
	it, err := e.st().ItemByNativeID(ctx, native)
	if err != nil || it == nil {
		return nil, err
	}
	batch, _, err := e.candidates(ctx, it.ID-1, it.ID, 0, 1)
	return batch, err
}
