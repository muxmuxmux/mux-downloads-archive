// Package calllog writes the phone's own call history (Android CallLog.Calls) as call items
// (phone.md). The platform reads the call log and sends its rows; Sync stores each row once, as an
// item in the conversation of its number, whose identity carries the phone key, so the calls join
// the person who has that number.
package calllog

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/nyaruka/phonenumbers"

	"most/core/localmx"
	"most/core/people"
	"most/core/store"
)

// Network is the call history's network name.
const Network = store.PhoneHistoryNetwork

// AccountID is the one account of the phone's call history.
const AccountID = store.PhoneHistoryAccount

// Call types of Android's CallLog.Calls.TYPE.
const (
	TypeIncoming  = 1
	TypeOutgoing  = 2
	TypeMissed    = 3
	TypeVoicemail = 4
	TypeRejected  = 5
	TypeBlocked   = 6
	TypeExternal  = 7 // answered on another device
)

// Call is one call-log row as the platform reads it.
type Call struct {
	ID           int64  `json:"id"`       // CallLog.Calls._ID
	Number       string `json:"number"`   // as dialled or received; empty for a hidden number
	Type         int    `json:"type"`     // CallLog.Calls.TYPE
	Date         int64  `json:"date"`     // unix ms
	Duration     int64  `json:"duration"` // seconds
	Name         string `json:"name"`     // the dialer's cached contact name
	SIM          string `json:"sim"`      // the phone account's label
	Region       string `json:"region"`   // the SIM's country, for numbers without a country code
	Video        bool   `json:"video"`
	Presentation int    `json:"presentation"` // number presentation, 0 for older importers
	Features     int    `json:"features"`
}

// Sink receives new call items.
type Sink interface {
	ItemAdded(ctx context.Context, it *store.Item, notify bool)
	ConversationChanged(ctx context.Context, conversationID int64)
}

// Options configure a sync.
type Options struct {
	Store *store.Store
	Sink  Sink
	// Region reads numbers without a country code when a row has no SIM region.
	Region string
	// NotifyMissed lets a missed call less than an hour old notify (off by default; phone.md).
	NotifyMissed bool
	// EvidenceThrough is the platform's query start time. Zero means the importer didn't supply
	// discovery metadata, so it cannot certify the full history.
	EvidenceThrough int64
	Now             func() time.Time
}

// Result says what a sync did.
type Result struct {
	Added   int   `json:"added"`
	Removed int   `json:"removed"`
	LastID  int64 `json:"last_id"`
}

const (
	stateLastID        = "last_id"
	stateLastFull      = "last_full"
	EvidenceThroughKey = "evidence_through"
	nativePrefix       = "androidcalllog/call/"
	convPrefix         = "androidcalllog/"
	privateKey         = "private"
	notifyWindow       = time.Hour
)

// LastID is the highest call-log row ID stored, so the platform sends only newer rows.
func LastID(ctx context.Context, st *store.Store) (int64, error) {
	v, err := st.SourceState(ctx, AccountID, stateLastID)
	if err != nil || v == "" {
		return 0, err
	}
	return strconv.ParseInt(v, 10, 64)
}

// LastFull is when the last full reconcile ran (unix ms), or 0.
func LastFull(ctx context.Context, st *store.Store) int64 {
	v, _ := st.SourceState(ctx, AccountID, stateLastFull)
	n, _ := strconv.ParseInt(v, 10, 64)
	return n
}

// EnsureAccount creates the call history's account.
func EnsureAccount(ctx context.Context, st *store.Store) error {
	return st.UpsertAccount(ctx, &store.Account{ID: AccountID, Kind: "calls", Network: Network, LoginID: "device", RemoteName: "Phone calls"})
}

// SetState records what the platform reports about access ("off", "restricted" or "error").
func SetState(ctx context.Context, st *store.Store, state, msg string) error {
	if err := EnsureAccount(ctx, st); err != nil {
		return err
	}
	_, err := st.SetAccountState(ctx, AccountID, state, "", msg, "")
	return err
}

// Sync stores calls. With full, calls is the whole call log, and stored calls missing from it (the
// user deleted them on the phone) are removed.
func Sync(ctx context.Context, o Options, calls []Call, full bool) (*Result, error) {
	st := o.Store
	if o.Now == nil {
		o.Now = time.Now
	}
	if err := EnsureAccount(ctx, st); err != nil {
		return nil, err
	}
	last, err := LastID(ctx, st)
	if err != nil {
		return nil, err
	}
	res := &Result{LastID: last}
	keep := map[string]bool{}
	for i := range calls {
		c := &calls[i]
		native := NativeID(c.ID)
		keep[native] = true
		added, err := o.store(ctx, c, native)
		if err != nil {
			return res, err
		}
		if added {
			res.Added++
		}
		res.LastID = max(res.LastID, c.ID)
	}
	if full {
		n, err := removeMissing(ctx, st, keep)
		if err != nil {
			return res, err
		}
		res.Removed = n
		if err = st.SetSourceState(ctx, AccountID, stateLastFull, strconv.FormatInt(o.Now().UnixMilli(), 10)); err != nil {
			return res, err
		}
	}
	if o.EvidenceThrough > 0 {
		if err = st.SetSourceState(ctx, AccountID, EvidenceThroughKey, strconv.FormatInt(o.EvidenceThrough, 10)); err != nil {
			return res, err
		}
		if full {
			if err = st.SetSourceState(ctx, AccountID, store.CallDiscoveryFull, strconv.FormatInt(o.EvidenceThrough, 10)); err != nil {
				return res, err
			}
		}
	}
	if err = st.SetSourceState(ctx, AccountID, stateLastID, strconv.FormatInt(res.LastID, 10)); err != nil {
		return res, err
	}
	total, _ := countCalls(ctx, st)
	_, _ = st.SetAccountState(ctx, AccountID, "CONNECTED", "", fmt.Sprintf("%d calls", total), "")
	return res, nil
}

// key is the number's stored form: E.164 when it parses, else its digits, else "private".
func key(number, region string) (k, e164 string) {
	number = strings.TrimSpace(number)
	if number == "" || strings.HasPrefix(number, "-") { // Android's PRESENTATION_* placeholders
		return privateKey, ""
	}
	if e := people.NormalizePhone(number, region); e != "" {
		return e, e
	}
	var b strings.Builder
	for _, r := range number {
		if r >= '0' && r <= '9' || r == '+' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return privateKey, ""
	}
	return b.String(), ""
}

// pretty formats an E.164 number for a title ("+1 613-555-0100").
func pretty(e164, fallback string) string {
	if e164 == "" {
		return fallback
	}
	if num, err := phonenumbers.Parse(e164, ""); err == nil {
		return phonenumbers.Format(num, phonenumbers.INTERNATIONAL)
	}
	return e164
}

func (o *Options) store(ctx context.Context, c *Call, native string) (bool, error) {
	st := o.Store
	region := c.Region
	if region == "" {
		region = o.Region
	}
	k, e164 := key(c.Number, region)
	if existing, err := st.ItemByNativeID(ctx, native); err != nil {
		return false, err
	} else if existing != nil {
		return false, o.updateDiscoveryEvidence(ctx, existing, c, k, region)
	}
	title := strings.TrimSpace(c.Name)
	if title == "" {
		title = pretty(e164, c.Number)
	}
	if k == privateKey {
		title = "Private number"
	}

	identityID, created, err := st.EnsureIdentity(ctx, Network, k, "")
	if err != nil {
		return false, err
	}
	if created {
		if e164 != "" {
			if err = st.AddIdentityKey(ctx, identityID, "phone", e164); err != nil {
				return false, err
			}
		}
		if err = st.SetIdentityName(ctx, identityID, title); err != nil {
			return false, err
		}
		if _, err = people.Resolve(ctx, st, identityID); err != nil {
			return false, err
		}
	}
	convID, convCreated, err := st.EnsureConversation(ctx, convPrefix+k, AccountID, "dm")
	if err != nil {
		return false, err
	}
	if convCreated {
		_ = st.SetConversationTitle(ctx, convID, title)
		if err = st.AddConversationIdentity(ctx, convID, identityID); err != nil {
			return false, err
		}
	}

	info := describe(c)
	body := summary(info)
	payload := map[string]any{
		"msgtype": "m.notice", "body": body,
		"com.beeper.action_message": map[string]string{"type": "call", "call_type": info.Type},
		"most.call_state":           info.State, "most.call_direction": info.Direction,
		"most.call_duration": info.DurationSec, "most.call_sim": info.SIM, "most.call_number": c.Number,
	}
	if o.EvidenceThrough > 0 {
		for key, value := range discoveryEvidence(c, c.Presentation) {
			payload[key] = value
		}
	}
	raw, _ := json.Marshal(payload)
	it := &store.Item{
		AccountID: AccountID, ConversationID: convID, Kind: "call", NativeID: native, EventType: localmx.CallEventType,
		FromMe: info.Direction == "outgoing", TS: c.Date, Summary: body, Payload: raw,
	}
	if !it.FromMe {
		it.SenderIdentityID = &identityID
	}
	missed := info.State == "missed"
	inserted, err := st.InsertItem(ctx, it, missed)
	if err != nil || !inserted {
		return false, err
	}
	if o.Sink != nil {
		if full, err := st.GetItem(ctx, it.ID); err == nil && full != nil {
			it = full
		}
		notify := missed && o.NotifyMissed && o.Now().Sub(time.UnixMilli(c.Date)) < notifyWindow
		o.Sink.ItemAdded(ctx, it, notify)
		o.Sink.ConversationChanged(ctx, convID)
	}
	return true, nil
}

func discoveryEvidence(c *Call, presentation int) map[string]any {
	// Android Calls.FEATURES_PULLED_EXTERNALLY and FEATURES_GROUP_CALL (the latter from API 37).
	const ambiguousFeatures = 2 | 512
	return map[string]any{
		"most.call_android_type": c.Type, "most.call_android_presentation": presentation,
		"most.call_android_duration": c.Duration, "most.call_android_group": c.Features&ambiguousFeatures != 0,
	}
}

// Keep existing timeline rows as they were while annotating the provider rows present now. The
// provider can complete a row after its first insert, so an item's original kind is not evidence.
func (o *Options) updateDiscoveryEvidence(ctx context.Context, item *store.Item, c *Call, number, region string) error {
	if o.EvidenceThrough == 0 || item.AccountID != AccountID || item.Kind != "call" {
		return nil
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(item.Payload, &payload); err != nil || payload == nil {
		return err
	}
	var oldNumber string
	_ = json.Unmarshal(payload["most.call_number"], &oldNumber)
	presentation := c.Presentation
	if old, _ := key(oldNumber, region); old != number {
		presentation = 0
	}
	changed := false
	for name, value := range discoveryEvidence(c, presentation) {
		raw, _ := json.Marshal(value)
		if string(payload[name]) != string(raw) {
			changed = true
			payload[name] = raw
		}
	}
	if !changed {
		return nil
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = o.Store.DB.ExecContext(ctx, `UPDATE most_item SET payload = ? WHERE id = ? AND account_id = ?`, string(raw), item.ID, AccountID)
	return err
}

func describe(c *Call) localmx.CallInfo {
	info := localmx.CallInfo{Type: "voice", Direction: "incoming", DurationSec: int(c.Duration), SIM: c.SIM, Number: c.Number}
	if c.Video {
		info.Type = "video"
	}
	switch c.Type {
	case TypeOutgoing:
		info.Direction, info.State = "outgoing", "ended"
	case TypeMissed:
		info.State = "missed"
	case TypeVoicemail:
		info.State = "voicemail"
	case TypeRejected:
		info.State = "rejected"
	case TypeBlocked:
		info.State = "blocked"
	default: // incoming, answered elsewhere and unknown types
		info.State = "ended"
	}
	return info
}

// summary is a call's timeline text, such as "Missed call" or "Outgoing call · 4:12".
func summary(info localmx.CallInfo) string {
	kind := "call"
	if info.Type == "video" {
		kind = "video call"
	}
	switch info.State {
	case "missed":
		return "Missed " + kind
	case "rejected":
		return "Declined " + kind
	case "blocked":
		return "Blocked " + kind
	case "voicemail":
		return "Voicemail"
	}
	dir := "Incoming"
	if info.Direction == "outgoing" {
		dir = "Outgoing"
	}
	s := dir + " " + kind
	if info.DurationSec > 0 {
		s += " · " + duration(info.DurationSec)
	}
	return s
}

func duration(sec int) string {
	if sec >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", sec/3600, sec%3600/60, sec%60)
	}
	return fmt.Sprintf("%d:%02d", sec/60, sec%60)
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

func countCalls(ctx context.Context, st *store.Store) (int, error) {
	var n int
	err := st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_item WHERE account_id = ?`, AccountID).Scan(&n)
	return n, err
}

// NativeID is the native ID of the call item of a call-log row.
func NativeID(rowID int64) string { return nativePrefix + strconv.FormatInt(rowID, 10) }
