package store

import (
	"context"
	"database/sql"
	"errors"
)

// FileExportState describes a guided import the owner already accepted.
type FileExportState string

const (
	FileExportWaiting        FileExportState = "waiting"
	FileExportConnected      FileExportState = "connected"
	FileExportComplete       FileExportState = "complete"
	FileExportSignIn         FileExportState = "sign_in"
	FileExportError          FileExportState = "error"
	FileExportReading        FileExportState = "reading"
	FileExportReauthRequired FileExportState = "reauth_required"
)

type FileExportFolderIssue string

const (
	FileExportFolderUnreadable FileExportFolderIssue = "unreadable"
	FileExportFolderAccess     FileExportFolderIssue = "access"
)

type FileExportAccount struct {
	AccountID   string                `json:"account_id"`
	Network     string                `json:"network"`
	State       FileExportState       `json:"-"`
	Issue       FileExportState       `json:"-"`
	FolderIssue FileExportFolderIssue `json:"-"`
}

// AcceptFileExport saves the user's final acceptance for the exact connected account.
func (s *Store) AcceptFileExport(ctx context.Context, owner string) (FileImportStatus, error) {
	return s.setFileExportState(ctx, owner, FileExportWaiting, "", "", true)
}

func (s *Store) ConnectFileExport(ctx context.Context, owner string) (FileImportStatus, error) {
	return s.setFileExportState(ctx, owner, FileExportConnected, "", "", true)
}

// SetFileExportState records progress or a recovery issue without accepting a setup.
func (s *Store) SetFileExportState(ctx context.Context, owner string, state FileExportState, archiveKey string) (FileImportStatus, error) {
	return s.SetFileExportProgress(ctx, owner, state, archiveKey, "")
}

func (s *Store) SetFileExportProgress(ctx context.Context, owner string, state FileExportState, archiveKey, detail string) (FileImportStatus, error) {
	switch detail {
	case "", "reading", "page", "link", "link_timeout", "link_origin", "link_response", "download", "ranges", "instagram_archive_html", "instagram_archive_sign_in", "archive", "storage", "expired", "unavailable", "account", "checkpoint", "provider_error", "collection":
	default:
		return FileImportStatus{}, errors.New("Invalid export detail")
	}
	switch state {
	case FileExportWaiting, FileExportSignIn, FileExportError, FileExportComplete, FileExportReading, FileExportReauthRequired:
		return s.setFileExportState(ctx, owner, state, archiveKey, detail, false)
	default:
		return FileImportStatus{}, errors.New("Invalid export state")
	}
}

func (s *Store) setFileExportState(ctx context.Context, owner string, state FileExportState, archiveKey, detail string, accept bool) (FileImportStatus, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return FileImportStatus{}, err
	}
	defer func() { _ = tx.Rollback() }()
	network, err := fileExportOwnerNetwork(ctx, tx, owner)
	if err != nil {
		return FileImportStatus{}, err
	}
	importID := FileImportAccountID(owner)
	status, err := loadFileImportStatus(ctx, tx, importID)
	if err != nil {
		return FileImportStatus{}, err
	}
	previous := status
	status.ExportDetail = detail
	status.ExportArchiveKey = ""
	switch state {
	case FileExportConnected:
		if !accept || status.ExportIssue == FileExportReauthRequired || status.ExportState != "" && status.ExportIssue == "" {
			return previous, nil
		}
		if status.ExportState == "" {
			status.ExportState = state
		}
		status.ExportIssue = ""
	case FileExportSignIn, FileExportError:
		status.ExportIssue = state
	case FileExportReauthRequired:
		if status.ExportState == "" || !validLinkedInDigest(archiveKey) {
			return FileImportStatus{}, errors.New("Select the verified ready export first")
		}
		status.ExportIssue, status.ExportArchiveKey = state, archiveKey
	case FileExportReading:
		if status.ExportState == "" || detail != "reading" {
			return FileImportStatus{}, errors.New("Accept export setup for this account first")
		}
		status.ExportIssue = ""
		if validLinkedInDigest(archiveKey) {
			status.ExportArchiveKey = archiveKey
		}
	default:
		if !accept && status.ExportState == "" {
			return FileImportStatus{}, errors.New("Accept export setup for this account first")
		}
		if state == FileExportComplete {
			if network != "linkedin" || !validLinkedInDigest(archiveKey) {
				return FileImportStatus{}, errors.New("Select a verified imported LinkedIn archive")
			}
			imported, err := linkedInArchiveImported(ctx, tx, importID, archiveKey)
			if err != nil {
				return FileImportStatus{}, err
			}
			if !imported {
				return FileImportStatus{}, errors.New("This LinkedIn archive has not been imported for the account")
			}
		}
		status.ExportState, status.ExportIssue = state, ""
	}
	if status != previous {
		if err = writeFileImportStatus(ctx, tx, importID, status); err != nil {
			return FileImportStatus{}, err
		}
	}
	return status, tx.Commit()
}

type LinkedInExportPickup struct {
	AccountID string `json:"account_id"`
	Waiting   bool   `json:"waiting"`
	Completed bool   `json:"completed"`
}

// LinkedInExportPickups includes an accepted setup even when its first export
// finished or a previous attempt reported an issue.
func (s *Store) LinkedInExportPickups(ctx context.Context) ([]LinkedInExportPickup, error) {
	rows, err := s.queryer().QueryContext(ctx, `SELECT a.id, json_extract(f.value, '$.export_state') = 'waiting',
			json_extract(f.value, '$.export_state') = 'complete'
		FROM most_account a JOIN most_source_state f ON f.account_id = 'file-import/' || a.id
		WHERE a.network = 'linkedin' AND f.key = 'file_import'
		  AND json_extract(f.value, '$.export_state') IN ('connected','waiting', 'complete') ORDER BY a.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LinkedInExportPickup{}
	for rows.Next() {
		var pickup LinkedInExportPickup
		if err = rows.Scan(&pickup.AccountID, &pickup.Waiting, &pickup.Completed); err != nil {
			return nil, err
		}
		out = append(out, pickup)
	}
	return out, rows.Err()
}

func (s *Store) SetFileExportFolderIssue(ctx context.Context, owner string, issue FileExportFolderIssue) (FileImportStatus, bool, error) {
	if issue != "" && issue != FileExportFolderUnreadable && issue != FileExportFolderAccess {
		return FileImportStatus{}, false, errors.New("Invalid export folder issue")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return FileImportStatus{}, false, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = fileExportOwnerNetwork(ctx, tx, owner); err != nil {
		return FileImportStatus{}, false, err
	}
	id := FileImportAccountID(owner)
	status, err := loadFileImportStatus(ctx, tx, id)
	if err != nil || status.FolderIssue == issue {
		return status, false, err
	}
	status.FolderIssue = issue
	if err = writeFileImportStatus(ctx, tx, id, status); err != nil {
		return FileImportStatus{}, false, err
	}
	if err = tx.Commit(); err != nil {
		return FileImportStatus{}, false, err
	}
	return status, true, nil
}

func fileExportOwnerNetwork(ctx context.Context, tx *sql.Tx, owner string) (string, error) {
	var network string
	err := tx.QueryRowContext(ctx, `SELECT network FROM most_account WHERE id = ? AND network IN ('linkedin', 'messenger', 'instagram')`,
		owner).Scan(&network)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errors.New("Pick a connected account for this export")
	}
	return network, err
}

// ActiveFileExports returns accepted waiting setups and recovery issues.
func (s *Store) ActiveFileExports(ctx context.Context) ([]FileExportAccount, error) {
	rows, err := s.queryer().QueryContext(ctx, `SELECT a.id, a.network,
		COALESCE(json_extract(f.value, '$.export_state'), ''),
		COALESCE(json_extract(f.value, '$.export_issue'), ''),
		COALESCE(json_extract(f.value, '$.folder_issue'), '')
		FROM most_account a JOIN most_source_state f ON f.account_id = 'file-import/' || a.id
		WHERE a.network IN ('linkedin', 'messenger', 'instagram') AND f.key = 'file_import'
		AND (json_extract(f.value, '$.export_state') = ? OR json_extract(f.value, '$.export_issue') IN (?, ?)
			OR json_extract(f.value, '$.export_issue') = 'reauth_required'
			OR json_extract(f.value, '$.folder_issue') IN (?, ?))
		ORDER BY a.id`,
		FileExportWaiting, FileExportSignIn, FileExportError, FileExportFolderUnreadable, FileExportFolderAccess)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FileExportAccount{}
	for rows.Next() {
		var a FileExportAccount
		if err = rows.Scan(&a.AccountID, &a.Network, &a.State, &a.Issue, &a.FolderIssue); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
