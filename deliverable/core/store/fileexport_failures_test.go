package store

import "testing"

func TestProviderFetchAndCollectionFailuresRemainDurableWithoutCompletion(t *testing.T) {
	for _, detail := range []string{"provider_error", "collection"} {
		t.Run(detail, func(t *testing.T) {
			s := openTest(t)
			ctx := t.Context()
			owner := "linkedin:fixture-failure"
			if err := s.UpsertAccount(ctx, &Account{ID: owner, Network: "linkedin", Kind: "chat"}); err != nil {
				t.Fatal(err)
			}
			if _, err := s.AcceptFileExport(ctx, owner); err != nil {
				t.Fatal(err)
			}
			if _, err := s.SetFileExportProgress(ctx, owner, FileExportError, "", detail); err != nil {
				t.Fatal(err)
			}
			status, err := s.FileImportStatus(ctx, FileImportAccountID(owner))
			if err != nil || status.ExportDetail != detail || status.ExportIssue != FileExportError || status.ExportState == FileExportComplete {
				t.Fatalf("failure not retained: %+v %v", status, err)
			}
			if history, err := s.FileArchiveHistory(ctx, owner); err != nil || len(history) != 0 {
				t.Fatalf("failure created a receipt: %+v %v", history, err)
			}
		})
	}
}
