// Package arrivals stores files received by Quick Share (and AirDrop through Quick Share) as items
// in one conversation per sending device (nearby-share.md). The platform lists the folder Quick
// Share saves to and passes the text of Quick Share's own "received" notifications; Sync stores
// each new file once, keyed by its content URI, never copying it, and names its device from the
// notification that matches it in time.
package arrivals

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"most/core/people"
	"most/core/store"
)

// Network is the arrivals' network name.
const Network = "quickshare"

// AccountID is the one account of the phone's Quick Share arrivals.
const AccountID = Network + ":device"

// File is one file in the granted folder as the platform lists it.
type File struct {
	URI      string `json:"uri"`      // the MediaStore URI where Android maps one, else the document URI
	Name     string `json:"name"`     // display name
	Mime     string `json:"mime"`     // MIME type, or ""
	Size     int64  `json:"size"`     // bytes
	Modified int64  `json:"modified"` // last-modified, unix ms, or 0
	Width    int    `json:"width,omitempty"`
	Height   int    `json:"height,omitempty"`
}

// Hint is one notification that a Quick Share package posted.
type Hint struct {
	TS      int64  `json:"ts"` // unix ms
	Package string `json:"package"`
	Title   string `json:"title"`
	Text    string `json:"text"`
}

// Sink receives new arrival items.
type Sink interface {
	ItemAdded(ctx context.Context, it *store.Item, notify bool)
	ConversationChanged(ctx context.Context, conversationID int64)
}

// Options configure a sync.
type Options struct {
	Store *store.Store
	Sink  Sink
	// Names is whether notification access is on, so a new file without a matching notification
	// is held back for a while.
	Names bool
	Now   func() time.Time
}

// Result says what a sync did.
type Result struct {
	Added    int `json:"added"`
	Removed  int `json:"removed"`
	Deferred int `json:"deferred"` // new files held back for their notification; scan again later
}

const (
	stateHints    = "hints"
	stateSeen     = "first_seen"
	stateSynced   = "synced"
	nativePrefix  = "quickshare/file/"
	convPrefix    = "quickshare/"
	unknownKey    = "unknown"
	unknownDevice = "Unknown device"

	// A file is matched to a "received" notification posted at most matchAfter after it was written
	// and at most matchBefore before it.
	matchAfter  = 15 * time.Minute
	matchBefore = time.Minute
	// holdFor is how long a new file without a matching notification waits for one.
	holdFor = 2 * time.Minute
	// hintsKept is how long notifications are kept for matching.
	hintsKept = 24 * time.Hour
)

// Packages are the apps whose notifications name arrivals: Samsung's Quick Share and Google's
// Quick Share in Play services.
var Packages = []string{"com.samsung.android.app.sharelive", "com.google.android.gms"}

// Received is a notification that named a device: a finished transfer of Count files.
type Received struct {
	TS     int64  `json:"ts"`
	Device string `json:"device"`
	Count  int    `json:"count"`
}

var (
	// The wording is unverified on One UI (nearby-share.md "Device names"); these cover "Received 3
	// files from X", "3 files received from X", "Received from X" and "File received from X".
	receivedRe = regexp.MustCompile(`(?i)\breceived\b`)
	fromRe     = regexp.MustCompile(`(?i)\bfrom\s+(.+?)\s*[.!]?\s*$`)
	countRe    = regexp.MustCompile(`(?i)\b(\d+)\s+(?:files?|items?|photos?|videos?|images?|pictures?)\b`)
	notDoneRe  = regexp.MustCompile(`(?i)\b(?:fail|failed|couldn'?t|could not|cancel+ed|declined|rejected|wants to|waiting|receiving|sending|sent to|incomplete|interrupted)\b`)
)

// ParseHint reads the sending device and the file count from a Quick Share notification. ok is
// false for any other notification: a transfer still running, waiting, failed or declined, or text
// without a device.
func ParseHint(h Hint) (r Received, ok bool) {
	if !knownPackage(h.Package) {
		return r, false
	}
	for _, s := range []string{h.Text, h.Title, strings.TrimSpace(h.Title + " " + h.Text)} {
		s = strings.TrimSpace(s)
		if s == "" || notDoneRe.MatchString(s) || !receivedRe.MatchString(s) {
			continue
		}
		m := fromRe.FindStringSubmatch(s)
		if m == nil {
			continue
		}
		device := strings.Trim(strings.TrimSpace(m[1]), `"'“”‘’`)
		if device == "" || len(device) > 64 {
			continue
		}
		r = Received{TS: h.TS, Device: device, Count: 1}
		if c := countRe.FindStringSubmatch(h.Title + " " + h.Text); c != nil {
			if n, err := strconv.Atoi(c[1]); err == nil && n > 0 {
				r.Count = n
			}
		}
		return r, true
	}
	return r, false
}

func knownPackage(p string) bool {
	for _, k := range Packages {
		if p == k {
			return true
		}
	}
	return false
}

// EnsureAccount creates the arrivals' account.
func EnsureAccount(ctx context.Context, st *store.Store) error {
	return st.UpsertAccount(ctx, &store.Account{ID: AccountID, Kind: "files", Network: Network, LoginID: "device", RemoteName: "Quick Share"})
}

// SetState records what the platform reports about the folder grant ("off" or "error").
func SetState(ctx context.Context, st *store.Store, state, msg string) error {
	if err := EnsureAccount(ctx, st); err != nil {
		return err
	}
	_, err := st.SetAccountState(ctx, AccountID, state, "", msg, "")
	return err
}

// Sync stores the new files of a folder listing. With complete, files is the whole folder, and
// stored arrivals whose file is no longer in it are removed.
func Sync(ctx context.Context, o Options, files []File, hints []Hint, complete bool) (*Result, error) {
	st := o.Store
	if o.Now == nil {
		o.Now = time.Now
	}
	now := o.Now()
	if err := EnsureAccount(ctx, st); err != nil {
		return nil, err
	}
	synced, _ := st.SourceState(ctx, AccountID, stateSynced)
	backfill := synced == ""

	var known []Received
	_, _ = st.SourceStateJSON(ctx, AccountID, stateHints, &known)
	for _, h := range hints {
		if r, ok := ParseHint(h); ok {
			known = append(known, r)
		}
	}
	kept := known[:0]
	for _, r := range known {
		if now.Sub(time.UnixMilli(r.TS)) < hintsKept {
			kept = append(kept, r)
		}
	}
	known = kept

	seen := map[string]int64{}
	_, _ = st.SourceStateJSON(ctx, AccountID, stateSeen, &seen)
	stillSeen := map[string]int64{}

	res := &Result{}
	keep := map[string]bool{}
	for i := range files {
		f := &files[i]
		if f.URI == "" || f.Size <= 0 || partial(f.Name) {
			continue
		}
		native := nativePrefix + f.URI
		keep[native] = true
		if existing, err := st.ItemByNativeID(ctx, native); err != nil {
			return res, err
		} else if existing != nil {
			continue
		}
		first := seen[f.URI]
		if first == 0 {
			first = now.UnixMilli()
		}
		hint := match(known, f.Modified, first)
		if hint == nil && !backfill && o.Names && now.Sub(time.UnixMilli(first)) < holdFor {
			stillSeen[f.URI] = first
			res.Deferred++
			continue
		}
		if err := o.store(ctx, f, native, hint, backfill, now); err != nil {
			return res, err
		}
		res.Added++
	}
	if complete {
		n, err := removeMissing(ctx, st, keep)
		if err != nil {
			return res, err
		}
		res.Removed = n
	}
	_ = st.SetSourceStateJSON(ctx, AccountID, stateHints, known)
	_ = st.SetSourceStateJSON(ctx, AccountID, stateSeen, stillSeen)
	_ = st.SetSourceState(ctx, AccountID, stateSynced, strconv.FormatInt(now.UnixMilli(), 10))
	total, _ := countFiles(ctx, st)
	_, _ = st.SetAccountState(ctx, AccountID, "CONNECTED", "", fmt.Sprintf("%d files", total), "")
	return res, nil
}

// partial is a file Quick Share is still writing.
func partial(name string) bool {
	n := strings.ToLower(name)
	return strings.HasSuffix(n, ".tmp") || strings.HasSuffix(n, ".part") || strings.HasSuffix(n, ".partial") || strings.HasPrefix(n, ".pending-")
}

// match picks the earliest "received" notification posted within the window after the file was
// written (or first seen, when the file's time is missing or kept from the sender).
func match(hints []Received, modified, firstSeen int64) *Received {
	var best *Received
	for i := range hints {
		h := &hints[i]
		if !within(h.TS, modified) && !within(h.TS, firstSeen) {
			continue
		}
		if best == nil || h.TS < best.TS {
			best = h
		}
	}
	return best
}

func within(hintTS, fileTS int64) bool {
	if fileTS <= 0 {
		return false
	}
	d := time.Duration(hintTS-fileTS) * time.Millisecond
	return d >= -matchBefore && d <= matchAfter
}

// msgType is the Matrix message type of a file by its MIME type.
func msgType(mime string) string {
	switch {
	case strings.HasPrefix(mime, "image/"):
		return "m.image"
	case strings.HasPrefix(mime, "video/"):
		return "m.video"
	case strings.HasPrefix(mime, "audio/"):
		return "m.audio"
	}
	return "m.file"
}

func summary(t, name string) string {
	switch t {
	case "m.image":
		return "Photo"
	case "m.video":
		return "Video"
	case "m.audio":
		return "Audio"
	}
	return strings.TrimSpace("File: " + name)
}

// deviceKey is a device's identity key: its name, lower-cased and trimmed.
func deviceKey(device string) string {
	return strings.ToLower(strings.Join(strings.Fields(device), " "))
}

func (o *Options) store(ctx context.Context, f *File, native string, hint *Received, backfill bool, now time.Time) error {
	st := o.Store
	device, key := unknownDevice, unknownKey
	if hint != nil {
		device, key = hint.Device, deviceKey(hint.Device)
	}
	title := "Quick Share · " + device

	identityID, created, err := st.EnsureIdentity(ctx, Network, key, "")
	if err != nil {
		return err
	}
	if created {
		if err = st.SetIdentityName(ctx, identityID, title); err != nil {
			return err
		}
		if _, err = people.Resolve(ctx, st, identityID); err != nil {
			return err
		}
	}
	convID, convCreated, err := st.EnsureConversation(ctx, convPrefix+key, AccountID, "dm")
	if err != nil {
		return err
	}
	if convCreated {
		_ = st.SetConversationTitle(ctx, convID, title)
		if err = st.AddConversationIdentity(ctx, convID, identityID); err != nil {
			return err
		}
	}

	ts := f.Modified
	if hint != nil {
		ts = hint.TS
	} else if ts <= 0 || ts > now.UnixMilli() {
		ts = now.UnixMilli()
	}
	mime := f.Mime
	if mime == "" {
		mime = "application/octet-stream"
	}
	t := msgType(mime)
	info := map[string]any{"mimetype": mime, "size": f.Size}
	if f.Width > 0 && f.Height > 0 {
		info["w"], info["h"] = f.Width, f.Height
	}
	via := map[string]any{"via": Network, "device": device}
	payload, _ := json.Marshal(map[string]any{
		"msgtype": t, "body": f.Name, "filename": f.Name, "info": info,
		"most.content_uri": f.URI, "most.arrival": via,
	})
	body := summary(t, f.Name)
	it := &store.Item{
		AccountID: AccountID, ConversationID: convID, Kind: "message", NativeID: native, EventType: "m.room.message",
		TS: ts, Summary: body, Payload: payload, BlobRef: f.URI, SenderIdentityID: &identityID,
	}
	inserted, err := st.InsertItem(ctx, it, !backfill)
	if err != nil || !inserted {
		return err
	}
	if o.Sink != nil {
		if full, err := st.GetItem(ctx, it.ID); err == nil && full != nil {
			it = full
		}
		// Quick Share posts its own "received" notification, so arrivals never notify.
		o.Sink.ItemAdded(ctx, it, false)
		o.Sink.ConversationChanged(ctx, convID)
	}
	return nil
}

func removeMissing(ctx context.Context, st *store.Store, keep map[string]bool) (int, error) {
	rows, err := st.DB.QueryContext(ctx, `SELECT id, native_id FROM most_item WHERE account_id = ? AND native_id LIKE ?`, AccountID, nativePrefix+"%")
	if err != nil {
		return 0, err
	}
	var gone []int64
	for rows.Next() {
		var id int64
		var native string
		if err = rows.Scan(&id, &native); err != nil {
			rows.Close()
			return 0, err
		}
		if !keep[native] {
			gone = append(gone, id)
		}
	}
	rows.Close()
	for _, id := range gone {
		if _, err = st.DB.ExecContext(ctx, `DELETE FROM most_item WHERE id = ?`, id); err != nil {
			return 0, err
		}
	}
	if len(gone) > 0 {
		if _, err = st.DeleteEmptyConversations(ctx, AccountID); err != nil {
			return len(gone), err
		}
	}
	return len(gone), nil
}

func countFiles(ctx context.Context, st *store.Store) (int, error) {
	var n int
	err := st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_item WHERE account_id = ?`, AccountID).Scan(&n)
	return n, err
}
