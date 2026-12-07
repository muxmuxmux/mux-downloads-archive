package api

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"most/core/portablebackup"
	"most/core/secrets"
	"most/core/store"
)

func TestArchiveTransferIntoOrdinaryViews(t *testing.T) {
	source, _ := newBareCore(t)
	source.secrets = secrets.NewMemory()
	target, _ := newBareCore(t)
	target.secrets = secrets.NewMemory()
	ctx := context.Background()

	const accountID = "whatsapp:fixture"
	if err := source.Store.UpsertAccount(ctx, &store.Account{ID: accountID, Network: "whatsapp", Kind: "chat", LoginID: "fixture-account"}); err != nil {
		t.Fatal(err)
	}
	conversation, _, err := source.Store.EnsureConversation(ctx, "fixture-group", accountID, "group")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := source.Store.InsertItem(ctx, &store.Item{
		AccountID: accountID, ConversationID: conversation, Kind: "message", NativeID: "fixture-message",
		TS: 1000, Summary: "Synthetic history",
	}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := source.Store.DB.Exec(`INSERT INTO most_person(id,display_name) VALUES(42,'Alice Example');
		INSERT INTO most_identity(id,network,native_id,display_name) VALUES(43,'email','alice@example.com','Alice Example');
		INSERT INTO most_person_identity(person_id,identity_id,source) VALUES(42,43,'fixture')`); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(t.TempDir(), "fixture.mux")
	var exported archiveTransferDigest
	if err := json.Unmarshal(call(t, source, "archive.current.export", map[string]any{"path": path}), &exported); err != nil || exported.Bytes == 0 {
		t.Fatalf("export receipt: %+v %v", exported, err)
	}
	call(t, source, "archive.current.verify_export", map[string]any{"path": path, "sha256": exported.SHA256, "bytes": exported.Bytes})

	var key struct {
		Key string `json:"encryption_key"`
	}
	if err := json.Unmarshal(call(t, source, "archive.key.reveal", nil), &key); err != nil || key.Key == "" {
		t.Fatal("missing explicit reveal result", err)
	}
	selection := portablebackup.UnifiedSelection{Categories: []string{"contacts", "history"}}
	profile, err := target.Store.CreateProfile(ctx, "Work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := target.Store.SetPref(ctx, "", "profile.active", profile.ID); err != nil {
		t.Fatal(err)
	}
	previewParams := archiveTransferParams{Path: path, Key: key.Key, Selection: selection, ProfileID: profile.ID}
	preview := func() archiveTransferPreview {
		t.Helper()
		var result archiveTransferPreview
		if err := json.Unmarshal(call(t, target, "archive.current.preview", previewParams), &result); err != nil {
			t.Fatal(err)
		}
		if result.SHA256 != exported.SHA256 || result.ProfileID != profile.ID || result.OwnOrigin ||
			result.Counts["accounts"] < 1 || result.Counts["contacts"] != 1 || result.Counts["history"] != 1 {
			t.Fatalf("unexpected preview: %+v", result)
		}
		return result
	}
	apply := func(review archiveTransferPreview) map[string]int64 {
		t.Helper()
		var result struct {
			Added map[string]int64 `json:"added"`
		}
		params := archiveTransferParams{Token: review.Token, SHA256: review.SHA256, ProfileID: review.ProfileID, Selection: review.Selection}
		if err := json.Unmarshal(call(t, target, "archive.current.apply", params), &result); err != nil {
			t.Fatal(err)
		}
		return result.Added
	}
	if counts := apply(preview()); counts["accounts"] < 1 || counts["history"] != 1 || counts["contacts"] != 1 {
		t.Fatalf("first apply: %v", counts)
	}
	if counts := apply(preview()); counts["accounts"] != 0 || counts["history"] != 0 || counts["contacts"] != 0 {
		t.Fatalf("repeat apply: %v", counts)
	}

	contacts, err := target.peopleDirectory(directoryQuery{ProfileID: profile.ID})
	if err != nil || len(contacts) != 1 || contacts[0].DisplayName != "Alice Example" || len(contacts[0].Reach) != 0 {
		t.Fatalf("ordinary contacts: %+v %v", contacts, err)
	}
	if contacts, err := target.peopleDirectory(directoryQuery{ProfileID: store.GlobalProfile}); err != nil || len(contacts) != 0 {
		t.Fatalf("contacts escaped profile: %+v %v", contacts, err)
	}
	threads, err := target.Store.ListThreads(ctx, store.HubFilter{ProfileID: profile.ID})
	if err != nil || len(threads) != 1 || !threads[0].ArchiveReadOnly {
		t.Fatalf("ordinary Inbox: %+v %v", threads, err)
	}
	if threads, err := target.Store.ListThreads(ctx, store.HubFilter{ProfileID: store.GlobalProfile}); err != nil || len(threads) != 0 {
		t.Fatalf("history escaped profile: %+v %v", threads, err)
	}
	items, err := target.Store.ChannelTimeline(ctx, threads[0].ConversationID, store.TimelineQuery{ArchiveProfile: profile.ID})
	if err != nil || len(items) != 1 || !items[0].ArchiveReadOnly || items[0].Summary != "Synthetic history" {
		t.Fatalf("ordinary history: %+v %v", items, err)
	}
	if _, err := target.sendText(threads[0].ConversationID, "not a send", ""); err == nil {
		t.Fatal("historical conversation accepted a send")
	}
	if accounts, err := target.Store.ListAccountsByNetwork(ctx, "whatsapp"); err != nil || len(accounts) != 0 {
		t.Fatalf("placeholder leaked into connector account store: %+v %v", accounts, err)
	}
	views, err := target.listAccountViews(ctx)
	var placeholder *AccountView
	for _, view := range views {
		if view.Network == "whatsapp" {
			placeholder = view
		}
	}
	if err != nil || placeholder == nil || !placeholder.ImportedPlaceholder || placeholder.BridgeID != "" || placeholder.LoginID != "" {
		t.Fatalf("account views: %+v %v", views, err)
	}

	// A later backup keeps the previous archive namespace without advertising
	// its view-only local IDs as fresh source history.
	reexport := filepath.Join(filepath.Dir(path), "second-device.mux")
	call(t, target, "archive.current.export", map[string]any{"path": reexport})

	// An independently authenticated self-origin archive can be skipped by a
	// scheduled importer even when the stored partner key does not open it.
	call(t, source, "archive.import_key.set", map[string]any{"encryption_key": strings.Repeat("A", 43)})
	var own archiveTransferPreview
	if err := json.Unmarshal(call(t, source, "archive.current.preview", archiveTransferParams{
		Path: path, UseStoredImportKey: true, ProfileID: store.GlobalProfile,
	}), &own); err != nil || !own.OwnOrigin {
		t.Fatalf("self-origin detection: %+v, %v", own.Counts, err)
	}
	call(t, source, "archive.current.discard", map[string]string{"token": own.Token})
	call(t, source, "archive.key.rotate", nil)
	retainedOldKey, err := source.handleArchiveTransfer("archive.current.preview", marshalTransfer(t, archiveTransferParams{
		Path: path, Key: key.Key, ProfileID: store.GlobalProfile,
	}))
	if err != nil || !retainedOldKey.(archiveTransferPreview).OwnOrigin {
		t.Fatalf("rotation changed signed origin or old-key readability: %v", err)
	}

	old := preview()
	if err := target.Store.SetPref(ctx, "", "profile.active", store.GlobalProfile); err != nil {
		t.Fatal(err)
	}
	_, err = target.handleArchiveTransfer("archive.current.apply", marshalTransfer(t, archiveTransferParams{
		Token: old.Token, SHA256: old.SHA256, ProfileID: old.ProfileID, Selection: old.Selection,
	}))
	if code := archiveErrorCode("archive.current.apply", err); code != "archive_wrong_profile" {
		t.Fatalf("profile switch error: %s (%v)", code, err)
	}

	if err := os.WriteFile(filepath.Join(filepath.Dir(path), "empty.mux"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = source.handleArchiveTransfer("archive.current.preview", marshalTransfer(t, archiveTransferParams{Path: filepath.Join(filepath.Dir(path), "empty.mux")}))
	if code := archiveErrorCode("archive.current.preview", err); code != "archive_empty" {
		t.Fatalf("empty file error: %s (%v)", code, err)
	}
	_, err = target.handleArchiveTransfer("archive.current.preview", marshalTransfer(t, archiveTransferParams{Path: path, Key: strings.Repeat("A", 43)}))
	if code := archiveErrorCode("archive.current.preview", err); code != "archive_wrong_key" {
		t.Fatalf("wrong key error: %s (%v)", code, err)
	}
}

func marshalTransfer(t *testing.T, params archiveTransferParams) json.RawMessage {
	t.Helper()
	encoded, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func TestArchiveExportPreflightErrorCodes(t *testing.T) {
	for err, want := range map[error]string{
		portablebackup.ErrUnifiedTooLarge:         "archive_too_large",
		portablebackup.ErrArchiveSettingsTooLarge: "archive_settings_too_large",
		portablebackup.ErrArchiveWorkspaceFull:    "archive_workspace_full",
		portablebackup.ErrArchiveIntegrity:        "archive_integrity",
	} {
		if got := archiveErrorCode("archive.current.export", err); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
