package store

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

type PersonMultiSendOwner struct {
	ID        int64
	PersonID  int64
	ProfileID string
	Payload   *PersonMultiSendPayload
}

type PersonMultiSendAttachment struct {
	Kind       string `json:"kind"`
	Mime       string `json:"mime"`
	Name       string `json:"name"`
	Size       int64  `json:"size"`
	Width      int    `json:"width,omitempty"`
	Height     int    `json:"height,omitempty"`
	DurationMS int    `json:"duration_ms,omitempty"`
}

type PersonMultiSendPayload struct {
	RequestHash string
	Subject     string
	Attachment  *PersonMultiSendAttachment
	Bytes       []byte
}

func (s *Store) PersonMultiSendPayload(ctx context.Context, id int64, includeBytes bool) (*PersonMultiSendPayload, error) {
	var payload PersonMultiSendPayload
	var attachment string
	bytes := "NULL"
	if includeBytes {
		bytes = "attachment_bytes"
	}
	err := s.queryer().QueryRowContext(ctx, `SELECT request_hash, subject, attachment, `+bytes+`
		FROM most_person_multi_payload WHERE blast_id = ?`, id).
		Scan(&payload.RequestHash, &payload.Subject, &attachment, &payload.Bytes)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(attachment), &payload.Attachment); err != nil {
		return nil, err
	}
	return &payload, nil
}

// BindPersonMultiSendConversation seeds an exact new address conversation before the first
// source item is inserted. It cannot overwrite a thread belonging to another person.
func (s *Store) BindPersonMultiSendConversation(ctx context.Context, id, personID int64, accountID, kind string) error {
	if kind != "dm" && kind != "email_thread" {
		return errors.New("a direct source conversation is required")
	}
	result, err := s.DB.ExecContext(ctx, `UPDATE most_conversation SET thread_kind = 'person', thread_person_id = ?
		WHERE id = ? AND account_id = ? AND kind = ? AND NOT EXISTS (SELECT 1 FROM most_request_chat WHERE conversation_id = most_conversation.id)
		AND (thread_person_id IS NULL OR thread_person_id = ?)
		AND EXISTS (SELECT 1 FROM most_person WHERE id = ? AND is_self = 0)`,
		personID, id, accountID, kind, personID, personID)
	if err != nil {
		return err
	}
	if count, err := result.RowsAffected(); err != nil || count != 1 {
		return errors.New("the exact direct source conversation is no longer available")
	}
	return nil
}

func (s *Store) CreatePersonMultiSend(ctx context.Context, owner PersonMultiSendOwner, reviewID, text string, lanes []*BroadcastRecipient) (int64, error) {
	return s.createBroadcast(ctx, text, lanes, 0, 0, reviewID, nil, &owner)
}

func (s *Store) PersonMultiSendByID(ctx context.Context, id int64) (*PersonMultiSendOwner, error) {
	return s.personMultiSend(ctx, "blast_id = ?", id)
}

func (s *Store) PersonMultiSendByReview(ctx context.Context, reviewID string) (*PersonMultiSendOwner, error) {
	return s.personMultiSend(ctx, "review_id = ?", reviewID)
}

func (s *Store) personMultiSend(ctx context.Context, where string, value any) (*PersonMultiSendOwner, error) {
	var owner PersonMultiSendOwner
	err := s.DB.QueryRowContext(ctx, `SELECT blast_id, person_id, profile_id
		FROM most_person_multi_send WHERE `+where, value).Scan(&owner.ID, &owner.PersonID, &owner.ProfileID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &owner, err
}

const personMultiSendRetryableLane = `((r.status = 'failed' AND r.item_native_id = '') OR (r.status = 'accepted' AND
	EXISTS (SELECT 1 FROM most_item it WHERE it.native_id = r.item_native_id AND it.send_status = 'failed'
		AND ` + searchableItemSQL + `)))`

func (s *Store) RetryPersonMultiSendRecipient(ctx context.Context, dispatchID, recipientID, revision int64) error {
	res, err := s.DB.ExecContext(ctx, `UPDATE most_blast_recipient AS r
		SET status = 'queued', error = '', item_native_id = '', sent_ts = NULL, updated_ts = MAX(updated_ts + 1, ?)
		WHERE r.blast_id = ? AND r.id = ? AND (? = 0 OR r.updated_ts = ?)
		AND EXISTS (SELECT 1 FROM most_person_multi_send WHERE blast_id = r.blast_id)
		AND `+personMultiSendDisplayableLane+` AND `+personMultiSendRetryableLane,
		now(), dispatchID, recipientID, revision, revision)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		if revision != 0 {
			return errors.New("this send failure is no longer current")
		}
		return errors.New("only a definite delivery failure can be retried")
	}
	return nil
}

// WaitPersonMultiSendBeforeSubmission releases a claim that lost account readiness before its
// first native attempt. It cannot requeue a route with any recorded submission.
func (s *Store) WaitPersonMultiSendBeforeSubmission(ctx context.Context, recipientID int64) (bool, error) {
	res, err := s.DB.ExecContext(ctx, `UPDATE most_blast_recipient AS r
		SET status = 'waiting', attempts = attempts - 1, updated_ts = MAX(updated_ts + 1, ?)
		WHERE r.id = ? AND r.status = 'sending' AND r.item_native_id = '' AND r.attempts > 0
		AND EXISTS (SELECT 1 FROM most_person_multi_send WHERE blast_id = r.blast_id)
		AND NOT EXISTS (SELECT 1 FROM most_blast_attempt WHERE recipient_id = r.id)`, now(), recipientID)
	if err != nil {
		return false, err
	}
	rows, err := res.RowsAffected()
	return rows == 1, err
}

// PersonMultiSendFailure identifies one currently retryable route without its content or address.
type PersonMultiSendFailure struct {
	ID          int64  `json:"id"`
	PersonID    int64  `json:"person_id"`
	ProfileID   string `json:"profile_id"`
	RecipientID int64  `json:"recipient_id"`
	Network     string `json:"network"`
	Attempt     int64  `json:"attempt"`
}

// PersonMultiSendFailureCandidates finds durable confirmed failures. The API checks scope and the
// route's current destination before exposing a candidate to a notification.
func (s *Store) PersonMultiSendFailureCandidates(ctx context.Context) ([]PersonMultiSendFailure, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT r.blast_id, pm.person_id, pm.profile_id, r.id, r.network, r.updated_ts
		FROM most_blast_recipient r JOIN most_person_multi_send pm ON pm.blast_id = r.blast_id
		WHERE r.updated_ts >= ? AND `+personMultiSendRetryableLane+` AND `+personMultiSendDisplayableLane+`
		ORDER BY r.updated_ts DESC, r.id DESC LIMIT 256`, now()-(24*time.Hour).Milliseconds())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PersonMultiSendFailure
	for rows.Next() {
		var failure PersonMultiSendFailure
		if err := rows.Scan(&failure.ID, &failure.PersonID, &failure.ProfileID,
			&failure.RecipientID, &failure.Network, &failure.Attempt); err != nil {
			return nil, err
		}
		out = append(out, failure)
	}
	return out, rows.Err()
}

func (s *Store) IsCurrentPersonMultiSendAttempt(ctx context.Context, nativeID string) (bool, error) {
	var found bool
	err := s.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM most_blast_attempt a
		JOIN most_blast_recipient r ON r.id = a.recipient_id AND r.item_native_id = a.item_native_id
		JOIN most_person_multi_send pm ON pm.blast_id = r.blast_id
		WHERE a.item_native_id = ?)`, nativeID).Scan(&found)
	return found, err
}

// PersonMultiSendRouteID changes whenever the exact destination behind a picker row changes.
func PersonMultiSendRouteID(lane *BroadcastRecipient) string {
	data, _ := json.Marshal([5]any{lane.ConversationID, lane.Network, lane.FrozenAccountID, lane.FrozenConversationNativeID, lane.ThreadKey})
	return fmt.Sprintf("conversation:%x", sha256.Sum256(data))
}

type PersonMultiSendRoute struct {
	ID             int64   `json:"id,omitempty"`
	RouteID        string  `json:"route_id,omitempty"`
	Address        string  `json:"address,omitempty"`
	Email          bool    `json:"email"`
	Media          any     `json:"media,omitempty"`
	ConversationID int64   `json:"conversation_id"`
	Network        string  `json:"network"`
	AccountID      string  `json:"account_id"`
	Label          string  `json:"label"`
	AccountLabel   string  `json:"account_label,omitempty"`
	Status         string  `json:"status,omitempty"`
	ItemStatus     string  `json:"item_status,omitempty"`
	Error          string  `json:"error,omitempty"`
	AttemptedTS    int64   `json:"attempted_ts,omitempty"`
	CanRetry       bool    `json:"can_retry,omitempty"`
	SourceItemIDs  []int64 `json:"source_item_ids,omitempty"`
}

type PersonMultiSend struct {
	ID         int64                      `json:"id"`
	Text       string                     `json:"text"`
	TS         int64                      `json:"ts"`
	Subject    string                     `json:"subject,omitempty"`
	Attachment *PersonMultiSendAttachment `json:"attachment,omitempty"`
	Routes     []PersonMultiSendRoute     `json:"routes"`
}

// PersonMultiSendScope is the intersection of the profile's chats and accounts for the
// canonical person. It is deliberately stricter than a visible person row by itself.
func (s *Store) PersonMultiSendScope(ctx context.Context, personID int64, profileID string) (map[int64]bool, error) {
	if profileID == "" {
		return map[int64]bool{}, nil
	}
	membership, err := s.LoadMembership(ctx)
	if err != nil {
		return nil, err
	}
	if profileID != EverythingProfile && membership.Profile(profileID) == nil {
		return map[int64]bool{}, nil
	}
	convs, err := s.liteConversations(ctx, `c.thread_kind = 'person' AND c.thread_person_id = ?`, personID)
	if err != nil {
		return nil, err
	}
	scope := map[int64]bool{}
	for _, c := range convs {
		accountProfiles := membership.accounts[c.AccountID]
		accountAllowed := profileID == EverythingProfile || (profileID == GlobalProfile && len(accountProfiles) == 0) ||
			slices.Contains(accountProfiles, profileID)
		if c.Network != "" && accountAllowed && membership.In(c, profileID) {
			scope[c.ID] = true
		}
	}
	return scope, nil
}

// A split, chat reassignment, or destination change invalidates aggregation as a whole.
// Each source item then appears normally wherever its own current conversation belongs.
const personMultiSendIntact = `NOT EXISTS (
	SELECT 1 FROM most_blast_recipient pr
	LEFT JOIN most_blast_route route ON route.recipient_id = pr.id
	LEFT JOIN most_blast_route_scope addressed ON addressed.recipient_id = pr.id
	LEFT JOIN most_conversation cv ON cv.id = pr.conversation_id
	LEFT JOIN most_account account ON account.id = cv.account_id
	WHERE pr.blast_id = pm.blast_id AND pr.status <> 'discarded' AND (
		(COALESCE(addressed.address_route, '') <> '' AND pr.conversation_id <> 0 AND (
			cv.id IS NULL OR cv.thread_kind <> 'person' OR cv.thread_person_id IS NOT pm.person_id
			OR cv.account_id IS NOT route.account_id OR account.network IS NOT pr.network
			OR (route.email_address <> '' AND cv.kind <> 'email_thread')
			OR (route.email_address = '' AND cv.kind <> 'dm')
		))
		OR (COALESCE(addressed.address_route, '') = '' AND (
		cv.id IS NULL OR cv.thread_kind <> 'person' OR cv.thread_person_id IS NOT pm.person_id
		OR cv.kind <> 'dm' OR account.network IS NOT pr.network
		OR cv.account_id IS NOT route.account_id OR cv.native_id IS NOT route.conversation_native_id
		OR (CASE WHEN pr.thread_key LIKE 'self:%' THEN NOT EXISTS (
			SELECT 1 FROM most_person self WHERE self.id = pm.person_id AND self.is_self = 1
				AND pr.thread_key = 'self:' || account.login_id
		) ELSE NOT EXISTS (
			SELECT 1 FROM most_conversation_identity ci JOIN most_person_identity pi ON pi.identity_id = ci.identity_id
			WHERE ci.conversation_id = cv.id AND ci.identity_id = CAST(pr.thread_key AS INTEGER)
				AND pi.person_id = pm.person_id AND (SELECT COUNT(*) FROM most_person_identity links
					WHERE links.identity_id = ci.identity_id) = 1
		) END)
		))
	)
)`

func (s *Store) PersonMultiSendIntact(ctx context.Context, id int64) (bool, error) {
	var intact bool
	err := s.queryer().QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM most_person_multi_send pm
		WHERE pm.blast_id = ? AND `+personMultiSendIntact+`)`, id).Scan(&intact)
	return intact, err
}

func (s *Store) GetPersonMultiSend(ctx context.Context, owner PersonMultiSendOwner, q TimelineQuery) (*PersonMultiSend, error) {
	snapshot, done, err := s.readSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	return snapshot.getPersonMultiSend(ctx, owner, q)
}

func (s *Store) getPersonMultiSend(ctx context.Context, owner PersonMultiSendOwner, q TimelineQuery) (*PersonMultiSend, error) {
	scope, err := s.PersonMultiSendScope(ctx, owner.PersonID, owner.ProfileID)
	if err != nil {
		return nil, err
	}
	intact, err := s.PersonMultiSendIntact(ctx, owner.ID)
	if err != nil || !intact {
		return nil, err
	}
	b, err := s.GetBroadcast(ctx, owner.ID)
	if err != nil || b == nil {
		return nil, err
	}
	return s.projectPersonMultiSend(ctx, b, owner.ProfileID, scope, q)
}

type PersonMultiSendLocation struct {
	ID       int64 `json:"id"`
	CursorID int64 `json:"cursor_id"`
	TS       int64 `json:"ts"`
}

// LocatePersonMultiSend maps an exact visible source item to the parent the person timeline
// would show, independently of when the source attempt was made.
func (s *Store) LocatePersonMultiSend(ctx context.Context, personID int64, profileID string, itemID int64, q TimelineQuery) (*PersonMultiSendLocation, error) {
	snapshot, done, err := s.readSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	return snapshot.locatePersonMultiSend(ctx, personID, profileID, itemID, q)
}

func (s *Store) locatePersonMultiSend(ctx context.Context, personID int64, profileID string, itemID int64, q TimelineQuery) (*PersonMultiSendLocation, error) {
	owner := PersonMultiSendOwner{PersonID: personID, ProfileID: profileID}
	err := s.queryer().QueryRowContext(ctx, `SELECT pm.blast_id FROM most_item it
		JOIN most_blast_attempt a ON a.item_native_id = it.native_id
		JOIN most_blast_recipient r ON r.id = a.recipient_id AND r.conversation_id = it.conversation_id
		JOIN most_blast_route route ON route.recipient_id = r.id AND route.account_id = it.account_id
		JOIN most_person_multi_send pm ON pm.blast_id = r.blast_id
		WHERE it.id = ? AND it.from_me = 1 AND pm.person_id = ? AND pm.profile_id = ?
		AND `+searchableItemSQL, itemID, personID, profileID).Scan(&owner.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out, err := s.getPersonMultiSend(ctx, owner, q)
	if err != nil || out == nil {
		return nil, err
	}
	if !slices.ContainsFunc(out.Routes, func(route PersonMultiSendRoute) bool {
		return slices.Contains(route.SourceItemIDs, itemID)
	}) {
		return nil, nil
	}
	return &PersonMultiSendLocation{ID: out.ID, CursorID: -out.ID, TS: out.TS}, nil
}

// A lane without any recorded submission can still be queued, failed before submission, or
// uncertain after interruption. With a linked attempt, deleting or losing all its source items
// removes the lane from history rather than reconstructing its text from the frozen send.
const personMultiSendDisplayableLane = `(r.status <> 'discarded' AND (
	(r.item_native_id = '' AND NOT EXISTS (SELECT 1 FROM most_blast_attempt a WHERE a.recipient_id = r.id))
	OR EXISTS (
		SELECT 1 FROM most_blast_attempt a
		JOIN most_blast_route source_route ON source_route.recipient_id = r.id
		JOIN most_item it ON it.native_id = a.item_native_id AND it.conversation_id = r.conversation_id
			AND it.account_id = source_route.account_id
		WHERE a.recipient_id = r.id AND ` + searchableItemSQL + `
	)
))`

func (s *Store) PersonMultiSendLaneDisplayable(ctx context.Context, id int64) (bool, error) {
	var displayable bool
	err := s.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM most_blast_recipient r
		WHERE r.id = ? AND `+personMultiSendDisplayableLane+`)`, id).Scan(&displayable)
	return displayable, err
}

// A deferred address is visible only while it still belongs to the person and is known
// from this profile or the device address book. The current account is checked separately.
const personMultiPendingAddressVisible = `(
	EXISTS (SELECT 1 FROM most_person_identity pi JOIN most_identity i ON i.id = pi.identity_id
		WHERE pi.person_id = pm.person_id AND (
			EXISTS (SELECT 1 FROM most_identity_key k WHERE k.identity_id = i.id
				AND k.type = CASE WHEN (route.email_address <> '' OR r.thread_key = 'email') THEN 'email' ELSE 'phone' END
				AND k.value = lower(r.name))
			OR (route.email_address = '' AND r.thread_key <> 'email' AND i.network = 'whatsapp' AND '+' || i.native_id = r.name)
		) AND (
			pm.profile_id = 'everything' OR i.network IN ('androidcontacts', 'maccontacts', 'qrcontacts')
			OR EXISTS (SELECT 1 FROM most_identity_source src WHERE src.identity_id = i.id
				AND src.origin NOT IN ('search', 'lookup') AND src.account_id IN (SELECT value FROM json_each(?)))
		))
	OR (route.email_address = '' AND r.thread_key <> 'email' AND EXISTS (
		SELECT 1 FROM most_chat_phone_recipient phone JOIN most_person_identity pi ON pi.identity_id = phone.identity_id
		WHERE phone.profile_id = pm.profile_id AND phone.phone = r.name AND pi.person_id = pm.person_id
	))
)`

func personMultiAccountJSON(allowed map[string]bool) (string, error) {
	ids := make([]string, 0, len(allowed))
	for id := range allowed {
		ids = append(ids, id)
	}
	encoded, err := json.Marshal(ids)
	return string(encoded), err
}

func (s *Store) projectPersonMultiSend(ctx context.Context, b *Broadcast, profileID string, scope map[int64]bool, q TimelineQuery) (*PersonMultiSend, error) {
	out := &PersonMultiSend{ID: b.ID, TS: b.CreatedTS, Routes: []PersonMultiSendRoute{}}
	allowed, all, err := s.ProfileAccounts(ctx, profileID)
	if err != nil {
		return nil, err
	}

	accountJSON, err := personMultiAccountJSON(allowed)
	if err != nil {
		return nil, err
	}
	for _, lane := range b.Recipients {
		if (len(q.Networks) > 0 && !slices.Contains(q.Networks, lane.Network)) ||
			(len(q.AccountIDs) > 0 && !slices.Contains(q.AccountIDs, lane.FrozenAccountID)) {
			continue
		}
		visible := scope[lane.ConversationID]
		if lane.ConversationID == 0 && lane.AddressRoute != "" && (all || allowed[lane.FrozenAccountID]) {
			if err := s.queryer().QueryRowContext(ctx, `SELECT `+personMultiPendingAddressVisible+`
				FROM most_blast_recipient r JOIN most_person_multi_send pm ON pm.blast_id = r.blast_id
				JOIN most_blast_route route ON route.recipient_id = r.id WHERE r.id = ?`,
				accountJSON, lane.ID).Scan(&visible); err != nil {
				return nil, err
			}
		}
		if !visible {
			continue
		}
		route := PersonMultiSendRoute{ID: lane.ID, ConversationID: lane.ConversationID, Network: lane.Network, AccountID: lane.FrozenAccountID,
			Label: lane.Name, Email: lane.EmailAddress != "", Status: lane.Status, ItemStatus: lane.ItemStatus, Error: lane.Error, AttemptedTS: lane.SentTS}
		rows, err := s.queryer().QueryContext(ctx, `SELECT it.id, it.native_id FROM most_blast_recipient r
			LEFT JOIN most_blast_attempt a ON a.recipient_id = r.id
			LEFT JOIN most_item it ON it.native_id = a.item_native_id AND it.conversation_id = ? AND it.account_id = ?
				AND `+searchableItemSQL+`
			WHERE r.id = ? AND ((a.recipient_id IS NULL AND r.item_native_id = '') OR it.id IS NOT NULL)
			ORDER BY it.id`, lane.ConversationID, lane.FrozenAccountID, lane.ID)
		if err != nil {
			return nil, err
		}
		displayable := false
		for rows.Next() {
			var itemID sql.NullInt64
			var nativeID sql.NullString
			if err := rows.Scan(&itemID, &nativeID); err != nil {
				rows.Close()
				return nil, err
			}
			displayable = true
			if itemID.Valid {
				route.SourceItemIDs = append(route.SourceItemIDs, itemID.Int64)
			}
			if lane.Status == "failed" && (lane.ItemNativeID == "" ||
				(nativeID.Valid && nativeID.String == lane.ItemNativeID && lane.ItemStatus == "failed")) {
				route.CanRetry = true
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		if !displayable {
			continue
		}
		account, err := s.GetAccount(ctx, lane.FrozenAccountID)
		if err != nil {
			return nil, err
		}
		if account == nil {
			continue
		}
		if lane.AddressRoute != "" {
			route.RouteID, route.Address = lane.AddressRoute, lane.Name
		} else {
			route.RouteID = PersonMultiSendRouteID(lane)
		}
		route.AccountLabel = account.RemoteName
		if route.AccountLabel == "" {
			route.AccountLabel = account.LoginID
		}
		out.Routes = append(out.Routes, route)
	}
	if len(out.Routes) == 0 {
		return nil, nil
	}
	out.Text = b.BodyTemplate
	payload, err := s.PersonMultiSendPayload(ctx, b.ID, false)
	if err != nil {
		return nil, err
	}
	if payload != nil {
		out.Attachment = payload.Attachment
		if slices.ContainsFunc(out.Routes, func(r PersonMultiSendRoute) bool { return r.Email }) {
			out.Subject = payload.Subject
		}
	}
	return out, nil
}

func (s *Store) ScopedPersonTimeline(ctx context.Context, personID int64, profileID string, q TimelineQuery) ([]*TimelineEntry, error) {
	snapshot, done, err := s.readSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	return snapshot.scopedPersonTimeline(ctx, personID, profileID, q)
}

func (s *Store) scopedPersonTimeline(ctx context.Context, personID int64, profileID string, q TimelineQuery) ([]*TimelineEntry, error) {
	scope, err := s.PersonMultiSendScope(ctx, personID, profileID)
	if err != nil {
		return nil, err
	}
	out := []*TimelineEntry{}

	chatIDs := make([]int64, 0, len(scope))
	for id := range scope {
		chatIDs = append(chatIDs, id)
	}
	raw, err := json.Marshal(chatIDs)
	if err != nil {
		return nil, err
	}
	itemScope, args := archiveTimeline(`SELECT value FROM json_each(?)`, []any{string(raw)}, profileID)
	itemScope = "(" + itemScope + ")"
	q.ArchiveProfile = profileID
	// Search indexes and jump-to-message keep native source messages. Normal browsing
	// collapses only attempts linked to an intact parent in this profile.
	project := !q.Search && strings.TrimSpace(q.Query) == "" && len(q.Types) == 0
	if project {
		itemScope += ` AND NOT EXISTS (
			SELECT 1 FROM most_blast_attempt a
			JOIN most_blast_recipient pr ON pr.id = a.recipient_id
			JOIN most_blast_route route ON route.recipient_id = pr.id
			JOIN most_person_multi_send pm ON pm.blast_id = pr.blast_id
			WHERE a.item_native_id = it.native_id AND pr.conversation_id = it.conversation_id
				AND route.account_id = it.account_id AND pm.person_id = ? AND pm.profile_id = ?
				AND ` + searchableItemSQL + ` AND ` + personMultiSendIntact + `
		)`
		args = append(args, personID, profileID)
	}
	items, err := s.timelineItems(ctx, itemScope, args, q)
	if err != nil {
		return nil, err
	}
	networks, err := s.accountNetworks(ctx)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		out = append(out, &TimelineEntry{Type: "item", TS: item.TS, Network: networks[item.AccountID], Item: item, CursorID: item.ID})
	}
	if !project {
		return out, nil
	}
	if q.Limit <= 0 {
		q.Limit = 50
	}
	ids, err := s.personMultiSendPage(ctx, personID, profileID, string(raw), q)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		b, err := s.GetBroadcast(ctx, id)
		if err != nil {
			return nil, err
		}
		if b == nil {
			continue
		}
		parent, err := s.projectPersonMultiSend(ctx, b, profileID, scope, q)
		if err != nil {
			return nil, err
		}
		if parent != nil {
			out = append(out, &TimelineEntry{Type: "multi_send", TS: parent.TS, MultiSend: parent, CursorID: -parent.ID})
		}
	}
	slices.SortFunc(out, func(a, b *TimelineEntry) int {
		if order := cmp.Compare(a.TS, b.TS); order != 0 {
			return order
		}
		return cmp.Compare(a.CursorID, b.CursorID)
	})
	if len(out) > q.Limit {
		if q.AfterTS > 0 {
			out = out[:q.Limit]
		} else {
			out = out[len(out)-q.Limit:]
		}
	}
	return out, nil
}

func (s *Store) personMultiSendPage(ctx context.Context, personID int64, profileID, chatIDs string, q TimelineQuery) ([]int64, error) {
	query := `SELECT pm.blast_id FROM most_person_multi_send pm JOIN most_blast b ON b.id = pm.blast_id
		WHERE pm.person_id = ? AND pm.profile_id = ? AND ` + personMultiSendIntact + `
		AND EXISTS (SELECT 1 FROM most_blast_recipient r JOIN most_blast_route route ON route.recipient_id = r.id
			LEFT JOIN most_blast_route_scope addressed ON addressed.recipient_id = r.id
			WHERE r.blast_id = pm.blast_id AND (
				r.conversation_id IN (SELECT value FROM json_each(?)) OR
				(r.conversation_id = 0 AND addressed.address_route <> '' AND
					(? OR route.account_id IN (SELECT value FROM json_each(?))) AND ` + personMultiPendingAddressVisible + `)
			)
			AND ` + personMultiSendDisplayableLane
	allowed, all, err := s.ProfileAccounts(ctx, profileID)
	if err != nil {
		return nil, err
	}
	accounts, err := personMultiAccountJSON(allowed)
	if err != nil {
		return nil, err
	}
	args := []any{personID, profileID, chatIDs, all, accounts, accounts}
	for _, filter := range []struct {
		column string
		values []string
	}{{"r.network", q.Networks}, {"route.account_id", q.AccountIDs}} {
		if len(filter.values) > 0 {
			query += ` AND ` + filter.column + ` IN (` + placeholders(len(filter.values)) + `)`
			for _, v := range filter.values {
				args = append(args, v)
			}
		}
	}
	query += `)`
	switch {
	case q.AfterTS > 0:
		query += ` AND (b.created_ts, -b.id) >= (?, ?) ORDER BY b.created_ts ASC, b.id DESC`
		afterID := q.AfterID
		if afterID == 0 && !q.AfterIDSet {
			afterID = math.MinInt64
		}
		args = append(args, q.AfterTS, afterID)
	default:
		if q.BeforeTS > 0 && q.BeforeID != 0 {
			query += ` AND (b.created_ts, -b.id) < (?, ?)`
			args = append(args, q.BeforeTS, q.BeforeID)
		} else if q.BeforeTS > 0 {
			query += ` AND b.created_ts < ?`
			args = append(args, q.BeforeTS)
		}
		query += ` ORDER BY b.created_ts DESC, b.id ASC`
	}
	query += ` LIMIT ?`
	args = append(args, q.Limit)
	rows, err := s.queryer().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
