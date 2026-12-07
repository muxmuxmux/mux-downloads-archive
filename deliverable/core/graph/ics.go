package graph

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"most/core/graph/geo"
)

// Calendar feeds (graph.md "Events from email and calendar feeds"): ICS links the user pastes,
// fetched hourly from their own host only, and events crossed with people.

const (
	SourceICS       = "ics"
	PredEventAt     = "event_at"
	EntityEvent     = "event"
	icsEvery        = time.Hour
	icsAhead        = 30 * 24 * time.Hour
	icsMaxBytes     = 5 << 20
	icsExtractor    = "ics"
	icsExtractorVer = 1
)

func init() {
	Sources = append(Sources, Source{ID: SourceICS, Name: "Calendar feeds", Group: "Event feeds",
		Reads: "The ICS feeds you subscribe to by pasting their link (a Luma calendar, a Meetup group): their events of the coming 30 days and who attends.",
		Gives: "Events with the people who attend them.", Class: "green", Handling: "ingest", Hosts: []string{},
		Needs: "A feed link you add", DefaultOn: true, Stored: true})
	Predicates = append(Predicates, Predicate{ID: PredEventAt, Label: "Event", Sensitivity: "normal", Trust: []string{SourceICS}})
}

// ICSFeed is one subscribed ICS link.
type ICSFeed struct {
	URL          string `json:"url"`
	Host         string `json:"host"`
	AddedTS      int64  `json:"added_ts"`
	LastFetch    int64  `json:"last_fetch"`
	LastModified string `json:"last_modified,omitempty"`
	ETag         string `json:"etag,omitempty"`
	Error        string `json:"error,omitempty"`
	Events       int    `json:"events"`
}

func (g *Graph) feeds(ctx context.Context) []ICSFeed {
	db, err := g.conn(false)
	if err != nil {
		return []ICSFeed{}
	}
	raw, _ := metaGet(ctx, db, "ics/feeds")
	out := []ICSFeed{}
	_ = json.Unmarshal([]byte(raw), &out)
	return out
}

func (g *Graph) saveFeeds(ctx context.Context, fs []ICSFeed) error {
	db, err := g.conn(false)
	if err != nil {
		return err
	}
	b, _ := json.Marshal(fs)
	return metaSet(ctx, db, "ics/feeds", string(b))
}

// Feeds lists the subscribed feeds.
func (g *Graph) Feeds(ctx context.Context) []ICSFeed { return g.feeds(ctx) }

// FeedHosts are the hosts the calendar feeds contact, for the source registry.
func (g *Graph) FeedHosts(ctx context.Context) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, f := range g.feeds(ctx) {
		if !seen[f.Host] {
			seen[f.Host] = true
			out = append(out, f.Host)
		}
	}
	sort.Strings(out)
	return out
}

// NormalizeFeedURL accepts https and webcal links; webcal becomes https.
func NormalizeFeedURL(raw string) (string, string, error) {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToLower(raw), "webcal://") {
		raw = "https://" + raw[len("webcal://"):]
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "", "", errors.New("a calendar feed must be an https or webcal link")
	}
	return u.String(), strings.ToLower(u.Hostname()), nil
}

// AddFeed subscribes to an ICS link; it is fetched on the next pass.
func (g *Graph) AddFeed(ctx context.Context, raw string) error {
	u, host, err := NormalizeFeedURL(raw)
	if err != nil {
		return err
	}
	fs := g.feeds(ctx)
	for _, f := range fs {
		if f.URL == u {
			return nil
		}
	}
	fs = append(fs, ICSFeed{URL: u, Host: host, AddedTS: g.now().UnixMilli()})
	return g.saveFeeds(ctx, fs)
}

// RemoveFeed unsubscribes and deletes what the feed gave.
func (g *Graph) RemoveFeed(ctx context.Context, raw string) error {
	u, _, err := NormalizeFeedURL(raw)
	if err != nil {
		return err
	}
	var keep []ICSFeed
	for _, f := range g.feeds(ctx) {
		if f.URL != u {
			keep = append(keep, f)
		}
	}
	if keep == nil {
		keep = []ICSFeed{}
	}
	if err = g.saveFeeds(ctx, keep); err != nil {
		return err
	}
	db, err := g.conn(false)
	if err != nil {
		return err
	}
	g.dropMoments()
	_, err = deleteObservations(ctx, db, `source = ? AND source_ref LIKE ?`, SourceICS, "ics:"+u+"#%")
	return err
}

// FetchFeeds fetches every feed not fetched in the last hour. It returns whether any changed.
func (g *Graph) FetchFeeds(ctx context.Context, client *http.Client) (bool, error) {
	if g.State() != StateOn || !g.SourceOn(ctx, SourceICS) {
		return false, nil
	}
	fs := g.feeds(ctx)
	now := g.now()
	changed := false
	for i := range fs {
		f := &fs[i]
		if now.Sub(time.UnixMilli(f.LastFetch)) < icsEvery {
			continue
		}
		events, notModified, lastMod, etag, err := fetchICS(ctx, client, f)
		f.LastFetch = now.UnixMilli()
		if err != nil {
			f.Error = err.Error()
			continue
		}
		f.Error = ""
		if notModified {
			continue
		}
		f.LastModified, f.ETag = lastMod, etag
		n, err := g.storeFeed(ctx, f.URL, f.Host, events)
		if err != nil {
			return changed, err
		}
		f.Events = n
		changed = true
	}
	if err := g.saveFeeds(ctx, fs); err != nil {
		return changed, err
	}
	if changed {
		g.dropMoments()
	}
	return changed, nil
}

func fetchICS(ctx context.Context, client *http.Client, f *ICSFeed) ([]icsEvent, bool, string, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.URL, nil)
	if err != nil {
		return nil, false, "", "", err
	}
	req.Header.Set("User-Agent", "most-calendar-feed/1")
	req.Header.Set("Accept", "text/calendar")
	if f.LastModified != "" {
		req.Header.Set("If-Modified-Since", f.LastModified)
	}
	if f.ETag != "" {
		req.Header.Set("If-None-Match", f.ETag)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, false, "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		return nil, true, f.LastModified, f.ETag, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, false, "", "", fmt.Errorf("the feed answered %s", resp.Status)
	}
	evs, err := ParseICS(io.LimitReader(resp.Body, icsMaxBytes))
	return evs, false, resp.Header.Get("Last-Modified"), resp.Header.Get("ETag"), err
}

// icsEvent is one VEVENT.
type icsEvent struct {
	UID       string   `json:"uid"`
	Title     string   `json:"title"`
	Start     int64    `json:"start"`
	End       int64    `json:"end,omitempty"`
	AllDay    bool     `json:"all_day,omitempty"`
	Location  string   `json:"location,omitempty"`
	URL       string   `json:"url,omitempty"`
	Attendees []string `json:"attendees,omitempty"`
}

// ParseICS reads the VEVENTs of an iCalendar stream. A repeating event counts by its first instance.
func ParseICS(r io.Reader) ([]icsEvent, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	var lines []string
	for sc.Scan() {
		l := strings.TrimRight(sc.Text(), "\r")
		if (strings.HasPrefix(l, " ") || strings.HasPrefix(l, "\t")) && len(lines) > 0 {
			lines[len(lines)-1] += l[1:]
			continue
		}
		lines = append(lines, l)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	var out []icsEvent
	var cur *icsEvent
	for _, l := range lines {
		name, value, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		prop, params, _ := strings.Cut(name, ";")
		switch strings.ToUpper(prop) {
		case "BEGIN":
			if strings.EqualFold(value, "VEVENT") {
				cur = &icsEvent{}
			}
		case "END":
			if strings.EqualFold(value, "VEVENT") && cur != nil {
				if cur.Start != 0 && cur.Title != "" {
					if cur.UID == "" {
						cur.UID = fmt.Sprintf("%s@%d", cur.Title, cur.Start)
					}
					out = append(out, *cur)
				}
				cur = nil
			}
		}
		if cur == nil {
			continue
		}
		switch strings.ToUpper(prop) {
		case "UID":
			cur.UID = value
		case "SUMMARY":
			cur.Title = icsText(value)
		case "LOCATION":
			cur.Location = icsText(value)
		case "URL":
			cur.URL = value
		case "DTSTART":
			cur.Start, cur.AllDay = icsTime(value, params)
		case "DTEND":
			cur.End, _ = icsTime(value, params)
		case "ATTENDEE", "ORGANIZER":
			if strings.HasPrefix(strings.ToLower(value), "mailto:") {
				cur.Attendees = append(cur.Attendees, strings.ToLower(strings.TrimSpace(value[7:])))
			}
		}
	}
	return out, nil
}

func icsText(s string) string {
	return strings.NewReplacer(`\n`, " ", `\N`, " ", `\,`, ",", `\;`, ";", `\\`, `\`).Replace(s)
}

func icsTime(value, params string) (int64, bool) {
	loc := time.UTC
	allDay := strings.Contains(strings.ToUpper(params), "VALUE=DATE") && !strings.Contains(strings.ToUpper(params), "DATE-TIME")
	for _, p := range strings.Split(params, ";") {
		if k, v, ok := strings.Cut(p, "="); ok && strings.EqualFold(k, "TZID") {
			if l, err := time.LoadLocation(strings.Trim(v, `"`)); err == nil {
				loc = l
			}
		}
	}
	for _, layout := range []string{"20060102T150405Z", "20060102T150405", "20060102"} {
		l := loc
		if strings.HasSuffix(layout, "Z") {
			l = time.UTC
		}
		if t, err := time.ParseInLocation(layout, value, l); err == nil {
			return t.UnixMilli(), allDay || layout == "20060102"
		}
	}
	return 0, false
}

// storeFeed replaces what a feed gave: one observation per event of the coming 30 days, an
// event_at claim on its event entity, and attends claims for attendees who are known identities.
func (g *Graph) storeFeed(ctx context.Context, feedURL, host string, events []icsEvent) (int, error) {
	db, err := g.conn(true)
	if err != nil {
		return 0, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = deleteObservations(ctx, tx, `source = ? AND source_ref LIKE ?`, SourceICS, "ics:"+feedURL+"#%"); err != nil {
		return 0, err
	}
	now := g.now()
	n := 0
	for _, e := range events {
		if e.Start < now.Add(-24*time.Hour).UnixMilli() || e.Start > now.Add(icsAhead).UnixMilli() {
			continue
		}
		obsID, _, err := addObservation(ctx, tx, &Observation{Source: SourceICS, SourceRef: "ics:" + feedURL + "#" + e.UID, PointerURL: e.URL,
			ObservedTS: now.UnixMilli(), Extractor: icsExtractor, ExtractorVersion: icsExtractorVer, Raw: e})
		if err != nil {
			return n, err
		}
		ev, err := ensureEntity(ctx, tx, EntityEvent, "ics:"+e.UID, e.Title)
		if err != nil {
			return n, err
		}
		v := map[string]any{"title": e.Title, "start": e.Start, "host": host}
		if e.End > 0 {
			v["end"] = e.End
		}
		if e.AllDay {
			v["all_day"] = true
		}
		if e.Location != "" {
			v["location"] = e.Location
		}
		if e.URL != "" {
			v["url"] = e.URL
		}
		if _, err = insertClaim(ctx, tx, ev, newClaim{Predicate: PredEventAt, Value: v, Method: MethodStated, Confidence: 1}, obsID, now.UnixMilli()); err != nil {
			return n, err
		}
		for _, addr := range e.Attendees {
			anchor, err := g.calendarAttendeeAnchor(ctx, addr)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return n, err
			}
			subj, err := ensureEntity(ctx, tx, EntityIdentity, anchor, "")
			if err != nil {
				return n, err
			}
			if _, err = insertClaim(ctx, tx, subj, newClaim{Predicate: PredAttends, Object: ev,
				Value: map[string]any{"event": e.Title}, Method: MethodStated, Confidence: 1}, obsID, now.UnixMilli()); err != nil {
				return n, err
			}
		}
		n++
	}
	return n, tx.Commit()
}

// calendarAttendeeAnchor resolves an address already saved for a single person, preferring that
// person's email identity when available. A shared address or an unknown attendee adds no claim.
func (g *Graph) calendarAttendeeAnchor(ctx context.Context, address string) (string, error) {
	var anchor string
	err := g.main.QueryRowContext(ctx, `WITH matches AS (
		SELECT id, network, native_id FROM most_identity WHERE network = 'email' AND native_id = ?
		UNION
		SELECT i.id, i.network, i.native_id FROM most_identity_key k
		JOIN most_identity i ON i.id = k.identity_id
		WHERE k.type = 'email' AND k.value = ? AND i.network IN ('androidcontacts','maccontacts','qrcontacts')
	)
	SELECT COALESCE(MIN(CASE WHEN m.network = 'email' THEN m.network || '/' || m.native_id END),
		MIN(m.network || '/' || m.native_id))
	FROM matches m JOIN most_person_identity pi ON pi.identity_id = m.id
	HAVING COUNT(DISTINCT pi.person_id) = 1`, address, address).Scan(&anchor)
	return anchor, err
}

// goingByTitle maps a folded event title to the identities (and the user, as SelfAnchor) with an
// attends claim from email or a feed.
func (g *Graph) goingByTitle(ctx context.Context) (map[string][]string, error) {
	claims, err := g.activeClaims(ctx, []string{PredAttends}, nil)
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for _, c := range claims {
		k := geo.Fold(c.str("event"))
		if k != "" {
			out[k] = append(out[k], c.subject)
		}
	}
	return out, nil
}

// feedEventCards are the coming week's feed events that the user or a shown person attends.
func (g *Graph) feedEventCards(ctx context.Context, day0 time.Time, hidden map[string]bool) ([]Card, error) {
	if !g.SourceOn(ctx, SourceICS) {
		return nil, nil
	}
	db, err := g.conn(true)
	if err != nil {
		return nil, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT e.key, c.value FROM g_claim c JOIN g_entity e ON e.id = c.subject
		WHERE c.predicate = ? AND c.status = 'active'`, PredEventAt)
	if err != nil {
		return nil, err
	}
	type fe struct {
		key string
		v   map[string]any
	}
	var evs []fe
	for rows.Next() {
		var k, raw string
		if err = rows.Scan(&k, &raw); err != nil {
			rows.Close()
			return nil, err
		}
		var v map[string]any
		_ = json.Unmarshal([]byte(raw), &v)
		evs = append(evs, fe{k, v})
	}
	rows.Close()
	if len(evs) == 0 {
		return nil, nil
	}
	going, err := g.goingByTitle(ctx)
	if err != nil {
		return nil, err
	}
	// Attendees by event entity.
	arows, err := db.QueryContext(ctx, `SELECT o.key, s.key FROM g_claim c JOIN g_entity s ON s.id = c.subject JOIN g_entity o ON o.id = c.object
		WHERE c.predicate = ? AND c.status = 'active'`, PredAttends)
	if err != nil {
		return nil, err
	}
	byEvent := map[string][]string{}
	for arows.Next() {
		var ev, who string
		if err = arows.Scan(&ev, &who); err != nil {
			arows.Close()
			return nil, err
		}
		byEvent[ev] = append(byEvent[ev], who)
	}
	arows.Close()
	end := day0.AddDate(0, 0, Days+1).UnixMilli()
	var out []Card
	for _, e := range evs {
		c := &claim{value: e.v}
		start := int64(0)
		if f, ok := e.v["start"].(float64); ok {
			start = int64(f)
		}
		if start < day0.UnixMilli() || start >= end {
			continue
		}
		title := c.str("title")
		anchors := append(append([]string{}, byEvent[e.key]...), going[geo.Fold(title)]...)
		selfGoing := false
		var real []string
		for _, a := range anchors {
			if a == SelfAnchor {
				selfGoing = true
			} else {
				real = append(real, a)
			}
		}
		pids := g.personsOfAnchors(ctx, dedupe(real))
		ps, err := g.loadPeople(ctx, pids, nil)
		if err != nil {
			return nil, err
		}
		var people []Person
		for _, id := range pids {
			if p := ps.byID[id]; p.shown(hidden) {
				people = append(people, *p)
			}
		}
		if len(people) == 0 && !selfGoing {
			continue
		}
		sort.SliceStable(people, func(i, j int) bool { return people[i].Name < people[j].Name })
		loc := day0.Location()
		when := "All day"
		if allDay, _ := e.v["all_day"].(bool); !allDay {
			when = time.UnixMilli(start).In(loc).Format("15:04")
		}
		line := when
		switch {
		case len(people) == 1:
			line += " · " + people[0].Name + " is going"
		case len(people) > 1:
			line += " · " + names(people) + " are going"
		}
		if selfGoing {
			line += " · you're registered"
		}
		card := Card{Key: KindEvent + ":" + e.key, Kind: KindEvent, Day: time.UnixMilli(start).In(loc).Format(time.DateOnly), TS: start,
			People: people, Title: title, Line: line, Detail: c.str("location"), Source: "From your calendar feed " + c.str("host"),
			Why: []Evidence{{Source: SourceICS, Label: "Calendar feed " + c.str("host")}}, Actions: []string{"dismiss"}, PointerURL: c.str("url")}
		if card.PointerURL != "" {
			card.Actions = []string{"pointer", "dismiss"}
		}
		if len(people) > 0 {
			card.Person = &people[0]
		}
		out = append(out, card)
	}
	return out, nil
}
