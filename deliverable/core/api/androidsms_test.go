package api

import (
	"encoding/json"
	"testing"

	"most/core/sources/androidsms"
	"most/core/store"
)

func TestAndroidSMSRequiresOptInAndPausesForGoogleMessages(t *testing.T) {
	c, events := newBareCore(t)
	status := func(method string, p map[string]any) androidsms.Status {
		t.Helper()
		var s androidsms.Status
		if err := json.Unmarshal(call(t, c, method, p), &s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	access := func(enable, grant bool) androidsms.Status {
		return status("sms.access", map[string]any{"enable": enable, "granted": grant})
	}
	now := c.now().UnixMilli()
	rows := []androidsms.Row{
		{ID: 4, Type: androidsms.Inbox, Date: now, Address: "+16135550102", Body: "Hello from Alice"},
		{ID: 5, Type: androidsms.Sent, Date: now + 1, Address: "+16135550102", Body: "Hi Alice"},
		{ID: 6, Type: androidsms.Inbox, Date: now + 2, Address: "EXAMPLE", Body: "Example update"},
		{ID: 7, Type: 3, Date: now + 3, Address: "+16135550102", Body: "Draft"},
	}
	sync := func() androidsms.Status {
		return status("sms.sync", map[string]any{"region": "CA", "rows": rows})
	}
	if s := access(true, false); s.Enabled || s.Active {
		t.Fatalf("denied permission enabled SMS: %+v", s)
	}
	if s := sync(); s.AfterID != 0 {
		t.Fatalf("SMS without permission was imported: %+v", s)
	}
	bridge := &store.Account{ID: "gmessages:fixture", Network: "gmessages", Kind: "chat", State: "BACKFILLING"}
	if err := c.Store.UpsertAccount(c.ctx, bridge); err != nil {
		t.Fatal(err)
	}
	if s := access(true, true); s.Active || s.State != androidsms.Standby {
		t.Fatalf("SMS read while Google Messages is backfilling: %+v", s)
	}
	if s := sync(); s.AfterID != 0 {
		t.Fatalf("paused source advanced its cursor: %+v", s)
	}
	if _, err := c.Store.SetAccountState(c.ctx, bridge.ID, "TRANSIENT_DISCONNECT", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if s := access(false, true); !s.Enabled || !s.Active {
		t.Fatalf("fallback inactive after Google Messages disconnected: %+v", s)
	}
	if s := sync(); s.AfterID != 7 {
		t.Fatalf("cursor did not advance: %+v", s)
	}
	sync()
	var total, sent int
	err := c.Store.DB.QueryRowContext(c.ctx, `SELECT COUNT(*), SUM(from_me) FROM most_item WHERE account_id = ?`,
		androidsms.AccountID).Scan(&total, &sent)
	if err != nil || total != 3 || sent != 1 {
		t.Fatalf("provider rows: total=%d sent=%d err=%v", total, sent, err)
	}
	for _, e := range events() {
		if e["type"] == "item.added" && e["notify"] != false {
			t.Fatal("imported SMS sent a duplicate notification")
		}
	}
	id, _, err := c.Store.ConversationIDByNativeID(c.ctx, "androidsms/thread/+16135550102")
	if err != nil || id == 0 {
		t.Fatal("normalized SMS channel missing")
	}
	features, err := c.features(id)
	if err != nil || features.Chat || features.OpenURL != "smsto:+16135550102" {
		t.Fatalf("native send escaped external compose: %+v, %v", features, err)
	}
	if s := access(false, false); s.Active || s.State != "ACCESS_OFF" {
		t.Fatalf("revocation did not stop the reader: %+v", s)
	}
	if err := c.removeAccount(androidsms.AccountID); err != nil {
		t.Fatal(err)
	}
	if s := access(false, true); s.Enabled || s.Active {
		t.Fatalf("app resumed forgotten SMS: %+v", s)
	}
}

func TestAndroidSMSImportsRowsThatBecomeSentBehindTheCursor(t *testing.T) {
	c, _ := newBareCore(t)
	call(t, c, "sms.access", map[string]any{"enable": true, "granted": true})
	now := c.now().UnixMilli()
	row := func(id int64, rowType int) androidsms.Row {
		return androidsms.Row{ID: id, Type: rowType, Date: now + id, Address: "+16135550110", Body: "Fictional SMS"}
	}
	sync := func(scan *androidsms.ScanPage, rows ...androidsms.Row) androidsms.Status {
		t.Helper()
		var s androidsms.Status
		if err := json.Unmarshal(call(t, c, "sms.sync", map[string]any{"region": "CA", "rows": rows, "scan": scan}), &s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	if s := sync(nil, row(12, androidsms.Inbox)); s.AfterID != 12 || s.Scan != nil {
		t.Fatalf("legacy cursor: %+v", s)
	}
	legacy := &androidsms.ScanPage{Through: 12, Waiting: []int64{10, 11}}
	if s := sync(legacy, row(12, androidsms.Inbox)); s.Scan == nil || len(s.Scan.Waiting) != 2 {
		t.Fatalf("provider replay did not retain unfinished rows: %+v", s.Scan)
	}
	newer := &androidsms.ScanPage{Base: 12, Through: 14}
	sync(newer, row(14, androidsms.Inbox))
	sync(newer, row(14, androidsms.Inbox))
	finished := &androidsms.ScanPage{Base: 14, Through: 14, Recheck: []int64{10, 11}}
	if s := sync(finished, row(10, androidsms.Sent)); s.Scan == nil || s.Scan.Through != 14 || len(s.Scan.Waiting) != 0 {
		t.Fatalf("late sent/deleted recheck did not settle: %+v", s.Scan)
	}
	var total, sent int
	err := c.Store.DB.QueryRowContext(c.ctx, `SELECT COUNT(*), SUM(from_me) FROM most_item WHERE account_id = ?`, androidsms.AccountID).Scan(&total, &sent)
	if err != nil || total != 3 || sent != 1 {
		t.Fatalf("legacy and new scans must deduplicate and import the late sent row: total=%d sent=%d err=%v", total, sent, err)
	}
}
