package api

import (
	"context"
	"testing"

	"most/core/localmx"
	"most/core/muxai"
	"most/core/people"
	"most/core/store"
)

func TestMuxAssistantAvatarReachesChatHubAndProfile(t *testing.T) {
	f := newMCPFixture(t)
	ctx := context.Background()
	blobs, err := localmx.NewBlobs(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	core := &Core{ctx: ctx, Store: f.s, blobs: blobs}
	id, err := muxai.EnsureHost(ctx, f.s)
	if err != nil {
		t.Fatal(err)
	}
	history := &muxai.History{Store: f.s, ConvID: id}
	if err := history.Append(ctx, muxai.Item{ID: "fixture-reply", Kind: muxai.KindAssistant, Text: "Hello"}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := core.ensureMuxAssistantAvatar(id); err != nil {
			t.Fatal(err)
		}
	}
	engine := people.NewEngine(f.s)
	engine.AvatarAvailable = blobs.HasLocalAvatar
	if _, err := engine.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	chat, err := f.s.GetConversation(ctx, id)
	if err != nil || chat == nil || chat.ThreadPersonID == nil || chat.ThreadKind != "standalone" ||
		chat.Title != "mux" || !blobs.HasLocalAvatar(chat.Avatar) {
		t.Fatalf("assistant chat missing local avatar or contact: %+v (%v)", chat, err)
	}
	thread, err := f.s.GetThread(ctx, store.ConversationThreadID(id))
	if err != nil || thread == nil || thread.Avatar != chat.Avatar {
		t.Fatalf("hub row missing assistant avatar: %+v (%v)", thread, err)
	}
	person, err := engine.Person(ctx, *chat.ThreadPersonID)
	if err != nil || person == nil || person.Avatar != chat.Avatar {
		t.Fatalf("assistant contact missing avatar: %+v (%v)", person, err)
	}
}
