package gphotos

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"most/core/store"
)

// The Takeout downloads queued in the core, kept so an import survives a restart (google-photos.md
// "Surviving a restart"). The database holds the export's account index, user agent and expiry and
// each part's resume offset; the cookies and the download URLs, which carry tokens, are kept only in
// the secret store under SecretKey.

// LinkLifetime is how long a hand-over's links are kept when the export's email gives no date.
const LinkLifetime = 7 * 24 * time.Hour

// Takeout is one export's stored hand-over: never a URL or a cookie.
type Takeout struct {
	ExportID  string
	AuthUser  int
	UserAgent string
	HandedTS  int64
	ExpiresTS int64
}

// TakeoutLinks are a part's addresses: the captured download URL and the part's own Takeout link.
type TakeoutLinks struct {
	URL       string `json:"url"`
	SourceURL string `json:"source_url,omitempty"`
}

// TakeoutSecret is what the secret store holds for an export: the browser's cookies and each part's
// links, by part index.
type TakeoutSecret struct {
	Cookies map[string]string    `json:"cookies"`
	Parts   map[int]TakeoutLinks `json:"parts"`
}

// SecretKey is the secret store key of an export's cookies and links.
func SecretKey(exportID string) string { return "gphotos/takeout/" + exportID }

// SaveTakeout stores an export's hand-over, replacing an earlier one.
func SaveTakeout(ctx context.Context, st *store.Store, t Takeout) error {
	_, err := st.DB.ExecContext(ctx, `INSERT INTO most_gphotos_takeout (export_id, authuser, user_agent, handed_ts, expires_ts)
		VALUES (?, ?, ?, ?, ?) ON CONFLICT (export_id) DO UPDATE SET authuser = excluded.authuser, user_agent = excluded.user_agent,
		handed_ts = excluded.handed_ts, expires_ts = excluded.expires_ts`, t.ExportID, t.AuthUser, t.UserAgent, t.HandedTS, t.ExpiresTS)
	return err
}

// Takeouts lists the stored hand-overs.
func Takeouts(ctx context.Context, st *store.Store) ([]Takeout, error) {
	rows, err := st.DB.QueryContext(ctx, `SELECT export_id, authuser, user_agent, handed_ts, expires_ts FROM most_gphotos_takeout ORDER BY handed_ts`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Takeout
	for rows.Next() {
		var t Takeout
		if err = rows.Scan(&t.ExportID, &t.AuthUser, &t.UserAgent, &t.HandedTS, &t.ExpiresTS); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// DeleteTakeout forgets an export's hand-over. Its parts' resume offsets stay (they hold no
// secret), so a part stopped half-way and handed over again after a new sign-in carries on from
// where it stopped; a part read to its end has none.
func DeleteTakeout(ctx context.Context, st *store.Store, exportID string) error {
	_, err := st.DB.ExecContext(ctx, `DELETE FROM most_gphotos_takeout WHERE export_id = ?`, exportID)
	return err
}

// HandOverResume is where a part handed over again carries on: its stored resume offset when the
// same part (name and size) stopped half-way, else 0.
func HandOverResume(ctx context.Context, st *store.Store, req Request) int64 {
	var off int64
	if err := st.DB.QueryRowContext(ctx, `SELECT r.resume_offset FROM most_gphotos_resume r JOIN most_gphotos_part p ON p.id = r.part_id
		WHERE p.name = ? AND (p.size = ? OR ? <= 0) AND p.state <> ? ORDER BY p.size DESC LIMIT 1`,
		partName(req), req.Size, req.Size, StateDone).Scan(&off); err != nil {
		return 0
	}
	return off
}

// QueuePart records a handed-over part as queued, so a restart knows it is still to be read. A part
// being read is left as it is.
func QueuePart(ctx context.Context, st *store.Store, req Request, now time.Time) (*Part, error) {
	name := partName(req)
	p, err := ensurePart(ctx, st.DB, name, req.Size, OriginDownload, req.ExportID, req.Index, now.UnixMilli())
	if err != nil {
		return nil, err
	}
	if p.State != StateReading && p.State != StateWaiting {
		if _, err = st.DB.ExecContext(ctx, `UPDATE most_gphotos_part SET state = ?, error = '', updated_ts = ? WHERE id = ?`,
			StateQueued, now.UnixMilli(), p.ID); err != nil {
			return nil, err
		}
		p.State, p.Error = StateQueued, ""
	}
	return p, nil
}

// Unfinished lists an export's downloaded parts still queued, being read or waiting.
func Unfinished(ctx context.Context, st *store.Store, exportID string) ([]*Part, error) {
	return parts(ctx, st.DB, `export_id = ? AND origin = ? AND state IN (?, ?, ?)`, exportID, OriginDownload,
		StateQueued, StateReading, StateWaiting)
}

// Requeue marks parts queued again after a restart, to be resumed.
func Requeue(ctx context.Context, st *store.Store, ids []int64, now time.Time) error {
	for _, id := range ids {
		if _, err := st.DB.ExecContext(ctx, `UPDATE most_gphotos_part SET state = ?, error = '', updated_ts = ? WHERE id = ?`,
			StateQueued, now.UnixMilli(), id); err != nil {
			return err
		}
	}
	return nil
}

// ResumeOffset is the stream offset a part can resume from: the start of the first zip entry whose
// photos were not yet written, or 0.
func ResumeOffset(ctx context.Context, st *store.Store, partID int64) int64 {
	var off int64
	if err := st.DB.QueryRowContext(ctx, `SELECT resume_offset FROM most_gphotos_resume WHERE part_id = ?`, partID).Scan(&off); err != nil {
		return 0
	}
	return off
}

func setResume(ctx context.Context, db *sql.DB, partID, offset int64) {
	if offset <= 0 {
		_, _ = db.ExecContext(ctx, `DELETE FROM most_gphotos_resume WHERE part_id = ?`, partID)
		return
	}
	_, _ = db.ExecContext(ctx, `INSERT INTO most_gphotos_resume (part_id, resume_offset) VALUES (?, ?)
		ON CONFLICT (part_id) DO UPDATE SET resume_offset = excluded.resume_offset`, partID, offset)
}

// partName is the part's file name, or a stand-in from its export and index.
func partName(req Request) string {
	if strings.TrimSpace(req.Name) != "" {
		return req.Name
	}
	return fmt.Sprintf("takeout-%s-%03d", req.ExportID, req.Index+1)
}

// PauseForSignIn marks an export's downloaded parts still to be read as waiting for a new sign-in,
// as the part Google refused is: one refusal pauses the whole export.
func PauseForSignIn(ctx context.Context, st *store.Store, exportID string, now time.Time) error {
	_, err := st.DB.ExecContext(ctx, `UPDATE most_gphotos_part SET state = ?, error = ?, updated_ts = ?
		WHERE export_id = ? AND origin = ? AND state IN (?, ?, ?)`, StateSignIn, ErrSignIn.Error(), now.UnixMilli(),
		exportID, OriginDownload, StateQueued, StateReading, StateWaiting)
	return err
}

// StopQueued marks the downloaded parts still waiting their turn, or waiting for a new sign-in, as
// stopped (Stop): they wait until they are handed over again, and ask for nothing.
func StopQueued(ctx context.Context, st *store.Store, now time.Time) error {
	_, err := st.DB.ExecContext(ctx, `UPDATE most_gphotos_part SET state = ?, error = 'Stopped', updated_ts = ?
		WHERE origin = ? AND ((state = ? AND error = '') OR state = ?)`, StateQueued, now.UnixMilli(), OriginDownload, StateQueued, StateSignIn)
	return err
}
