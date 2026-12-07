// Package dedup clusters items from different sources that are the same real-world thing into one
// activity (see dedup.md).
//
// Sources compute an item's match keys with the helpers below (KeysFromICS for the text/calendar
// part of an invitation email, ICalKey, ZoomKey, MeetKey, ZoomIDsFromText) and call Attach after the
// item is stored. Attach finds or creates the activity, merges activities that one item's keys
// connect, and records the keys in most_activity_key.
package dedup

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"most/core/store"
)

// Key types (dedup.md).
const (
	TypeICalUID = "ical_uid"
	TypeZoomID  = "zoom_id"
	TypeMeet    = "meet_code"
)

// Key is one activity match key.
type Key struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

// Keys returns the activity keys a stored item yields from its own fields. Chat messages yield
// none; native sources compute their keys while parsing and pass them to Attach.
func Keys(it *store.Item) []Key {
	return nil
}

// ICalKey is the key of one calendar event instance: its iCalendar UID plus, for an instance of a
// recurring event, the instance's original start. A single event has no recurrence part.
func ICalKey(uid string, recurrenceStart time.Time) Key {
	uid = strings.TrimSpace(uid)
	if recurrenceStart.IsZero() {
		return Key{TypeICalUID, uid}
	}
	return Key{TypeICalUID, uid + "@" + recurrenceStart.UTC().Format("20060102T150405Z")}
}

// ZoomKey is the key of one Zoom meeting occurrence. The start is always part of it, rounded to the
// minute, because Personal Meeting IDs and recurring meetings reuse one id (dedup.md).
func ZoomKey(meetingID string, start time.Time) Key {
	id := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, meetingID)
	return Key{TypeZoomID, id + "@" + start.UTC().Round(time.Minute).Format("20060102T1504Z")}
}

// MeetKey is the key of a Google Meet conference code.
func MeetKey(code string) Key {
	return Key{TypeMeet, strings.ToLower(strings.TrimSpace(code))}
}

var (
	zoomURL = regexp.MustCompile(`zoom\.us/(?:j|w|s)/(\d{9,11})`)
	zoomApp = regexp.MustCompile(`zoommtg://[^\s"'<>]*confno=(\d+)`)
)

// ZoomIDsFromText finds Zoom meeting ids in an event's location or description (dedup.md).
func ZoomIDsFromText(text string) []string {
	seen := map[string]bool{}
	var out []string
	for _, re := range []*regexp.Regexp{zoomURL, zoomApp} {
		for _, m := range re.FindAllStringSubmatch(text, -1) {
			if !seen[m[1]] {
				seen[m[1]] = true
				out = append(out, m[1])
			}
		}
	}
	return out
}

// ICSEvent is what dedup reads from one VEVENT of an iCalendar object.
type ICSEvent struct {
	UID            string
	Summary        string
	Start          time.Time
	RecurrenceID   time.Time
	Method         string
	Cancelled      bool
	Location       string
	Description    string
	ConferenceURLs []string
}

// ParseICS reads the VEVENTs of an iCalendar object, such as the text/calendar part of an
// invitation, update or cancellation email.
func ParseICS(data []byte) []ICSEvent {
	var lines []string
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) && len(lines) > 0 {
			lines[len(lines)-1] += line[1:] // unfold (RFC 5545 3.1)
			continue
		}
		lines = append(lines, line)
	}
	var out []ICSEvent
	var cur *ICSEvent
	method := ""
	for _, line := range lines {
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		prop, params, _ := strings.Cut(name, ";")
		prop = strings.ToUpper(prop)
		switch {
		case prop == "METHOD" && cur == nil:
			method = strings.ToUpper(strings.TrimSpace(value))
		case prop == "BEGIN" && strings.EqualFold(value, "VEVENT"):
			cur = &ICSEvent{Method: method}
		case prop == "END" && strings.EqualFold(value, "VEVENT") && cur != nil:
			cur.Cancelled = cur.Cancelled || method == "CANCEL"
			if cur.UID != "" {
				out = append(out, *cur)
			}
			cur = nil
		case cur == nil:
		case prop == "UID":
			cur.UID = strings.TrimSpace(value)
		case prop == "SUMMARY":
			cur.Summary = unescapeICS(value)
		case prop == "LOCATION":
			cur.Location = unescapeICS(value)
		case prop == "DESCRIPTION":
			cur.Description = unescapeICS(value)
		case prop == "STATUS":
			cur.Cancelled = strings.EqualFold(strings.TrimSpace(value), "CANCELLED")
		case prop == "DTSTART":
			cur.Start = parseICSTime(value, params)
		case prop == "RECURRENCE-ID":
			cur.RecurrenceID = parseICSTime(value, params)
		case prop == "URL" || strings.HasPrefix(prop, "X-GOOGLE-CONFERENCE") || prop == "CONFERENCE":
			cur.ConferenceURLs = append(cur.ConferenceURLs, strings.TrimSpace(value))
		}
	}
	return out
}

func unescapeICS(s string) string {
	r := strings.NewReplacer(`\n`, "\n", `\N`, "\n", `\,`, ",", `\;`, ";", `\\`, `\`)
	return r.Replace(s)
}

func parseICSTime(value, params string) time.Time {
	value = strings.TrimSpace(value)
	loc := time.UTC
	for _, p := range strings.Split(params, ";") {
		if k, v, ok := strings.Cut(p, "="); ok && strings.EqualFold(k, "TZID") {
			if l, err := time.LoadLocation(strings.Trim(v, `"`)); err == nil {
				loc = l
			}
		}
	}
	for _, layout := range []string{"20060102T150405Z", "20060102T150405", "20060102"} {
		var t time.Time
		var err error
		if strings.HasSuffix(layout, "Z") {
			t, err = time.Parse(layout, value)
		} else {
			t, err = time.ParseInLocation(layout, value, loc)
		}
		if err == nil {
			return t
		}
	}
	return time.Time{}
}

// KeysFromICS returns the match keys of an iCalendar object: one ical_uid key per event instance,
// plus zoom_id and meet_code keys found in its location, description and conference URLs.
func KeysFromICS(data []byte) []Key {
	var out []Key
	for _, ev := range ParseICS(data) {
		out = append(out, ICalKey(ev.UID, ev.RecurrenceID))
		start := ev.Start
		if !ev.RecurrenceID.IsZero() {
			start = ev.RecurrenceID
		}
		text := ev.Location + "\n" + ev.Description + "\n" + strings.Join(ev.ConferenceURLs, "\n")
		if !start.IsZero() {
			for _, id := range ZoomIDsFromText(text) {
				out = append(out, ZoomKey(id, start))
			}
		}
		for _, code := range meetCodes(text) {
			out = append(out, MeetKey(code))
		}
	}
	return uniqueKeys(out)
}

var meetURL = regexp.MustCompile(`meet\.google\.com/([a-z]{3}-[a-z]{4}-[a-z]{3})`)

func meetCodes(text string) []string {
	var out []string
	for _, m := range meetURL.FindAllStringSubmatch(text, -1) {
		out = append(out, m[1])
	}
	return out
}

func uniqueKeys(keys []Key) []Key {
	seen := map[Key]bool{}
	out := keys[:0]
	for _, k := range keys {
		if k.Value == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, k)
	}
	return out
}

// Attach clusters a stored item by its keys (dedup.md): a key that matches an existing activity
// attaches the item to it; keys that match several activities merge them into the oldest; no match
// creates a new activity titled after the item. It returns the item's activity, or 0 when the item
// has no keys.
func Attach(ctx context.Context, s *store.Store, itemID int64, title string, startTS int64, keys []Key) (int64, error) {
	keys = uniqueKeys(append([]Key(nil), keys...))
	if len(keys) == 0 {
		return 0, nil
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	found := map[int64]bool{}
	for _, k := range keys {
		rows, err := tx.QueryContext(ctx, `SELECT activity_id FROM most_activity_key WHERE type = ? AND value = ?`, k.Type, k.Value)
		if err != nil {
			return 0, err
		}
		for rows.Next() {
			var id int64
			if err = rows.Scan(&id); err != nil {
				rows.Close()
				return 0, err
			}
			found[id] = true
		}
		rows.Close()
	}
	var current sql.NullInt64
	if err = tx.QueryRowContext(ctx, `SELECT activity_id FROM most_item WHERE id = ?`, itemID).Scan(&current); errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("no item %d", itemID)
	} else if err != nil {
		return 0, err
	}
	if current.Valid {
		found[current.Int64] = true
	}
	ids := make([]int64, 0, len(found))
	for id := range found {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	var target int64
	if len(ids) == 0 {
		var start any
		if startTS > 0 {
			start = startTS
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO most_activity (title, start_ts) VALUES (?, ?)`, title, start)
		if err != nil {
			return 0, err
		}
		target, _ = res.LastInsertId()
	} else {
		target = ids[0]
		for _, other := range ids[1:] {
			if _, err = tx.ExecContext(ctx, `UPDATE most_item SET activity_id = ? WHERE activity_id = ?`, target, other); err != nil {
				return 0, err
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO most_activity_key (activity_id, type, value)
				SELECT ?, type, value FROM most_activity_key WHERE activity_id = ? ON CONFLICT DO NOTHING`, target, other); err != nil {
				return 0, err
			}
			if _, err = tx.ExecContext(ctx, `DELETE FROM most_activity WHERE id = ?`, other); err != nil {
				return 0, err
			}
		}
		if _, err = tx.ExecContext(ctx, `UPDATE most_activity SET
			title = CASE WHEN title = '' THEN ? ELSE title END,
			start_ts = COALESCE(start_ts, ?) WHERE id = ?`, title, nullable(startTS), target); err != nil {
			return 0, err
		}
	}
	for _, k := range keys {
		if _, err = tx.ExecContext(ctx, `INSERT INTO most_activity_key (activity_id, type, value) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, target, k.Type, k.Value); err != nil {
			return 0, err
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE most_item SET activity_id = ? WHERE id = ?`, target, itemID); err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	s.MarkThreadsDirty()
	return target, nil
}

// MarkCancelled marks an activity cancelled (a cancelled event or a deleted Zoom meeting). The
// activity stays in history (dedup.md).
func MarkCancelled(ctx context.Context, s *store.Store, activityID int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE most_activity SET cancelled = 1 WHERE id = ?`, activityID)
	return err
}

func nullable(ts int64) any {
	if ts <= 0 {
		return nil
	}
	return ts
}

// ActivityKeys lists an activity's match keys.
func ActivityKeys(ctx context.Context, s *store.Store, activityID int64) ([]Key, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT type, value FROM most_activity_key WHERE activity_id = ? ORDER BY type, value`, activityID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Key
	for rows.Next() {
		var k Key
		if err = rows.Scan(&k.Type, &k.Value); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}
