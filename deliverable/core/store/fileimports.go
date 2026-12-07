package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/rs/zerolog"
)

const (
	LinkedInExportNetwork  = "linkedinexport"
	FacebookExportNetwork  = "fbexport"
	InstagramExportNetwork = "igexport"
)

func FileImportAccountID(owner string) string { return "file-import/" + owner }

// FileImportStatus describes the last complete import owned by one account.
type FileImportStatus struct {
	People           int                   `json:"people"`
	Messages         int                   `json:"messages,omitempty"`
	Invitations      int                   `json:"invitations,omitempty"`
	At               int64                 `json:"at"`
	ExportState      FileExportState       `json:"export_state,omitempty"`
	ExportIssue      FileExportState       `json:"export_issue,omitempty"`
	ExportDetail     string                `json:"export_detail,omitempty"`
	ExportArchiveKey string                `json:"export_archive_key,omitempty"`
	FolderIssue      FileExportFolderIssue `json:"folder_issue,omitempty"`
	// SkippedRows and SkippedSections describe the last LinkedIn archive import.
	// Sections are fixed lowercase file names joined by commas.
	SkippedRows     int    `json:"skipped_rows,omitempty"`
	SkippedSections string `json:"skipped_sections,omitempty"`
	// Match is the outcome of the import's matching step (data-exports.md "Matching after an
	// import"), or nil before it ran.
	Match *ImportMatch `json:"match,omitempty"`
}

// ImportMatch counts an import's records by how they matched the user's other contacts.
type ImportMatch struct {
	Joined    int `json:"joined"`
	Suggested int `json:"suggested"`
	Unmatched int `json:"unmatched"`
}

// SetFileImportMatch records the matching step's counts on an owner's import status.
func (s *Store) SetFileImportMatch(ctx context.Context, owner string, match ImportMatch) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	id := FileImportAccountID(owner)
	status, err := loadFileImportStatus(ctx, tx, id)
	if err != nil {
		return err
	}
	status.Match = &match
	if err = writeFileImportStatus(ctx, tx, id, status); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) FileImportStatus(ctx context.Context, id string) (FileImportStatus, error) {
	return loadFileImportStatus(ctx, s.queryer(), id)
}

func loadFileImportStatus(ctx context.Context, q readQueryer, id string) (FileImportStatus, error) {
	var status FileImportStatus
	var raw string
	err := q.QueryRowContext(ctx, `SELECT value FROM most_source_state WHERE account_id = ? AND key = 'file_import'`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return status, nil
	}
	if err != nil {
		return status, err
	}
	err = json.Unmarshal([]byte(raw), &status)
	return status, err
}

func writeFileImportStatus(ctx context.Context, tx *sql.Tx, id string, status FileImportStatus) error {
	raw, _ := json.Marshal(status)
	_, err := tx.ExecContext(ctx, `INSERT INTO most_source_state (account_id, key, value) VALUES (?, 'file_import', ?)
		ON CONFLICT (account_id, key) DO UPDATE SET value = excluded.value`, id, string(raw))
	return err
}

// ReplaceFileImport swaps one owner's complete file import in a single transaction. File import
// identities belong to that owner alone, so the export can replace their names, keys and extras.
func (s *Store) ReplaceFileImport(ctx context.Context, owner string, entries []DirectoryEntry) (FileImportStatus, error) {
	status, _, err := s.applyFileImport(ctx, owner, entries, nil, nil, nil, nil, false)
	return status, err
}

// MergeMetaFileImport adds a date-limited export to an accepted Facebook or Instagram import.
func (s *Store) MergeMetaFileImport(ctx context.Context, owner string, entries []DirectoryEntry) (FileImportStatus, error) {
	if entries == nil {
		return FileImportStatus{}, errors.New("Select a parsed monthly archive")
	}
	status, _, err := s.applyFileImport(ctx, owner, entries, nil, nil, nil, nil, true)
	return status, err
}

type MetaArchiveReceipt struct {
	Key, ContentDigest            string
	CollectionKey, ManifestDigest string
	PartIndex, PartCount          int
}

func (s *Store) ApplyReadyMetaArchive(ctx context.Context, owner string, entries []DirectoryEntry, receipt MetaArchiveReceipt,
	incremental bool) (FileImportStatus, bool, error) {
	if entries == nil || (!validLinkedInDigest(receipt.Key) && receipt.CollectionKey == "") || !validLinkedInDigest(receipt.ContentDigest) {
		return FileImportStatus{}, false, errors.New("Select a verified Meta archive")
	}
	return s.applyFileImport(ctx, owner, entries, nil, nil, nil, &receipt, incremental)
}

func (s *Store) applyFileImport(ctx context.Context, owner string, entries []DirectoryEntry,
	history map[string][]LinkedInArchiveEntry, matches map[string]int64, receipt *LinkedInArchiveReceipt,
	metaReceipt *MetaArchiveReceipt, incremental bool) (resultStatus FileImportStatus, resultChanged bool, resultErr error) {
	receiptResult := ""
	if receipt != nil || metaReceipt != nil {
		zerolog.Ctx(ctx).Info().Str("stage", "store_start").Int("records", len(entries)).Msg("Provider archive")
		defer func() {
			result := "committed"
			if resultErr != nil {
				result = "error"
			}
			event := zerolog.Ctx(ctx).Info().Str("stage", "store_result").Str("result", result)
			if receiptResult != "" {
				event.Str("receipt", receiptResult)
			}
			event.Msg("Provider archive")
		}()
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return FileImportStatus{}, false, err
	}
	defer func() { _ = tx.Rollback() }()

	id := FileImportAccountID(owner)
	if entries == nil && (owner == LinkedInExportNetwork+":device" || owner == FacebookExportNetwork+":device") {
		id = owner
	}
	var network string
	err = tx.QueryRowContext(ctx, `SELECT network FROM most_account WHERE id = ?`, owner).Scan(&network)
	if errors.Is(err, sql.ErrNoRows) {
		return FileImportStatus{}, false, errors.New("This account is no longer on this device")
	}
	if err != nil {
		return FileImportStatus{}, false, err
	}
	if (history != nil || receipt != nil) && network != "linkedin" {
		return FileImportStatus{}, false, errors.New("Pick a LinkedIn account for this archive")
	}

	forget := entries == nil && history == nil
	status := FileImportStatus{}
	if !forget {
		if status, err = loadFileImportStatus(ctx, tx, id); err != nil {
			return FileImportStatus{}, false, err
		}
	}
	incoming := entries
	if metaReceipt != nil {
		if (network != "messenger" && network != "instagram") || status.ExportState == "" {
			return FileImportStatus{}, false, errors.New("Accept this Meta export setup first")
		}
		if metaReceipt.CollectionKey != "" {
			if !incremental {
				return FileImportStatus{}, false, errors.New("Archive parts must preserve earlier imports")
			}
			collection, err := metaCollectionRow(ctx, tx, id, metaReceipt)
			if err != nil {
				return FileImportStatus{}, false, err
			}
			for _, previous := range collection.Parts {
				if previous.Index != metaReceipt.PartIndex && previous.ImportedAt > 0 && previous.ContentDigest == metaReceipt.ContentDigest {
					receiptResult = "rejected"
					return FileImportStatus{}, false, ErrMetaArchiveCollection
				}
			}
			part := collection.Parts[metaReceipt.PartIndex-1]
			if part.ImportedAt > 0 {
				if part.ContentDigest != metaReceipt.ContentDigest {
					receiptResult = "rejected"
					return FileImportStatus{}, false, ErrMetaArchiveCollection
				}
				receiptResult = "duplicate"
				return status, false, tx.Commit()
			}
		} else {
			previous, err := archiveHistoryRow(ctx, tx, id, metaReceipt.Key)
			if err != nil {
				return FileImportStatus{}, false, err
			}
			if previous.ImportedAt > 0 {
				if previous.ContentDigest != metaReceipt.ContentDigest {
					receiptResult = "rejected"
					return FileImportStatus{}, false, errors.New("The verified provider archive content changed")
				}
				status.ExportState, status.ExportIssue, status.ExportDetail, status.ExportArchiveKey = FileExportComplete, "", "", ""
				if err = writeFileImportStatus(ctx, tx, id, status); err != nil {
					return FileImportStatus{}, false, err
				}
				receiptResult = "duplicate"
				return status, true, tx.Commit()
			}
		}
	}
	if incremental {
		if (network != "messenger" && network != "instagram") || status.ExportState == "" {
			return FileImportStatus{}, false, errors.New("Accept export setup for this Facebook or Instagram account first")
		}
		if network == "instagram" {
			entries, err = mergeInstagramFileRelations(ctx, tx, id, entries)
			if err != nil {
				return FileImportStatus{}, false, err
			}
		}
	}
	if receipt != nil && receipt.KeepWaiting && (receipt.ArchiveKey == "" || status.ExportState != FileExportWaiting) {
		return FileImportStatus{}, false, errors.New("A partial export requires an accepted LinkedIn archive")
	}
	if receipt != nil {
		duplicate, err := receipt.record(ctx, tx, id)
		if err != nil {
			return FileImportStatus{}, false, err
		}
		if duplicate {
			receiptResult = "duplicate"
			// Equal content can give an existing import a newly verified provider key.
			was := status
			if receipt.ArchiveKey != "" && !receipt.KeepWaiting && status.ExportState != "" {
				status.ExportState, status.ExportIssue = FileExportComplete, ""
				status.ExportDetail = ""
				status.ExportArchiveKey = ""
				if status != was {
					if err = writeFileImportStatus(ctx, tx, id, status); err != nil {
						return FileImportStatus{}, false, err
					}
				}
			}
			return status, status != was, tx.Commit()
		}
	}
	if entries != nil || forget {
		var gen int64
		if err = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(sync_gen), 0) + 1
			FROM most_identity_source WHERE account_id = ? AND origin = 'directory'`, id).Scan(&gen); err != nil {
			return FileImportStatus{}, false, err
		}
		ids, _, importErr := importIdentities(ctx, tx, id, OriginDirectory, gen, entries, !incremental)
		if importErr != nil {
			return FileImportStatus{}, false, importErr
		}
		if !forget {
			switch network {
			case "linkedin":
				err = recordLinkedInConnections(ctx, tx, owner, entries, ids)
			case "messenger", "instagram":
				err = recordMetaArchive(ctx, tx, owner, network, incoming, ids, incremental)
			}
			if err != nil {
				return FileImportStatus{}, false, err
			}
		}
		if incremental {
			err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_identity_source WHERE account_id = ? AND origin = 'directory'`, id).
				Scan(&status.People)
		} else {
			err = deleteFileImportRows(ctx, tx, id, gen)
			status.People = len(entries)
		}
		if err != nil {
			return FileImportStatus{}, false, err
		}
	}
	if forget {
		switch network {
		case "linkedin":
			err = forgetLinkedInProviderStreams(ctx, tx, owner)
		case "messenger", "instagram":
			err = forgetMetaProviderStreams(ctx, tx, owner)
		}
		if err != nil {
			return FileImportStatus{}, false, err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM most_linkedin_archive WHERE account_id=?`, owner); err != nil {
			return FileImportStatus{}, false, err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM most_linkedin_archive_match WHERE account_id=?`, owner); err != nil {
			return FileImportStatus{}, false, err
		}
		err = deleteFileImportState(ctx, tx, id)
		if err == nil && id == owner {
			_, err = tx.ExecContext(ctx, `DELETE FROM most_account WHERE id = ?`, id)
		}
	} else {
		if err = replaceLinkedInHistory(ctx, tx, owner, history, matches); err != nil {
			return FileImportStatus{}, false, err
		}
		if err = recordLinkedInHistory(ctx, tx, owner, history); err != nil {
			return FileImportStatus{}, false, err
		}
		if m, ok := history[LinkedInArchiveMessage]; ok {
			status.Messages = len(m)
		}
		if i, ok := history[LinkedInArchiveInvitation]; ok {
			status.Invitations = len(i)
		}
		status.SkippedRows, status.SkippedSections = 0, ""
		if receipt != nil {
			status.SkippedRows, status.SkippedSections = receipt.SkippedRows, receipt.SkippedSections
		}
		status.At = now()
		if receipt != nil || status.ExportIssue != FileExportSignIn {
			status.ExportIssue = ""
			status.ExportDetail = ""
			status.ExportArchiveKey = ""
		}
		if status.ExportState != "" && (receipt == nil || !receipt.KeepWaiting) {
			status.ExportState = FileExportComplete
		}
		if metaReceipt != nil && metaReceipt.CollectionKey != "" {
			if err = recordMetaCollectionPart(ctx, tx, id, metaReceipt, &status, len(incoming)); err != nil {
				return FileImportStatus{}, false, err
			}
		}
		err = writeFileImportStatus(ctx, tx, id, status)
		if err == nil && receipt != nil {
			err = recordFileArchiveImport(ctx, tx, id, receipt.ArchiveKey, receipt.ContentHash, status)
		}
		if err == nil && metaReceipt != nil && metaReceipt.CollectionKey == "" {
			err = recordFileArchiveImport(ctx, tx, id, metaReceipt.Key, metaReceipt.ContentDigest, status)
		}
	}
	if err != nil {
		return FileImportStatus{}, false, err
	}
	if err = tx.Commit(); err != nil {
		return FileImportStatus{}, false, err
	}
	s.identityChanged(0)
	if receipt != nil || metaReceipt != nil {
		receiptResult = "new"
	}
	return status, true, nil
}

func mergeInstagramFileRelations(ctx context.Context, tx *sql.Tx, owner string, entries []DirectoryEntry) ([]DirectoryEntry, error) {
	merged := slices.Clone(entries)
	for i := range merged {
		e := &merged[i]
		if e.Relation == "mutual_follow" {
			continue
		}
		var old string
		err := tx.QueryRowContext(ctx, `SELECT s.relation FROM most_identity_source s
			JOIN most_identity i ON i.id = s.identity_id WHERE s.account_id = ? AND s.origin = 'directory'
			AND i.network = ? AND i.native_id = ?`, owner, e.Network, e.NativeID).Scan(&old)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if old == "mutual_follow" || (old == "follower" && e.Relation == "following") ||
			(old == "following" && e.Relation == "follower") {
			e.Relation = "mutual_follow"
		}
	}
	return merged, nil
}

func deleteFileImportState(ctx context.Context, tx *sql.Tx, id string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM most_source_state WHERE account_id = ?
		AND (key = 'file_import' OR key GLOB ? OR key GLOB ?)`, id, linkedInReceiptPrefix+"*", fileArchiveHistoryPrefix+"*")
	return err
}

// deleteFileImportRows removes only identities created by that file import, leaving live directory
// identities alone. File import identities never take part in conversations.
func deleteFileImportRows(ctx context.Context, tx *sql.Tx, id string, before int64) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM most_identity WHERE (network IN (?, ?, ?) OR (network = 'linkedin' AND native_id LIKE 'owner/%')) AND id IN (
		SELECT identity_id FROM most_identity_source WHERE account_id = ? AND origin = 'directory' AND sync_gen < ?
	)`, LinkedInExportNetwork, FacebookExportNetwork, InstagramExportNetwork, id, before)
	return err
}
