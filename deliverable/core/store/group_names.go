package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

const groupNameKey = "group_name"

// GroupName reads the local name of a group from its anchor conversation's native ID.
func (s *Store) GroupName(ctx context.Context, anchorNativeID string) (string, error) {
	var name string
	err := s.DB.QueryRowContext(ctx, `SELECT value FROM most_pref WHERE scope = ? AND key = ?`,
		"conv:"+anchorNativeID, groupNameKey).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return name, err
}

// SetGroupName names the local group containing conversationID. An empty name restores Automatic.
func (s *Store) SetGroupName(ctx context.Context, conversationID int64, name string) error {
	var nativeID string
	err := s.DB.QueryRowContext(ctx, `
		SELECT anchor.native_id FROM most_conversation c
		JOIN most_conversation anchor ON anchor.id = COALESCE(c.thread_group_id, c.id)
		WHERE c.id = ? AND c.kind = 'group' AND c.thread_kind = 'group'
			AND anchor.kind = 'group' AND anchor.thread_kind = 'group'`, conversationID).Scan(&nativeID)
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("no such group")
	}
	if err != nil {
		return err
	}
	return s.SetPref(ctx, "conv:"+nativeID, groupNameKey, strings.TrimSpace(name))
}

func (s *Store) applyGroupNames(ctx context.Context, threads map[string]*Thread, searchTitles bool) error {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT c.id, p.value FROM most_pref p
		JOIN most_conversation c ON p.scope = 'conv:' || c.native_id
		WHERE p.key = ? AND p.value <> '' AND c.kind = 'group' AND c.thread_kind = 'group'`, groupNameKey)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var anchorID int64
		var name string
		if err := rows.Scan(&anchorID, &name); err != nil {
			return err
		}
		thread := threads[ConversationThreadID(anchorID)]
		if thread == nil || thread.Kind != "group" {
			continue
		}
		if searchTitles && thread.Title != "" && thread.Title != name && !containsStr(thread.SearchAliases, thread.Title) {
			thread.SearchAliases = append(thread.SearchAliases, thread.Title)
		}
		thread.Title = name
	}
	return rows.Err()
}
