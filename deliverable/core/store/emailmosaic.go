package store

import (
	"context"
	"sort"
)

// Email thread mosaics (views.md "Hub rows"): an email thread with several other senders shows up to
// four of their pictures, newest sender first.

// MosaicSender is one sender of an email thread, for its mosaic.
type MosaicSender struct {
	// Key is the sender's person ID, or the negated identity ID for an identity with no person.
	Key    int64
	Name   string
	Avatar string
	lastTS int64
}

// MaxMosaicSenders is how many senders an email thread's mosaic shows.
const MaxMosaicSenders = 4

// EmailThreadSenders returns, per email thread that is not a person's or a merged group's, its
// distinct senders other than the user, newest message first, at most MaxMosaicSenders. Each
// sender's picture is their person's (a chosen photo, a contact or network photo, or a sender
// logo), else the identity's.
func (s *Store) EmailThreadSenders(ctx context.Context) (map[int64][]MosaicSender, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT it.conversation_id, COALESCE(p.id, -i.id), COALESCE(NULLIF(p.display_name, ''), NULLIF(i.display_name, ''), i.native_id),
			COALESCE(NULLIF(`+emailSenderAvatarSQL+`, ''), i.avatar, ''), MAX(it.ts)
		FROM most_conversation c
		JOIN most_item it ON it.conversation_id = c.id
		JOIN most_identity i ON i.id = it.sender_identity_id
		LEFT JOIN most_person_identity pi ON pi.identity_id = i.id
		LEFT JOIN most_person p ON p.id = pi.person_id
		WHERE c.kind = 'email_thread' AND c.thread_kind <> 'person' AND c.thread_group_id IS NULL
			AND it.from_me = 0 AND COALESCE(p.is_self, 0) = 0
		GROUP BY it.conversation_id, COALESCE(p.id, -i.id)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]MosaicSender{}
	for rows.Next() {
		var conv int64
		var m MosaicSender
		if err = rows.Scan(&conv, &m.Key, &m.Name, &m.Avatar, &m.lastTS); err != nil {
			return nil, err
		}
		out[conv] = append(out[conv], m)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	for conv, ss := range out {
		sort.Slice(ss, func(i, j int) bool {
			if ss[i].lastTS != ss[j].lastTS {
				return ss[i].lastTS > ss[j].lastTS
			}
			return ss[i].Key < ss[j].Key
		})
		if len(ss) > MaxMosaicSenders {
			ss = ss[:MaxMosaicSenders]
		}
		out[conv] = ss
	}
	return out, nil
}
