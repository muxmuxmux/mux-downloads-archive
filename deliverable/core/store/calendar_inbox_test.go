package store

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestInboxEventPreviewUsesSurfacedOccurrenceStartAcrossDST(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	const account = "androidcalendar:fixture"
	if err := s.UpsertAccount(ctx, &Account{ID: account, Network: "androidcalendar", Kind: "calendar"}); err != nil {
		t.Fatal(err)
	}
	conv, _, err := s.EnsureConversation(ctx, "fixture-series", account, ConversationKindEvent)
	if err != nil {
		t.Fatal(err)
	}
	zone, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Fatal(err)
	}
	starts := []time.Time{
		time.Date(2026, 10, 26, 9, 0, 0, 0, zone),
		time.Date(2026, 11, 2, 9, 0, 0, 0, zone),
	}
	for i, start := range starts {
		item := &Item{
			AccountID: account, ConversationID: conv, Kind: "event",
			NativeID: fmt.Sprintf("fixture-occurrence-%d", i), TS: start.UnixMilli(),
			Summary: fmt.Sprintf("Book club %d", i),
			Payload: []byte(`{"recurring":true,"tz":"America/Los_Angeles","reminders":[60]}`),
		}
		if _, err := s.InsertItem(ctx, item, false); err != nil {
			t.Fatal(err)
		}
	}
	for i, start := range starts {
		surface := start.Add(-time.Hour).UnixMilli()
		if _, err := s.RefreshEventActivity(ctx, surface); err != nil {
			t.Fatal(err)
		}
		rows, err := s.ListThreads(ctx, HubFilter{})
		if err != nil || len(rows) != 1 {
			t.Fatalf("expected one surfaced series, got %d rows: %v", len(rows), err)
		}
		row := rows[0]
		if row.LastActivityTS != start.UnixMilli() || row.PreviewEvent == nil || row.PreviewEvent.Start != start.UnixMilli() ||
			row.Preview != fmt.Sprintf("Book club %d", i) {
			t.Fatalf("occurrence %d: sort time = %d, event = %+v, preview = %q", i, row.LastActivityTS, row.PreviewEvent, row.Preview)
		}
	}
}
