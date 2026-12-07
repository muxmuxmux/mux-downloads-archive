package localmx

import (
	"context"
	"testing"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
)

// pagingClient answers backward history pages from fixtures, like Messenger's encrypted archive.
type pagingClient struct {
	*fakeClient
	pages []*bridgev2.FetchMessagesResponse
}

func (c *pagingClient) FetchMessages(_ context.Context, params bridgev2.FetchMessagesParams) (*bridgev2.FetchMessagesResponse, error) {
	if params.Forward || len(c.pages) == 0 {
		return nil, nil
	}
	page := c.pages[0]
	c.pages = c.pages[1:]
	return page, nil
}

func archived(id, text string, ts time.Time) *bridgev2.BackfillMessage {
	return &bridgev2.BackfillMessage{
		ID: networkid.MessageID(id), Timestamp: ts, Sender: bridgev2.EventSender{Sender: "alice"},
		ConvertedMessage: &bridgev2.ConvertedMessage{Parts: []*bridgev2.ConvertedMessagePart{{
			Type: event.EventMessage, Content: &event.MessageEventContent{MsgType: event.MsgText, Body: text},
		}}},
	}
}

// TestEncryptedHistoryPagesDedupeLiveMessages restores two archive pages that repeat a message
// live sync already stored and one the first page stored; each message is stored once, quietly.
func TestEncryptedHistoryPagesDedupeLiveMessages(t *testing.T) {
	ctx := context.Background()
	fb := startFakeBridge(t)
	room := fb.dm(t, "m3", "live three")
	key := networkid.PortalKey{ID: "alice", Receiver: fb.login.ID}
	convID, _, _ := fb.st.ConversationIDByNativeID(ctx, string(room))
	before, _ := fb.st.GetConversation(ctx, convID)
	anchor, err := fb.br.DB.Message.GetFirstPortalMessage(ctx, key)
	if err != nil || anchor == nil {
		t.Fatalf("anchor = %v, %v", anchor, err)
	}
	live := anchor.Timestamp
	client := &pagingClient{fakeClient: fb.login.Client.(*fakeClient), pages: []*bridgev2.FetchMessagesResponse{
		{Messages: []*bridgev2.BackfillMessage{
			archived("m1", "one", live.Add(-2*time.Hour)),
			archived("m2", "two", live.Add(-time.Hour)),
			archived("m3", "live three", live),
		}, Cursor: "page2", HasMore: true, AggressiveDeduplication: true},
		{Messages: []*bridgev2.BackfillMessage{
			archived("m0", "zero", live.Add(-3*time.Hour)),
			archived("m1", "one", live.Add(-2*time.Hour)),
		}, HasMore: false, AggressiveDeduplication: true},
	}}
	fb.login.Client = client
	// As the core configures Messenger: 25-message pages, no batch limit.
	fb.br.Config.Backfill.Queue.BatchSize = 25
	fb.br.Config.Backfill.Queue.MaxBatches = -1
	portal, err := fb.br.GetExistingPortalByKey(ctx, key)
	if err != nil || portal == nil {
		t.Fatalf("portal = %v, %v", portal, err)
	}
	if err := fb.br.DB.BackfillTask.EnsureExists(ctx, key, fb.login.ID); err != nil {
		t.Fatal(err)
	}
	page := func() {
		t.Helper()
		result := make(chan error, 1)
		manual := bridgev2.ManualBackfill{Source: fb.login, Portal: portal, DoneCallback: func(err error) { result <- err }}
		manual.Do(WithOlderHistory(ctx))
		select {
		case err := <-result:
			if err != nil {
				t.Fatal(err)
			}
		default:
			t.Fatal("the page did not complete")
		}
	}
	page()
	page()
	items, err := fb.st.ListItems(ctx, convID, 0, 20)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, it := range items {
		counts[it.Summary]++
	}
	if len(items) != 4 || counts["zero"] != 1 || counts["one"] != 1 || counts["two"] != 1 || counts["live three"] != 1 {
		t.Fatalf("items = %v", counts)
	}
	task, err := fb.br.DB.BackfillTask.GetNextForPortal(ctx, key, true)
	if err != nil || task == nil || !task.IsDone {
		t.Fatalf("task = %+v, %v", task, err)
	}
	after, _ := fb.st.GetConversation(ctx, convID)
	if after.UnreadCount != before.UnreadCount || after.LastActivityTS != before.LastActivityTS {
		t.Fatalf("restored history changed unread or activity: before %+v after %+v", before, after)
	}
	fb.sink.mu.Lock()
	defer fb.sink.mu.Unlock()
	notified := 0
	for _, n := range fb.sink.notified {
		if n {
			notified++
		}
	}
	if notified != 1 {
		t.Fatalf("restored history notified: %v", fb.sink.notified)
	}
}
