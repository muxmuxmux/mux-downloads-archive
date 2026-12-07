package store

import "context"

// VoiceClip is one message or story a person sent that holds their voice, for their Voice clone
// page (talk-mode.md "The Voice clone page"): the item, its kind of source, its network, the chat it
// is in, and whether its media is stored on the device.
type VoiceClip struct {
	Item *Item `json:"item"`
	// Source is "voice" (a voice message or audio file), "video" (a video or video note) or "story".
	Source    string `json:"source"`
	Network   string `json:"network"`
	ChatTitle string `json:"chat_title"`
	ChatKind  string `json:"chat_kind"`
	HasMedia  bool   `json:"has_media"`
}

// PersonVoiceClips lists, newest first, the voice messages, audio files, videos and stories with
// video or audio that the person sent in any chat, 1:1 or group: items whose sender identity belongs
// to the person, never the user's own. GIFs, which have no voice, are left out. Clips whose media
// was never stored are listed too, so the page can count them. With own, it lists the user's own sent
// clips instead, for the user's own voice (talk-mode.md "Your own voice for mux").
func (s *Store) PersonVoiceClips(ctx context.Context, personID int64, own bool, limit int) ([]*VoiceClip, error) {
	if limit <= 0 || limit > 500 {
		limit = 300
	}
	rows, err := s.queryer().QueryContext(ctx, `SELECT `+itemCols+`,
			CASE WHEN it.kind = 'story' THEN 'story' WHEN json_extract(it.payload, '$.msgtype') = 'm.video' THEN 'video' ELSE 'voice' END,
			COALESCE(a.network, ''), COALESCE(c.title, ''), COALESCE(c.kind, ''), it.blob_ref <> ''`+itemFrom+`
		LEFT JOIN most_account a ON a.id = it.account_id
		LEFT JOIN most_conversation c ON c.id = it.conversation_id
		WHERE it.kind IN ('message', 'story') AND it.relation_type = ''
			AND json_valid(it.payload)
			AND json_extract(it.payload, '$.msgtype') IN ('m.audio', 'm.video')
			AND COALESCE(json_extract(it.payload, '$.info."fi.mau.gif"'), 0) = 0
			AND (CASE WHEN ? THEN it.from_me = 1
				ELSE it.from_me = 0 AND it.sender_identity_id IN (SELECT identity_id FROM most_person_identity WHERE person_id = ?) END)
		ORDER BY it.ts DESC, it.id DESC LIMIT ?`, own, personID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	// An empty list, never null: the app decodes a JSON array.
	out := []*VoiceClip{}
	for rows.Next() {
		v := &VoiceClip{}
		it, err := scanItem(rowExtra{rows, []any{&v.Source, &v.Network, &v.ChatTitle, &v.ChatKind, &v.HasMedia}})
		if err != nil {
			return nil, err
		}
		v.Item = it
		out = append(out, v)
	}
	return out, rows.Err()
}

// rowExtra scans an item row followed by extra columns.
type rowExtra struct {
	row   interface{ Scan(...any) error }
	extra []any
}

func (r rowExtra) Scan(dest ...any) error {
	return r.row.Scan(append(dest, r.extra...)...)
}
