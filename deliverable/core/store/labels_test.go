package store

import (
	"context"
	"testing"
)

func TestLabelsOnThreadsAndHubFilter(t *testing.T) {
	ctx := context.Background()
	f := newCuratedFixture(t)
	s := f.s
	pid, gid := PersonThreadID(f.person), ConversationThreadID(f.group)

	family, err := s.CreateLabel(ctx, "Family", "green")
	if err != nil {
		t.Fatal(err)
	}
	climbing, _ := s.CreateLabel(ctx, "Climbing", "blue")
	if _, err = s.CreateLabel(ctx, "family", "red"); err == nil {
		t.Fatal("duplicate name accepted")
	}
	if _, err = s.CreateLabel(ctx, "X", "magenta"); err == nil {
		t.Fatal("unknown colour accepted")
	}
	if _, err = s.CreateLabel(ctx, "  ", "red"); err == nil {
		t.Fatal("empty name accepted")
	}

	_ = s.SetThreadLabels(ctx, pid, []int64{family.ID, climbing.ID})
	_ = s.SetThreadLabels(ctx, gid, []int64{family.ID})
	if th := f.thread(t, HubFilter{}, pid); len(th.Labels) != 2 || th.Labels[0] != climbing.ID {
		t.Fatalf("person labels = %v", th.Labels)
	}
	threads, _ := s.ListThreads(ctx, HubFilter{LabelIDs: []int64{climbing.ID}})
	if len(threads) != 1 || threads[0].ID != pid {
		t.Fatalf("climbing filter = %+v", threads)
	}
	threads, _ = s.ListThreads(ctx, HubFilter{LabelIDs: []int64{family.ID}})
	if len(threads) != 2 {
		t.Fatalf("family filter = %d threads", len(threads))
	}
	labels, _ := s.ListLabels(ctx)
	if len(labels) != 2 || labels[0].Name != "Climbing" || labels[0].Threads != 1 || labels[1].Threads != 2 {
		t.Fatalf("labels = %+v", labels)
	}

	// Setting replaces; renaming and recolouring keep the threads.
	_ = s.SetThreadLabels(ctx, pid, []int64{climbing.ID})
	if th := f.thread(t, HubFilter{}, pid); len(th.Labels) != 1 || th.Labels[0] != climbing.ID {
		t.Fatalf("after set = %v", th.Labels)
	}
	if err = s.UpdateLabel(ctx, climbing.ID, "Bouldering", "purple"); err != nil {
		t.Fatal(err)
	}
	if err = s.UpdateLabel(ctx, climbing.ID, "Family", "purple"); err == nil {
		t.Fatal("rename onto an existing name accepted")
	}
	l, _ := s.GetLabel(ctx, climbing.ID)
	if l.Name != "Bouldering" || l.Color != "purple" {
		t.Fatalf("label = %+v", l)
	}
	// Deleting a label takes it off every thread and deletes no chat.
	_ = s.DeleteLabel(ctx, family.ID)
	if th := f.thread(t, HubFilter{}, gid); th == nil || len(th.Labels) != 0 {
		t.Fatalf("group after delete = %+v", th)
	}
	var n int
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM most_label_thread WHERE label_id = ?`, family.ID).Scan(&n)
	if n != 0 {
		t.Fatal("label rows left")
	}
}
