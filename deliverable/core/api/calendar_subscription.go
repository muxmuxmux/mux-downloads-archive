package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"most/core/secrets"
	"most/core/sources/calendarfeed"
	"most/core/sources/devicecalendar"
	"most/core/store"
)

type calendarSubscription struct {
	Name        string `json:"name"`
	Origin      string `json:"origin"`
	Color       int64  `json:"color"`
	RefreshedAt int64  `json:"refreshed_at"`
	AttemptedAt int64  `json:"attempted_at"`
	Status      string `json:"status"`
}

type calendarSubscriptionInput struct {
	ProfileID string  `json:"profile_id"`
	ID        string  `json:"id"`
	URL       string  `json:"url"`
	Name      *string `json:"name"`
	Color     *int64  `json:"color"`
}

const calendarFeedPrefix = store.CalendarFeedNetwork + ":"
const calendarFeedDefaultColor = 0xFF5369AF

var errCalendarSubscription = errors.New("the calendar subscription is unavailable in this profile")

func calendarSubscriptionKey(id string) string { return "calendar/subscription/" + id }

func (c *Core) calendarSubscriptionState(id string) (calendarSubscription, bool, error) {
	var sub calendarSubscription
	ok, err := c.Store.SourceStateJSON(c.ctx, id, store.CalendarFeedState, &sub)
	return sub, ok, err
}

func (c *Core) calendarSubscriptionProfile(id string) (string, error) {
	if id == "" || id == store.EverythingProfile {
		return store.EverythingProfile, nil
	}
	p, err := c.Store.GetProfile(c.ctx, id)
	if err != nil {
		return "", err
	}
	if p == nil {
		return "", errCalendarSubscription
	}
	return id, nil
}

func (m *calendarSubscription) apply(input calendarSubscriptionInput) error {
	if input.Name != nil {
		name := strings.TrimSpace(*input.Name)
		if name == "" || utf8.RuneCountInString(name) > 100 || strings.ContainsAny(name, "\r\n\x00") {
			return errors.New("enter a calendar name of up to 100 characters")
		}
		m.Name = name
	}
	if input.Color != nil {
		color := *input.Color
		if color < -1<<31 || color > 0xFFFFFFFF {
			return errors.New("invalid calendar color")
		}
		m.Color = 0xFF000000 | (color & 0xFFFFFF)
	}
	return nil
}

type calendarFeedFetch func(context.Context, *url.URL) ([]byte, error)

func (c *Core) handleCalendarSubscription(method string, params json.RawMessage) (any, error) {
	if method == "calendar.subscription_occurrences" {
		p, err := parse[calendarSubscriptionRange](params)
		if err != nil {
			return nil, err
		}
		return c.calendarSubscriptionOccurrences(p)
	}
	p, err := parse[calendarSubscriptionInput](params)
	if err != nil {
		return nil, errors.New("invalid calendar subscription input")
	}
	p.ProfileID, err = c.calendarSubscriptionProfile(p.ProfileID)
	if err != nil {
		return nil, err
	}
	c.calendarSubscriptionMu.Lock()
	switch method {
	case "calendar.subscription_add":
		err = c.addCalendarSubscription(p, calendarfeed.Fetch)
	default:
		err = c.changeCalendarSubscription(method, p, calendarfeed.Fetch)
	}
	c.calendarSubscriptionMu.Unlock()
	if err != nil {
		return nil, err
	}
	return c.calendarWorkspace(p.ProfileID)
}

func (c *Core) addCalendarSubscription(p calendarSubscriptionInput, fetch calendarFeedFetch) error {
	if _, encrypted := c.secrets.(*secrets.EncryptedFileStore); !encrypted {
		return errors.New("secure device storage is required for calendar links")
	}
	link, err := calendarfeed.Normalize(p.URL)
	if err != nil {
		return err
	}
	origin := "https://" + link.Host
	sub := calendarSubscription{Name: link.Hostname(), Origin: origin, Color: calendarFeedDefaultColor}
	if err = sub.apply(p); err != nil {
		return err
	}
	list, err := c.Store.ListAccountsByNetwork(c.ctx, store.CalendarFeedNetwork)
	if err != nil {
		return err
	}
	if len(list) >= 32 {
		return errors.New("the device already has 32 calendar subscriptions")
	}
	for _, acc := range list {
		previous, err := c.secrets.Get(calendarSubscriptionKey(acc.ID))
		if err == nil && previous == link.String() {
			return errors.New("this calendar link is already subscribed")
		}
	}
	id := calendarFeedPrefix + uuid.NewString()
	if err = c.secrets.Put(calendarSubscriptionKey(id), link.String()); err != nil {
		return errors.New("the calendar link could not be saved securely")
	}
	if err = c.saveCalendarSubscription(id, p.ProfileID, sub, link, fetch); err != nil {
		_ = c.secrets.Delete(calendarSubscriptionKey(id))
		return err
	}
	c.publishCalendarSubscription(id, true)
	return nil
}

func (c *Core) changeCalendarSubscription(method string, p calendarSubscriptionInput, fetch calendarFeedFetch) error {
	if !strings.HasPrefix(p.ID, calendarFeedPrefix) {
		return errCalendarSubscription
	}
	accounts, all, err := c.Store.ProfileAccounts(c.ctx, p.ProfileID)
	if err != nil {
		return err
	}
	if !all && !accounts[p.ID] {
		return errCalendarSubscription
	}
	sub, ok, err := c.calendarSubscriptionState(p.ID)
	if err != nil {
		return err
	}
	if !ok {
		return errCalendarSubscription
	}
	switch method {
	case "calendar.subscription_update":
		if err = sub.apply(p); err != nil {
			return err
		}
		if err = c.Store.UpdateCalendarFeed(c.ctx, p.ID, sub.Name, calendarFeedColor(sub.Color), sub); err != nil {
			return err
		}
		c.publishCalendarSubscription(p.ID, true)
	case "calendar.subscription_refresh":
		return c.refreshCalendarSubscription(p.ID, sub, fetch)
	case "calendar.subscription_remove":
		return c.removeCalendarSubscription(p.ID)
	}
	return nil
}

func (c *Core) removeCalendarSubscription(id string) error {
	key := calendarSubscriptionKey(id)
	previous, err := c.secrets.Get(key)
	if err != nil && !errors.Is(err, secrets.ErrNotFound) {
		return errors.New("the calendar link could not be read from secret storage")
	}
	if err := c.secrets.Delete(key); err != nil && !errors.Is(err, secrets.ErrNotFound) {
		return errors.New("the calendar link could not be removed from secret storage")
	}
	if err := c.Store.DeleteAccountData(c.ctx, id); err != nil {
		if previous != "" {
			if restoreErr := c.secrets.Put(key, previous); restoreErr != nil {
				return errors.New("the calendar could not be removed or its private link restored")
			}
		}
		return err
	}
	c.publish(map[string]any{"type": "account.removed", "account_id": id})
	c.publishCalendarSubscription("", true)
	return nil
}

func (c *Core) refreshCalendarSubscription(id string, sub calendarSubscription, fetch calendarFeedFetch) error {
	raw, err := c.secrets.Get(calendarSubscriptionKey(id))
	if err == nil {
		var link *url.URL
		link, err = calendarfeed.Normalize(raw)
		if err == nil {
			err = c.saveCalendarSubscription(id, "", sub, link, fetch)
		}
	}
	if err != nil {
		sub.Status = "stale"
		sub.AttemptedAt = c.now().UnixMilli()
		if err = c.Store.SetSourceStateJSON(c.ctx, id, store.CalendarFeedState, &sub); err != nil {
			return err
		}
		c.publishCalendarSubscription("", false)
		return nil
	}
	c.publishCalendarSubscription(id, true)
	return nil
}

func calendarFeedColor(color int64) string { return fmt.Sprintf("#%06X", color&0xFFFFFF) }

func (c *Core) saveCalendarSubscription(id, profile string, sub calendarSubscription, link *url.URL, fetch calendarFeedFetch) error {
	raw, err := fetch(c.ctx, link)
	if err != nil {
		return err
	}
	now, loc := c.now(), c.location()
	found, err := calendarfeed.Parse(c.ctx, raw, now.In(loc), loc)
	if err != nil {
		return err
	}
	if profile != "" {
		if _, err = c.calendarSubscriptionProfile(profile); err != nil {
			return err
		}
	}
	events := make([]store.CalendarFeedEvent, 0, len(found))
	for _, e := range found {
		payload := devicecalendar.Payload{CalendarID: id, Calendar: sub.Name, Color: calendarFeedColor(sub.Color),
			EventID: e.ID, Title: e.Title, Start: e.Start, End: e.End, AllDay: e.AllDay, TZ: e.Zone,
			Location: e.Location, Description: e.Description, Recurring: e.Recurring, UID: e.UID,
			SurfaceAt: devicecalendar.SurfaceAt(&devicecalendar.Instance{Begin: e.Start, AllDay: e.AllDay}, nil, loc)}
		if e.Organizer != "" {
			payload.Organizer = &devicecalendar.Person{Email: e.Organizer}
		}
		wrapped := calendarSubscriptionItem{Payload: payload, OriginalStart: e.OriginalStart, Floating: e.Floating, OriginalFloating: e.OriginalFloating}
		b, err := json.Marshal(wrapped)
		if err != nil {
			return err
		}
		events = append(events, store.CalendarFeedEvent{ID: e.ID, Series: e.Series, Title: e.Title, Start: e.Start, Payload: b})
	}
	sub.RefreshedAt, sub.AttemptedAt, sub.Status = now.UnixMilli(), now.UnixMilli(), "ready"
	return c.Store.ReplaceCalendarFeed(c.ctx, id, sub.Name, profile, sub, events, now.UnixMilli())
}

type calendarSubscriptionItem struct {
	devicecalendar.Payload
	OriginalStart    int64 `json:"original_start,omitempty"`
	Floating         bool  `json:"floating,omitempty"`
	OriginalFloating bool  `json:"original_floating,omitempty"`
}

type calendarSubscriptionRange struct {
	ProfileID   string   `json:"profile_id"`
	CalendarIDs []string `json:"calendar_ids"`
	Start       int64    `json:"from"`
	End         int64    `json:"to"`
	Zone        string   `json:"zone"`
}

func (c *Core) calendarSubscriptionOccurrences(p calendarSubscriptionRange) ([]calendarfeed.Occurrence, error) {
	profile, err := c.calendarSubscriptionProfile(p.ProfileID)
	if err != nil {
		return nil, err
	}
	zone, err := time.LoadLocation(p.Zone)
	if err != nil || p.Zone == "" || p.Start >= p.End || len(p.CalendarIDs) > 32 {
		return nil, errors.New("invalid calendar date range or time zone")
	}
	const outerLimit = int64(1 << 52)
	if p.Start < -outerLimit || p.End > outerLimit ||
		time.UnixMilli(p.End).Sub(time.UnixMilli(p.Start)) > 3*366*24*time.Hour {
		return nil, errors.New("the calendar date range is too large")
	}
	workspace, err := c.calendarWorkspace(profile)
	if err != nil {
		return nil, err
	}
	out := []calendarfeed.Occurrence{}
	for _, cal := range workspace.Calendars {
		if cal.Source != "subscription" || !cal.Shown || !slices.Contains(p.CalendarIDs, cal.ID) {
			continue
		}
		found, err := c.calendarSubscriptionCalendarOccurrences(cal.ID, p.Start, p.End, zone)
		if err != nil {
			return nil, err
		}
		if len(out)+len(found) > 24000 {
			return nil, errors.New("too many occurrences in this calendar date range")
		}
		out = append(out, found...)
	}
	slices.SortFunc(out, func(a, b calendarfeed.Occurrence) int {
		if a.Start < b.Start {
			return -1
		}
		if a.Start > b.Start {
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}

func (c *Core) calendarSubscriptionCalendarOccurrences(id string, from, to int64, zone *time.Location) ([]calendarfeed.Occurrence, error) {
	const padding = 48 * 60 * 60 * 1000
	rows, err := c.Store.DB.QueryContext(c.ctx, `SELECT payload FROM most_item WHERE account_id=? AND kind='event'
		AND ts<? AND MAX(ts+1,COALESCE(json_extract(payload,'$.end'),ts))>?`, id, to+padding, from-padding)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []calendarfeed.Occurrence
	for rows.Next() {
		var b []byte
		var p calendarSubscriptionItem
		if err = rows.Scan(&b); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(b, &p); err != nil {
			return nil, err
		}
		if p.AllDay || p.Floating || p.OriginalFloating {
			if original, err := time.LoadLocation(p.TZ); err == nil {
				rebase := func(ts int64, source *time.Location) int64 {
					local := time.UnixMilli(ts).In(source)
					return time.Date(local.Year(), local.Month(), local.Day(), local.Hour(), local.Minute(), local.Second(), local.Nanosecond(), zone).UnixMilli()
				}
				if p.AllDay || p.Floating {
					p.Start, p.End = rebase(p.Start, original), rebase(p.End, original)
				}
				if p.OriginalStart != 0 && p.OriginalFloating {
					p.OriginalStart = rebase(p.OriginalStart, original)
				}
				if p.AllDay || p.Floating {
					p.TZ = zone.String()
				}
			}
		}
		if p.Start >= to || max(p.Start+1, p.End) <= from {
			continue
		}
		e := calendarfeed.Occurrence{ID: id + "/" + p.EventID, CalendarID: id, Title: p.Title, Start: p.Start, End: p.End, AllDay: p.AllDay,
			Location: p.Location, Description: p.Description, Zone: p.TZ, OriginalStart: p.OriginalStart, UID: p.UID, Recurring: p.Recurring}
		if p.Organizer != nil {
			e.Organizer = p.Organizer.Email
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (c *Core) publishCalendarSubscription(id string, changed bool) {
	if id != "" {
		c.publishAccount(id)
	}
	c.publish(map[string]any{"type": "calendar.workspace_changed"})
	if changed {
		c.publishHubChanged()
		c.publish(map[string]any{"type": "calendar.changed"})
		c.calendarTimerChanged()
	}
}

func (c *Core) calendarSubscriptionLoop() {
	defer c.peopleWG.Done()
	ticker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()
	for {
		c.refreshDueCalendarSubscriptions()
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (c *Core) refreshDueCalendarSubscriptions() {
	accounts, err := c.Store.ListAccountsByNetwork(c.ctx, store.CalendarFeedNetwork)
	if err != nil {
		return
	}
	for _, acc := range accounts {
		if c.ctx.Err() != nil {
			return
		}
		c.calendarSubscriptionMu.Lock()
		sub, ok, err := c.calendarSubscriptionState(acc.ID)
		if err == nil && ok && c.now().Sub(time.UnixMilli(sub.AttemptedAt)) >= time.Hour {
			_ = c.refreshCalendarSubscription(acc.ID, sub, calendarfeed.Fetch)
		}
		c.calendarSubscriptionMu.Unlock()
	}
}
