package tracking

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"most/core/store"
	trk "most/core/tracking"
)

// Live-update services (tracking.md "Live updates"). Each is called only with the user's own key,
// only with a tracking number and carrier or a flight number and date.

// Service describes one service.
type Service struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	For      string `json:"for"` // deliveries or flights
	Budget   int    `json:"-"`
	Base     string `json:"-"`
	Free     string `json:"free"`
	KeyHelp  string `json:"key_help"`
	HTTPOnly bool   `json:"http_only"`
	// countsPolls is whether every request counts against the budget, not only registrations.
	countsPolls bool
}

// Services are the services offered.
var Services = []Service{
	{ID: "aftership", Name: "AfterShip", For: "deliveries", Budget: 100, Base: "https://api.aftership.com/tracking/2026-07",
		Free:    "No free plan: the API needs AfterShip's Premium plan (about US$70 a month for 500 shipments); plans start with a free trial. Prices as read in November 2026.",
		KeyHelp: "1. Sign up at aftership.com.\n2. Open organization.automizely.com/api-keys.\n3. Choose Create an API key, copy it and paste it here."},
	{ID: "ship24", Name: "Ship24", For: "deliveries", Budget: 10, Base: "https://api.ship24.com/public/v1",
		Free:    "Free plan: 10 shipments a month; Pro is US$39 a month for 1,000. Prices as read in November 2026.",
		KeyHelp: "1. Sign up at ship24.com and pick the free plan.\n2. Open dashboard.ship24.com/integrations/api-keys: a Default key is made for you.\n3. Copy it and paste it here."},
	{ID: "aviationstack", Name: "AviationStack", For: "flights", Budget: 100, Base: "https://api.aviationstack.com/v1", countsPolls: true,
		Free:    "Free plan: 100 requests a month, for non-commercial use. As read in November 2026.",
		KeyHelp: "1. Sign up for the free plan at aviationstack.com.\n2. Copy the API access key from the Dashboard and paste it here."},
	{ID: "aeroapi", Name: "FlightAware AeroAPI", For: "flights", Budget: 1000, Base: "https://aeroapi.flightaware.com/aeroapi", countsPolls: true,
		Free:    "Personal tier: the first US$5 of queries each month are free; a flight lookup costs US$0.005 (about 1,000 a month). As read in November 2026.",
		KeyHelp: "1. Open flightaware.com/commercial/aeroapi and choose Personal → Get started.\n2. Sign in and create an API key in the AeroAPI portal.\n3. Copy it and paste it here."},
}

func serviceByID(id string) *Service {
	for i := range Services {
		if Services[i].ID == id {
			return &Services[i]
		}
	}
	return nil
}

func secretKey(id string) string { return "tracking/" + id + "/key" }

func (e *Engine) key(id string) string {
	if e.o.Secrets == nil {
		return ""
	}
	v, _ := e.o.Secrets.Get(secretKey(id))
	return strings.TrimSpace(v)
}

func (e *Engine) hasKey(id string) bool { return e.key(id) != "" }

// Key returns a service's saved key, or empty.
func (e *Engine) Key(id string) string { return e.key(id) }

// SetKey stores or, empty, deletes a service's key. A new key clears the service's error.
func (e *Engine) SetKey(ctx context.Context, id, key string) error {
	if serviceByID(id) == nil {
		return fmt.Errorf("unknown service %q", id)
	}
	if e.o.Secrets == nil {
		return errors.New("no secret store")
	}
	key = strings.TrimSpace(strings.Trim(strings.TrimSpace(key), `"'`))
	_ = e.st().SetSourceState(ctx, AccountID, "svc/"+id+"/error", "")
	_ = e.st().SetSourceState(ctx, AccountID, "svc/"+id+"/hold", "")
	if key == "" {
		return e.o.Secrets.Delete(secretKey(id))
	}
	if err := e.o.Secrets.Put(secretKey(id), key); err != nil {
		return err
	}
	e.reschedule(ctx)
	return nil
}

// ServiceStatus is one service in tracking.status.
type ServiceStatus struct {
	Service
	HasKey bool   `json:"has_key"`
	Used   int    `json:"used"`
	Limit  int    `json:"budget"`
	Month  string `json:"month"`
	Error  string `json:"error"`
}

// ServiceStatuses lists the services with usage.
func (e *Engine) ServiceStatuses(ctx context.Context) []ServiceStatus {
	set := e.Settings(ctx)
	month := e.month()
	var out []ServiceStatus
	for _, s := range Services {
		used, _ := e.used(ctx, s.ID)
		errText, _ := e.st().SourceState(ctx, AccountID, "svc/"+s.ID+"/error")
		out = append(out, ServiceStatus{Service: s, HasKey: e.hasKey(s.ID), Used: used, Limit: set.Budgets[s.ID], Month: month, Error: errText})
	}
	return out
}

func (e *Engine) month() string { return e.o.Now().In(e.o.Loc()).Format("2006-01") }

func (e *Engine) used(ctx context.Context, id string) (int, error) {
	v, err := e.st().SourceState(ctx, AccountID, "usage/"+id+"/"+e.month())
	n, _ := strconv.Atoi(v)
	return n, err
}

func (e *Engine) spend(ctx context.Context, id string) {
	n, _ := e.used(ctx, id)
	_ = e.st().SetSourceState(ctx, AccountID, "usage/"+id+"/"+e.month(), strconv.Itoa(n+1))
}

// left is how many requests (or registrations) remain this month.
func (e *Engine) left(ctx context.Context, id string) int {
	n, _ := e.used(ctx, id)
	return e.Settings(ctx).Budgets[id] - n
}

// held reports a service stopped by a rejected key or backing off.
func (e *Engine) held(ctx context.Context, id string) bool {
	v, _ := e.st().SourceState(ctx, AccountID, "svc/"+id+"/hold")
	if v == "key" {
		return true
	}
	until, _ := strconv.ParseInt(v, 10, 64)
	return until > e.o.Now().UnixMilli()
}

// fail records a service error: a rejected key stops it, rate limits and server errors back off.
func (e *Engine) fail(ctx context.Context, id string, status int) {
	st := e.st()
	s := serviceByID(id)
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		_ = st.SetSourceState(ctx, AccountID, "svc/"+id+"/hold", "key")
		_ = st.SetSourceState(ctx, AccountID, "svc/"+id+"/error", s.Name+" rejected the key")
		return
	}
	back, _ := strconv.Atoi(mustState(ctx, st, "svc/"+id+"/backoff"))
	if back == 0 {
		back = 5
	} else {
		back = min(back*2, 120)
	}
	_ = st.SetSourceState(ctx, AccountID, "svc/"+id+"/backoff", strconv.Itoa(back))
	_ = st.SetSourceState(ctx, AccountID, "svc/"+id+"/hold", strconv.FormatInt(e.o.Now().Add(time.Duration(back)*time.Minute).UnixMilli(), 10))
	msg := fmt.Sprintf("%s did not answer (HTTP %d); trying again in %d min", s.Name, status, back)
	if status == http.StatusTooManyRequests {
		msg = fmt.Sprintf("%s says too many requests; trying again in %d min", s.Name, back)
	} else if status == 0 {
		msg = fmt.Sprintf("%s could not be reached; trying again in %d min", s.Name, back)
	}
	_ = st.SetSourceState(ctx, AccountID, "svc/"+id+"/error", msg)
}

func (e *Engine) ok(ctx context.Context, id string) {
	_ = e.st().SetSourceState(ctx, AccountID, "svc/"+id+"/backoff", "")
	_ = e.st().SetSourceState(ctx, AccountID, "svc/"+id+"/error", "")
}

func mustState(ctx context.Context, st *store.Store, key string) string {
	v, _ := st.SourceState(ctx, AccountID, key)
	return v
}

// serviceFor is the service set for a kind, with a key, or nil.
func (e *Engine) serviceFor(ctx context.Context, kind string) *Service {
	set := e.Settings(ctx)
	id := ""
	switch kind {
	case trk.KindDelivery:
		id = set.DeliveryService
	case trk.KindFlight:
		id = set.FlightService
	}
	s := serviceByID(id)
	if s == nil || !e.hasKey(s.ID) {
		return nil
	}
	return s
}

// nextPoll is when a tracking is next polled (tracking.md "Deliveries", "Flights"), 0 for never.
func (e *Engine) nextPoll(ctx context.Context, d *trk.Details, r *row) int64 {
	if e.serviceFor(ctx, d.Kind) == nil {
		return 0
	}
	now := e.o.Now()
	return pollAt(d, now, e.flightAllowance(ctx), r != nil && r.ref != "")
}

// flightAllowance is the requests each upcoming flight may use this month.
func (e *Engine) flightAllowance(ctx context.Context) int {
	s := e.serviceFor(ctx, trk.KindFlight)
	if s == nil {
		return 0
	}
	var n int
	end := endOfMonth(e.o.Now().In(e.o.Loc())).UnixMilli()
	_ = e.st().DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_tracking WHERE kind = 'flight' AND archived_ts = 0 AND start_ts > ? AND start_ts < ?
		AND status NOT IN ('cancelled', 'landed')`, e.o.Now().Add(-12*time.Hour).UnixMilli(), end).Scan(&n)
	return e.left(ctx, s.ID) / max(1, n)
}

func endOfMonth(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, t.Location())
}

// pollAt plans the next poll of a delivery or flight at now.
func pollAt(d *trk.Details, now time.Time, allowance int, registered bool) int64 {
	n := now.UnixMilli()
	switch d.Kind {
	case trk.KindDelivery:
		if len(d.Parcels) == 0 {
			return 0
		}
		switch d.Status {
		case trk.StageDelivered, trk.StatusCancelled:
			return 0
		case trk.StageOutForDelivery, trk.StagePickup:
			return n + int64(30*time.Minute/time.Millisecond)
		case trk.StageOrdered:
			if !registered {
				return n
			}
			return n + int64(6*time.Hour/time.Millisecond)
		}
		if !registered {
			return n
		}
		return n + int64(3*time.Hour/time.Millisecond)
	case trk.KindFlight:
		if d.Status == trk.StatusCancelled || d.Status == trk.FlightLanded || d.Depart.TS == 0 || d.Airline == "" || d.Number == "" {
			return 0
		}
		dep := d.Depart.TS
		arr := d.Arrive.TS
		if arr == 0 {
			arr = dep + int64(6*time.Hour/time.Millisecond)
		}
		h := int64(time.Hour / time.Millisecond)
		if n > arr+3*h {
			return 0
		}
		if allowance <= 0 {
			return 0
		}
		// The planned polls left: hourly to T-3h, every 15 min to departure, hourly to landing.
		var step int64
		switch {
		case n < dep-24*h:
			return dep - 24*h
		case n < dep-3*h:
			step = h
		case n < dep:
			step = 15 * 60 * 1000
		default:
			step = h
		}
		planned := int64(0)
		if n < dep-3*h {
			planned += (dep - 3*h - n) / h
		}
		if n < dep {
			planned += min(dep-n, 3*h) / (15 * 60 * 1000)
		}
		planned += max(0, arr-max(n, dep)) / h
		if planned > int64(allowance) {
			// Spread what is left, keeping the polls at T-3h and T-30min.
			stretched := (arr + h - n) / int64(allowance)
			step = max(step, stretched)
			next := n + step
			for _, keep := range []int64{dep - 3*h, dep - 30*60*1000} {
				if keep > n && keep < next {
					next = keep
				}
			}
			return next
		}
		return n + step
	}
	return 0
}

// NextPollDue is the earliest poll due, 0 when none.
func (e *Engine) NextPollDue(ctx context.Context) int64 {
	if !e.Settings(ctx).Enabled {
		return 0
	}
	var next int64
	_ = e.st().DB.QueryRowContext(ctx, `SELECT COALESCE(MIN(next_poll_ts), 0) FROM most_tracking WHERE next_poll_ts > 0 AND archived_ts = 0`).Scan(&next)
	return next
}

// reschedule plans every active tracking's next poll again (a service or key changed).
func (e *Engine) reschedule(ctx context.Context) {
	rows, err := e.st().DB.QueryContext(ctx, `SELECT id FROM most_tracking WHERE archived_ts = 0`)
	if err != nil {
		return
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		r, err := e.loadRow(ctx, id)
		if err != nil || r == nil {
			continue
		}
		_, _ = e.st().DB.ExecContext(ctx, `UPDATE most_tracking SET next_poll_ts = ? WHERE id = ?`, e.nextPoll(ctx, &r.card, r), id)
	}
}

// PollDue polls every tracking whose poll is due; it reports whether anything changed.
func (e *Engine) PollDue(ctx context.Context) bool {
	if !e.Settings(ctx).Enabled {
		return false
	}
	now := e.o.Now().UnixMilli()
	rows, err := e.st().DB.QueryContext(ctx, `SELECT id FROM most_tracking WHERE next_poll_ts > 0 AND next_poll_ts <= ? AND archived_ts = 0 ORDER BY next_poll_ts LIMIT 20`, now)
	if err != nil {
		return false
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	changed := false
	for _, id := range ids {
		c, _ := e.Poll(ctx, id)
		changed = changed || c
	}
	return changed
}

// Poll polls one tracking's service now, within the budget.
func (e *Engine) Poll(ctx context.Context, id int64) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	r, err := e.loadRow(ctx, id)
	if err != nil || r == nil {
		return false, err
	}
	s := e.serviceFor(ctx, r.kind)
	if s == nil {
		return false, errors.New("no live-update service with a key is set for this")
	}
	if e.held(ctx, s.ID) {
		_, _ = e.st().DB.ExecContext(ctx, `UPDATE most_tracking SET next_poll_ts = ? WHERE id = ?`, e.o.Now().Add(15*time.Minute).UnixMilli(), id)
		return false, errors.New(mustState(ctx, e.st(), "svc/"+s.ID+"/error"))
	}
	_ = e.st().SetSourceState(ctx, AccountID, fmt.Sprintf("polled/%d", id), strconv.FormatInt(e.o.Now().UnixMilli(), 10))
	var changed bool
	if r.kind == trk.KindDelivery {
		changed, err = e.pollDelivery(ctx, s, r)
	} else {
		changed, err = e.pollFlight(ctx, s, r)
	}
	// Plan the next poll from the card as it is now.
	if r2, _ := e.loadRow(ctx, id); r2 != nil {
		next := e.nextPoll(ctx, &r2.card, r2)
		if err != nil && next > 0 {
			// A failed poll waits at least 15 minutes, whatever the plan says.
			next = max(next, e.o.Now().Add(15*time.Minute).UnixMilli())
		}
		_, _ = e.st().DB.ExecContext(ctx, `UPDATE most_tracking SET next_poll_ts = ? WHERE id = ?`, next, id)
	}
	return changed, err
}

// Checkpoint is one event of a parcel's journey.
type Checkpoint struct {
	ID     string
	TS     int64
	Status string
	Text   string
	Place  string
}

// parcelUpdate is a delivery service's answer.
type parcelUpdate struct {
	Status          string
	ExpectedTS      int64
	ExpectedEnd     int64
	ExpectedDate    string
	ExpectedEndDate string
	Checkpoints     []Checkpoint
}

func (e *Engine) pollDelivery(ctx context.Context, s *Service, r *row) (bool, error) {
	if len(r.card.Parcels) == 0 {
		return false, nil
	}
	p := r.card.Parcels[len(r.card.Parcels)-1]
	ref := r.ref
	if ref == "" || r.svc != s.ID {
		if e.left(ctx, s.ID) <= 0 {
			_ = e.setPollError(ctx, r.id, s.Name+": this month's budget is used up")
			return false, nil
		}
		var err error
		var status int
		ref, status, err = e.register(ctx, s, p)
		if err != nil {
			e.fail(ctx, s.ID, status)
			return false, errors.New(mustState(ctx, e.st(), "svc/"+s.ID+"/error"))
		}
		e.spend(ctx, s.ID)
		if _, err = e.st().DB.ExecContext(ctx, `UPDATE most_tracking SET service = ?, service_ref = ? WHERE id = ?`, s.ID, ref, r.id); err != nil {
			return false, err
		}
	}
	up, status, err := e.fetchParcel(ctx, s, ref, p)
	if err != nil {
		e.fail(ctx, s.ID, status)
		return false, errors.New(mustState(ctx, e.st(), "svc/"+s.ID+"/error"))
	}
	e.ok(ctx, s.ID)
	_ = e.setPollError(ctx, r.id, "")
	changed := false
	for i, cp := range up.Checkpoints {
		f := trk.Finding{Method: "service"}
		f.Kind = trk.KindDelivery
		f.Parcels = []trk.Parcel{p}
		f.Status = cp.Status
		if i == len(up.Checkpoints)-1 {
			f.ExpectedTS, f.ExpectedEnd = up.ExpectedTS, up.ExpectedEnd
			f.ExpectedDate, f.ExpectedEndDate = up.ExpectedDate, up.ExpectedEndDate
			f.ExpectedWindow = f.ExpectedEnd > f.ExpectedTS && f.ExpectedDate == "" && f.ExpectedEndDate == ""
			if up.Status != "" {
				f.Status = up.Status
			}
		}
		if f.Status == trk.StageDelivered {
			f.DeliveredTS = cp.TS
		}
		f.Line = firstNonEmpty(trk.StatusLabel(trk.KindDelivery, f.Status), "Update")
		text := strings.Trim(strings.Join([]string{cp.Text, cp.Place}, " · "), " ·")
		c, err := e.addServiceFinding(ctx, r.id, s, cp.ID, cp.TS, f, text, cp.Place, cp.Text)
		if err != nil {
			return changed, err
		}
		changed = changed || c
	}
	if r2, _ := e.loadRow(ctx, r.id); r2 != nil && r2.card.Status == trk.StageDelivered && r2.ref != "" {
		e.unregister(ctx, r2.svc, r2.ref)
		_, _ = e.st().DB.ExecContext(ctx, `UPDATE most_tracking SET service_ref = '' WHERE id = ?`, r.id)
	}
	return changed, nil
}

func (e *Engine) setPollError(ctx context.Context, id int64, msg string) error {
	_, err := e.st().DB.ExecContext(ctx, `UPDATE most_tracking SET poll_error = ? WHERE id = ?`, msg, id)
	return err
}

// addServiceFinding records one service update as a source and an item; it notifies when meaningful.
func (e *Engine) addServiceFinding(ctx context.Context, id int64, s *Service, key string, ts int64, f trk.Finding, text, place, raw string) (bool, error) {
	if ts == 0 {
		ts = e.o.Now().UnixMilli()
	}
	native := fmt.Sprintf("svc/%s/%d/%s", s.ID, id, key)
	fj, _ := json.Marshal(f)
	res, err := e.st().DB.ExecContext(ctx, `INSERT OR IGNORE INTO most_tracking_source (tracking_id, item_native_id, ts, authenticated, method, finding)
		VALUES (?, ?, ?, 1, 'service', ?)`, id, native, ts, string(fj))
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, nil
	}
	before, after, err := e.recompute(ctx, id)
	if err != nil {
		return false, err
	}
	r, err := e.loadRow(ctx, id)
	if err != nil || r == nil {
		return false, err
	}
	notify := meaningful(before, after, false, e.o.Now())
	summary := strings.Trim(f.Line+" · "+text, " ·")
	payload, _ := json.Marshal(map[string]any{"source": "service", "network": s.ID, "sender": s.Name, "authenticated": true, "method": "service",
		"status": f.Status, "status_label": trk.StatusLabel(f.Kind, f.Status), "text": raw, "place": place})
	it := &store.Item{AccountID: AccountID, ConversationID: r.convID, Kind: "tracking", NativeID: "trk/" + native, EventType: "most.tracking",
		TS: ts, Summary: summary, Payload: payload}
	inserted, err := e.st().InsertItem(ctx, it, notify)
	if err != nil || !inserted {
		return false, err
	}
	if e.o.Sink != nil {
		if full, err := e.st().GetItem(ctx, it.ID); err == nil && full != nil {
			it = full
		}
		e.o.Sink.ItemAdded(ctx, it, notify)
		e.o.Sink.ConversationChanged(ctx, r.convID)
	}
	return true, nil
}

func (e *Engine) base(s *Service) string {
	if b, ok := e.o.Bases[s.ID]; ok {
		return b
	}
	return s.Base
}

// do runs one request; it answers the status, 0 for a network error.
func (e *Engine) do(ctx context.Context, s *Service, method, path string, body any, out any) (int, error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	u := e.base(s) + path
	key := e.key(s.ID)
	if s.ID == "aviationstack" {
		sep := "?"
		if strings.Contains(u, "?") {
			sep = "&"
		}
		u += sep + "access_key=" + url.QueryEscape(key)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	switch s.ID {
	case "aftership":
		req.Header.Set("as-api-key", key)
	case "ship24":
		req.Header.Set("Authorization", "Bearer "+key)
	case "aeroapi":
		req.Header.Set("x-apikey", key)
	}
	if s.countsPolls {
		e.spend(ctx, s.ID)
	}
	resp, err := e.o.HTTP.Do(req)
	if err != nil {
		return 0, errors.New("network error")
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 300 {
		return resp.StatusCode, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if out != nil {
		if err = json.Unmarshal(data, out); err != nil {
			return resp.StatusCode, errors.New("unreadable answer")
		}
	}
	return resp.StatusCode, nil
}

// AfterShip slugs and Ship24 courier codes of the carriers `most` knows.
var aftershipSlug = map[string]string{"ups": "ups", "fedex": "fedex", "usps": "usps", "canadapost": "canada-post", "purolator": "purolator", "dhl": "dhl", "amazon": "amazon"}
var ship24Courier = map[string]string{"ups": "ups", "fedex": "fedex", "usps": "us-post", "canadapost": "ca-post", "purolator": "purolator", "dhl": "dhl", "amazon": "amazon"}

func (e *Engine) register(ctx context.Context, s *Service, p trk.Parcel) (string, int, error) {
	switch s.ID {
	case "aftership":
		body := map[string]any{"tracking_number": p.Number}
		if slug := aftershipSlug[p.Carrier]; slug != "" {
			body["slug"] = slug
		}
		var out struct {
			Data struct {
				ID       string `json:"id"`
				Tracking *struct {
					ID string `json:"id"`
				} `json:"tracking"`
			} `json:"data"`
		}
		status, err := e.do(ctx, s, http.MethodPost, "/trackings", body, &out)
		if err != nil {
			return "", status, err
		}
		id := out.Data.ID
		if id == "" && out.Data.Tracking != nil {
			id = out.Data.Tracking.ID
		}
		if id == "" {
			return "", status, errors.New("no tracking id")
		}
		return id, status, nil
	case "ship24":
		body := map[string]any{"trackingNumber": p.Number}
		if c := ship24Courier[p.Carrier]; c != "" {
			body["courierCode"] = []string{c}
		}
		var out ship24Answer
		status, err := e.do(ctx, s, http.MethodPost, "/trackers/track", body, &out)
		if err != nil {
			return "", status, err
		}
		if len(out.Data.Trackings) == 0 || out.Data.Trackings[0].Tracker.TrackerID == "" {
			return "", status, errors.New("no tracker id")
		}
		return out.Data.Trackings[0].Tracker.TrackerID, status, nil
	}
	return "", 0, errors.New("not a delivery service")
}

type ship24Answer struct {
	Data struct {
		Trackings []struct {
			Tracker struct {
				TrackerID string `json:"trackerId"`
			} `json:"tracker"`
			Shipment struct {
				StatusMilestone string `json:"statusMilestone"`
				Delivery        struct {
					EstimatedDeliveryDate string `json:"estimatedDeliveryDate"`
				} `json:"delivery"`
			} `json:"shipment"`
			Events []struct {
				EventID            string `json:"eventId"`
				Status             string `json:"status"`
				OccurrenceDatetime string `json:"occurrenceDatetime"`
				Location           string `json:"location"`
				StatusMilestone    string `json:"statusMilestone"`
			} `json:"events"`
		} `json:"trackings"`
	} `json:"data"`
}

func (e *Engine) fetchParcel(ctx context.Context, s *Service, ref string, p trk.Parcel) (*parcelUpdate, int, error) {
	loc := e.o.Loc()
	up := &parcelUpdate{}
	switch s.ID {
	case "aftership":
		var out struct {
			Data json.RawMessage `json:"data"`
		}
		status, err := e.do(ctx, s, http.MethodGet, "/trackings/"+url.PathEscape(ref), nil, &out)
		if err != nil {
			return nil, status, err
		}
		type tracking struct {
			Tag                     string `json:"tag"`
			LatestEstimatedDelivery *struct {
				Datetime    string `json:"datetime"`
				DatetimeMin string `json:"datetime_min"`
				DatetimeMax string `json:"datetime_max"`
			} `json:"latest_estimated_delivery"`
			Checkpoints []struct {
				CheckpointTime string `json:"checkpoint_time"`
				Message        string `json:"message"`
				Location       string `json:"location"`
				City           string `json:"city"`
				Tag            string `json:"tag"`
				Hash           string `json:"hash"`
			} `json:"checkpoints"`
		}
		var t tracking
		var wrapped struct {
			Tracking *tracking `json:"tracking"`
		}
		if json.Unmarshal(out.Data, &wrapped) == nil && wrapped.Tracking != nil {
			t = *wrapped.Tracking
		} else {
			_ = json.Unmarshal(out.Data, &t)
		}
		up.Status = aftershipTag(t.Tag)
		if ed := t.LatestEstimatedDelivery; ed != nil {
			start := firstNonEmpty(ed.Datetime, ed.DatetimeMin)
			if ts := parseAny(start, loc); ts > 0 {
				up.ExpectedTS, up.ExpectedDate = ts, trk.DeliveryCivilDate(start)
			}
			if ed.DatetimeMax != "" && ed.Datetime == "" {
				up.ExpectedEnd = parseAny(ed.DatetimeMax, loc)
				up.ExpectedEndDate = trk.DeliveryCivilDate(ed.DatetimeMax)
			}
		}
		for _, c := range t.Checkpoints {
			id := c.Hash
			if id == "" {
				id = hash(c.CheckpointTime + c.Message + c.Location)
			}
			up.Checkpoints = append(up.Checkpoints, Checkpoint{ID: id, TS: parseAny(c.CheckpointTime, loc), Status: aftershipTag(c.Tag),
				Text: c.Message, Place: firstNonEmpty(c.Location, c.City)})
		}
		return up, status, nil
	case "ship24":
		var out ship24Answer
		status, err := e.do(ctx, s, http.MethodGet, "/trackers/"+url.PathEscape(ref)+"/results", nil, &out)
		if err != nil {
			return nil, status, err
		}
		if len(out.Data.Trackings) == 0 {
			return up, status, nil
		}
		t := out.Data.Trackings[0]
		up.Status = ship24Milestone(t.Shipment.StatusMilestone)
		up.ExpectedTS = parseAny(t.Shipment.Delivery.EstimatedDeliveryDate, loc)
		up.ExpectedDate = trk.DeliveryCivilDate(t.Shipment.Delivery.EstimatedDeliveryDate)
		// Ship24 lists events newest first.
		for i := len(t.Events) - 1; i >= 0; i-- {
			ev := t.Events[i]
			id := firstNonEmpty(ev.EventID, hash(ev.OccurrenceDatetime+ev.Status+ev.Location))
			up.Checkpoints = append(up.Checkpoints, Checkpoint{ID: id, TS: parseAny(ev.OccurrenceDatetime, loc),
				Status: ship24Milestone(ev.StatusMilestone), Text: ev.Status, Place: ev.Location})
		}
		return up, status, nil
	}
	return nil, 0, errors.New("not a delivery service")
}

func (e *Engine) unregister(ctx context.Context, svc, ref string) {
	s := serviceByID(svc)
	if s == nil || ref == "" || !e.hasKey(s.ID) {
		return
	}
	// Only AfterShip counts registered trackings; Ship24 has no delete.
	if s.ID == "aftership" {
		_, _ = e.do(ctx, s, http.MethodDelete, "/trackings/"+url.PathEscape(ref), nil, nil)
	}
}

func aftershipTag(tag string) string {
	switch tag {
	case "InfoReceived", "Pending":
		return trk.StageShipped
	case "InTransit":
		return trk.StageInTransit
	case "OutForDelivery":
		return trk.StageOutForDelivery
	case "AvailableForPickup":
		return trk.StagePickup
	case "Delivered":
		return trk.StageDelivered
	case "AttemptFail", "Exception", "Expired":
		return trk.StageException
	}
	return ""
}

func ship24Milestone(m string) string {
	switch m {
	case "pending", "info_received":
		return trk.StageShipped
	case "in_transit":
		return trk.StageInTransit
	case "out_for_delivery":
		return trk.StageOutForDelivery
	case "available_for_pickup":
		return trk.StagePickup
	case "delivered":
		return trk.StageDelivered
	case "failed_attempt", "exception":
		return trk.StageException
	}
	return ""
}

func parseAny(s string, loc *time.Location) int64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	for _, l := range []string{time.RFC3339, "2006-01-02T15:04:05.999999999Z07:00"} {
		if t, err := time.Parse(l, s); err == nil {
			return t.UnixMilli()
		}
	}
	for _, l := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02"} {
		if t, err := time.ParseInLocation(l, s, loc); err == nil {
			return t.UnixMilli()
		}
	}
	return 0
}

func hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:8])
}

// flightUpdate is a flight service's answer.
type flightUpdate struct {
	Status   string
	DelayMin int
	From, To trk.Place
	Depart   trk.Times
	Arrive   trk.Times
}

func (e *Engine) pollFlight(ctx context.Context, s *Service, r *row) (bool, error) {
	d := r.card
	if e.left(ctx, s.ID) <= 0 {
		_ = e.setPollError(ctx, r.id, s.Name+": this month's budget is used up")
		return false, nil
	}
	up, status, err := e.fetchFlight(ctx, s, &d)
	if err != nil {
		e.fail(ctx, s.ID, status)
		return false, errors.New(mustState(ctx, e.st(), "svc/"+s.ID+"/error"))
	}
	e.ok(ctx, s.ID)
	_ = e.setPollError(ctx, r.id, "")
	if up == nil {
		return false, nil
	}
	f := trk.Finding{Method: "service"}
	f.Kind = trk.KindFlight
	f.Airline, f.Number, f.Date = d.Airline, d.Number, d.Date
	f.Status, f.DelayMin = up.Status, up.DelayMin
	f.From, f.To = up.From, up.To
	f.Depart, f.Arrive = up.Depart, up.Arrive
	// Only estimates and actuals: the schedule stays the airline's.
	f.Depart.Local, f.Depart.TS, f.Arrive.Local, f.Arrive.TS = "", 0, "", 0
	f.From.Name, f.To.Name = "", ""
	state, _ := json.Marshal([]any{f.Status, f.DelayMin, f.From, f.To, f.Depart.EstTS, f.Depart.ActTS, f.Arrive.EstTS, f.Arrive.ActTS})
	f.Line = flightLine(&d, up)
	text := ""
	if up.DelayMin >= 15 {
		text = trk.DelayText(up.DelayMin)
	}
	if up.From.Gate != "" {
		text = strings.Trim(text+" · Gate "+up.From.Gate, " ·")
	}
	return e.addServiceFinding(ctx, r.id, s, hash(string(state)), e.o.Now().UnixMilli(), f, text, "", "")
}

func flightLine(d *trk.Details, up *flightUpdate) string {
	switch {
	case up.Status != "" && up.Status != d.Status:
		if up.Status == trk.FlightOnTime && up.DelayMin >= 15 {
			return "Delayed"
		}
		return trk.StatusLabel(trk.KindFlight, up.Status)
	case up.From.Gate != "" && up.From.Gate != d.From.Gate:
		return "Gate " + up.From.Gate
	case up.DelayMin != d.DelayMin:
		return "New times"
	}
	return "Update"
}

func (e *Engine) fetchFlight(ctx context.Context, s *Service, d *trk.Details) (*flightUpdate, int, error) {
	ident := d.Airline + d.Number
	switch s.ID {
	case "aviationstack":
		// The free plan has no date filter: the answer lists the flight's recent and next days.
		var out struct {
			Data []struct {
				FlightDate   string `json:"flight_date"`
				FlightStatus string `json:"flight_status"`
				Departure    avEnd  `json:"departure"`
				Arrival      avEnd  `json:"arrival"`
			} `json:"data"`
		}
		status, err := e.do(ctx, s, http.MethodGet, "/flights?flight_iata="+url.QueryEscape(ident), nil, &out)
		if err != nil {
			return nil, status, err
		}
		for _, f := range out.Data {
			if f.FlightDate != d.Date {
				continue
			}
			up := &flightUpdate{DelayMin: f.Departure.Delay}
			switch f.FlightStatus {
			case "scheduled":
				up.Status = trk.FlightOnTime
			case "active":
				up.Status = trk.FlightDeparted
			case "landed":
				up.Status = trk.FlightLanded
			case "cancelled":
				up.Status = trk.StatusCancelled
			case "diverted", "incident":
				up.Status = trk.FlightDelayed
			}
			if up.Status == trk.FlightOnTime && up.DelayMin >= 15 {
				up.Status = trk.FlightDelayed
			}
			up.From = trk.Place{Code: f.Departure.IATA, Terminal: f.Departure.Terminal, Gate: f.Departure.Gate}
			up.To = trk.Place{Code: f.Arrival.IATA, Terminal: f.Arrival.Terminal, Gate: f.Arrival.Gate}
			up.Depart = estTimes(f.Departure.Estimated, f.Departure.Actual, d.From.Code, e.o.Loc())
			up.Arrive = estTimes(f.Arrival.Estimated, f.Arrival.Actual, d.To.Code, e.o.Loc())
			return up, status, nil
		}
		return nil, status, nil
	case "aeroapi":
		day, err := time.Parse("2006-01-02", d.Date)
		if err != nil {
			return nil, 0, err
		}
		q := url.Values{"ident_type": {"designator"}, "start": {day.AddDate(0, 0, -1).Format("2006-01-02")}, "end": {day.AddDate(0, 0, 2).Format("2006-01-02")}}
		var out struct {
			Flights []struct {
				IdentIATA      string `json:"ident_iata"`
				Status         string `json:"status"`
				Cancelled      bool   `json:"cancelled"`
				GateOrigin     string `json:"gate_origin"`
				GateDest       string `json:"gate_destination"`
				TerminalOrigin string `json:"terminal_origin"`
				TerminalDest   string `json:"terminal_destination"`
				ScheduledOut   string `json:"scheduled_out"`
				EstimatedOut   string `json:"estimated_out"`
				ActualOut      string `json:"actual_out"`
				EstimatedIn    string `json:"estimated_in"`
				ActualIn       string `json:"actual_in"`
				DepartureDelay int    `json:"departure_delay"`
				Origin         struct {
					IATA string `json:"code_iata"`
				} `json:"origin"`
				Destination struct {
					IATA string `json:"code_iata"`
				} `json:"destination"`
			} `json:"flights"`
		}
		status, err := e.do(ctx, s, http.MethodGet, "/flights/"+url.PathEscape(ident)+"?"+q.Encode(), nil, &out)
		if err != nil {
			return nil, status, err
		}
		zone := trk.AirportZone(d.From.Code)
		if zone == nil {
			zone = e.o.Loc()
		}
		for _, f := range out.Flights {
			sched := parseAny(f.ScheduledOut, zone)
			if sched == 0 || time.UnixMilli(sched).In(zone).Format("2006-01-02") != d.Date {
				continue
			}
			up := &flightUpdate{DelayMin: f.DepartureDelay / 60}
			st := strings.ToLower(f.Status)
			switch {
			case f.Cancelled || strings.Contains(st, "cancel"):
				up.Status = trk.StatusCancelled
			case strings.Contains(st, "arrived") || strings.Contains(st, "landed"):
				up.Status = trk.FlightLanded
			case strings.Contains(st, "en route") || f.ActualOut != "":
				up.Status = trk.FlightDeparted
			case strings.Contains(st, "delay") || up.DelayMin >= 15:
				up.Status = trk.FlightDelayed
			default:
				up.Status = trk.FlightOnTime
			}
			up.From = trk.Place{Code: f.Origin.IATA, Terminal: f.TerminalOrigin, Gate: f.GateOrigin}
			up.To = trk.Place{Code: f.Destination.IATA, Terminal: f.TerminalDest, Gate: f.GateDest}
			up.Depart = estTimes(f.EstimatedOut, f.ActualOut, d.From.Code, e.o.Loc())
			up.Arrive = estTimes(f.EstimatedIn, f.ActualIn, d.To.Code, e.o.Loc())
			return up, status, nil
		}
		return nil, status, nil
	}
	return nil, 0, errors.New("not a flight service")
}

type avEnd struct {
	IATA      string `json:"iata"`
	Terminal  string `json:"terminal"`
	Gate      string `json:"gate"`
	Delay     int    `json:"delay"`
	Estimated string `json:"estimated"`
	Actual    string `json:"actual"`
}

func estTimes(est, act, airport string, fallback *time.Location) trk.Times {
	zone := trk.AirportZone(airport)
	if zone == nil {
		zone = fallback
	}
	var t trk.Times
	if ts := parseAny(est, zone); ts > 0 {
		t.EstTS = ts
		t.EstLocal = time.UnixMilli(ts).In(zone).Format("2006-01-02T15:04")
	}
	if ts := parseAny(act, zone); ts > 0 {
		t.ActTS = ts
		t.ActLocal = time.UnixMilli(ts).In(zone).Format("2006-01-02T15:04")
	}
	return t
}
