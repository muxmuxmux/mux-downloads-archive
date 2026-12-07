package gphotos

import (
	"context"
	"encoding/json"
	"html"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"most/core/sources/exports"
	"most/core/sources/gmail"
	"most/core/store"
)

// Takeout's "Your Google data is ready" emails (google-photos.md, step 1): the core reads the part
// links and the expiry date from the emails already in the store. The wording is [unverified];
// only English is read.

// takeoutSender is the address Takeout writes from.
const takeoutSender = "noreply@google.com"

// exportWindow is how far back export emails are looked for.
const exportWindow = 45 * 24 * time.Hour

// assumedLife is how long a link lasts when the email gives no date [unverified].
const assumedLife = 7 * 24 * time.Hour

var (
	subjectRe = regexp.MustCompile(`(?i)(google data is ready|google photos data is ready|takeout.*ready|ready to download)`)
	urlRe     = regexp.MustCompile(`https://[^\s"'<>)\]]+`)
	archiveRe = regexp.MustCompile(`^/manage/archive/([A-Za-z0-9_-]+)`)
	expiryRe  = regexp.MustCompile(`(?i)(?:until|expires?(?: on)?|available until|by)\s+(?:[A-Za-z]+,\s+)?([A-Za-z]{3,9}\.? \d{1,2}, \d{4})`)
)

// Export is one export email with its links.
type Export struct {
	ID     string `json:"id"`
	ItemID int64  `json:"item_id"`
	// ConversationID is the email's conversation, where its import bar shows.
	ConversationID int64 `json:"conversation_id"`
	TS             int64 `json:"ts"`
	Expires        int64 `json:"expires"`
	Expired        bool  `json:"expired"`
	// Links are the export's part download links when the email lists them, else its Manage page
	// (takeout.google.com/manage/archive/<id>), whose Download buttons give the parts.
	Links []string `json:"links"`
	// Manage is the export's Manage page, when the email links it.
	Manage string `json:"manage,omitempty"`
	// Parts are how many part links the email has, 0 when it links only the Manage page; Done how
	// many parts of the export are read.
	Parts     int               `json:"parts"`
	Done      int               `json:"done"`
	ReadyMail exports.ReadyMail `json:"-"`
}

// TakeoutLink reads one link of a Takeout email: a Manage page (directly, or wrapped in Google's
// account chooser as its continue address) or a part's download link (j and i parameters). kind is
// "manage" or "download", id the export's ID (the archive ID, or j), index the part's index.
func TakeoutLink(raw string) (link, kind, id string, index int, ok bool) {
	u, secure := exports.HTTPS(html.UnescapeString(raw))
	if !secure {
		return "", "", "", 0, false
	}
	if strings.EqualFold(u.Host, "accounts.google.com") {
		if c := u.Query().Get("continue"); TakeoutEndpoints.Allows(c) {
			return TakeoutLink(c)
		}
		return "", "", "", 0, false
	}
	if !strings.EqualFold(u.Host, "takeout.google.com") || u.Scheme != "https" {
		return "", "", "", 0, false
	}
	if m := archiveRe.FindStringSubmatch(u.Path); m != nil {
		return "https://takeout.google.com" + m[0], "manage", m[1], 0, true
	}
	q := u.Query()
	if j := q.Get("j"); j != "" && strings.Contains(u.Path, "download") {
		i, err := strconv.Atoi(q.Get("i"))
		if err != nil {
			i = -1
		}
		return u.String(), "download", j, i, true
	}
	return "", "", "", 0, false
}

// ParseExport reads one email. ok is false unless it is from Takeout and links the export.
func ParseExport(from, subject, text, htmlBody string, ts time.Time) (Export, bool) {
	if !strings.EqualFold(strings.TrimSpace(from), takeoutSender) || !subjectRe.MatchString(subject) {
		return Export{}, false
	}
	byIndex := map[int]string{}
	id, manage := "", ""
	for _, raw := range urlRe.FindAllString(text+"\n"+htmlBody, -1) {
		link, kind, lid, i, ok := TakeoutLink(raw)
		if !ok {
			continue
		}
		if id == "" {
			id = lid
		}
		switch {
		case kind == "manage" && manage == "":
			manage, id = link, lid
		case kind == "download" && (lid == id || manage != ""):
			if i < 0 {
				i = len(byIndex)
			}
			if _, ok := byIndex[i]; !ok {
				byIndex[i] = link
			}
		}
	}
	if len(byIndex) == 0 && manage == "" {
		return Export{}, false
	}
	var idx []int
	for i := range byIndex {
		idx = append(idx, i)
	}
	sort.Ints(idx)
	e := Export{ID: id, TS: ts.UnixMilli(), Manage: manage}
	for _, i := range idx {
		e.Links = append(e.Links, byIndex[i])
	}
	e.Parts = len(e.Links)
	if len(e.Links) == 0 {
		e.Links = []string{manage}
	}
	e.Expires = ts.Add(assumedLife).UnixMilli()
	if m := expiryRe.FindStringSubmatch(text + "\n" + stripTags(htmlBody)); m != nil {
		for _, layout := range []string{"January 2, 2006", "Jan 2, 2006", "Jan. 2, 2006"} {
			if t, err := time.ParseInLocation(layout, m[1], ts.Location()); err == nil {
				e.Expires = t.Add(24*time.Hour - time.Second).UnixMilli()
				break
			}
		}
	}
	return e, true
}

var tagRe = regexp.MustCompile(`<[^>]*>`)

func stripTags(s string) string { return html.UnescapeString(tagRe.ReplaceAllString(s, " ")) }

// Exports lists the export emails of the last 45 days, newest first, with how many of their parts
// are read. blobs, when set, reads a stored message for its HTML.
func Exports(ctx context.Context, st *store.Store, now time.Time, blobs func(ref string) ([]byte, error)) ([]Export, error) {
	rows, err := st.DB.QueryContext(ctx, `SELECT id, conversation_id, ts, payload, blob_ref, account_id FROM most_item
		WHERE kind = 'email' AND NOT from_me AND ts >= ?
		AND (summary LIKE '%data is ready%' OR summary LIKE '%Takeout%' OR summary LIKE '%ready to download%') ORDER BY ts DESC LIMIT 50`,
		now.Add(-exportWindow).UnixMilli())
	if err != nil {
		return nil, err
	}
	type row struct {
		id      int64
		conv    int64
		ts      int64
		payload string
		blob    string
		mailbox string
	}
	var rs []row
	for rows.Next() {
		var r row
		if err = rows.Scan(&r.id, &r.conv, &r.ts, &r.payload, &r.blob, &r.mailbox); err != nil {
			rows.Close()
			return nil, err
		}
		rs = append(rs, r)
	}
	rows.Close()
	out := []Export{}
	seen := map[string]bool{}
	for _, r := range rs {
		p, err := gmail.DecodePayload(json.RawMessage(r.payload))
		if err != nil {
			continue
		}
		network, mailbox, _ := strings.Cut(r.mailbox, ":")
		ready := exports.ReadyMail{MailboxNetwork: network, MailboxAddress: mailbox, From: p.From.Addr, To: p.To, Auth: p.Auth}
		// Old mail without a verdict can be opened manually; a failed verdict is rejected.
		if p.Auth != nil && !ready.Authenticated() {
			continue
		}
		var htmlBody string
		if r.blob != "" && blobs != nil {
			if raw, err := blobs(r.blob); err == nil {
				if parsed, err := gmail.Parse(raw); err == nil && parsed != nil {
					htmlBody = parsed.HTML
				}
			}
		}
		e, ok := ParseExport(p.From.Addr, p.Subject, p.Text, htmlBody, time.UnixMilli(r.ts).In(now.Location()))
		if !ok || seen[e.ID] {
			continue
		}
		seen[e.ID] = true
		e.ItemID, e.ConversationID, e.ReadyMail = r.id, r.conv, ready
		e.Expired = now.UnixMilli() > e.Expires
		if err = st.DB.QueryRowContext(ctx, `SELECT COUNT(DISTINCT part_index) FROM most_gphotos_part WHERE export_id = ? AND state = ?`,
			e.ID, StateDone).Scan(&e.Done); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}
