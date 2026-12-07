package store

import (
	"context"
	"encoding/json"
	"strings"
)

// TimelineQuery narrows and pages a person timeline, All activity or a merged group's timeline
// (views.md "Search in conversation"). Empty fields do not filter.
type TimelineQuery struct {
	// BeforeTS ends the page before this time (0 = now); the page is the newest items before it.
	BeforeTS       int64  `json:"before_ts,omitempty"`
	ArchiveProfile string `json:"-"`
	BeforeID       int64  `json:"before_id,omitempty"`
	// AfterTS, when set, starts the page at this time instead: the oldest items at or after it.
	AfterTS    int64 `json:"after_ts,omitempty"`
	AfterID    int64 `json:"after_id,omitempty"`
	AfterIDSet bool  `json:"-"`
	Limit      int   `json:"limit,omitempty"`
	// Networks and AccountIDs keep only items of those networks or accounts.
	Networks   []string `json:"networks,omitempty"`
	AccountIDs []string `json:"account_ids,omitempty"`
	// Query keeps only items matching a full-text search.
	Query  string   `json:"query,omitempty"`
	Types  []string `json:"types,omitempty"`
	Search bool     `json:"search,omitempty"`
}

// ftsMatch turns typed words into an FTS MATCH expression of prefix terms, or "" for none.
func (s *Store) ftsMatch(query string) string {
	terms := strings.Fields(query)
	for i, t := range terms {
		t = strings.ReplaceAll(t, `"`, `""`)
		if s.fts5 {
			terms[i] = `"` + t + `"*`
		} else {
			terms[i] = `"` + t + `*"`
		}
	}
	return strings.Join(terms, " ")
}

// timelineItems runs one timeline page: timeline items (no relations) of the conversations or items
// that scope selects, narrowed by q, returned oldest first with their relations folded in.
func (s *Store) timelineItems(ctx context.Context, scope string, scopeArgs []any, q TimelineQuery) ([]*Item, error) {
	if q.Limit <= 0 {
		q.Limit = 50
	}
	where := []string{`it.relation_type = ''`, `(` + scope + `)`}
	args := append([]any(nil), scopeArgs...)
	if q.ArchiveProfile != "" && q.ArchiveProfile != EverythingProfile {
		where = append(where, `NOT EXISTS(SELECT 1 FROM most_archive_chat p
			WHERE p.conversation_id=it.conversation_id AND p.profile_id<>?)`)
		args = append(args, q.ArchiveProfile)
	}
	// Calendar events show only once they have surfaced (calendar-meetings.md "Surfacing").
	where = append(where, EventSurfacedSQL, `NOT EXISTS (SELECT 1 FROM most_conversation c
		WHERE c.id = it.conversation_id AND c.kind = 'story_feed')`)
	args = append(args, now())
	if len(q.Networks) > 0 {
		where = append(where, `coalesce((SELECT network FROM most_account WHERE id=it.account_id),
			(SELECT network FROM most_current_archive_conversation c WHERE 'archive-chat:'||c.id=it.account_id),'')
			IN (`+placeholders(len(q.Networks))+`)`)
		for _, n := range q.Networks {
			args = append(args, n)
		}
	}
	if len(q.AccountIDs) > 0 {
		where = append(where, `it.account_id IN (`+placeholders(len(q.AccountIDs))+`)`)
		for _, a := range q.AccountIDs {
			args = append(args, a)
		}
	}
	m := s.ftsMatch(q.Query)
	if q.Search || m != "" || len(q.Types) > 0 {
		where = append(where, searchableItemSQL)
	}
	if types := expandSearchTypes(q.Types); len(types) > 0 {
		where = append(where, ContentTypeSQL+` IN (`+placeholders(len(types))+`)`)
		for _, t := range types {
			args = append(args, t)
		}
	}
	if m != "" {
		where = append(where, `it.id IN (SELECT ref FROM most_fts WHERE most_fts MATCH ? AND kind IN ('item', 'transcript'))`)
		args = append(args, m)
	}
	order := `ORDER BY it.ts DESC, it.id DESC`
	if q.AfterTS > 0 {
		where = append(where, `(it.ts, it.id) >= (?, ?)`)
		args = append(args, q.AfterTS, q.AfterID)
		order = `ORDER BY it.ts ASC, it.id ASC`
	} else {
		before := q.BeforeTS
		if before <= 0 {
			before = 1<<62 - 1
		}
		if q.BeforeTS > 0 && q.BeforeID != 0 {
			where = append(where, `(it.ts, it.id) < (?, ?)`)
			args = append(args, before, q.BeforeID)
		} else {
			where = append(where, `it.ts < ?`)
			args = append(args, before)
		}
	}
	args = append(args, q.Limit)
	rows, err := s.queryer().QueryContext(ctx, `SELECT `+itemCols+itemFrom+` WHERE `+strings.Join(where, ` AND `)+` `+order+` LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	var items []*Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		items = append(items, it)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if q.AfterTS <= 0 {
		for i, j := 0, len(items)-1; i < j; i, j = i+1, j-1 {
			items[i], items[j] = items[j], items[i]
		}
	}
	if len(items) > 0 {
		if err = s.foldRelations(ctx, items); err != nil {
			return nil, err
		}
	}
	return items, nil
}

// ChannelTimeline queries a single conversation's stored timeline.
func (s *Store) ChannelTimeline(ctx context.Context, id int64, q TimelineQuery) ([]*Item, error) {
	scope, args := archiveTimeline("SELECT ?", []any{id}, q.ArchiveProfile)
	items, err := s.timelineItems(ctx, scope, args, q)
	if err == nil && items == nil {
		items = []*Item{}
	}
	return items, err
}

// SearchTimelineItems searches only the stored IDs selected by a composite timeline.
func (s *Store) SearchTimelineItems(ctx context.Context, ids []int64, q TimelineQuery) ([]*Item, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	q.Search = true
	return s.timelineItems(ctx, "it.id IN (SELECT value FROM json_each(?))", []any{string(raw)}, q)
}
