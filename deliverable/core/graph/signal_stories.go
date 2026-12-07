package graph

import (
	"context"
	"database/sql"
	"strings"
)

const SourceSignalStories = "signal.stories"

type signalStoryRow struct {
	Story
	account, native, author, title string
}

func (g *Graph) signalStories(ctx context.Context, accounts map[string]bool) ([]signalStoryRow, error) {
	out := []signalStoryRow{}
	if g.State() != StateOn || !g.SourceOn(ctx, SourceSignalStories) {
		return out, nil
	}
	now := g.now().UnixMilli()
	rows, err := g.main.QueryContext(ctx, `
		SELECT it.native_id, it.ts, it.summary, it.blob_ref, c.account_id,
			pi.person_id, i.native_id, COALESCE(NULLIF(p.display_name, ''), NULLIF(i.display_name, ''), 'Signal contact'),
			COALESCE(json_extract(it.payload, '$.kind'), ''),
			COALESCE(json_extract(it.payload, '$.mime'), ''),
			COALESCE(gc.id, 0), COALESCE(gc.title, '')
		FROM most_item it
		JOIN most_conversation c ON c.id = it.conversation_id AND c.kind = 'story_feed' AND c.account_id = it.account_id
		JOIN most_account a ON a.id = c.account_id AND a.network = 'signal'
		JOIN most_identity i ON i.id = it.sender_identity_id AND i.network = 'signal'
		JOIN most_person_identity pi ON pi.identity_id = i.id
		JOIN most_person p ON p.id = pi.person_id
		LEFT JOIN most_conversation gc ON gc.native_id = json_extract(it.payload, '$.group_room')
			AND gc.kind = 'group' AND gc.account_id = c.account_id
		WHERE it.kind = 'story' AND it.event_type = 'signal.story' AND it.from_me = 0
			AND it.ts > ? AND it.ts <= ?
			AND (json_extract(it.payload, '$.group_room') = '' OR EXISTS (
				SELECT 1 FROM most_mx_state membership
				WHERE membership.room_id = gc.native_id AND membership.type = 'm.room.member'
					AND membership.state_key = '@owner:most.local'
					AND json_extract(membership.content, '$.membership') = 'join'
			))
		ORDER BY it.ts, it.native_id`, now-storyWindow.Milliseconds(), now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var r signalStoryRow
		if err := rows.Scan(&r.native, &r.TS, &r.Text, &r.BlobRef, &r.account,
			&r.PersonID, &r.author, &r.Author, &r.Kind, &r.Mime, &r.GroupID, &r.title); err != nil {
			return nil, err
		}
		if accounts != nil && !accounts[r.account] {
			continue
		}
		r.Key, r.Network = "sg:"+r.native, "signal"
		r.Expire = r.TS + storyWindow.Milliseconds()
		r.CanMarkSeen = true
		out = append(out, r)
	}
	return out, rows.Err()
}

func (g *Graph) SignalGroupStories(ctx context.Context, groupID int64, accounts map[string]bool) ([]Story, error) {
	out := []Story{}
	if groupID <= 0 {
		return out, nil
	}
	rows, err := g.signalStories(ctx, accounts)
	if err != nil {
		return nil, err
	}
	seen, err := g.viewedStories(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if r.GroupID == groupID {
			r.Viewed, r.ReceiptRequested = seen.viewed(r.Key), seen.keys[storyReceiptKeyPrefix+r.Key]
			out = append(out, r.Story)
		}
	}
	return out, nil
}

func (g *Graph) signalSeenTarget(ctx context.Context, key string, accounts map[string]bool) (*SeenTarget, error) {
	rows, err := g.signalStories(ctx, accounts)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if r.Key != key {
			continue
		}
		if r.GroupID == 0 {
			stories, err := g.PersonStoriesInAccounts(ctx, r.PersonID, accounts)
			if err != nil {
				return nil, err
			}
			visible := false
			for _, story := range stories {
				visible = visible || story.Key == key
			}
			if !visible {
				break
			}
		}
		return &SeenTarget{Network: "signal", AccountID: r.account, ItemNativeID: r.native,
			SignalAuthor: strings.TrimSpace(r.author), SignalTimestamp: r.TS, SignalGroupID: r.GroupID, Expires: r.Expire}, nil
	}
	return nil, sql.ErrNoRows
}

func (g *Graph) ViewSignalGroupStory(ctx context.Context, groupID int64, key string, accounts map[string]bool) (bool, error) {
	target, err := g.signalSeenTarget(ctx, key, accounts)
	if err != nil || target.SignalGroupID != groupID || groupID <= 0 {
		return false, err
	}
	return g.recordStoryMarker(ctx, key, target.Expires)
}

func signalGroupStoryRings(signal []signalStoryRow, seen storySeenState) []StoryPerson {
	groups := map[int64]*StoryPerson{}
	out := []StoryPerson{}
	for _, story := range signal {
		if story.GroupID == 0 {
			continue
		}
		row := groups[story.GroupID]
		if row == nil {
			row = &StoryPerson{GroupID: story.GroupID, Person: &Person{Name: story.title}, Networks: []string{"signal"}}
			groups[story.GroupID] = row
		}
		if !seen.viewed(story.Key) && story.TS > row.UnseenTS {
			row.UnseenTS = story.TS
		}
		row.Preview = StoryPreview{Key: story.Key, Kind: story.Kind, Text: story.Text, TS: story.TS}
	}
	for _, row := range groups {
		out = append(out, *row)
	}
	return out
}
