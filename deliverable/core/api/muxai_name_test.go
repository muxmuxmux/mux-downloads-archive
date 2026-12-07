package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "github.com/mattn/go-sqlite3"

	"most/core/muxai"
	"most/core/store"
)

// The assistant's visible name is "mux" (mux-ai.md "Name").

func muxAIHostNames(t *testing.T, c *Core) (account, conversation string) {
	t.Helper()
	ctx := context.Background()
	if err := c.Store.DB.QueryRowContext(ctx, `SELECT remote_name FROM most_account WHERE id = ?`, muxai.HostAccountID).Scan(&account); err != nil {
		t.Fatal(err)
	}
	if err := c.Store.DB.QueryRowContext(ctx, `SELECT title FROM most_conversation WHERE native_id = ?`, muxai.ConversationNativeID).Scan(&conversation); err != nil {
		t.Fatal(err)
	}
	return account, conversation
}

func TestMuxAIOpenNamesTheChatAndContactMux(t *testing.T) {
	c, _ := newBareCore(t)
	var opened struct {
		ConversationID int64 `json:"conversation_id"`
	}
	_ = json.Unmarshal(call(t, c, "muxai.open", nil), &opened)
	if opened.ConversationID == 0 {
		t.Fatal("no conversation")
	}
	if a, conv := muxAIHostNames(t, c); a != "mux" || conv != "mux" {
		t.Fatalf("account %q, conversation %q", a, conv)
	}
	if info := c.muxAINetworkInfo(); info.DisplayName != "mux" {
		t.Fatalf("network display name %q", info.DisplayName)
	}
}

func TestMuxAIInstructionsNameMux(t *testing.T) {
	if !strings.HasPrefix(muxAIInstructions, "You are mux, ") || strings.Contains(muxAIInstructions, "Mux AI") {
		t.Fatalf("instructions start %q", muxAIInstructions[:40])
	}
}

func TestCoreRenamesTheEarlierAssistantNameOnOpen(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	// A Store written by an earlier version, before Core opens it.
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(dir, "most.db")+"?_foreign_keys=on&_txlock=immediate&_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	st := store.New(db)
	if err := st.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertAccount(ctx, &store.Account{ID: muxai.HostAccountID, Kind: muxai.Network, Network: muxai.Network,
		RemoteName: "Mux AI", State: "CONNECTED"}); err != nil {
		t.Fatal(err)
	}
	conv, _, err := st.EnsureConversation(ctx, muxai.ConversationNativeID, muxai.HostAccountID, "dm")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetConversationTitle(ctx, conv, "Mux AI"); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	c, err := New(Config{DataDir: dir, LogLevel: "warn", Networks: []string{"none"}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Shutdown()
	// Renamed before anything opens the assistant's chat.
	if a, title := muxAIHostNames(t, c); a != "mux" || title != "mux" {
		t.Fatalf("account %q, conversation %q", a, title)
	}
}

// The instructions send the model straight to the action tools and make it report the tool's real
// outcome (mux-ai.md "Tools and approvals").
func TestMuxAIInstructionsUseDirectActionTools(t *testing.T) {
	for _, want := range []string{"call the matching action tool directly", "mux.send_message",
		"Say a message was sent only when the result says it was sent"} {
		if !strings.Contains(muxAIInstructions, want) {
			t.Fatalf("instructions miss %q", want)
		}
	}
	for _, old := range []string{"review tool", "normal send review", "you never send anything yourself"} {
		if strings.Contains(muxAIInstructions, old) {
			t.Fatalf("instructions still say %q", old)
		}
	}
}
