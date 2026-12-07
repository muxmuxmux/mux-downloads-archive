package store

import (
	"context"
	"database/sql"
	"strings"
)

// ConversationPage is a keyset page request over conversations, newest activity first, for the
// MCP chat tools (mcp-server.md "Tool catalog"). Story feeds are never listed.
type ConversationPage struct {
	// Query matches the title case-insensitively; empty matches all.
	Query string
	// Archived filters on the archive state when set.
	Archived *bool
	// Kind filters on the conversation kind ("dm", "group", "email_thread"…) when set.
	Kind string
	// ExcludeNetworks are never listed.
	ExcludeNetworks []string
	// BeforeTS and BeforeID continue after the last row of the previous page; zero starts.
	BeforeTS, BeforeID int64
	Limit              int
}

// ConversationsKeyset returns up to Limit conversations ordered by (last_activity_ts, id) descending.
func (s *Store) ConversationsKeyset(ctx context.Context, q ConversationPage) ([]*Conversation, error) {
	where := []string{`c.kind <> 'story_feed'`}
	var args []any
	if q.Query != "" {
		where = append(where, `c.title LIKE ? ESCAPE '\'`)
		args = append(args, "%"+likeEscape(q.Query)+"%")
	}
	if q.Archived != nil {
		where = append(where, `c.archived = ?`)
		args = append(args, *q.Archived)
	}
	if q.Kind != "" {
		where = append(where, `c.kind = ?`)
		args = append(args, q.Kind)
	}
	for _, n := range q.ExcludeNetworks {
		where = append(where, `COALESCE(a.network, '') <> ?`)
		args = append(args, n)
	}
	if q.BeforeTS != 0 || q.BeforeID != 0 {
		where = append(where, `(c.last_activity_ts < ? OR (c.last_activity_ts = ? AND c.id < ?))`)
		args = append(args, q.BeforeTS, q.BeforeTS, q.BeforeID)
	}
	if q.Limit <= 0 {
		q.Limit = 50
	}
	args = append(args, q.Limit)
	rows, err := s.DB.QueryContext(ctx, conversationSelect+` WHERE `+strings.Join(where, " AND ")+
		` ORDER BY c.last_activity_ts DESC, c.id DESC LIMIT ?`, args...)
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

// ItemPage is a keyset page request over one conversation's top-level items, newest first.
type ItemPage struct {
	ConversationID     int64
	BeforeTS, BeforeID int64
	// SinceTS and UntilTS bound the time range when non-zero (milliseconds, inclusive since).
	SinceTS, UntilTS int64
	Limit            int
}

// ItemsKeyset returns surfaced top-level items ordered by (ts, id) descending. It reads only; it
// never changes read state.
func (s *Store) ItemsKeyset(ctx context.Context, q ItemPage) ([]*Item, error) {
	where := []string{`it.conversation_id = ?`, `it.relation_type = ''`, EventSurfacedSQL}
	args := []any{q.ConversationID, now()}
	if q.BeforeTS != 0 || q.BeforeID != 0 {
		where = append(where, `(it.ts < ? OR (it.ts = ? AND it.id < ?))`)
		args = append(args, q.BeforeTS, q.BeforeTS, q.BeforeID)
	}
	if q.SinceTS > 0 {
		where = append(where, `it.ts >= ?`)
		args = append(args, q.SinceTS)
	}
	if q.UntilTS > 0 {
		where = append(where, `it.ts < ?`)
		args = append(args, q.UntilTS)
	}
	if q.Limit <= 0 {
		q.Limit = 50
	}
	args = append(args, q.Limit)
	rows, err := s.DB.QueryContext(ctx, `SELECT `+itemCols+itemFrom+` WHERE `+strings.Join(where, " AND ")+
		` ORDER BY it.ts DESC, it.id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	if err = rows.Err(); err != nil || len(out) == 0 {
		return out, err
	}
	rows.Close()
	return out, s.foldRelations(ctx, out)
}

func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// PersonDisplayName returns a person's display name and whether the person exists.
func (s *Store) PersonDisplayName(ctx context.Context, id int64) (string, bool, error) {
	var name string
	err := s.DB.QueryRowContext(ctx, `SELECT display_name FROM most_person WHERE id = ?`, id).Scan(&name)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	return name, err == nil, err
}

// PersonIdentities lists a person's identities.
func (s *Store) PersonIdentities(ctx context.Context, personID int64) ([]*Identity, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT i.id, i.network, i.native_id, COALESCE(i.mxid, ''), i.display_name, i.avatar
		FROM most_person_identity pi JOIN most_identity i ON i.id = pi.identity_id
		WHERE pi.person_id = ? ORDER BY i.network, i.id`, personID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Identity
	for rows.Next() {
		var i Identity
		if err := rows.Scan(&i.ID, &i.Network, &i.NativeID, &i.MXID, &i.DisplayName, &i.Avatar); err != nil {
			return nil, err
		}
		out = append(out, &i)
	}
	return out, rows.Err()
}

// StoryItems lists source stories newer than sinceTS from the private story feeds, newest first,
// continuing before (beforeTS, beforeID). It is a local read: it sends no view receipt.
func (s *Store) StoryItems(ctx context.Context, sinceTS, beforeTS, beforeID int64, limit int) ([]*Item, error) {
	if beforeTS == 0 && beforeID == 0 {
		beforeTS, beforeID = 1<<62, 1<<62
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT `+itemCols+itemFrom+`
		JOIN most_conversation c ON c.id = it.conversation_id
		WHERE c.kind = 'story_feed' AND it.kind = 'story' AND it.relation_type = '' AND it.ts >= ?
		AND (it.ts < ? OR (it.ts = ? AND it.id < ?))
		ORDER BY it.ts DESC, it.id DESC LIMIT ?`, sinceTS, beforeTS, beforeTS, beforeID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}
