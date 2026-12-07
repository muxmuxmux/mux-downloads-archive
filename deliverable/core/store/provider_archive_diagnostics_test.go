package store

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/rs/zerolog"
)

func TestProviderArchiveDiagnosticsReceiptBranchesAndAllowlistedFields(t *testing.T) {
	var output bytes.Buffer
	logger := zerolog.New(&output)
	ctx := logger.WithContext(t.Context())
	s := openTest(t)
	owner := "messenger:private-fixture-owner"
	if err := s.UpsertAccount(ctx, &Account{ID: owner, Network: "messenger", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AcceptFileExport(ctx, owner); err != nil {
		t.Fatal(err)
	}
	receipt := MetaArchiveReceipt{Key: strings.Repeat("a", 64), ContentDigest: strings.Repeat("b", 64)}
	entries := []DirectoryEntry{{Network: FacebookExportNetwork, NativeID: "private-fixture-id", Name: "Private Fixture Name", Relation: "friend"}}
	for _, expected := range []string{"new", "duplicate", "rejected"} {
		output.Reset()
		if expected == "rejected" {
			receipt.ContentDigest = strings.Repeat("c", 64)
		}
		_, _, err := s.ApplyReadyMetaArchive(ctx, owner, entries, receipt, true)
		if (err != nil) != (expected == "rejected") {
			t.Fatalf("unexpected outcome for %s", expected)
		}
		lines := strings.Split(strings.TrimSpace(output.String()), "\n")
		if len(lines) != 2 {
			t.Fatalf("expected two diagnostic events, got %d", len(lines))
		}
		for index, line := range lines {
			var event map[string]any
			if err := json.Unmarshal([]byte(line), &event); err != nil {
				t.Fatal(err)
			}
			for key := range event {
				switch key {
				case "level", "stage", "result", "receipt", "records", "message":
				default:
					t.Fatalf("unapproved diagnostic field: %s", key)
				}
			}
			if index == 0 && event["stage"] != "store_start" {
				t.Fatal("missing start")
			}
			if index == 1 && (event["stage"] != "store_result" || event["receipt"] != expected) {
				t.Fatalf("wrong receipt branch: %v", event)
			}
		}
		for _, private := range []string{owner, entries[0].NativeID, entries[0].Name, receipt.Key, receipt.ContentDigest} {
			if strings.Contains(output.String(), private) {
				t.Fatal("private fixture value leaked")
			}
		}
	}
}
