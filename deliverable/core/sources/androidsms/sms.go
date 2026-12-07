// Package androidsms copies eligible rows of the Android SMS provider into the local inbox.
package androidsms

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"most/core/people"
	"most/core/store"
)

const (
	Network            = "androidsms"
	AccountID          = Network + ":device"
	Standby            = "SMS_STANDBY"
	cursorKey          = "last_id"
	scanKey            = "provider_scan"
	conversationPrefix = Network + "/thread/"
	Inbox              = 1
	Sent               = 2
	BatchSize          = 128
)

// Row is one sent or received plain SMS as Android reports it.
type Row struct {
	ID      int64  `json:"id"`
	Date    int64  `json:"date"`
	Type    int    `json:"type"`
	Address string `json:"address"`
	Body    string `json:"body"`
}

// ScanState is the last provider row examined and the unfinished rows still being followed.
type ScanState struct {
	Through int64   `json:"through"`
	Waiting []int64 `json:"waiting,omitempty"`
}

// ScanPage describes a bounded provider scan alongside the finalized messages it found.
type ScanPage struct {
	Base    int64   `json:"base"`
	Through int64   `json:"through"`
	Recheck []int64 `json:"recheck,omitempty"`
	Waiting []int64 `json:"waiting,omitempty"`
}

type Status struct {
	Enabled bool       `json:"enabled"`
	Active  bool       `json:"active"`
	AfterID int64      `json:"after_id"`
	State   string     `json:"state,omitempty"`
	Scan    *ScanState `json:"scan,omitempty"`
}

func bridgeReady(ctx context.Context, st *store.Store) (bool, error) {
	var ready bool
	err := st.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM most_account
		WHERE network = 'gmessages' AND state IN ('CONNECTED', 'BACKFILLING', 'CONNECTING', 'STARTING'))`).Scan(&ready)
	return ready, err
}

func State(ctx context.Context, st *store.Store) (Status, error) {
	acc, err := st.GetAccount(ctx, AccountID)
	if err != nil || acc == nil {
		return Status{}, err
	}
	ready, err := bridgeReady(ctx, st)
	if err != nil {
		return Status{}, err
	}
	last, err := st.SourceState(ctx, AccountID, cursorKey)
	if err != nil {
		return Status{}, err
	}
	id, _ := strconv.ParseInt(last, 10, 64)
	status := Status{Enabled: true, Active: !ready && acc.State == "CONNECTED", AfterID: id, State: acc.State}
	var scan ScanState
	if ok, err := st.SourceStateJSON(ctx, AccountID, scanKey, &scan); err != nil {
		return Status{}, err
	} else if ok {
		status.Scan = &scan
		status.AfterID = max(status.AfterID, scan.Through)
	}
	return status, nil
}

// RefreshAccess records the platform's actual access and the bridge's current availability.
func RefreshAccess(ctx context.Context, st *store.Store, granted, providerError bool) (Status, bool, error) {
	acc, err := st.GetAccount(ctx, AccountID)
	if err != nil || acc == nil {
		return Status{}, false, err
	}
	ready, err := bridgeReady(ctx, st)
	if err != nil {
		return Status{}, false, err
	}
	state, message := "CONNECTED", ""
	switch {
	case !granted:
		state, message = "ACCESS_OFF", "SMS access off"
	case ready:
		state, message = Standby, "Google Messages is connected or syncing"
	case providerError:
		state, message = "UNKNOWN_ERROR", "Android's SMS provider could not be read"
	}
	changed, err := st.SetAccountState(ctx, AccountID, state, "", message, "")
	if err != nil {
		return Status{}, false, err
	}
	status, err := State(ctx, st)
	return status, changed, err
}

func Enable(ctx context.Context, st *store.Store) error {
	return st.UpsertAccount(ctx, &store.Account{ID: AccountID, Kind: "sms", Network: Network, LoginID: "device", RemoteName: "On this phone"})
}

var senderID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._&-]{0,29}$`)
var dialable = regexp.MustCompile(`^\+[1-9][0-9]{5,14}$`)

func addressOf(raw, region string) (key, phone string) {
	raw = strings.TrimSpace(raw)
	if phone := people.NormalizePhone(raw, region); phone != "" {
		return phone, phone
	}
	if senderID.MatchString(raw) {
		return "sender:" + strings.ToUpper(raw), ""
	}
	return "", ""
}

func ComposeNumber(conv *store.Conversation) string {
	if conv.AccountID != AccountID {
		return ""
	}
	key, ok := strings.CutPrefix(conv.NativeID, conversationPrefix)
	if !ok || !dialable.MatchString(key) {
		return ""
	}
	return key
}

// Sync accepts one page from a client using the original finalized-row cursor.
func Sync(ctx context.Context, st *store.Store, region string, rows []Row) (Status, []*store.Item, error) {
	return SyncProvider(ctx, st, region, rows, nil)
}

// SyncProvider accepts a page of finalized messages and optional provider scan progress.
// Inactive or obsolete pages cannot advance their cursor.
func SyncProvider(ctx context.Context, st *store.Store, region string, rows []Row, page *ScanPage) (Status, []*store.Item, error) {
	status, err := State(ctx, st)
	if err != nil || !status.Active {
		return status, nil, err
	}
	if len(rows) > BatchSize {
		return status, nil, errors.New("SMS page is too large")
	}
	var next *ScanState
	if page != nil {
		var current ScanState
		if status.Scan != nil {
			current = *status.Scan
		}
		if page.Base != current.Through {
			return status, nil, nil
		}
		next, err = advanceScan(current, *page, rows)
		if err != nil {
			return status, nil, err
		}
	}
	var items []*store.Item
	for _, row := range rows {
		if page == nil && row.ID <= status.AfterID {
			continue
		}
		item, err := insert(ctx, st, row, region)
		if err != nil {
			return status, nil, err
		}
		if item != nil {
			items = append(items, item)
		}
		status.AfterID = max(status.AfterID, row.ID)
	}
	if next == nil {
		err = st.SetSourceState(ctx, AccountID, cursorKey, strconv.FormatInt(status.AfterID, 10))
	} else {
		err = st.SetSourceStateJSON(ctx, AccountID, scanKey, next)
	}
	if err != nil {
		return status, items, err
	}
	status, err = State(ctx, st)
	return status, items, err
}

func advanceScan(current ScanState, page ScanPage, rows []Row) (*ScanState, error) {
	invalid := errors.New("invalid SMS scan page")
	if page.Through < page.Base || len(page.Recheck) > BatchSize || len(page.Waiting) > BatchSize {
		return nil, invalid
	}
	waiting := make(map[int64]bool, len(current.Waiting))
	for _, id := range current.Waiting {
		waiting[id] = true
	}
	rechecked := make(map[int64]bool, len(page.Recheck))
	for _, id := range page.Recheck {
		if !waiting[id] {
			return nil, invalid
		}
		rechecked[id] = true
		delete(waiting, id)
	}
	inPage := func(id int64) bool { return id > page.Base && id <= page.Through || rechecked[id] }
	for _, id := range page.Waiting {
		if !inPage(id) {
			return nil, invalid
		}
		waiting[id] = true
	}
	for _, row := range rows {
		if !inPage(row.ID) || (row.Type != Inbox && row.Type != Sent) || waiting[row.ID] {
			return nil, invalid
		}
	}
	next := &ScanState{Through: page.Through, Waiting: make([]int64, 0, len(waiting))}
	for id := range waiting {
		next.Waiting = append(next.Waiting, id)
	}
	slices.Sort(next.Waiting)
	return next, nil
}

func insert(ctx context.Context, st *store.Store, row Row, region string) (*store.Item, error) {
	if row.Date <= 0 || strings.TrimSpace(row.Body) == "" || (row.Type != Inbox && row.Type != Sent) {
		return nil, nil
	}
	key, phone := addressOf(row.Address, region)
	if key == "" {
		return nil, nil
	}
	native := Network + "/message/" + strconv.FormatInt(row.ID, 10) + "/" + strconv.FormatInt(row.Date, 10)
	if existing, err := st.ItemByNativeID(ctx, native); err != nil || existing != nil {
		return nil, err
	}
	name := strings.TrimSpace(row.Address)
	if phone != "" {
		name = phone
	}
	identity, _, err := st.EnsureIdentity(ctx, Network, key, "")
	if err != nil {
		return nil, err
	}
	if phone != "" {
		if err = st.AddIdentityKey(ctx, identity, "phone", phone); err != nil {
			return nil, err
		}
	}
	if err = st.SetIdentityName(ctx, identity, name); err != nil {
		return nil, err
	}
	if _, err = people.Resolve(ctx, st, identity); err != nil {
		return nil, err
	}
	conv, _, err := st.EnsureConversation(ctx, conversationPrefix+key, AccountID, "dm")
	if err != nil {
		return nil, err
	}
	if err = st.AddConversationIdentity(ctx, conv, identity); err != nil {
		return nil, err
	}
	if err = st.SetConversationTitle(ctx, conv, name); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(map[string]string{"msgtype": "m.text", "body": row.Body})
	if err != nil {
		return nil, err
	}
	item := &store.Item{AccountID: AccountID, ConversationID: conv, Kind: "message", EventType: "m.room.message",
		NativeID: native, TS: row.Date, FromMe: row.Type == Sent, Summary: row.Body, Payload: payload}
	if !item.FromMe {
		item.SenderIdentityID = &identity
	}
	inserted, err := st.InsertItem(ctx, item, false)
	if !inserted || err != nil {
		return nil, err
	}
	return item, nil
}
