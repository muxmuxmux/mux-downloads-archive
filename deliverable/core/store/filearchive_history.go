package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

const fileArchiveHistoryPrefix = "file_import/provider_archive/"

type FileArchiveHistory struct {
	ManifestDigest string            `json:"manifest_digest,omitempty"`
	PartCount      int               `json:"part_count,omitempty"`
	CompletedParts int               `json:"completed_parts,omitempty"`
	Parts          []FileArchivePart `json:"parts,omitempty"`
	Key            string            `json:"key"`
	State          string            `json:"state,omitempty"`
	Requested      string            `json:"requested,omitempty"`
	Ready          string            `json:"ready,omitempty"`
	Expires        string            `json:"expires,omitempty"`
	RangeStart     string            `json:"range_start,omitempty"`
	RangeEnd       string            `json:"range_end,omitempty"`
	ImportedAt     int64             `json:"imported_at,omitempty"`
	ContentDigest  string            `json:"content_digest,omitempty"`
	People         int               `json:"people"`
	Messages       int               `json:"messages"`
	Invitations    int               `json:"invitations"`
}

// FileArchiveHistory omits legacy all-pending collection placeholders. They describe no
// import attempt or receipt; exclude them before limiting so they cannot crowd out real history.
func (s *Store) FileArchiveHistory(ctx context.Context, owner string) ([]FileArchiveHistory, error) {
	rows, err := s.queryer().QueryContext(ctx, `SELECT value FROM most_source_state
		WHERE account_id=? AND key GLOB ?
        AND NOT (
          COALESCE(json_extract(value,'$.manifest_digest'),'') != ''
          AND COALESCE(json_extract(value,'$.state'),'') IN ('ready','partial')
          AND COALESCE(json_extract(value,'$.part_count'),0) BETWEEN 1 AND 1000
          AND COALESCE(json_type(value,'$.parts'),'')='array'
          AND json_array_length(value,'$.parts')=json_extract(value,'$.part_count')
          AND COALESCE(json_extract(value,'$.completed_parts'),0)=0
          AND COALESCE(json_extract(value,'$.imported_at'),0)=0
          AND COALESCE(json_extract(value,'$.content_digest'),'')=''
          AND COALESCE(json_extract(value,'$.people'),0)=0
          AND COALESCE(json_extract(value,'$.messages'),0)=0
          AND COALESCE(json_extract(value,'$.invitations'),0)=0
          AND NOT EXISTS (
            SELECT 1 FROM json_each(most_source_state.value,'$.parts') part
            WHERE COALESCE(json_extract(part.value,'$.state'),'')!='pending'
              OR COALESCE(json_type(part.value,'$.index'),'')!='integer'
              OR json_extract(part.value,'$.index')!=CAST(part.key AS INTEGER)+1
              OR COALESCE(json_extract(part.value,'$.imported_at'),0)!=0
              OR COALESCE(json_extract(part.value,'$.content_digest'),'')!=''
              OR COALESCE(json_extract(part.value,'$.people'),0)!=0
          )
        )
		ORDER BY CASE WHEN json_extract(value,'$.state') IN ('ready','pending','partial')
		  AND COALESCE(json_extract(value,'$.imported_at'),0)=0 THEN 0 ELSE 1 END,
		  COALESCE(json_extract(value,'$.imported_at'),0) DESC, key LIMIT 100`,
		FileImportAccountID(owner), fileArchiveHistoryPrefix+"*")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	history := []FileArchiveHistory{}
	for rows.Next() {
		var raw string
		var row FileArchiveHistory
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(raw), &row); err != nil {
			return nil, err
		}
		history = append(history, row)
	}
	return history, rows.Err()
}

func archiveHistoryRow(ctx context.Context, tx *sql.Tx, id, key string) (FileArchiveHistory, error) {
	row := FileArchiveHistory{Key: key}
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT value FROM most_source_state WHERE account_id=? AND key=?`,
		id, fileArchiveHistoryPrefix+key).Scan(&raw)
	if err == nil {
		err = json.Unmarshal([]byte(raw), &row)
	} else if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return row, err
}

func saveArchiveHistory(ctx context.Context, tx *sql.Tx, id string, row FileArchiveHistory) error {
	raw, err := json.Marshal(row)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO most_source_state (account_id,key,value) VALUES (?,?,?)
		ON CONFLICT (account_id,key) DO UPDATE SET value=excluded.value`,
		id, fileArchiveHistoryPrefix+row.Key, string(raw))
	return err
}

func (s *Store) ObserveFileArchive(ctx context.Context, owner string, observation FileArchiveHistory) error {
	if !validLinkedInDigest(observation.Key) {
		return errors.New("Invalid provider archive identity")
	}
	switch observation.State {
	case "pending", "ready", "unavailable":
	default:
		return errors.New("Invalid provider archive state")
	}
	for _, field := range []string{observation.Requested, observation.Ready, observation.Expires, observation.RangeStart, observation.RangeEnd} {
		if len(field) > 80 {
			return errors.New("Invalid provider archive date")
		}
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = fileExportOwnerNetwork(ctx, tx, owner); err != nil {
		return err
	}
	id := FileImportAccountID(owner)
	status, err := loadFileImportStatus(ctx, tx, id)
	if err != nil || status.ExportState == "" {
		return errors.New("Accept this export setup first")
	}
	row, err := archiveHistoryRow(ctx, tx, id, observation.Key)
	if err != nil {
		return err
	}
	row.State = observation.State
	if observation.Requested != "" {
		row.Requested = observation.Requested
	}
	if observation.Ready != "" {
		row.Ready = observation.Ready
	}
	if observation.Expires != "" {
		row.Expires = observation.Expires
	}
	if observation.RangeStart != "" {
		row.RangeStart = observation.RangeStart
	}
	if observation.RangeEnd != "" {
		row.RangeEnd = observation.RangeEnd
	}
	if err = saveArchiveHistory(ctx, tx, id, row); err != nil {
		return err
	}
	return tx.Commit()
}

func recordFileArchiveImport(ctx context.Context, tx *sql.Tx, id, key, digest string, status FileImportStatus) error {
	if key == "" || status.At <= 0 {
		return nil
	}
	row, err := archiveHistoryRow(ctx, tx, id, key)
	if err != nil {
		return err
	}
	if row.ImportedAt > 0 {
		return nil
	}
	if row.State == "" {
		row.State = "ready"
	}
	row.ImportedAt, row.ContentDigest = status.At, digest
	row.People, row.Messages, row.Invitations = status.People, status.Messages, status.Invitations
	return saveArchiveHistory(ctx, tx, id, row)
}
