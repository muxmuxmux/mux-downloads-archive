package androidsms

import (
	"context"
	"database/sql"
	"testing"

	_ "github.com/mattn/go-sqlite3"

	"most/core/store"
)

func TestSMSExactOverlapAndAmbiguity(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite3", "file:overlap?mode=memory&cache=shared&_foreign_keys=on")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	st := store.New(db)
	if err = st.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	if err = Enable(ctx, st); err != nil {
		t.Fatal(err)
	}
	if _, _, err = RefreshAccess(ctx, st, true, false); err != nil {
		t.Fatal(err)
	}
	const phone = "+16135550102"
	const account = "gmessages:fixture"
	_, native, err := Sync(ctx, st, "CA", []Row{
		{ID: 1, Date: 1000, Type: Inbox, Address: phone, Body: "First"},
		{ID: 2, Date: 2000, Type: Inbox, Address: phone, Body: "Repeated"},
		{ID: 3, Date: 2000, Type: Inbox, Address: phone, Body: "Repeated"},
		{ID: 4, Date: 3000, Type: Sent, Address: phone, Body: "Outgoing"},
	})
	if err != nil || len(native) != 4 {
		t.Fatalf("native rows: %v, %d", err, len(native))
	}
	if err = st.UpsertAccount(ctx, &store.Account{ID: account, Network: "gmessages", Kind: "chat", State: "CONNECTED"}); err != nil {
		t.Fatal(err)
	}
	identity, _, err := st.EnsureIdentity(ctx, "gmessages", "synthetic-peer", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = st.AddIdentityKey(ctx, identity, "phone", phone); err != nil {
		t.Fatal(err)
	}
	cv, _, err := st.EnsureConversation(ctx, "!fixture:most.local", account, "dm")
	if err != nil {
		t.Fatal(err)
	}
	if err = st.AddConversationIdentity(ctx, cv, identity); err != nil {
		t.Fatal(err)
	}
	check := func(nativeID, body string, ts int64, fromMe, shouldRemove bool) {
		t.Helper()
		i := &store.Item{AccountID: account, ConversationID: cv, Kind: "message", NativeID: nativeID, TS: ts, FromMe: fromMe,
			Payload: []byte(`{"msgtype":"m.text","body":"` + body + `"}`)}
		if _, err := st.InsertItem(ctx, i, false); err != nil {
			t.Fatal(err)
		}
		if removed, err := ReconcileOverlap(ctx, st, i.NativeID); err != nil || (removed != 0) != shouldRemove {
			t.Fatalf("overlap: removed=%d err=%v, expected removal %v", removed, err, shouldRemove)
		}
		if kept, err := st.ItemByNativeID(ctx, nativeID); err != nil || kept == nil {
			t.Fatal("original bridge item discarded")
		}
	}
	check("$exact", "First", 1000, false, true)
	check("$ambiguous", "Repeated", 2000, false, false)
	check("$wrong-direction", "Outgoing", 3000, false, false)
	check("$wrong-timestamp", "Outgoing", 3001, true, false)
}
