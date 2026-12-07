package store

import "context"

// ThreadConversations returns the conversations of a local thread.
func (s *Store) ThreadConversations(ctx context.Context, threadID string) ([]*Conversation, error) {
	return s.threadConversations(ctx, threadID)
}

// ThreadHasPinRow reports whether the user's pins hold a row for the thread, pinned or unpinned.
func (s *Store) ThreadHasPinRow(ctx context.Context, threadID string) (bool, error) {
	keys, err := s.keysOf(ctx, "most_pin", threadID, false)
	return len(keys) > 0, err
}

// ThreadHasArchiveRow reports whether the archive holds a row for the thread, archived or not.
func (s *Store) ThreadHasArchiveRow(ctx context.Context, threadID string) (bool, error) {
	keys, err := s.keysOf(ctx, "most_archive", threadID, false)
	return len(keys) > 0, err
}
