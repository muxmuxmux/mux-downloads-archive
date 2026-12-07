package api

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"

	"most/core/store"
)

type presenceCalls struct {
	mu         sync.Mutex
	sends      []bool
	subscribes [][]string
}

func (p *presenceCalls) take() ([]bool, [][]string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s, sub := p.sends, p.subscribes
	p.sends, p.subscribes = nil, nil
	return s, sub
}

func withPresence(c *Core, incognito, visible bool) {
	c.mu.Lock()
	c.settings.Incognito = incognito
	c.mu.Unlock()
	c.github.mu.Lock()
	c.github.foreground = visible
	c.github.mu.Unlock()
}

// TestWhatsAppOwnPresenceFollowsTheGate covers safety.md "Incognito and presence": available
// only in the foreground outside Incognito, unavailable otherwise, bounded subscriptions.
func TestWhatsAppOwnPresenceFollowsTheGate(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := context.Background()
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: "whatsapp:w", Kind: "chat", Network: "whatsapp", State: "CONNECTED"}); err != nil {
		t.Fatal(err)
	}
	ident, _, err := c.Store.EnsureIdentity(ctx, "whatsapp", "16135550101", "")
	if err != nil {
		t.Fatal(err)
	}
	conv, _, err := c.Store.EnsureConversation(ctx, "!dm-alice:most.local", "whatsapp:w", "dm")
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Store.AddConversationIdentity(ctx, conv, ident); err != nil {
		t.Fatal(err)
	}
	calls := &presenceCalls{}
	c.waPresenceLogin = func(*store.Account) (*bridgev2.UserLogin, error) {
		return &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: "w"}}, nil
	}
	c.waPresenceSend = func(_ context.Context, _ *bridgev2.UserLogin, available bool) error {
		calls.mu.Lock()
		calls.sends = append(calls.sends, available)
		calls.mu.Unlock()
		return nil
	}
	c.waPresenceSubscribe = func(_ context.Context, _ *bridgev2.UserLogin, ids []string) (int, error) {
		calls.mu.Lock()
		calls.subscribes = append(calls.subscribes, ids)
		calls.mu.Unlock()
		return len(ids), nil
	}
	expect := func(step string, sends []bool, subscribes int) {
		t.Helper()
		gotSends, gotSubs := calls.take()
		if len(gotSends) != len(sends) || len(gotSubs) != subscribes {
			t.Fatalf("%s: sends %v, subscribes %v", step, gotSends, gotSubs)
		}
		for i := range sends {
			if gotSends[i] != sends[i] {
				t.Fatalf("%s: sends %v, want %v", step, gotSends, sends)
			}
		}
	}

	withPresence(c, false, false)
	c.syncOwnPresence("")
	expect("background", nil, 0)

	withPresence(c, false, true)
	c.syncOwnPresence("")
	expect("foreground", []bool{true}, 1)
	c.syncOwnPresence("")
	expect("foreground again within the spacing", nil, 0)

	withPresence(c, true, true)
	c.syncOwnPresence("")
	expect("Incognito on", []bool{false}, 0)
	c.syncOwnPresence("whatsapp:w")
	expect("reconnect in Incognito", nil, 0)

	withPresence(c, false, true)
	c.syncOwnPresence("whatsapp:w")
	expect("reconnect after Incognito", []bool{true}, 1)

	withPresence(c, false, false)
	c.syncOwnPresence("")
	expect("background again", []bool{false}, 0)
}

// TestIncognitoWithholdsReceiptsAndTypingAtTheGate covers the receipt and typing exits.
func TestIncognitoWithholdsReceiptsAndTypingAtTheGate(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := context.Background()
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: "whatsapp:w", Kind: "chat", Network: "whatsapp"}); err != nil {
		t.Fatal(err)
	}
	id, _, err := c.Store.EnsureConversation(ctx, "!dm-bob:most.local", "whatsapp:w", "dm")
	if err != nil {
		t.Fatal(err)
	}
	conv, err := c.Store.GetConversation(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.setIncognito(true); err != nil {
		t.Fatal(err)
	}
	if err := c.dispatchReadReceipt(conv, store.ReceiptPosition{ID: 1, NativeID: "$e"}, false); !errors.Is(err, errIncognitoWithheld) {
		t.Fatalf("an automatic receipt passed the gate in Incognito: %v", err)
	}
	if err := c.dispatchReadReceipt(conv, store.ReceiptPosition{ID: 1, NativeID: "$e"}, true); errors.Is(err, errIncognitoWithheld) {
		t.Fatal("Send receipts now was withheld")
	}
	f, err := c.features(id)
	if err != nil || f.SendTyping || f.ReceiptMode != string(ModeNever) {
		t.Fatalf("Incognito features = %+v, %v", f, err)
	}
	if c.storyReceiptAllowedLocked(true) {
		t.Fatal("an automatic story receipt passed in Incognito")
	}
	if err := c.setIncognito(false); err != nil {
		t.Fatal(err)
	}
	if f, err := c.features(id); err != nil || !f.SendTyping || f.ReceiptMode != string(ModeNormal) {
		t.Fatalf("normal features = %+v, %v", f, err)
	}
}

// TestOnlyGatedPathsSendPresence fails when connector or core code sends the user's presence
// outside the gated functions (networks.md "Adding a network").
func TestOnlyGatedPathsSendPresence(t *testing.T) {
	allowed := map[string]bool{
		"networks/whatsapp.go":      true, // WhatsAppSendPresence, WhatsAppSubscribePresence
		"api/presence_whatsapp.go":  true, // syncOwnPresence asks presence.MayBroadcast
		"networks/matrix/client.go": true, // sync sets presence offline, never online
		"networks/reddit/client.go": true, // sync sets presence offline, never online
	}
	send := regexp.MustCompile(`\.(SendPresence|SubscribePresence|SetPresence|SendChatPresence|UpdateStatus)\b|OwnPresence\.WhatsApp(Send|Subscribe)\b|waPresenceSend\(`)
	for _, dir := range []string{".."} {
		err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			rel, _ := filepath.Rel("..", path)
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if send.Match(raw) && !allowed[filepath.ToSlash(rel)] && rel != filepath.Join("networks", "networks.go") {
				t.Errorf("%s sends presence outside the gated paths; ask presence.MayBroadcast and list it here", rel)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
