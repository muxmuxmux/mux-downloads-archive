package store

import (
	"encoding/json"
	"testing"
)

func TestChannelTimelineSearchScopeTypesAndPrivacy(t *testing.T) {
	s, ctx, chat := deletedFixture(t)
	other, _, err := s.EnsureConversation(ctx, "!other:most.local", "signal:alice", "dm")
	if err != nil {
		t.Fatal(err)
	}
	stories, _, err := s.EnsureConversation(ctx, "!story:most.local", "signal:alice", "story_feed")
	if err != nil {
		t.Fatal(err)
	}
	add := func(conversation int64, native, msgtype string) *Item {
		t.Helper()
		payload, _ := json.Marshal(map[string]string{"msgtype": msgtype})
		item := &Item{NativeID: native, Summary: "fictional lake", Payload: payload, TS: 100}
		addDeletionFixture(t, s, ctx, conversation, item)
		return item
	}
	photo := add(chat, "$photo", "m.image")
	video := add(chat, "$video", "m.video")
	add(other, "$unrelated", "m.image")
	story := add(stories, "$story", "m.image")
	deleted := add(chat, "$deleted", "m.image")
	addDeletionFixture(t, s, ctx, chat, &Item{
		NativeID: "$redaction", EventType: "m.room.redaction", RelationType: "redaction",
		RelatesTo: deleted.NativeID, TS: 101,
	})

	for _, tc := range []struct {
		name string
		id   int64
		q    TimelineQuery
		want int64
	}{
		{"photo without query", chat, TimelineQuery{Types: []string{TypePhoto}}, photo.ID},
		{"video with query", chat, TimelineQuery{Types: []string{TypeVideo}, Query: "lake"}, video.ID},
		{"network-only", chat, TimelineQuery{Networks: []string{"signal"}, Search: true, Limit: 1}, video.ID},
		{"account mismatch", chat, TimelineQuery{Types: []string{TypePhoto}, AccountIDs: []string{"signal:other"}}, 0},
		{"hidden story", stories, TimelineQuery{Types: []string{TypePhoto}}, 0},
		{"exact anchor at identical timestamp", chat, TimelineQuery{AfterTS: video.TS, AfterID: video.ID, Limit: 1}, video.ID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			items, err := s.ChannelTimeline(ctx, tc.id, tc.q)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == 0 && len(items) == 0 {
				return
			}
			if len(items) != 1 || items[0].ID != tc.want {
				t.Fatalf("got %v, want item %d", items, tc.want)
			}
		})
	}
	items, err := s.SearchTimelineItems(ctx, []int64{photo.ID, video.ID, story.ID, deleted.ID}, TimelineQuery{Types: []string{TypePhoto}})
	if err != nil || len(items) != 1 || items[0].ID != photo.ID {
		t.Fatalf("composite search = %v, %v", items, err)
	}
}
