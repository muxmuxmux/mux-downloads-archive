package muxai

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	_ "github.com/mattn/go-sqlite3"

	"most/core/store"
)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "most.db")+"?_foreign_keys=on&_txlock=immediate&_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s := store.New(db)
	if err = s.Upgrade(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestHistoryRoundTripsThroughTheStore(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	conv, err := EnsureHost(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := EnsureHost(ctx, st); again != conv {
		t.Fatal("a second conversation was created")
	}
	h := &History{Store: st, ConvID: conv}
	m := newMockAPI(t,
		reply{calls: []scriptedCall{{"c1", "mux__echo", `{"text":"ping"}`}}, model: "m1"},
		reply{text: "pong", model: "m1"})
	u := Item{ID: newID("u_"), Kind: KindUser, Trust: TrustUserInstruction, Text: "echo ping"}
	if err := h.Append(ctx, u); err != nil {
		t.Fatal(err)
	}
	res := newTurn(adapters(m)["responses"], h, &fakeRegistry{t: t}, "echo ping").Run(ctx)
	if res.Status != StatusCompleted {
		t.Fatal(res.Status, res.Err)
	}
	items, err := h.Items(ctx)
	if err != nil {
		t.Fatal(err)
	}
	kinds := ""
	for _, it := range items {
		kinds += string(it.Kind) + ","
	}
	if kinds != "user,tool_call,tool_result,assistant," {
		t.Fatalf("history %s", kinds)
	}
	if items[3].Model != "m1" || items[0].Trust != TrustUserInstruction {
		t.Fatalf("attribution lost: %+v", items[3])
	}
	c, _ := st.GetConversation(ctx, conv)
	if c.Network != Network || c.Title != Title {
		t.Fatalf("conversation %+v", c)
	}
}

func hostNames(t *testing.T, st *store.Store) (account, conversation string) {
	t.Helper()
	ctx := context.Background()
	if err := st.DB.QueryRowContext(ctx, `SELECT remote_name FROM most_account WHERE id = ?`, HostAccountID).Scan(&account); err != nil {
		t.Fatal(err)
	}
	if err := st.DB.QueryRowContext(ctx, `SELECT title FROM most_conversation WHERE native_id = ?`, ConversationNativeID).Scan(&conversation); err != nil {
		t.Fatal(err)
	}
	return account, conversation
}

func TestEnsureHostNamesTheContactAndChatMux(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	if Title != "mux" {
		t.Fatalf("Title = %q", Title)
	}
	if _, err := EnsureHost(ctx, st); err != nil {
		t.Fatal(err)
	}
	if a, c := hostNames(t, st); a != "mux" || c != "mux" {
		t.Fatalf("account %q, conversation %q", a, c)
	}
}

func TestEnsureHostRenamesTheEarlierName(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	// A Store written by an earlier version: account and conversation both carry the old name.
	if err := st.UpsertAccount(ctx, &store.Account{ID: HostAccountID, Kind: Network, Network: Network,
		RemoteName: "Mux AI", State: "CONNECTED"}); err != nil {
		t.Fatal(err)
	}
	conv, _, err := st.EnsureConversation(ctx, ConversationNativeID, HostAccountID, "dm")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetConversationTitle(ctx, conv, "Mux AI"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := RenameLegacyTitle(ctx, st); err != nil {
			t.Fatal(err)
		}
		if a, c := hostNames(t, st); a != "mux" || c != "mux" {
			t.Fatalf("run %d: account %q, conversation %q", i, a, c)
		}
	}
	if again, err := EnsureHost(ctx, st); err != nil || again != conv {
		t.Fatalf("EnsureHost = %d, %v; want %d", again, err, conv)
	}

	// A title the user chose stays.
	if err := st.SetConversationTitle(ctx, conv, "Assistant"); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureHost(ctx, st); err != nil {
		t.Fatal(err)
	}
	if _, c := hostNames(t, st); c != "Assistant" {
		t.Fatalf("user title replaced: %q", c)
	}
}
