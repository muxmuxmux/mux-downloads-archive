package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"
)

// Requests (requests.md): chats that are pending message requests, the requests that are not chats
// (most_request), and the WhatsApp and Telegram chats from people not in the user's contacts.

// Request kinds stored in most_request.
const (
	RequestFriend     = "friend"      // a Discord friend request
	RequestChat       = "chat"        // a Reddit chat request or a Matrix room invitation
	RequestRepoInvite = "repo_invite" // a GitHub repository invitation
	RequestOrgInvite  = "org_invite"  // a GitHub organization invitation
)

// StoredRequest is one row of most_request.
type StoredRequest struct {
	ID        int64  `json:"id"`
	AccountID string `json:"account_id"`
	Network   string `json:"network"`
	Kind      string `json:"kind"`
	NativeID  string `json:"native_id"`
	Name      string `json:"name"`
	Handle    string `json:"handle,omitempty"`
	Avatar    string `json:"avatar,omitempty"`
	Context   string `json:"context,omitempty"`
	URL       string `json:"url,omitempty"`
	TS        int64  `json:"ts"`
	Notified  bool   `json:"-"`
}

// SetConversationRequest sets a chat's message-request flag; it reports whether the flag changed.
func (s *Store) SetConversationRequest(ctx context.Context, id int64, request bool) (bool, error) {
	q := `DELETE FROM most_request_chat WHERE conversation_id = ?`
	if request {
		q = `INSERT OR IGNORE INTO most_request_chat (conversation_id) VALUES (?)`
	}
	res, err := s.DB.ExecContext(ctx, q, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// RequestConversations lists the pending message requests with a message, newest first.
func (s *Store) RequestConversations(ctx context.Context) ([]*Conversation, error) {
	rows, err := s.DB.QueryContext(ctx, conversationSelect+` WHERE EXISTS (SELECT 1 FROM most_request_chat rc WHERE rc.conversation_id = c.id) AND c.last_activity_ts > 0 ORDER BY c.last_activity_ts DESC, c.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Conversation
	for rows.Next() {
		c, err := scanConversation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// FirstIncomingSummary is the preview of a conversation's first message from someone else.
func (s *Store) FirstIncomingSummary(ctx context.Context, convID int64) (string, error) {
	var summary string
	err := s.DB.QueryRowContext(ctx, `SELECT summary FROM most_item WHERE conversation_id = ? AND from_me = 0
		AND relation_type = '' AND kind <> 'pending' AND summary <> '' ORDER BY ts, id LIMIT 1`, convID).Scan(&summary)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return summary, err
}

// FirstIncomingSender is the identity of a conversation's first message from someone else, 0 when
// it is not known.
func (s *Store) FirstIncomingSender(ctx context.Context, convID int64) (int64, error) {
	var sender sql.NullInt64
	err := s.DB.QueryRowContext(ctx, `SELECT sender_identity_id FROM most_item WHERE conversation_id = ? AND from_me = 0
		AND relation_type = '' AND kind <> 'pending' AND sender_identity_id IS NOT NULL ORDER BY ts, id LIMIT 1`, convID).Scan(&sender)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return sender.Int64, err
}

// NotInContactsWindow is how far back Not in contacts looks (requests.md "Requests view").
const NotInContactsWindow = 30 * 24 * time.Hour

// NotInContacts lists the 1:1 chats on these networks with a message from someone else since
// sinceTS, none from the user, whose sender is known from no contact directory and no card, on
// accounts whose directory has synced (requests.md "Requests view").
func (s *Store) NotInContacts(ctx context.Context, networks []string, sinceTS int64) ([]*Conversation, error) {
	if len(networks) == 0 {
		return nil, nil
	}
	args := []any{}
	for _, n := range networks {
		args = append(args, n)
	}
	args = append(args, sinceTS)
	rows, err := s.DB.QueryContext(ctx, conversationSelect+` WHERE c.kind = 'dm' AND NOT EXISTS (SELECT 1 FROM most_request_chat rc WHERE rc.conversation_id = c.id)
		AND COALESCE(a.network, '') IN (`+placeholders(len(networks))+`) AND c.last_activity_ts >= ?
		AND EXISTS (SELECT 1 FROM most_item it WHERE it.conversation_id = c.id AND it.from_me = 0 AND it.relation_type = '')
		AND NOT EXISTS (SELECT 1 FROM most_item it WHERE it.conversation_id = c.id AND it.from_me = 1)
		AND EXISTS (SELECT 1 FROM most_identity_source ds WHERE ds.account_id = c.account_id AND ds.origin = 'directory')
		AND c.thread_person_id IS NOT NULL
		AND NOT EXISTS (SELECT 1 FROM most_person p WHERE p.id = c.thread_person_id AND p.is_self = 1)
		AND NOT EXISTS (SELECT 1 FROM most_person_identity pj JOIN most_identity_source src ON src.identity_id = pj.identity_id
			WHERE pj.person_id = c.thread_person_id AND src.origin IN ('directory', 'card'))
		ORDER BY c.last_activity_ts DESC, c.id DESC LIMIT 100`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Conversation
	for rows.Next() {
		c, err := scanConversation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ListRequests returns the stored requests, newest first.
func (s *Store) ListRequests(ctx context.Context) ([]*StoredRequest, error) {
	return s.queryRequests(ctx, ``)
}

// GetRequest returns one stored request, or nil.
func (s *Store) GetRequest(ctx context.Context, id int64) (*StoredRequest, error) {
	rs, err := s.queryRequests(ctx, ` WHERE r.id = ?`, id)
	if err != nil || len(rs) == 0 {
		return nil, err
	}
	return rs[0], nil
}

func (s *Store) queryRequests(ctx context.Context, where string, args ...any) ([]*StoredRequest, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT r.id, r.account_id, COALESCE(a.network, ''), r.kind, r.native_id, r.name,
		r.handle, r.avatar, r.context, r.url, r.ts, r.notified
		FROM most_request r LEFT JOIN most_account a ON a.id = r.account_id`+where+` ORDER BY r.ts DESC, r.id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*StoredRequest
	for rows.Next() {
		var r StoredRequest
		if err = rows.Scan(&r.ID, &r.AccountID, &r.Network, &r.Kind, &r.NativeID, &r.Name, &r.Handle, &r.Avatar,
			&r.Context, &r.URL, &r.TS, &r.Notified); err != nil {
			return nil, err
		}
		out = append(out, &r)
	}
	return out, rows.Err()
}

// ReplaceRequests makes the account's stored requests of these kinds exactly reqs, as just read from
// the network. A request already stored keeps its ID, time and notified mark. With seed set (the
// account's first read), new requests are stored as already notified. It returns the requests that
// are new and not yet notified, and whether anything changed.
func (s *Store) ReplaceRequests(ctx context.Context, accountID string, kinds []string, reqs []*StoredRequest, seed bool) ([]*StoredRequest, bool, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = tx.Rollback() }()
	keep := map[string]bool{}
	changed := false
	var fresh []*StoredRequest
	now := time.Now().UnixMilli()
	for _, r := range reqs {
		key := r.Kind + "\x00" + r.NativeID
		if keep[key] {
			continue
		}
		keep[key] = true
		ts := r.TS
		if ts == 0 {
			ts = now
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO most_request (account_id, kind, native_id, name, handle, avatar, context, url, ts, notified)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (account_id, kind, native_id) DO NOTHING`,
			accountID, r.Kind, r.NativeID, r.Name, r.Handle, r.Avatar, r.Context, r.URL, ts, seed)
		if err != nil {
			return nil, false, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			changed = true
			id, _ := res.LastInsertId()
			cp := *r
			cp.ID, cp.AccountID, cp.TS, cp.Notified = id, accountID, ts, seed
			if !seed {
				fresh = append(fresh, &cp)
			}
			continue
		}
		res, err = tx.ExecContext(ctx, `UPDATE most_request SET name = ?, handle = ?, avatar = ?, context = ?, url = ?
			WHERE account_id = ? AND kind = ? AND native_id = ? AND (name <> ? OR handle <> ? OR avatar <> ? OR context <> ? OR url <> ?)`,
			r.Name, r.Handle, r.Avatar, r.Context, r.URL, accountID, r.Kind, r.NativeID, r.Name, r.Handle, r.Avatar, r.Context, r.URL)
		if err != nil {
			return nil, false, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			changed = true
		}
	}
	for _, kind := range kinds {
		rows, err := tx.QueryContext(ctx, `SELECT id, native_id FROM most_request WHERE account_id = ? AND kind = ?`, accountID, kind)
		if err != nil {
			return nil, false, err
		}
		var gone []int64
		for rows.Next() {
			var id int64
			var native string
			if err = rows.Scan(&id, &native); err != nil {
				rows.Close()
				return nil, false, err
			}
			if !keep[kind+"\x00"+native] {
				gone = append(gone, id)
			}
		}
		rows.Close()
		for _, id := range gone {
			if _, err = tx.ExecContext(ctx, `DELETE FROM most_request WHERE id = ?`, id); err != nil {
				return nil, false, err
			}
			changed = true
		}
	}
	if isSteamAccount(accountID) && slices.Contains(kinds, RequestFriend) {
		if err = recordSteamRequests(ctx, tx, accountID, reqs, changed); err != nil {
			return nil, false, err
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, false, err
	}
	return fresh, changed, nil
}

// SetRequestAvatar keeps the local picture of a stored request's requester.
func (s *Store) SetRequestAvatar(ctx context.Context, id int64, avatar string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE most_request SET avatar = ? WHERE id = ?`, avatar, id)
	return err
}

// MarkRequestNotified records that a stored request was announced.
func (s *Store) MarkRequestNotified(ctx context.Context, id int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE most_request SET notified = 1 WHERE id = ?`, id)
	return err
}

// DeleteRequest removes one stored request (after the user acted on it).
func (s *Store) DeleteRequest(ctx context.Context, id int64) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM most_request WHERE id = ?`, id)
	return err
}

// Peer is what a request's link is built from: the other person's identity in a 1:1 chat.
type Peer struct {
	NativeID string
	Handle   string
	Phone    string
}

// ConversationPeers lists the identities of a conversation other than the ghost with ownID (the
// account's own network ID), with their handle and first phone number.
func (s *Store) ConversationPeers(ctx context.Context, convID int64, ownID string) ([]Peer, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT i.native_id,
			COALESCE(CASE WHEN json_valid(i.extra) THEN json_extract(i.extra, '$.handle') END, ''),
			COALESCE((SELECT k.value FROM most_identity_key k WHERE k.identity_id = i.id AND k.type = 'phone' ORDER BY k.value LIMIT 1), '')
		FROM most_conversation_identity ci JOIN most_identity i ON i.id = ci.identity_id
		WHERE ci.conversation_id = ? AND i.native_id <> ? ORDER BY i.id`, convID, ownID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Peer
	for rows.Next() {
		var p Peer
		if err = rows.Scan(&p.NativeID, &p.Handle, &p.Phone); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ScopeConversation is what a stored request is matched against the profiles as (requests.md):
// its account, and for a GitHub invitation its repository or organization, so the same account,
// organization and repository members that scope the hub's threads scope it.
func (r *StoredRequest) ScopeConversation() *Conversation {
	c := &Conversation{AccountID: r.AccountID, Network: r.Network, NativeID: "request:" + r.Kind + ":" + r.NativeID,
		Kind: "dm", ThreadKind: "standalone"}
	owner, repo := "", ""
	switch r.Kind {
	case RequestRepoInvite:
		// GitHub's html_url: https://github.com/<owner>/<repo>/invitations.
		if rest, ok := strings.CutPrefix(r.URL, "https://github.com/"); ok {
			if parts := strings.Split(rest, "/"); len(parts) >= 2 && parts[0] != "" && parts[1] != "" {
				owner, repo = parts[0], parts[1]
			}
		}
	case RequestOrgInvite:
		owner, repo = r.NativeID, "*"
	}
	if owner != "" {
		c.NativeID = GitHubThreadRef{AccountID: r.AccountID, Owner: owner, Repo: repo, Type: "issue"}.NativeID()
	}
	return c
}
