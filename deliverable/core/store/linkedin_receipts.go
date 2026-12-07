package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
)

const (
	linkedInReceiptPrefix = "file_import/linkedin_receipt/"
	linkedInKeyPrefix     = linkedInReceiptPrefix + "archive/"
	linkedInContentPrefix = linkedInReceiptPrefix + "content/"
)

// LinkedInArchiveReceipt binds exact imported CSV contents to an optional verified provider key.
type LinkedInArchiveReceipt struct {
	ArchiveKey  string
	ContentHash string
	KeepWaiting bool
	// SkippedRows and SkippedSections report what the parser left out; they are not part of the receipt key.
	SkippedRows     int
	SkippedSections string
}

func validLinkedInDigest(value string) bool {
	if len(value) != 2*sha256.Size {
		return false
	}
	for i := range len(value) {
		if c := value[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// LinkedInArchiveImported reports whether this connected account imported the exact provider key.
func (s *Store) LinkedInArchiveImported(ctx context.Context, owner, archiveKey string) (bool, error) {
	if !validLinkedInDigest(archiveKey) {
		return false, errors.New("Invalid LinkedIn archive key")
	}
	var imported bool
	err := s.queryer().QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM most_source_state WHERE account_id = ? AND key = ?
	) FROM most_account WHERE id = ? AND network = 'linkedin'`,
		FileImportAccountID(owner), linkedInKeyPrefix+archiveKey, owner).Scan(&imported)
	if errors.Is(err, sql.ErrNoRows) {
		return false, errors.New("Pick a LinkedIn account for this archive")
	}
	return imported, err
}

func linkedInArchiveImported(ctx context.Context, q readQueryer, accountID, archiveKey string) (bool, error) {
	var imported bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM most_source_state
		WHERE account_id = ? AND key = ?)`, accountID, linkedInKeyPrefix+archiveKey).Scan(&imported)
	return imported, err
}

// record runs inside the same transaction as the import. A duplicate can learn its verified
// provider key without changing counts or replaying an older archive into the account.
func (r LinkedInArchiveReceipt) record(ctx context.Context, tx *sql.Tx, accountID string) (bool, error) {
	if !validLinkedInDigest(r.ContentHash) || (r.ArchiveKey != "" && !validLinkedInDigest(r.ArchiveKey)) {
		return false, errors.New("Invalid LinkedIn archive receipt")
	}
	if r.ArchiveKey != "" {
		key := linkedInKeyPrefix + r.ArchiveKey
		var saved string
		err := tx.QueryRowContext(ctx, `SELECT value FROM most_source_state WHERE account_id = ? AND key = ?`,
			accountID, key).Scan(&saved)
		if err == nil {
			if saved != r.ContentHash {
				return false, errors.New("This LinkedIn archive key is already linked to different contents")
			}
			return true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO most_source_state (account_id, key, value) VALUES (?, ?, ?)`,
			accountID, key, r.ContentHash); err != nil {
			return false, err
		}
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO most_source_state (account_id, key, value) VALUES (?, ?, '1')
		ON CONFLICT (account_id, key) DO NOTHING`, accountID, linkedInContentPrefix+r.ContentHash)
	if err != nil {
		return false, err
	}
	added, err := result.RowsAffected()
	return added == 0, err
}
