// Package signatures reads contact details from the signatures of stored email, for every email
// provider (email.md "Signatures", people.md "Email signatures"). It keeps per sender only derived
// data, feeds strong identifiers to the people grouping through one identity per sender on the
// emailsig network, and lists the rest as suggestions with their evidence.
package signatures

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"sync"

	"most/core/mailtext"
	"most/core/people"
	"most/core/sources/gmail"
	"most/core/store"
)

// Network holds one identity per sender whose signatures carry a strong identifier: its keys are
// the sender's address and those identifiers, so the people grouping links them by its own rules.
const Network = "emailsig"

const (
	prefScope = "signatures"
	prefOn    = "on"
	metaLive  = "signatures/live"
	metaBack  = "signatures/back"
	// ExtractorVersion is raised when reading changes enough to read everything again.
	ExtractorVersion = 1
	metaVersion      = "signatures/version"
)

// The bar for an automatic identifier (people.md "Email signatures").
const (
	strongMessages   = 3
	strongSender     = 0.8
	strongConfidence = 0.85
)

// Engine reads stored emails' signatures.
type Engine struct {
	St *store.Store
	// Raw returns a cached raw message by its blob reference; nil or an error falls back to the
	// stored text.
	Raw func(ref string) ([]byte, error)
	mu  sync.Mutex
}

// On reports the global setting, on by default.
func (e *Engine) On(ctx context.Context) bool {
	p, err := e.St.Prefs(ctx, prefScope)
	if err != nil {
		return false
	}
	return p[prefOn] != "off"
}

// SetOn sets the global setting. Turning it off deletes what was read and the identities it made;
// the user's decisions stay. It reports whether identities changed.
func (e *Engine) SetOn(ctx context.Context, on bool) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	v := "on"
	if !on {
		v = "off"
	}
	if err := e.St.SetPref(ctx, prefScope, prefOn, v); err != nil {
		return false, err
	}
	if on {
		return false, nil
	}
	return e.reset(ctx)
}

func (e *Engine) reset(ctx context.Context) (bool, error) {
	if err := e.St.ClearSignatures(ctx); err != nil {
		return false, err
	}
	for _, k := range []string{metaLive, metaBack} {
		if err := e.St.SetMeta(ctx, k, ""); err != nil {
			return false, err
		}
	}
	return e.dropIdentities(ctx, nil)
}

// Status is what Settings shows.
type Status struct {
	On       bool `json:"on"`
	Senders  int  `json:"senders"`
	Fields   int  `json:"fields"`
	Linked   int  `json:"linked"`
	Backfill bool `json:"backfill"`
}

// Status counts what was read.
func (e *Engine) Status(ctx context.Context) (*Status, error) {
	st := &Status{On: e.On(ctx)}
	db := e.St.DB
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_signature_sender WHERE signed > 0`).Scan(&st.Senders)
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_signature_field`).Scan(&st.Fields)
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_identity WHERE network = ?`, Network).Scan(&st.Linked)
	back, _ := e.St.Meta(ctx, metaBack)
	st.Backfill = st.On && back != "0"
	return st, nil
}

type itemRow struct {
	id      int64
	ts      int64
	payload string
	blob    string
}

// Result is what one pass did.
type Result struct {
	Read int
	// More is true when items are left for another pass.
	More bool
	// Identities is true when the emailsig identities changed.
	Identities bool
}

// Pass reads up to limit stored emails: new ones first, then, when backfill is allowed, older
// ones from the newest down.
func (e *Engine) Pass(ctx context.Context, backfill bool, limit int) (*Result, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	res := &Result{}
	if !e.On(ctx) {
		return res, nil
	}
	if v, _ := e.St.Meta(ctx, metaVersion); v != strconv.Itoa(ExtractorVersion) {
		// A newer reader: read everything again.
		if _, err := e.reset(ctx); err != nil {
			return res, err
		}
		if err := e.St.SetMeta(ctx, metaVersion, strconv.Itoa(ExtractorVersion)); err != nil {
			return res, err
		}
	}
	live, back, err := e.cursors(ctx)
	if err != nil {
		return res, err
	}
	items, err := e.items(ctx, `it.id > ? ORDER BY it.id`, live, limit)
	if err != nil {
		return res, err
	}
	corr := map[string]bool{}
	for _, it := range items {
		if err = e.read(ctx, it, corr); err != nil {
			return res, err
		}
		live = it.id
		res.Read++
	}
	if err = e.St.SetMeta(ctx, metaLive, strconv.FormatInt(live, 10)); err != nil {
		return res, err
	}
	res.More = len(items) == limit
	if backfill && back > 0 && res.Read < limit {
		want := limit - res.Read
		old, err := e.items(ctx, `it.id < ? ORDER BY it.id DESC`, back, want)
		if err != nil {
			return res, err
		}
		for _, it := range old {
			if err = e.read(ctx, it, corr); err != nil {
				return res, err
			}
			back = it.id
			res.Read++
		}
		if len(old) < want {
			back = 0
		}
		if err = e.St.SetMeta(ctx, metaBack, strconv.FormatInt(back, 10)); err != nil {
			return res, err
		}
		res.More = res.More || back > 0
	} else if back > 0 {
		res.More = true
	}
	if res.Read > 0 {
		if res.Identities, err = e.syncIdentities(ctx); err != nil {
			return res, err
		}
	}
	return res, nil
}

// BackfillLeft reports whether older emails remain to be read.
func (e *Engine) BackfillLeft(ctx context.Context) bool {
	v, _ := e.St.Meta(ctx, metaBack)
	return e.On(ctx) && v != "0"
}

// cursors returns the live cursor (the newest item read) and the backfill cursor (the oldest item
// read; 0 once history is done). The first pass starts both at the newest stored item.
func (e *Engine) cursors(ctx context.Context) (int64, int64, error) {
	l, err := e.St.Meta(ctx, metaLive)
	if err != nil {
		return 0, 0, err
	}
	b, err := e.St.Meta(ctx, metaBack)
	if err != nil {
		return 0, 0, err
	}
	if l == "" {
		var max sql.NullInt64
		if err = e.St.DB.QueryRowContext(ctx, `SELECT MAX(id) FROM most_item`).Scan(&max); err != nil {
			return 0, 0, err
		}
		live, back := max.Int64, max.Int64+1
		if err = e.St.SetMeta(ctx, metaLive, strconv.FormatInt(live, 10)); err != nil {
			return 0, 0, err
		}
		return live, back, e.St.SetMeta(ctx, metaBack, strconv.FormatInt(back, 10))
	}
	live, _ := strconv.ParseInt(l, 10, 64)
	back, _ := strconv.ParseInt(b, 10, 64)
	return live, back, nil
}

func (e *Engine) items(ctx context.Context, where string, arg int64, limit int) ([]itemRow, error) {
	if limit <= 0 {
		return nil, nil
	}
	rows, err := e.St.DB.QueryContext(ctx, `SELECT it.id, it.ts, it.payload, COALESCE(it.blob_ref, '') FROM most_item it
		WHERE it.kind = 'email' AND it.from_me = 0 AND `+where+` LIMIT ?`, arg, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []itemRow
	for rows.Next() {
		var r itemRow
		if err = rows.Scan(&r.id, &r.ts, &r.payload, &r.blob); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// read reads one email into its sender's record.
func (e *Engine) read(ctx context.Context, it itemRow, corr map[string]bool) error {
	p, err := gmail.DecodePayload(json.RawMessage(it.payload))
	if err != nil {
		return nil
	}
	sender := people.NormalizeEmail(p.From.Addr)
	if sender == "" || mailtext.AutomatedAddress(sender) {
		return nil
	}
	if bulk, _ := e.St.SenderIsBulk(ctx, sender); bulk {
		return nil
	}
	msg := mailtext.Message{Subject: p.Subject, InReplyTo: p.InReplyTo, References: p.References}
	var raw []byte
	if it.blob != "" && e.Raw != nil {
		raw, _ = e.Raw(it.blob)
	}
	if len(raw) > 0 {
		if gmail.IsBulk(raw) {
			return nil
		}
		parsed, err := gmail.Parse(raw)
		if err != nil {
			return nil
		}
		msg.Plain, msg.HTML = parsed.PlainText, parsed.HTML
	} else {
		// No cached message: the stored text, its quoted part after it.
		msg.Plain = p.Text + "\n\n" + p.Quoted
	}
	lines, err := e.St.SigLineCounts(ctx, sender)
	if err != nil {
		return err
	}
	from := mailtext.Sender{Name: p.From.Name, Addr: sender}
	seg := mailtext.Segment(msg)
	tail := mailtext.TailOf(seg.New())
	sig := mailtext.DetectTail(tail, from, func(h string) int { return lines[h] })
	rec := &store.SigMessage{Address: sender, Name: p.From.Name, TS: it.ts, Tail: tail.Hashes}
	if sig != nil {
		c, ok := corr[sender]
		if !ok {
			if c, err = e.St.Corresponded(ctx, sender); err != nil {
				return err
			}
			corr[sender] = c
		}
		if mailtext.Personal(sig, c) {
			rec.Fingerprint, rec.Confidence = sig.Fingerprint, sig.Confidence
			for _, f := range mailtext.Extract(sig, from) {
				rec.Fields = append(rec.Fields, store.SigField{Type: f.Type, Value: f.Value, Label: f.Label, Hash: f.Hash, Base: f.Confidence})
			}
		}
	}
	return e.St.RecordSigMessage(ctx, rec)
}

// Suggestion is one field of a person's signatures, with its evidence.
type Suggestion struct {
	Address    string  `json:"address"`
	Type       string  `json:"type"`
	Value      string  `json:"value"`
	Label      string  `json:"label,omitempty"`
	Confidence float64 `json:"confidence"`
	// Emails is the number of the sender's emails whose signature held it.
	Emails   int    `json:"emails"`
	LastTS   int64  `json:"last_ts"`
	Evidence string `json:"evidence"`
	// State is "", "accepted" or "rejected"; Linked is true when it is a key of the sender's
	// emailsig identity.
	State  string `json:"state,omitempty"`
	Linked bool   `json:"linked"`
}

// confidence is a field's confidence for its sender: its own, weighed by the sender's signature
// confidence, raised by the emails it was seen in.
func confidence(f *store.SigField, senderConf float64) float64 {
	n := f.Count
	if f.Lines > n {
		n = f.Lines
	}
	return mailtext.FieldConfidence(f.Base*(0.6+0.4*senderConf), n)
}

// Evidence says where a field comes from, in words.
func Evidence(emails int) string {
	if emails == 1 {
		return "From their email signature, seen in 1 email"
	}
	return fmt.Sprintf("From their email signature, seen in %d emails", emails)
}

// MinShown is the lowest confidence a suggestion is shown with.
const MinShown = 0.5

// ForAddresses returns the suggestions for a person's email addresses, best first: every field
// but the name (the person already has one) above MinShown, and those the user accepted.
// Rejected fields are left out.
func (e *Engine) ForAddresses(ctx context.Context, addresses []string) ([]*Suggestion, error) {
	if len(addresses) == 0 || !e.On(ctx) {
		return nil, nil
	}
	senders, err := e.St.SigSenders(ctx, addresses...)
	if err != nil {
		return nil, err
	}
	conf := map[string]float64{}
	for _, s := range senders {
		conf[s.Address] = s.Confidence
	}
	fields, err := e.St.SigFields(ctx, addresses...)
	if err != nil {
		return nil, err
	}
	linked, err := e.linkedKeys(ctx)
	if err != nil {
		return nil, err
	}
	var out []*Suggestion
	for _, f := range fields {
		if f.Type == mailtext.FieldName || f.State == "rejected" {
			continue
		}
		c := confidence(f, conf[f.Address])
		if c < MinShown && f.State != "accepted" {
			continue
		}
		out = append(out, &Suggestion{Address: f.Address, Type: f.Type, Value: f.Value, Label: f.Label, Confidence: round2(c),
			Emails: f.Count, LastTS: f.LastTS, Evidence: Evidence(f.Count), State: f.State,
			Linked: linked[f.Address+"|"+keyType(f.Type)+"|"+f.Value]})
	}
	// One value per type and address except phones, emails and links; best first.
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Type != out[j].Type {
			return typeOrder(out[i].Type) < typeOrder(out[j].Type)
		}
		return out[i].Confidence > out[j].Confidence
	})
	var kept []*Suggestion
	single := map[string]bool{}
	for _, s := range out {
		switch s.Type {
		case mailtext.FieldTitle, mailtext.FieldCompany, mailtext.FieldLocation, mailtext.FieldWebsite:
			k := s.Address + "|" + s.Type
			if single[k] {
				continue
			}
			single[k] = true
		}
		kept = append(kept, s)
	}
	return kept, nil
}

func round2(f float64) float64 { return float64(int(f*100+0.5)) / 100 }

func typeOrder(t string) int {
	for i, x := range []string{mailtext.FieldTitle, mailtext.FieldCompany, mailtext.FieldPhone, mailtext.FieldEmail,
		mailtext.FieldWebsite, mailtext.FieldLinkedIn, mailtext.FieldX, mailtext.FieldGitHub, mailtext.FieldLocation} {
		if x == t {
			return i
		}
	}
	return 99
}

func keyType(fieldType string) string {
	if fieldType == mailtext.FieldPhone {
		return "phone"
	}
	return fieldType
}

// Decide records the user's Link or Not right on a field and updates the identities. It reports
// whether they changed.
func (e *Engine) Decide(ctx context.Context, address, typ, value, state string) (bool, error) {
	address = people.NormalizeEmail(address)
	if address == "" {
		return false, errors.New("no address")
	}
	if err := e.St.SetSigDecision(ctx, address, typ, value, state); err != nil {
		return false, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.syncIdentities(ctx)
}

// linkedKeys are the current keys of the emailsig identities, as "address|type|value".
func (e *Engine) linkedKeys(ctx context.Context) (map[string]bool, error) {
	rows, err := e.St.DB.QueryContext(ctx, `SELECT i.native_id, k.type, k.value FROM most_identity i
		JOIN most_identity_key k ON k.identity_id = i.id WHERE i.network = ?`, Network)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var a, t, v string
		if err = rows.Scan(&a, &t, &v); err != nil {
			return nil, err
		}
		out[a+"|"+t+"|"+v] = true
	}
	return out, rows.Err()
}

// selfKeys are the phone and email keys of the user's own persons.
func (e *Engine) selfKeys(ctx context.Context) (map[string]bool, error) {
	rows, err := e.St.DB.QueryContext(ctx, `SELECT k.type, k.value FROM most_person p
		JOIN most_person_identity pi ON pi.person_id = p.id JOIN most_identity_key k ON k.identity_id = pi.identity_id
		WHERE p.is_self = 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var t, v string
		if err = rows.Scan(&t, &v); err != nil {
			return nil, err
		}
		out[t+"|"+v] = true
	}
	return out, rows.Err()
}

// Strong reports whether a field may become a key automatically (people.md "Email signatures"):
// a phone that is not a fax and is a mobile number, or another email that is not a role address;
// seen in the signatures of at least 3 of the sender's emails, with the sender's signature at
// confidence 0.8 or more and the field at 0.85 or more; found in no other sender's signature and
// not the user's own; and the user has written to the sender.
func Strong(f *store.SigField, senderConf float64, otherSenders int, corresponded bool) bool {
	switch f.Type {
	case mailtext.FieldPhone:
		if f.Label == mailtext.PhoneFax || !(f.Label == mailtext.PhoneMobile || mailtext.IsMobileNumber(f.Value)) {
			return false
		}
	case mailtext.FieldEmail:
		if mailtext.AutomatedAddress(f.Value) {
			return false
		}
	default:
		return false
	}
	return corresponded && otherSenders == 0 && f.Count >= strongMessages && senderConf >= strongSender &&
		confidence(f, senderConf) >= strongConfidence
}

// syncIdentities makes the emailsig identities match the strong and accepted identifiers.
func (e *Engine) syncIdentities(ctx context.Context) (bool, error) {
	fields, err := e.St.SigFields(ctx)
	if err != nil {
		return false, err
	}
	senders, err := e.St.SigSenders(ctx)
	if err != nil {
		return false, err
	}
	conf := map[string]float64{}
	for _, s := range senders {
		conf[s.Address] = s.Confidence
	}
	self, err := e.selfKeys(ctx)
	if err != nil {
		return false, err
	}
	owners := map[string]int{}
	for _, f := range fields {
		if f.Type == mailtext.FieldPhone || f.Type == mailtext.FieldEmail {
			owners[f.Type+"|"+f.Value]++
		}
	}
	want := map[string]map[[2]string]bool{}
	corr := map[string]bool{}
	for _, f := range fields {
		if f.Type != mailtext.FieldPhone && f.Type != mailtext.FieldEmail || f.State == "rejected" {
			continue
		}
		kt := keyType(f.Type)
		if self[kt+"|"+f.Value] {
			continue
		}
		ok := f.State == "accepted"
		if !ok {
			c, seen := corr[f.Address]
			if !seen {
				if c, err = e.St.Corresponded(ctx, f.Address); err != nil {
					return false, err
				}
				corr[f.Address] = c
			}
			ok = Strong(f, conf[f.Address], owners[f.Type+"|"+f.Value]-1, c)
		}
		if ok {
			if want[f.Address] == nil {
				want[f.Address] = map[[2]string]bool{}
			}
			want[f.Address][[2]string{kt, f.Value}] = true
		}
	}
	changed, err := e.dropIdentities(ctx, want)
	if err != nil {
		return changed, err
	}
	for addr, keys := range want {
		id, created, err := e.St.EnsureIdentity(ctx, Network, addr, "")
		if err != nil {
			return changed, err
		}
		changed = changed || created
		have, err := e.St.IdentityKeys(ctx, id)
		if err != nil {
			return changed, err
		}
		cur := map[[2]string]bool{}
		for _, k := range have {
			cur[k] = true
		}
		keys[[2]string{"email", addr}] = true
		for k := range keys {
			if !cur[k] {
				if err = e.St.AddIdentityKey(ctx, id, k[0], k[1]); err != nil {
					return changed, err
				}
				changed = true
			}
		}
		for k := range cur {
			if !keys[k] {
				if err = e.St.RemoveIdentityKey(ctx, id, k[0], k[1]); err != nil {
					return changed, err
				}
				changed = true
			}
		}
	}
	return changed, nil
}

// dropIdentities deletes the emailsig identities of senders not in keep.
func (e *Engine) dropIdentities(ctx context.Context, keep map[string]map[[2]string]bool) (bool, error) {
	rows, err := e.St.DB.QueryContext(ctx, `SELECT id, native_id FROM most_identity WHERE network = ?`, Network)
	if err != nil {
		return false, err
	}
	var drop []int64
	for rows.Next() {
		var id int64
		var addr string
		if err = rows.Scan(&id, &addr); err != nil {
			rows.Close()
			return false, err
		}
		if keep[addr] == nil {
			drop = append(drop, id)
		}
	}
	rows.Close()
	for _, id := range drop {
		if err = e.St.DeleteIdentity(ctx, id); err != nil {
			return false, err
		}
	}
	return len(drop) > 0, nil
}

// Places are the sender locations for the location framework: one per sender, the best.
type Place struct {
	Address    string
	Text       string
	Precision  string // mailtext.PrecisionAddress or PrecisionCity
	Confidence float64
	Emails     int
	LastTS     int64
}

// Places returns each sender's best location, above MinShown and not rejected.
func (e *Engine) Places(ctx context.Context) ([]Place, error) {
	if !e.On(ctx) {
		return nil, nil
	}
	senders, err := e.St.SigSenders(ctx)
	if err != nil {
		return nil, err
	}
	conf := map[string]float64{}
	for _, s := range senders {
		conf[s.Address] = s.Confidence
	}
	fields, err := e.St.SigFields(ctx)
	if err != nil {
		return nil, err
	}
	best := map[string]Place{}
	for _, f := range fields {
		if f.Type != mailtext.FieldLocation || f.State == "rejected" {
			continue
		}
		c := confidence(f, conf[f.Address])
		if c < MinShown && f.State != "accepted" {
			continue
		}
		if b, ok := best[f.Address]; !ok || c > b.Confidence {
			best[f.Address] = Place{Address: f.Address, Text: f.Value, Precision: f.Label, Confidence: c, Emails: f.Count, LastTS: f.LastTS}
		}
	}
	out := make([]Place, 0, len(best))
	for _, p := range best {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Address < out[j].Address })
	return out, nil
}
