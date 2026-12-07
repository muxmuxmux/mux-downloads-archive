package store

import (
	"bytes"
	"context"
	"encoding/json"
	"sync"
)

// OwnerMXID is the user's own Matrix ID inside localmx. Connectors name it in an event's
// m.mentions when someone mentions the user or replies to the user's message (chat-networks.md
// "Mentions").
const OwnerMXID = "@owner:most.local"

// MentionsOwner reports whether an event's content names the user in m.mentions.user_ids. A room
// mention (@room, @channel, @everyone) does not count.
func MentionsOwner(content []byte) bool {
	if !bytes.Contains(content, []byte(OwnerMXID)) {
		return false
	}
	var c struct {
		Mentions *struct {
			UserIDs []string `json:"user_ids"`
		} `json:"m.mentions"`
	}
	if json.Unmarshal(content, &c) != nil || c.Mentions == nil {
		return false
	}
	for _, u := range c.Mentions.UserIDs {
		if u == OwnerMXID {
			return true
		}
	}
	return false
}

// itemMentionsOwner is whether a stored item is an incoming message that mentions the user.
func itemMentionsOwner(it *Item) bool {
	return !it.FromMe && it.RelationType == "" && it.Kind == "message" && MentionsOwner(it.Payload)
}

// maxMentionScan bounds how many unread messages of one conversation are checked for a mention.
const maxMentionScan = 500

// mentionKey is what decides a conversation's unread mention: its unread count and last activity.
// A new message, a read or a removal changes one of them.
type mentionKey struct {
	unread       int
	lastActivity int64
}

type mentionEntry struct {
	key       mentionKey
	mentioned bool
}

// mentionCache keeps each unread conversation's answer while its key holds, so the hub, which lists
// on every change, does not read up to maxMentionScan payloads per unread conversation each time.
type mentionCache struct {
	mu      sync.Mutex
	entries map[int64]mentionEntry
}

func newMentionCache() *mentionCache { return &mentionCache{entries: map[int64]mentionEntry{}} }

// UnreadMentions returns the conversations whose unread incoming messages (their newest
// unread_count messages from others) include one that mentions the user (views.md "Hub list").
func (s *Store) UnreadMentions(ctx context.Context) (map[int64]bool, error) {
	rows, err := s.queryer().QueryContext(ctx, `
		SELECT c.id, c.unread_count, c.last_activity_ts FROM most_conversation c WHERE c.unread_count > 0`)
	if err != nil {
		return nil, err
	}
	type cand struct {
		id  int64
		key mentionKey
	}
	var cands []cand
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.id, &c.key.unread, &c.key.lastActivity); err != nil {
			rows.Close()
			return nil, err
		}
		cands = append(cands, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	cache := s.mentions
	if cache == nil {
		cache = newMentionCache()
	}
	cache.mu.Lock()
	known := make(map[int64]mentionEntry, len(cands))
	for _, c := range cands {
		if e, ok := cache.entries[c.id]; ok && e.key == c.key {
			known[c.id] = e
		}
	}
	cache.mu.Unlock()
	out := map[int64]bool{}
	fresh := make(map[int64]mentionEntry, len(cands))
	for _, c := range cands {
		if e, ok := known[c.id]; ok {
			fresh[c.id] = e
			if e.mentioned {
				out[c.id] = true
			}
			continue
		}
		mentioned, err := s.unreadMentionsOwner(ctx, c.id, c.key.unread)
		if err != nil {
			return nil, err
		}
		fresh[c.id] = mentionEntry{key: c.key, mentioned: mentioned}
		if mentioned {
			out[c.id] = true
		}
	}
	// Only the conversations unread now are kept, so the cache never outgrows them.
	cache.mu.Lock()
	cache.entries = fresh
	cache.mu.Unlock()
	return out, nil
}

// unreadMentionsOwner is whether one of the newest unread incoming messages of a conversation
// mentions the user.
func (s *Store) unreadMentionsOwner(ctx context.Context, convID int64, unread int) (bool, error) {
	// Messages are listed newest first; the newest unread_count of them are the unread ones.
	rs, err := s.queryer().QueryContext(ctx, `SELECT u.payload FROM (SELECT it.payload FROM most_item it
		WHERE it.conversation_id = ? AND it.from_me = 0 AND it.relation_type = '' AND it.kind = 'message'
		ORDER BY it.ts DESC, it.id DESC LIMIT ?) u WHERE instr(u.payload, ?) > 0`, convID, min(unread, maxMentionScan), OwnerMXID)
	if err != nil {
		return false, err
	}
	defer rs.Close()
	for rs.Next() {
		var payload []byte
		if err := rs.Scan(&payload); err != nil {
			return false, err
		}
		if MentionsOwner(payload) {
			return true, nil
		}
	}
	return false, rs.Err()
}
