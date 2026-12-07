package store

import (
	"context"
	"encoding/json"
	"strings"
)

// Hub search's message candidates (views.md "Hub search"): full-text matches over item summaries
// and voice-note transcripts, each with its content type, narrowed by type and scope in SQL. The
// API reranks them in memory.

// Content types a hub search can be narrowed to (views.md "Search and filters").
const (
	TypeMessage  = "message"
	TypeMedia    = "media" // Compatibility filter for clients that request both.
	TypePhoto    = "photo"
	TypeVideo    = "video"
	TypeFile     = "file"
	TypeAudio    = "audio"
	TypeLocation = "location"
	TypeLink     = "link"
	TypeEvent    = "event"
	TypeCall     = "call"
)

// ContentTypes are the types the hub's type chips offer.
var ContentTypes = []string{TypePhoto, TypeVideo, TypeFile, TypeAudio, TypeLocation, TypeLink, TypeEvent, TypeCall}

// msgTypeSQL is a message item's Matrix msgtype, NULL for anything else.
const msgTypeSQL = `(CASE WHEN it.kind = 'message' AND json_valid(it.payload) THEN json_extract(it.payload, '$.msgtype') END)`

// ContentTypeSQL is an item's content type.
const ContentTypeSQL = `(CASE
	WHEN it.kind = 'call' THEN 'call'
	WHEN it.kind = 'event' THEN 'event'
	WHEN ` + msgTypeSQL + ` = 'm.image' THEN 'photo'
	WHEN ` + msgTypeSQL + ` = 'm.video' THEN 'video'
	WHEN ` + msgTypeSQL + ` = 'm.audio' THEN 'audio'
	WHEN ` + msgTypeSQL + ` = 'm.location' THEN 'location'
	WHEN ` + msgTypeSQL + ` = 'm.file' THEN 'file'
	WHEN it.kind = 'email' AND json_valid(it.payload) AND json_array_length(it.payload, '$.attachments') > 0 THEN 'file'
	WHEN it.kind = 'message' AND (it.summary LIKE '%http://%' OR it.summary LIKE '%https://%' OR it.summary LIKE '%www.%') THEN 'link'
	ELSE 'message' END)`

// ItemHit is one item a hub search matched.
type ItemHit struct {
	ItemID         int64
	ConversationID int64
	TS             int64
	Kind           string
	// Type is the content type (TypeMessage, TypePhoto…).
	Type string
	// Text is the matched text: the summary, or the transcript when Transcript is set.
	Text       string
	Transcript bool
	// ThreadPersonID is the conversation's person for a 1:1, else 0.
	ThreadPersonID int64
	ConvKind       string
	ConvTitle      string
	ConvLastTS     int64
}

// ItemSearch narrows SearchItems.
type ItemSearch struct {
	// Query is the typed text; empty lists the newest items of Types.
	Query string
	// Types keeps only items of these content types; empty keeps every type.
	Types []string
	// Convs keeps only items of these conversations, when not nil.
	Convs map[int64]bool
	// Best and Newest are how many matches to take by full-text rank and by time.
	Best, Newest int
}

// SearchItems returns the items matching a hub search: the best matches by full-text rank and the
// newest ones, without duplicates. Calendar events that have not surfaced are left out.
func (s *Store) SearchItems(ctx context.Context, q ItemSearch) ([]*ItemHit, error) {
	match := s.ftsMatch(q.Query)
	q.Types = expandSearchTypes(q.Types)
	if match == "" && len(q.Types) == 0 {
		return []*ItemHit{}, nil
	}
	where := []string{EventSurfacedSQL, searchableItemSQL, `c.kind <> 'story_feed'`}
	args := []any{now()}
	if len(q.Types) > 0 {
		where = append(where, ContentTypeSQL+` IN (`+placeholders(len(q.Types))+`)`)
		for _, t := range q.Types {
			args = append(args, t)
		}
	}
	if q.Convs != nil {
		ids := make([]int64, 0, len(q.Convs))
		for id := range q.Convs {
			ids = append(ids, id)
		}
		raw, _ := json.Marshal(ids)
		where = append(where, `it.conversation_id IN (SELECT value FROM json_each(?))`)
		args = append(args, string(raw))
	}
	cols := `f.ref, f.src, f.text, it.conversation_id, it.ts, it.kind, ` + ContentTypeSQL + `,
		COALESCE(c.thread_person_id, 0), c.kind, c.title, c.last_activity_ts`
	var queries []string
	var argSets [][]any
	if match == "" {
		from := `(SELECT it.id AS ref, 'item' AS src, it.summary AS text FROM most_item it
			WHERE it.relation_type = '' AND it.kind IN ('message', 'email', 'call', 'event')) f`
		queries = append(queries, `SELECT `+cols+` FROM `+from+` JOIN most_item it ON it.id = f.ref
			JOIN most_conversation c ON c.id = it.conversation_id WHERE `+strings.Join(where, ` AND `)+`
			ORDER BY it.ts DESC, it.id DESC LIMIT ?`)
		argSets = append(argSets, append(append([]any(nil), args...), max(q.Best+q.Newest, 1)))
	} else {
		rk := `rank`
		if !s.fts5 {
			rk = `-rowid`
		}
		from := `(SELECT ref, kind AS src, text, ` + rk + ` AS rk FROM most_fts WHERE most_fts MATCH ? AND kind IN ('item', 'transcript')) f`
		base := `SELECT ` + cols + ` FROM ` + from + ` JOIN most_item it ON it.id = f.ref
			JOIN most_conversation c ON c.id = it.conversation_id WHERE ` + strings.Join(where, ` AND `)
		full := append([]any{match}, args...)
		if q.Best > 0 {
			queries = append(queries, base+` ORDER BY f.rk LIMIT ?`)
			argSets = append(argSets, append(append([]any(nil), full...), q.Best))
		}
		if q.Newest > 0 {
			queries = append(queries, base+` ORDER BY it.ts DESC, it.id DESC LIMIT ?`)
			argSets = append(argSets, append(append([]any(nil), full...), q.Newest))
		}
	}
	out := []*ItemHit{}
	seen := map[[2]any]bool{}
	for i, qs := range queries {
		rows, err := s.DB.QueryContext(ctx, qs, argSets[i]...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var h ItemHit
			var src string
			if err = rows.Scan(&h.ItemID, &src, &h.Text, &h.ConversationID, &h.TS, &h.Kind, &h.Type,
				&h.ThreadPersonID, &h.ConvKind, &h.ConvTitle, &h.ConvLastTS); err != nil {
				rows.Close()
				return nil, err
			}
			h.Transcript = src == "transcript"
			k := [2]any{h.ItemID, src}
			if seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, &h)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ConversationMessageCounts counts the timeline items of each conversation, for closeness.
func (s *Store) ConversationMessageCounts(ctx context.Context, convs []int64) (map[int64]int, error) {
	out := map[int64]int{}
	if len(convs) == 0 {
		return out, nil
	}
	raw, _ := json.Marshal(convs)
	rows, err := s.DB.QueryContext(ctx, `SELECT conversation_id, COUNT(*) FROM most_item
		WHERE conversation_id IN (SELECT value FROM json_each(?)) AND relation_type = '' GROUP BY conversation_id`, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var n int
		if err = rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// PersonMessageCounts counts the timeline items of each person's 1:1 conversations, for closeness.
func (s *Store) PersonMessageCounts(ctx context.Context, persons []int64) (map[int64]int, error) {
	out := map[int64]int{}
	if len(persons) == 0 {
		return out, nil
	}
	raw, _ := json.Marshal(persons)
	rows, err := s.DB.QueryContext(ctx, `SELECT c.thread_person_id, COUNT(*) FROM most_conversation c
		JOIN most_item it ON it.conversation_id = c.id
		WHERE c.thread_person_id IN (SELECT value FROM json_each(?)) AND it.relation_type = ''
		GROUP BY c.thread_person_id`, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var n int
		if err = rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// PersonName is a person's name, for hub search's in-memory name matching.
type PersonName struct {
	ID   int64
	Name string
}

// SelfPersonIDs lists self person IDs, including any legacy rows pending recomputation.
func (s *Store) SelfPersonIDs(ctx context.Context) ([]int64, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id FROM most_person WHERE is_self = 1 ORDER BY id`)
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

// PersonNames lists every person but the user with at least one identity.
func (s *Store) PersonNames(ctx context.Context) ([]PersonName, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT p.id, p.display_name FROM most_person p
		WHERE p.is_self = 0 AND p.display_name <> '' AND EXISTS (SELECT 1 FROM most_person_identity x WHERE x.person_id = p.id)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PersonName{}
	for rows.Next() {
		var p PersonName
		if err = rows.Scan(&p.ID, &p.Name); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// searchableItemSQL guards both indexed and filter-only searches.
const searchableItemSQL = `it.relation_type = '' AND NOT EXISTS (SELECT 1 FROM most_item d
	WHERE d.conversation_id = it.conversation_id AND d.relates_to = it.native_id
	AND d.relates_to <> '' AND d.relation_type = 'redaction'
	AND d.send_status IN ('', 'sent', 'delivered', 'read'))`

func expandSearchTypes(types []string) []string {
	var expanded []string
	for _, t := range types {
		if t == TypeMedia {
			expanded = append(expanded, TypePhoto, TypeVideo)
		} else {
			expanded = append(expanded, t)
		}
	}
	return expanded
}
