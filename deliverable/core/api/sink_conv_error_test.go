package api

import (
	"context"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	"most/core/store"
)

// TestSinkItemAddedLogsConversationReadFailure: a new item whose conversation cannot be read is
// reported in the log instead of vanishing silently, and the log carries no message text.
func TestSinkItemAddedLogsConversationReadFailure(t *testing.T) {
	c, events := newBareCore(t)
	// Startup goroutines (scheduled sends, for one) may still log while the test reads.
	logs := &syncBuffer{}
	c.log = zerolog.New(logs)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	(*sink)(c).ItemAdded(ctx, &store.Item{ID: 7, ConversationID: 1, NativeID: "$x", Kind: "message", Summary: "Hi Bob"}, true)
	got := logs.String()
	if !strings.Contains(got, "Failed to read the conversation of a new item") {
		t.Fatalf("missing warning, log = %s", got)
	}
	if strings.Contains(got, "Hi Bob") {
		t.Fatal("log exposed message text")
	}
	for _, evt := range events() {
		if evt["type"] == "item.added" {
			t.Fatalf("unexpected event %v", evt)
		}
	}
}
