package api

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"testing"

	"most/core/store"
)

func incognitoFixture(t *testing.T, c *Core, account, native string) int64 {
	t.Helper()
	if err := c.Store.UpsertAccount(c.ctx, &store.Account{ID: account, Kind: "chat", Network: "telegram"}); err != nil {
		t.Fatal(err)
	}
	conv, _, err := c.Store.EnsureConversation(c.ctx, native, account, "dm")
	if err != nil {
		t.Fatal(err)
	}
	return conv
}

func TestStoryIncognitoPersistsAndDefaultsOff(t *testing.T) {
	c, _ := newBareCore(t)
	if c.privacyView()["story_incognito"] != false {
		t.Fatal("story Incognito should be off by default")
	}
	call(t, c, "settings.set_privacy", map[string]any{"story_incognito": true})
	copy := &Core{cfg: c.cfg}
	if err := copy.loadSettings(); err != nil || !copy.settings.StoryIncognito || copy.settings.Incognito {
		t.Fatalf("story Incognito did not persist independently: %v", err)
	}
	call(t, c, "settings.set_privacy", map[string]any{"story_incognito": false})
	copy.settings.StoryIncognito = false
	if err := copy.loadSettings(); err != nil || copy.settings.StoryIncognito {
		t.Fatalf("clearing story Incognito did not persist: %v", err)
	}
}

func TestStoryReceiptPolicyFailsClosedWithoutSavedPrivacy(t *testing.T) {
	c, _ := newBareCore(t)
	c.mu.Lock()
	c.storyPrivacyUnknown = true
	allowed := c.storyReceiptAllowedLocked(true)
	c.mu.Unlock()
	if allowed {
		t.Fatal("unreadable settings allowed a receipt")
	}
	call(t, c, "settings.set_privacy", map[string]any{"incognito": true, "story_incognito": true})
	if err := os.Mkdir(c.settingsPath()+".tmp", 0700); err != nil {
		t.Fatal(err)
	}
	off := false
	if err := c.setPrivacy(privacyParams{Incognito: &off, StoryIncognito: &off}); err == nil {
		t.Fatal("fixture save unexpectedly succeeded")
	}
	if got := c.privacyView(); got["incognito"] != true || got["story_incognito"] != true {
		t.Fatal("a failed save cleared the active privacy policy")
	}
}

func receiptFixtureItem(t *testing.T, c *Core, conv int64, account, native string, ts int64, mode string) *store.Item {
	t.Helper()
	item := &store.Item{AccountID: account, ConversationID: conv, Kind: "message", NativeID: native, TS: ts, Summary: "Fixture"}
	if mode != "" {
		item.FromMe = true
		item.SendStatus = mode
	}
	if inserted, err := c.Store.InsertItem(c.ctx, item, !item.FromMe); err != nil || !inserted {
		t.Fatalf("fixture did not insert: %v %v", inserted, err)
	}
	return item
}

func TestIncognitoLocalReadAndManualFlush(t *testing.T) {
	c, _ := newBareCore(t)
	const account = "telegram:fixture"
	conv := incognitoFixture(t, c, account, "!fixture:most.local")
	if err := c.setIncognito(true); err != nil {
		t.Fatal(err)
	}
	if err := c.setChatIncognito(conv, "", true); err != nil {
		t.Fatal(err)
	}
	var sent []string
	var failure error
	c.explicitReceipt = func(cv *store.Conversation, event string) error {
		if cv.AccountID != account || cv.ID != conv {
			t.Fatal("receipt crossed a route")
		}
		sent = append(sent, event)
		return failure
	}
	if err := c.sendReceiptNow(conv, ""); err == nil {
		t.Fatal("there is no covered receipt")
	}
	receiptFixtureItem(t, c, conv, account, "incoming-1", 10, "")
	if err := c.markRead(conv, true); err != nil {
		t.Fatal(err)
	}
	cv, _ := c.Store.GetConversation(c.ctx, conv)
	f, _ := c.features(conv)
	if len(sent) != 0 || cv.UnreadCount != 0 || f.SendTyping || !f.ReceiptPending || !f.ShowInIncognito {
		t.Fatalf("local read: unread=%d, sent=%v, features=%+v", cv.UnreadCount, sent, f)
	}
	if err := c.setIncognito(false); err != nil {
		t.Fatal(err)
	}
	// A provider can re-report the already covered item as unread during its next sync.
	if err := c.Store.SetConversationUnreadCount(c.ctx, conv, 1); err != nil {
		t.Fatal(err)
	}
	if err := c.markRead(conv, true); err != nil || len(sent) != 0 {
		t.Fatalf("toggle followed by a passive open flushed a covered receipt: %v, %v", sent, err)
	}
	if err := c.setIncognito(true); err != nil {
		t.Fatal(err)
	}
	receiptFixtureItem(t, c, conv, account, "newer-unseen", 20, "")
	failure = errors.New("fixture receipt failure")
	if err := c.sendReceiptNow(conv, ""); !errors.Is(err, failure) {
		t.Fatalf("manual failure was not reported: %v", err)
	}
	failure = nil
	if err := c.sendReceiptNow(conv, ""); err != nil {
		t.Fatal(err)
	}
	if err := c.sendReceiptNow(conv, ""); err == nil {
		t.Fatal("already sent receipt is still eligible")
	}
	cv, _ = c.Store.GetConversation(c.ctx, conv)
	f, _ = c.features(conv)
	if !reflect.DeepEqual(sent, []string{"incoming-1", "incoming-1"}) || cv.UnreadCount == 0 || f.ReceiptPending {
		t.Fatalf("covered manual flush: sent=%v, unread=%d, pending=%v", sent, cv.UnreadCount, f.ReceiptPending)
	}
}

func TestSuccessfulIncognitoPostSendsCoveredEarlierReceipts(t *testing.T) {
	c, _ := newBareCore(t)
	const account = "telegram:fixture"
	const other = "telegram:other"
	conv := incognitoFixture(t, c, account, "!fixture:most.local")
	otherConv := incognitoFixture(t, c, other, "!unrelated:most.local")
	if err := c.setIncognito(true); err != nil {
		t.Fatal(err)
	}
	var sent []string
	c.explicitReceipt = func(cv *store.Conversation, event string) error {
		if cv.AccountID != account || cv.ID != conv {
			t.Fatal("receipt crossed a route")
		}
		sent = append(sent, event)
		return nil
	}
	receiptFixtureItem(t, c, conv, account, "earlier", 10, "")
	receiptFixtureItem(t, c, otherConv, other, "other-account", 12, "")
	if err := c.markRead(conv, true); err != nil {
		t.Fatal(err)
	}
	post := receiptFixtureItem(t, c, conv, account, "post", 20, "pending")
	failed := receiptFixtureItem(t, c, conv, account, "failed", 25, "pending")
	receiptFixtureItem(t, c, conv, account, "after-post", 30, "")
	receiptFixtureItem(t, c, conv, account, "backfill-after-post", 15, "")
	checkStatus := func(native, status string, want bool) {
		t.Helper()
		id, confirmed, err := c.Store.SetItemSendStatusWithPost(c.ctx, native, status, "")
		if err != nil || confirmed != want || id != conv {
			t.Fatalf("%s %s: id=%d confirmed=%v err=%v", native, status, id, confirmed, err)
		}
		if confirmed {
			if err := c.receiptAfterPost(id, native); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := c.receiptAfterPost(conv, post.NativeID); err != nil || len(sent) != 0 {
		t.Fatalf("pending invoked a receipt: %v, %v", sent, err)
	}
	checkStatus(failed.NativeID, "failed", false)
	checkStatus(post.NativeID, "retrying", false)
	checkStatus(post.NativeID, "sent", true)
	checkStatus(post.NativeID, "delivered", false)
	if err := c.receiptAfterPost(conv, post.NativeID); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(sent, []string{"earlier"}) {
		t.Fatalf("receipt targeted later or unrelated data: %v", sent)
	}
	if err := c.setIncognito(false); err != nil {
		t.Fatal(err)
	}
	normal := receiptFixtureItem(t, c, conv, account, "normal-post", 40, "pending")
	checkStatus(normal.NativeID, "delivered", true)
	if !reflect.DeepEqual(sent, []string{"earlier", "after-post"}) {
		t.Fatalf("confirmed normal post did not release an earlier receipt: %v", sent)
	}
}

func TestInlineReplyDefersChatReceiptUntilProviderConfirmation(t *testing.T) {
	c, _ := newBareCore(t)
	const account = "telegram:fixture"
	conv := incognitoFixture(t, c, account, "!notification:most.local")
	receiptFixtureItem(t, c, conv, account, "incoming", 10, "")
	post := receiptFixtureItem(t, c, conv, account, "inline-reply", 20, "pending")
	var got []string
	c.explicitReceipt = func(_ *store.Conversation, event string) error { got = append(got, event); return nil }
	call(t, c, "channel.mark_read", map[string]any{"conversation_id": conv, "after_notification_reply": true})
	cv, _ := c.Store.GetConversation(c.ctx, conv)
	if cv.UnreadCount != 0 || len(got) != 0 {
		t.Fatalf("notification reply marked the pending chat read remotely: unread=%d, receipts=%v", cv.UnreadCount, got)
	}
	if _, confirmed, err := c.Store.SetItemSendStatusWithPost(c.ctx, post.NativeID, "sent", ""); err != nil || !confirmed {
		t.Fatalf("missing confirmation: %v %v", confirmed, err)
	}
	if err := c.receiptAfterPost(conv, post.NativeID); err != nil || !reflect.DeepEqual(got, []string{"incoming"}) {
		t.Fatalf("confirmed reply did not release the receipt: %v %v", got, err)
	}
}

func TestIncognitoPreservesHubRowsAndSearch(t *testing.T) {
	c, _ := newBareCore(t)
	const account = "telegram:fixture"
	first := incognitoFixture(t, c, account, "!marked:most.local")
	second := incognitoFixture(t, c, account, "!other:most.local")
	receiptFixtureItem(t, c, first, account, "first-content", 10, "")
	receiptFixtureItem(t, c, second, account, "second-content", 11, "")
	check := func() {
		t.Helper()
		// An old client may still send the obsolete filter. Neither endpoint changes its scope.
		raw := call(t, c, "hub.threads", map[string]any{"account_ids": []string{account}, "incognito_only": true})
		var rows []store.Thread
		if err := json.Unmarshal(raw, &rows); err != nil || len(rows) != 2 ||
			rows[0].ConversationID != second || rows[1].ConversationID != first {
			t.Fatalf("Incognito changed the Hub order or scope: %+v %v", rows, err)
		}
		raw = call(t, c, "search.query", map[string]any{"query": "Fixture", "scope": "hub",
			"rail": map[string]any{"account_ids": []string{account}, "incognito_only": true}})
		var result struct {
			Messages []struct {
				Item store.Item `json:"item"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(raw, &result); err != nil || len(result.Messages) != 2 {
			t.Fatalf("Incognito changed search visibility: %+v %v", result, err)
		}
	}
	check()
	if err := c.setIncognito(true); err != nil {
		t.Fatal(err)
	}
	check()
	if err := c.setChatIncognito(first, "", true); err != nil {
		t.Fatal(err)
	}
	if err := c.setIncognito(false); err != nil {
		t.Fatal(err)
	}
	check()
}

func TestPerChatIncognitoAppliesItsPrivacyWithGlobalOff(t *testing.T) {
	c, _ := newBareCore(t)
	const account = "telegram:fixture"
	selected := incognitoFixture(t, c, account, "!saved:most.local")
	other := incognitoFixture(t, c, account, "!other:most.local")
	if err := c.setChatIncognito(selected, "", true); err != nil {
		t.Fatal(err)
	}
	var sent []string
	c.explicitReceipt = func(_ *store.Conversation, native string) error {
		sent = append(sent, native)
		return nil
	}
	check := func(conv int64, active, saved bool) {
		t.Helper()
		f, err := c.features(conv)
		if err != nil || f.Incognito != active || f.ShowInIncognito != saved ||
			(f.ReceiptMode == "never") != active || f.SendTyping == active ||
			f.ReceiptBanner != active {
			t.Fatalf("unexpected effective privacy for %d: %+v %v", conv, f, err)
		}
	}
	check(selected, true, true)
	check(other, false, false)
	receiptFixtureItem(t, c, selected, account, "private-chat", 10, "")
	receiptFixtureItem(t, c, other, account, "normal-chat", 12, "")
	if err := c.markRead(selected, true); err != nil {
		t.Fatal(err)
	}
	if cv, _ := c.Store.GetConversation(c.ctx, selected); cv.UnreadCount != 0 || len(sent) != 0 {
		t.Fatalf("per-chat Incognito did not clear locally: %+v %v", cv, sent)
	}
	if err := c.setIncognito(true); err != nil {
		t.Fatal(err)
	}
	check(other, true, false)
	if err := c.markRead(other, true); err != nil {
		t.Fatal(err)
	}
	if err := c.setIncognito(false); err != nil {
		t.Fatal(err)
	}
	if err := c.setChatIncognito(selected, "", false); err != nil {
		t.Fatal(err)
	}
	check(selected, false, false)
	check(other, false, false)
	if len(sent) != 0 {
		t.Fatal("a mode switch emitted a receipt")
	}
	if err := c.sendReceiptNow(selected, ""); err != nil || !reflect.DeepEqual(sent, []string{"private-chat"}) {
		t.Fatalf("explicit receipt did not keep the exact saved anchor: %v %v", sent, err)
	}
}

func TestIncognitoControlsWithLegacySettingsAndScopedSelection(t *testing.T) {
	c, _ := newBareCore(t)
	if err := os.WriteFile(c.settingsPath(), []byte(`{"incognito":true,"receipt_mode":"manual","network_receipt_modes":{"telegram":"normal"},"typing_off":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := c.loadSettings(); err != nil {
		t.Fatal(err)
	}
	const account = "telegram:example"
	conv := incognitoFixture(t, c, account, "!fixture:most.local")
	other := incognitoFixture(t, c, "telegram:excluded", "!outside:most.local")
	receiptFixtureItem(t, c, conv, account, "one", 10, "")
	receiptFixtureItem(t, c, other, "telegram:excluded", "two", 11, "")
	view := c.settingsView()
	if view["incognito"] != true || view["suppress_read_receipts"] != true || view["suppress_typing_indicators"] != true || view["network_receipt_modes"] != nil {
		t.Fatalf("legacy controls were applied as overrides: %v", view)
	}
	profile, err := c.Store.CreateProfile(c.ctx, "Fixture", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Store.SetAccountMember(c.ctx, profile.ID, account, true); err != nil {
		t.Fatal(err)
	}
	if c.setChatIncognito(other, profile.ID, true) == nil || c.setChatIncognito(conv, profile.ID, true) != nil {
		t.Fatal("incognito selection did not honor profile membership")
	}
	if c.setChatIncognito(other, store.EverythingProfile, true) != nil {
		t.Fatal("selected chat could not be added to all profiles")
	}
	rows, err := c.reads.ListThreads(c.ctx, store.HubFilter{ProfileID: profile.ID})
	if err != nil || len(rows) != 1 || !reflect.DeepEqual(rows[0].IncognitoConversationIDs, []int64{conv}) {
		t.Fatalf("incognito row exposed out-of-profile chats: %+v %v", rows, err)
	}
	var p privacyParams
	if err := json.Unmarshal([]byte(`{"suppress_read_receipts":false,"suppress_typing_indicators":false,"receipt_banner":false}`), &p); err != nil {
		t.Fatal(err)
	}
	if err := c.setPrivacy(p); err != nil {
		t.Fatal(err)
	}
	if err := c.loadSettings(); err != nil {
		t.Fatal(err)
	}
	view = c.settingsView()
	if view["suppress_read_receipts"] != false || view["suppress_typing_indicators"] != false || view["receipt_banner"] != false {
		t.Fatalf("controls did not persist: %v", view)
	}
}
