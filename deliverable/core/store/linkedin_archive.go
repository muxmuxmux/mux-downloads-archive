package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"unicode"
)

const (
	LinkedInArchiveMessage    = "message"
	LinkedInArchiveInvitation = "invitation"
)

// LinkedInArchiveEntry is read-only evidence from an account export.
type LinkedInArchiveEntry struct {
	Timestamp    int64  `json:"timestamp"`
	Conversation string `json:"conversation,omitempty"`
	Title        string `json:"title,omitempty"`
	From         string `json:"from,omitempty"`
	To           string `json:"to,omitempty"`
	FromURL      string `json:"from_url,omitempty"`
	ToURL        string `json:"to_url,omitempty"`
	Subject      string `json:"subject,omitempty"`
	Text         string `json:"text,omitempty"`
	Direction    string `json:"direction,omitempty"`
}

func IsLinkedInArchiveIdentity(network, nativeID string) bool {
	return network == "linkedin" && strings.HasPrefix(nativeID, "owner/")
}

// LinkedInProfileSlug compares the exact profile path across official host and URL variants.
func LinkedInProfileSlug(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Port() != "" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	sub, regional := strings.CutSuffix(host, ".linkedin.com")
	if host != "linkedin.com" && !(regional && (sub == "www" || len(sub) == 2 && sub[0] >= 'a' && sub[0] <= 'z' && sub[1] >= 'a' && sub[1] <= 'z')) {
		return ""
	}
	path, ok := strings.CutPrefix(strings.TrimSuffix(u.Path, "/"), "/in/")
	if !ok || path == "" || len(path) > 300 {
		return ""
	}
	for _, r := range path {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_' {
			return ""
		}
	}
	return strings.ToLower(path)
}

func (s *Store) ReplaceLinkedInArchive(ctx context.Context, owner string, entries []DirectoryEntry,
	history map[string][]LinkedInArchiveEntry, matches map[string]int64, receipt LinkedInArchiveReceipt) (FileImportStatus, bool, error) {
	return s.applyFileImport(ctx, owner, entries, history, matches, &receipt, nil, false)
}

func replaceLinkedInHistory(ctx context.Context, tx *sql.Tx, owner string, sections map[string][]LinkedInArchiveEntry, matches map[string]int64) error {
	for kind, entries := range sections {
		if _, err := tx.ExecContext(ctx, `DELETE FROM most_linkedin_archive WHERE account_id=? AND kind=?`, owner, kind); err != nil {
			return err
		}
		stmt, err := tx.PrepareContext(ctx, `INSERT INTO most_linkedin_archive (account_id,kind,ordinal,ts,data) VALUES (?,?,?,?,?)`)
		if err != nil {
			return err
		}
		for row, entry := range entries {
			data, _ := json.Marshal(entry)
			if _, err = stmt.ExecContext(ctx, owner, kind, row, entry.Timestamp, string(data)); err != nil {
				stmt.Close()
				return err
			}
		}
		if err = stmt.Close(); err != nil {
			return err
		}
	}
	if _, hasMessages := sections[LinkedInArchiveMessage]; hasMessages {
		if _, err := tx.ExecContext(ctx, `DELETE FROM most_linkedin_archive_match WHERE account_id=?`, owner); err != nil {
			return err
		}
		for slug, id := range matches {
			if _, err := tx.ExecContext(ctx, `INSERT INTO most_linkedin_archive_match (account_id,slug,identity_id)
				SELECT ?,?,id FROM most_identity WHERE id=? AND network='linkedin' AND native_id NOT LIKE 'owner/%'`, owner, slug, id); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) LinkedInArchivePage(ctx context.Context, owner, kind, conversation string, offset int) ([]LinkedInArchiveEntry, error) {
	if kind != LinkedInArchiveMessage && kind != LinkedInArchiveInvitation || offset < 0 {
		return nil, errors.New("Unknown LinkedIn archive section or page")
	}
	rows, err := s.queryer().QueryContext(ctx, `SELECT data FROM most_linkedin_archive
		WHERE account_id=? AND kind=? AND (?='' OR json_extract(data,'$.conversation')=?)
		ORDER BY ts DESC, ordinal DESC LIMIT 50 OFFSET ?`, owner, kind, conversation, conversation, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LinkedInArchiveEntry{}
	for rows.Next() {
		var row LinkedInArchiveEntry
		var data string
		if err = rows.Scan(&data); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(data), &row); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}
