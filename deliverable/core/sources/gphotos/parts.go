package gphotos

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"most/core/store"
)

// Archive parts and their progress (google-photos.md "Resuming").

// Part states.
const (
	StateQueued  = "queued"
	StateReading = "reading"
	StateWaiting = "waiting" // for Wi-Fi, or to retry
	StateDone    = "done"
	StateFailed  = "failed"
	StateSignIn  = "sign_in" // a new sign-in or browser handover is needed
)

// RestartHandoverError is recorded when a part loses its links or sign-in during a restart.
const RestartHandoverError = "Stopped when the app closed; open the export in mux again to continue"

// Part origins.
const (
	OriginDownload = "download"
	OriginFolder   = "folder"
	OriginFile     = "file"
)

// batchSize is how many sidecars are written per transaction.
const batchSize = 500

// Part is one archive part's progress.
type Part struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	Origin    string `json:"origin"`
	ExportID  string `json:"export_id,omitempty"`
	Index     int    `json:"index"`
	State     string `json:"state"`
	Bytes     int64  `json:"bytes"`
	Sidecars  int    `json:"sidecars"`
	Photos    int    `json:"photos"`
	Error     string `json:"error,omitempty"`
	Attempts  int    `json:"attempts"`
	UpdatedTS int64  `json:"updated_ts"`
	DoneTS    int64  `json:"done_ts,omitempty"`
	// Fetched is the bytes a download fetched (only the sidecars in precision mode), for the
	// progress beside the part's size; Mode is how it was read, for the log.
	Fetched int64  `json:"fetched,omitempty"`
	Mode    string `json:"mode,omitempty"`
	// SidecarsTotal is how many sidecars a part read in precision mode holds, from its central
	// directory: the part's progress is its sidecars read of these.
	SidecarsTotal   int  `json:"sidecars_total,omitempty"`
	ResumeInBrowser bool `json:"resume_in_browser,omitempty"`
}

// Download modes: only the sidecars by Range (precision), or the whole part as a stream.
const (
	ModeRanges = "ranges"
	ModeStream = "stream"
)

// fetchedScope keeps each download's fetched bytes in the preferences table, by part ID.
const fetchedScope = "gphotos_fetched"

func setFetched(ctx context.Context, db *sql.DB, partID, fetched int64, mode string, total int) {
	_, _ = db.ExecContext(ctx, `INSERT INTO most_pref (scope, key, value, updated_ts) VALUES (?, ?, ?, ?)
		ON CONFLICT (scope, key) DO UPDATE SET value = excluded.value, updated_ts = excluded.updated_ts`,
		fetchedScope, strconv.FormatInt(partID, 10), mode+":"+strconv.FormatInt(fetched, 10)+":"+strconv.Itoa(total), time.Now().UnixMilli())
}

// ensurePart returns the part row for (name, size), creating it queued.
func ensurePart(ctx context.Context, db *sql.DB, name string, size int64, origin, exportID string, index int, now int64) (*Part, error) {
	// A part handed over without a size (the browser did not know it) is the part of that name
	// already seen, whatever size the server gave it.
	if size <= 0 {
		if p, err := partBy(ctx, db, `name = ? AND size = (SELECT MAX(size) FROM most_gphotos_part WHERE name = ?)`, name, name); err != nil || p != nil {
			return p, err
		}
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO most_gphotos_part (name, size, origin, export_id, part_index, state, updated_ts)
		VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT (name, size) DO NOTHING`, name, size, origin, exportID, index, StateQueued, now); err != nil {
		return nil, err
	}
	if exportID != "" {
		if _, err := db.ExecContext(ctx, `UPDATE most_gphotos_part SET export_id = ?, part_index = ? WHERE name = ? AND size = ?`,
			exportID, index, name, size); err != nil {
			return nil, err
		}
	}
	return partBy(ctx, db, `name = ? AND size = ?`, name, size)
}

func partBy(ctx context.Context, db *sql.DB, where string, args ...any) (*Part, error) {
	ps, err := parts(ctx, db, where, args...)
	if err != nil || len(ps) == 0 {
		return nil, err
	}
	return ps[0], nil
}

func parts(ctx context.Context, db *sql.DB, where string, args ...any) ([]*Part, error) {
	q := `SELECT id, name, size, origin, export_id, part_index, state, bytes, sidecars, photos, error, attempts, updated_ts, done_ts,
		COALESCE((SELECT value FROM most_pref WHERE scope = '` + fetchedScope + `' AND key = CAST(most_gphotos_part.id AS TEXT)), '')
		FROM most_gphotos_part`
	if where != "" {
		q += ` WHERE ` + where
	}
	rows, err := db.QueryContext(ctx, q+` ORDER BY name`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Part
	for rows.Next() {
		p := &Part{}
		var fetched string
		if err = rows.Scan(&p.ID, &p.Name, &p.Size, &p.Origin, &p.ExportID, &p.Index, &p.State, &p.Bytes, &p.Sidecars, &p.Photos,
			&p.Error, &p.Attempts, &p.UpdatedTS, &p.DoneTS, &fetched); err != nil {
			return nil, err
		}
		p.ResumeInBrowser = p.State == StateSignIn && p.Error == RestartHandoverError
		if mode, rest, ok := strings.Cut(fetched, ":"); ok {
			n, total, _ := strings.Cut(rest, ":")
			p.Mode = mode
			p.Fetched, _ = strconv.ParseInt(n, 10, 64)
			p.SidecarsTotal, _ = strconv.Atoi(total)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// RecoverParts settles parts left reading, waiting or queued by an app that stopped: a downloaded
// part waits for a new browser handover, any other part is
// queued to be read again. A downloaded part the user stopped stays stopped: it asks for nothing
// until it is handed over again. It reports how many it changed.
func RecoverParts(ctx context.Context, st *store.Store, now time.Time) (int, error) {
	res, err := st.DB.ExecContext(ctx, `UPDATE most_gphotos_part SET
		state = CASE WHEN origin = ? THEN ? ELSE ? END,
		error = CASE WHEN origin = ? THEN ? ELSE 'Stopped when the app closed' END,
		updated_ts = ? WHERE state IN (?, ?, ?) AND NOT (origin = ? AND error = 'Stopped')`,
		OriginDownload, StateSignIn, StateQueued, OriginDownload, RestartHandoverError, now.UnixMilli(), StateReading, StateWaiting, StateQueued, OriginDownload)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// Parts lists every part's progress, by name.
func Parts(ctx context.Context, st *store.Store) ([]*Part, error) {
	ps, err := parts(ctx, st.DB, "")
	if ps == nil {
		ps = []*Part{}
	}
	return ps, err
}

func setPart(ctx context.Context, db *sql.DB, p *Part, now int64) error {
	p.UpdatedTS = now
	_, err := db.ExecContext(ctx, `UPDATE most_gphotos_part SET state = ?, bytes = ?, sidecars = ?, photos = ?, error = ?, attempts = ?,
		updated_ts = ?, done_ts = ? WHERE id = ?`, p.State, p.Bytes, p.Sidecars, p.Photos, p.Error, p.Attempts, p.UpdatedTS, p.DoneTS, p.ID)
	if err == nil && p.Mode != "" {
		setFetched(ctx, db, p.ID, p.Fetched, p.Mode, p.SidecarsTotal)
	}
	return err
}

// reader reads one archive into the index in batches, counting what it read.
type reader struct {
	w       *Writer
	ctx     context.Context
	pending []Sidecar
	medias  []media
	counts  Counts
	// onBatch, when set, runs after each batch is written.
	onBatch func(Counts)
}

func (r *reader) visitor() Visitor {
	return Visitor{
		JSON: func(p string, data []byte) error {
			s, ok := ParseSidecar(p, data)
			if !ok {
				r.counts.Skipped++
				return nil
			}
			r.pending = append(r.pending, s)
			if len(r.pending) >= batchSize {
				return r.flush()
			}
			return nil
		},
		Media: func(p string, size int64) {
			if path.Base(p) != "" {
				r.medias = append(r.medias, media{path: p, size: size})
			}
		},
	}
}

func (r *reader) flush() error {
	if len(r.pending) == 0 && len(r.medias) == 0 {
		return nil
	}
	c, err := r.w.Apply(r.ctx, r.pending, r.medias)
	r.pending, r.medias = r.pending[:0], r.medias[:0]
	if err != nil {
		return err
	}
	r.counts.add(c)
	if r.onBatch != nil {
		r.onBatch(r.counts)
	}
	return nil
}

// countingReader counts the bytes read through it.
type countingReader struct {
	r io.Reader
	n atomic.Int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	return n, err
}

// ImportFile reads an archive file in place (google-photos.md "Fallback"): a zip through its
// central directory, a tgz as a stream. The file is open already, so a /proc/self/fd path the app
// passed may be closed by it once this returns from opening.
func ImportFile(ctx context.Context, st *store.Store, f *os.File, name string, origin string, now func() time.Time,
	progress func(*Part)) (*Part, Counts, error) {
	if now == nil {
		now = time.Now
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, Counts{}, fmt.Errorf("%w: %v", ErrUnreadable, err)
	}
	size := info.Size()
	// A pipe or a provider's stream cannot seek: it is read front to back, a zip by its local
	// headers (google-photos.md "Streaming").
	_, serr := f.Seek(0, io.SeekCurrent)
	seekable := serr == nil && info.Mode().IsRegular()
	if !seekable {
		size = 0
	}
	p, err := ensurePart(ctx, st.DB, name, size, origin, "", -1, now().UnixMilli())
	if err != nil {
		return nil, Counts{}, err
	}
	p.State, p.Error, p.Attempts, p.Bytes, p.Sidecars = StateReading, "", p.Attempts+1, 0, 0
	_ = setPart(ctx, st.DB, p, now().UnixMilli())
	r := &reader{w: NewWriter(st, now), ctx: ctx}
	r.onBatch = func(c Counts) {
		p.Sidecars, p.Photos = c.Sidecars, c.New+c.Updated
		_ = setPart(ctx, st.DB, p, now().UnixMilli())
		if progress != nil {
			progress(p)
		}
	}
	head := make([]byte, 4)
	var hn int
	if seekable {
		hn, err = io.ReadFull(f, head)
		if err == nil || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
			_, err = f.Seek(0, io.SeekStart)
		}
	}
	if err != nil {
		err = fmt.Errorf("%w: %v", ErrUnreadable, err)
	}
	format := Sniff(head[:hn])
	switch {
	case err != nil:
	case !seekable:
		cr := &countingReader{r: f}
		err = ReadStream(cr, r.visitor())
		p.Bytes = cr.n.Load()
		if err != nil && !errors.Is(err, ErrNotArchive) && !errors.Is(err, ErrNotStreamable) && !errors.Is(err, io.ErrUnexpectedEOF) {
			err = fmt.Errorf("%w: %v", ErrUnreadable, err)
		}
	case format == FormatZip:
		err = ReadZipAt(f, info.Size(), r.visitor(), func(done, total int) {
			if total > 0 {
				p.Bytes = info.Size() * int64(done) / int64(total)
			}
		})
	case format == FormatTgz:
		cr := &countingReader{r: f}
		err = ReadTgz(cr, r.visitor())
		p.Bytes = cr.n.Load()
	default:
		err = ErrNotArchive
	}
	if err == nil {
		err = r.flush()
	} else {
		_ = r.flush() // keep what was read before the error
	}
	if err == nil {
		err = r.w.PairCut(ctx)
	}
	finish(p, r.counts, err, now().UnixMilli())
	_ = setPart(ctx, st.DB, p, now().UnixMilli())
	return p, r.counts, err
}

// finish sets a part's end state.
func finish(p *Part, c Counts, err error, now int64) {
	p.Sidecars, p.Photos = c.Sidecars, c.New+c.Updated
	switch {
	case err == nil:
		p.State, p.Error, p.DoneTS = StateDone, "", now
		if p.Size > 0 {
			p.Bytes = p.Size
		}
	case errors.Is(err, context.Canceled):
		p.State, p.Error = StateQueued, "Stopped"
	case errors.Is(err, io.ErrUnexpectedEOF):
		p.State, p.Error = StateFailed, "The archive ends early; it may be incomplete"
	default:
		p.State, p.Error = StateFailed, errText(err)
	}
}

// errText is an error for the UI that never carries a URL or a cookie.
func errText(err error) string {
	for _, known := range []error{ErrNotArchive, ErrNotStreamable, ErrSignIn, ErrExpired, errNoRange} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	if errors.Is(err, ErrUnreadable) {
		return err.Error()
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		return "The connection failed"
	}
	return "Couldn't read the archive"
}
