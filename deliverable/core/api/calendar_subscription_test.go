package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"most/core/secrets"
	"most/core/store"
)

func TestCalendarSubscriptionSnapshotAndProfiles(t *testing.T) {
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	dir := t.TempDir()
	ready := make(chan struct{}, 1)
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	c, err := New(Config{DataDir: dir, Networks: []string{"none"},
		SecretsKey: base64.StdEncoding.EncodeToString(make([]byte, 32)), Now: func() time.Time { return now },
		Location: time.UTC, OnEvent: func(raw []byte) {
			if bytes.Contains(raw, []byte(`"core.ready"`)) {
				ready <- struct{}{}
			}
		}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Shutdown()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("core never became ready")
	}
	var profile store.Profile
	if err = json.Unmarshal(call(t, c, "profiles.create", map[string]any{"name": "Book club"}), &profile); err != nil {
		t.Fatal(err)
	}
	const private = "https://calendar.example.com/private-fixture?token=fixture-secret"
	valid := []byte("BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nUID:fixture\r\nDTSTART:20260309T130000Z\r\nSUMMARY:Fixture event\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n")
	fetch := func(_ context.Context, link *url.URL) ([]byte, error) {
		if link.String() != private {
			t.Fatalf("wrong fixture link %v", link)
		}
		return valid, nil
	}
	c.calendarSubscriptionMu.Lock()
	err = c.addCalendarSubscription(calendarSubscriptionInput{ProfileID: profile.ID, URL: private}, fetch)
	c.calendarSubscriptionMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	ws := func(id string) calendarWorkspace {
		t.Helper()
		raw := call(t, c, "calendar.workspace", map[string]string{"profile_id": id})
		if bytes.Contains(raw, []byte("fixture-secret")) || bytes.Contains(raw, []byte("private-fixture")) {
			t.Fatal("workspace contained the private link")
		}
		var out calendarWorkspace
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	list := ws(profile.ID)
	if len(list.Calendars) != 1 || list.DefaultID != "" {
		t.Fatalf("unexpected workspace %+v", list)
	}
	cal := list.Calendars[0]
	if cal.Writable || !cal.Shown || cal.Origin != "https://calendar.example.com" || cal.Status != "ready" ||
		cal.Source != "subscription" || cal.RefreshedAt != now.UnixMilli() || len(ws(store.GlobalProfile).Calendars) != 0 {
		t.Fatalf("unexpected calendar %+v", cal)
	}
	key := calendarSubscriptionKey(cal.ID)
	actual, err := c.secrets.Get(key)
	if err != nil || actual != private {
		t.Fatal("link was not stored in secrets", err)
	}
	encrypted, err := os.ReadFile(filepath.Join(dir, "secrets.enc"))
	if err != nil || bytes.Contains(encrypted, []byte(private)) {
		t.Fatal("encrypted secret missing or exposed", err)
	}
	rangeInput := calendarSubscriptionRange{ProfileID: profile.ID, CalendarIDs: []string{cal.ID},
		Start: now.AddDate(0, 0, -7).UnixMilli(), End: now.AddDate(0, 0, 7).UnixMilli(), Zone: "UTC"}
	occ, err := c.calendarSubscriptionOccurrences(rangeInput)
	if err != nil || len(occ) != 1 || occ[0].Title != "Fixture event" {
		t.Fatalf("events %+v: %v", occ, err)
	}
	entries, err := c.Store.EventsBetween(c.ctx, rangeInput.Start, rangeInput.End, 10)
	if err != nil || len(entries) != 1 {
		t.Fatalf("normal events %+v: %v", entries, err)
	}
	if hits, err := c.Store.Search(c.ctx, "Fixture", 10); err != nil || len(hits) != 1 {
		t.Fatalf("subscription did not reach normal search: %+v, %v", hits, err)
	}
	name := "Local calendar"
	color := int64(0xFF123456)
	call(t, c, "calendar.subscription_update", calendarSubscriptionInput{ProfileID: profile.ID, ID: cal.ID, Name: &name, Color: &color})
	if got := ws(profile.ID).Calendars[0]; got.Name != name || got.Color != color {
		t.Fatalf("subscription presentation did not update: %+v", got)
	}
	sub, _, err := c.calendarSubscriptionState(cal.ID)
	if err != nil {
		t.Fatal(err)
	}
	c.calendarSubscriptionMu.Lock()
	err = c.refreshCalendarSubscription(cal.ID, sub, func(context.Context, *url.URL) ([]byte, error) {
		return []byte(strings.ReplaceAll(string(valid), "END:VCALENDAR", "")), nil
	})
	c.calendarSubscriptionMu.Unlock()
	occ, readErr := c.calendarSubscriptionOccurrences(rangeInput)
	updated := ws(profile.ID).Calendars[0]
	if err != nil || readErr != nil || len(occ) != 1 || updated.Status != "stale" || updated.RefreshedAt != cal.RefreshedAt {
		t.Fatalf("previous snapshot not kept: %v, %v, %+v, %+v", err, readErr, occ, updated)
	}
	call(t, c, "calendar.workspace_visibility", map[string]any{"profile_id": profile.ID, "id": cal.ID, "on": false})
	if hidden, err := c.calendarSubscriptionOccurrences(rangeInput); err != nil || len(hidden) != 0 {
		t.Fatal("hidden events exposed", err)
	}
	call(t, c, "calendar.workspace_visibility", map[string]any{"profile_id": profile.ID, "id": cal.ID, "on": true})
	c.calendarSubscriptionMu.Lock()
	err = c.refreshCalendarSubscription(cal.ID, sub, func(context.Context, *url.URL) ([]byte, error) {
		return []byte("BEGIN:VCALENDAR\nEND:VCALENDAR"), nil
	})
	c.calendarSubscriptionMu.Unlock()
	entries, readErr = c.Store.EventsBetween(c.ctx, rangeInput.Start, rangeInput.End, 10)
	if err != nil || readErr != nil || len(entries) != 0 {
		t.Fatalf("retraction failed: %v, %v, %+v", err, readErr, entries)
	}
	call(t, c, "calendar.subscription_remove", calendarSubscriptionInput{ProfileID: profile.ID, ID: cal.ID})
	if _, err = c.secrets.Get(key); !errors.Is(err, secrets.ErrNotFound) || len(ws(profile.ID).Calendars) != 0 {
		t.Fatal("subscription survived removal", err)
	}
}
