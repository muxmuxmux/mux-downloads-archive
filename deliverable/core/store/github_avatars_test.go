package store

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
)

func TestGitHubThreadAvatarsUseVisibleContributors(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	const account = "github:owner"
	const other = "github:other"
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(s.UpsertAccount(ctx, &Account{ID: account, Network: GitHubNetwork, RemoteName: "owner"}))
	check(s.UpsertAccount(ctx, &Account{ID: other, Network: GitHubNetwork}))
	conv, _, err := s.EnsureConversation(ctx, "example/repo#1", account, "thread")
	check(err)
	check(s.SetConversationThread(ctx, conv, "standalone", nil))
	check(s.SetConversationTitle(ctx, conv, "Example pull request"))
	neighbor, _, err := s.EnsureConversation(ctx, "example/repo#2", account, "thread")
	check(err)
	check(s.SetConversationThread(ctx, neighbor, "standalone", nil))

	item := func(id, login, kind, state, itemAccount string, thread, ts int64, own bool) int64 {
		t.Helper()
		sender, _, err := s.EnsureIdentity(ctx, GitHubNetwork, login, "")
		check(err)
		payload, err := json.Marshal(map[string]string{"type": kind, "review_state": state, "body": "@mentioned"})
		check(err)
		_, err = s.InsertItem(ctx, &Item{AccountID: itemAccount, ConversationID: thread, NativeID: id,
			Kind: "github", TS: ts, SenderIdentityID: &sender, FromMe: own, Payload: payload}, false)
		check(err)
		return sender
	}
	alice := item("opening", "alice", "opening", "", account, conv, 1, false)
	check(s.SetIdentityAvatar(ctx, alice, "mxc://most.local/alice"))
	item("comment", "bob", "comment", "", account, conv, 2, false)
	item("review", "carol", "review", "APPROVED", account, conv, 3, false)
	item("repeat", "carol", "review_comment", "", account, conv, 4, false)
	item("another-comment", "dave", "comment", "", account, conv, 5, false)
	item("own", "owner", "comment", "", account, conv, 6, false)
	item("outgoing", "self-alias", "comment", "", account, conv, 7, true)
	item("bot", "ci[bot]", "comment", "", account, conv, 8, false)
	item("former", "ghost", "comment", "", account, conv, 9, false)
	item("pending", "private-reviewer", "review", "PENDING", account, conv, 10, false)
	item("removed", "removed", "comment", "", account, conv, 11, false)
	item("wrong-account", "wrong-account", "comment", "", other, conv, 12, false)
	item("wrong-thread", "wrong-thread", "comment", "", account, neighbor, 13, false)
	_, err = s.InsertItem(ctx, &Item{AccountID: account, ConversationID: conv, NativeID: "redaction",
		Kind: "github", TS: 14, RelationType: "redaction", RelatesTo: "removed"}, false)
	check(err)

	item("older-comment", "erin", "comment", "", account, conv, 1, false)
	participants, err := s.ThreadParticipants(ctx, conv, GlobalProfile)
	check(err)
	var participantNames []string
	for _, participant := range participants {
		participantNames = append(participantNames, participant.Name)
	}
	if want := []string{"alice", "dave", "carol", "bob", "erin"}; !reflect.DeepEqual(participantNames, want) {
		t.Fatalf("thread participants: got %v, want %v", participantNames, want)
	}

	const chosen = "mxc://most.local/chosen"
	check(s.SetGroupPhoto(ctx, []string{"example/repo#1"}, &PhotoChoice{Blob: chosen}))
	rows, err := s.ListThreads(ctx, HubFilter{ProfileID: GlobalProfile})
	check(err)
	for _, row := range rows {
		if row.ConversationID != conv {
			continue
		}
		var names []string
		for _, member := range row.AvatarMembers {
			names = append(names, member.Name)
		}
		if row.Title != "Example pull request" || !reflect.DeepEqual(names, []string{"alice", "dave", "carol", "bob"}) {
			t.Fatalf("unexpected title or avatar members: %q, %v", row.Title, names)
		}
		if row.Avatar != chosen {
			t.Fatalf("chosen thread picture = %q", row.Avatar)
		}
		if row.AvatarMembers[0].Avatar != "mxc://most.local/alice" {
			t.Fatalf("opening author's avatar = %q", row.AvatarMembers[0].Avatar)
		}
		return
	}
	t.Fatal("expected GitHub pull request in the hub")
}
