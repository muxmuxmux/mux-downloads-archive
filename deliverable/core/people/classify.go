package people

import (
	"context"
	"database/sql"
	"sort"
	"strings"
)

// Email networks: an email identity alone does not make its person "known" for thread purposes.
var emailNetworks = map[string]bool{"email": true, "gmail": true, "outlook": true, "imap": true, "pop3": true, "emailsig": true}

// Thread kinds (views.md).
const (
	ThreadPerson     = "person"
	ThreadGroup      = "group"
	ThreadStandalone = "standalone"
	// ThreadMarketplace is a Facebook Marketplace chat (views.md "Marketplace threads").
	ThreadMarketplace = "marketplace"
)

type threadState struct {
	kind   string
	person int64
}

// classify recomputes thread_kind and thread_person_id of every conversation and activity
// (views.md) and writes the ones that changed.
func (e *Engine) classify(ctx context.Context, snap *snapshot, plans []*personPlan, personOf map[int64]int64, selfPersons map[int64]bool) ([]int64, bool, error) {
	db := e.s.DB
	// A person is "known" when it has more than email: a chat identity or a contact card.
	known := map[int64]bool{}
	for _, p := range plans {
		for _, i := range p.members {
			if !emailNetworks[snap.idents[i].Ref.Network] {
				known[p.id] = true
			}
		}
	}
	type conv struct {
		id               int64
		kind, nativeID   string
		network, loginID string
		accountID        string
		cur              threadState
	}
	var convs []*conv
	rows, err := db.QueryContext(ctx, `
		SELECT c.id, c.kind, c.native_id, COALESCE(a.network, ''), COALESCE(a.login_id, ''), c.account_id, c.thread_kind, COALESCE(c.thread_person_id, 0)
		FROM most_conversation c LEFT JOIN most_account a ON a.id = c.account_id
		WHERE c.kind <> 'story_feed' ORDER BY c.id`)
	if err != nil {
		return nil, false, err
	}
	for rows.Next() {
		var c conv
		if err = rows.Scan(&c.id, &c.kind, &c.nativeID, &c.network, &c.loginID, &c.accountID, &c.cur.kind, &c.cur.person); err != nil {
			rows.Close()
			return nil, false, err
		}
		convs = append(convs, &c)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, false, err
	}

	marketplace, err := marketplaceRooms(ctx, db)
	if err != nil {
		return nil, false, err
	}
	var primarySelf int64
	for id := range selfPersons {
		if primarySelf == 0 || id < primarySelf {
			primarySelf = id
		}
	}
	var selfChats map[int64]bool
	if primarySelf != 0 {
		selfChats, err = ownDirectChats(ctx, db)
		if err != nil {
			return nil, false, err
		}
	}
	members, err := pairsQuery(ctx, db, `SELECT conversation_id, identity_id FROM most_conversation_identity`)
	if err != nil {
		return nil, false, err
	}
	// Both queries start from the email and event conversations (CROSS JOIN fixes the order), so
	// they read only those conversations' items instead of every chat message.
	itemMembers, err := pairsQuery(ctx, db, `
		SELECT DISTINCT it.conversation_id, ii.identity_id FROM most_conversation c
		CROSS JOIN most_item it ON it.conversation_id = c.id
		CROSS JOIN most_item_identity ii ON ii.item_id = it.id
		WHERE c.kind NOT IN ('dm', 'group', 'story_feed')`)
	if err != nil {
		return nil, false, err
	}
	sentTo := map[int64]bool{}
	rows, err = db.QueryContext(ctx, `
		SELECT c.id FROM most_conversation c WHERE c.kind NOT IN ('dm', 'group', 'story_feed')
		AND EXISTS (SELECT 1 FROM most_item it WHERE it.conversation_id = c.id AND it.from_me = 1)`)
	if err != nil {
		return nil, false, err
	}
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return nil, false, err
		}
		sentTo[id] = true
	}
	rows.Close()

	// otherPersons resolves participant identities to persons, leaving out the user's own.
	otherPersons := func(identities []int64, ownNetwork, ownLogin string) []int64 {
		seen := map[int64]bool{}
		var out []int64
		for _, ident := range identities {
			if i, ok := snap.byID[ident]; ok && ownLogin != "" {
				if r := snap.idents[i].Ref; r.Network == ownNetwork && r.NativeID == ownLogin {
					continue
				}
			}
			p, ok := personOf[ident]
			if !ok || selfPersons[p] || seen[p] {
				continue
			}
			seen[p] = true
			out = append(out, p)
		}
		sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
		return out
	}

	// Native nearby DMs have no bridge portal. Ownership of their exact attached device
	// determines thread placement only. Sending still checks the original connector route.
	isOwnDeviceChat := func(c *conv) bool {
		ids := members[c.id]
		if primarySelf == 0 || len(ids) != 1 || (c.network != "kdeconnect" && c.network != "localsend") {
			return false
		}
		index, ok := snap.byID[ids[0]]
		if !ok || personOf[ids[0]] != primarySelf {
			return false
		}
		ref := snap.idents[index].Ref
		if ref.Network != c.network || !snap.markedRefs[selfKey(ref.Network, ref.NativeID)] {
			return false
		}
		device := ref.NativeID
		if c.network == "kdeconnect" {
			device, _, _ = strings.Cut(device, "/")
		}
		return c.nativeID == c.accountID+"/dev/"+device
	}

	var changedConvs []int64
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = tx.Rollback() }()
	write := func(table string, id int64, cur, next threadState) error {
		if cur == next {
			return nil
		}
		var person any
		if next.person != 0 {
			person = next.person
		}
		_, err := tx.ExecContext(ctx, `UPDATE `+table+` SET thread_kind = ?, thread_person_id = ? WHERE id = ?`, next.kind, person, id)
		return err
	}
	for _, c := range convs {
		var next threadState
		switch c.kind {
		case "dm":
			// The room decides (views.md): a 1:1 room is the person thread of its other side.
			others := otherPersons(members[c.id], c.network, c.loginID)
			switch {
			case c.network == "muxai" && len(others) > 0:
				// The assistant has a contact profile and its own channel composer.
				next = threadState{ThreadStandalone, others[0]}
			case len(others) > 0:
				next = threadState{ThreadPerson, others[0]}
			case selfChats[c.id] || isOwnDeviceChat(c):
				next = threadState{ThreadPerson, primarySelf}
			default:
				next = threadState{ThreadStandalone, 0}
			}
		case "group":
			next = threadState{ThreadGroup, 0}
			if marketplace[c.nativeID] {
				next = threadState{ThreadMarketplace, 0}
			}
		case "email_thread":
			others := otherPersons(itemMembers[c.id], "", "")
			switch {
			case len(others) == 0:
				next = threadState{ThreadStandalone, 0}
			case len(others) == 1 && (known[others[0]] || sentTo[c.id]):
				next = threadState{ThreadPerson, others[0]}
			case len(others) == 1:
				next = threadState{ThreadStandalone, 0}
			default:
				next = threadState{ThreadGroup, 0}
			}
		case "event":
			// One calendar event series (calendar-meetings.md "Events in threads"): one other attendee
			// is that person's thread, known or not. With more, groupThreads decides: the thread of
			// the group with exactly those members, else standalone; here it keeps what it has.
			others := otherPersons(itemMembers[c.id], "", "")
			switch {
			case len(others) == 0:
				next = threadState{ThreadStandalone, 0}
			case len(others) == 1:
				next = threadState{ThreadPerson, others[0]}
			case c.cur.kind == ThreadGroup:
				next = threadState{ThreadGroup, 0}
			default:
				next = threadState{ThreadStandalone, 0}
			}
		default:
			// Meeting lists are containers; their activities carry the threads.
			next = threadState{ThreadStandalone, 0}
		}
		if next != c.cur {
			if err = write("most_conversation", c.id, c.cur, next); err != nil {
				return nil, false, err
			}
			changedConvs = append(changedConvs, c.id)
		}
	}

	// Activities: the attendees of all their items decide.
	type act struct {
		id  int64
		cur threadState
	}
	var acts []act
	// Reads inside the transaction stay on its connection: one from the pool could wait behind
	// writers queued for the write lock this transaction holds.
	rows, err = tx.QueryContext(ctx, `SELECT id, thread_kind, COALESCE(thread_person_id, 0) FROM most_activity ORDER BY id`)
	if err != nil {
		return nil, false, err
	}
	for rows.Next() {
		var a act
		if err = rows.Scan(&a.id, &a.cur.kind, &a.cur.person); err != nil {
			rows.Close()
			return nil, false, err
		}
		acts = append(acts, a)
	}
	rows.Close()
	actsChanged := false
	if len(acts) > 0 {
		// From the activities through the item activity index, not a scan of every item.
		attendees, err := pairsQuery(ctx, tx, `
			SELECT DISTINCT it.activity_id, ii.identity_id FROM most_activity a
			CROSS JOIN most_item it ON it.activity_id = a.id
			CROSS JOIN most_item_identity ii ON ii.item_id = it.id`)
		if err != nil {
			return nil, false, err
		}
		for _, a := range acts {
			others := otherPersons(attendees[a.id], "", "")
			next := threadState{ThreadStandalone, 0}
			if len(others) == 1 {
				next = threadState{ThreadPerson, others[0]}
			} else if len(others) > 1 {
				next = threadState{ThreadGroup, 0}
			}
			if next != a.cur {
				if err = write("most_activity", a.id, a.cur, next); err != nil {
					return nil, false, err
				}
				actsChanged = true
			}
		}
	}
	return changedConvs, actsChanged, tx.Commit()
}

// marketplaceRooms returns the room IDs of Messenger's Facebook Marketplace chats
// (chat-networks.md "Facebook Marketplace"): portals of thread type Marketplace (5), or under the
// Marketplace parent portal "-12". bridgev2's portal table is only read.
func marketplaceRooms(ctx context.Context, db *sql.DB) (map[string]bool, error) {
	out := map[string]bool{}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'portal'`).Scan(&n); err != nil || n == 0 {
		return out, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT mxid FROM portal WHERE bridge_id = 'messenger' AND COALESCE(mxid, '') <> ''
		AND (COALESCE(parent_id, '') = '-12'
			OR CASE WHEN json_valid(metadata) THEN json_extract(metadata, '$.thread_type') END = 5)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var mxid string
		if err = rows.Scan(&mxid); err != nil {
			return nil, err
		}
		out[mxid] = true
	}
	return out, rows.Err()
}

// queryer is a pool or a transaction.
type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func pairsQuery(ctx context.Context, db queryer, q string) (map[int64][]int64, error) {
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]int64{}
	for rows.Next() {
		var a, b int64
		if err = rows.Scan(&a, &b); err != nil {
			return nil, err
		}
		out[a] = append(out[a], b)
	}
	return out, rows.Err()
}
