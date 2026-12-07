package store

import "context"

// AccountHistoryConversations pages already-known ordinary chats with a local message anchor.
func (s *Store) AccountHistoryConversations(ctx context.Context, account string, after int64) ([]*Conversation, error) {
	rows, err := s.queryer().QueryContext(ctx, conversationSelect+` WHERE c.account_id=? AND c.id>?
		AND c.kind IN ('dm','group','channel')
		AND NOT EXISTS (SELECT 1 FROM most_request_chat r WHERE r.conversation_id=c.id)
		AND EXISTS (SELECT 1 FROM most_item i WHERE i.conversation_id=c.id AND i.kind='message' AND i.relation_type='')
		ORDER BY c.id LIMIT 30`, account, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Conversation{}
	for rows.Next() {
		conv, err := scanConversation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, conv)
	}
	return out, rows.Err()
}

func (s *Store) AccountHistoryConversation(ctx context.Context, account string, id int64) (*Conversation, error) {
	return scanConversation(s.queryer().QueryRowContext(ctx, conversationSelect+` WHERE c.account_id=? AND c.id=?
		AND c.kind IN ('dm','group','channel')
		AND NOT EXISTS (SELECT 1 FROM most_request_chat r WHERE r.conversation_id=c.id)
		AND EXISTS (SELECT 1 FROM most_item i WHERE i.conversation_id=c.id AND i.kind='message' AND i.relation_type='')`, account, id))
}

// RestoreConversations lists an account's chats, most recent activity first, for the Messenger
// encrypted-history restore (chat-networks.md "Messenger encrypted history").
func (s *Store) RestoreConversations(ctx context.Context, account string) ([]int64, error) {
	rows, err := s.queryer().QueryContext(ctx, `SELECT c.id FROM most_conversation c WHERE c.account_id=?
		AND c.kind IN ('dm','group','channel')
		AND NOT EXISTS (SELECT 1 FROM most_request_chat r WHERE r.conversation_id=c.id)
		ORDER BY c.last_activity_ts DESC, c.id DESC`, account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// CountMessages counts a conversation's message items.
func (s *Store) CountMessages(ctx context.Context, conversation int64) (int, error) {
	var n int
	err := s.queryer().QueryRowContext(ctx, `SELECT COUNT(*) FROM most_item WHERE conversation_id=? AND kind='message'`, conversation).Scan(&n)
	return n, err
}
