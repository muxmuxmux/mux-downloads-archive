package people

import (
	"testing"

	"most/core/store"
)

// TestChosenPhoto: a chosen identity photo wins over the network order, follows that identity's
// picture, survives a split of another identity, and Automatic restores the default; a photo of the
// user's own wins too (people.md "Person name and picture").
func TestChosenPhoto(t *testing.T) {
	f := newFixture(t)
	wa := f.ident("whatsapp", "16135550123", "Nadja", "phone:+16135550123")
	tg := f.ident("telegram", "42", "Nadja", "phone:+16135550123")
	sig := f.ident("signal", "abc", "Nadja", "phone:+16135550123")
	setAvatar := func(id int64, uri string) {
		t.Helper()
		if _, err := f.s.DB.Exec(`UPDATE most_identity SET avatar = ? WHERE id = ?`, uri, id); err != nil {
			t.Fatal(err)
		}
	}
	setAvatar(wa, "mxc://x/wa")
	setAvatar(tg, "mxc://x/tg")
	setAvatar(sig, "mxc://x/sig")
	f.recompute()
	pid := f.personOf(wa)
	if got := f.person(pid).Avatar; got != "mxc://x/wa" {
		t.Fatalf("automatic = %q", got)
	}
	if err := f.s.SetPersonPhoto(f.ctx, pid, &store.PhotoChoice{Identity: "telegram/42"}); err != nil {
		t.Fatal(err)
	}
	f.recompute()
	if got := f.person(pid).Avatar; got != "mxc://x/tg" {
		t.Fatalf("chosen = %q", got)
	}
	// The chosen identity's new picture follows; another network's update does not replace it.
	setAvatar(tg, "mxc://x/tg2")
	setAvatar(wa, "mxc://x/wa2")
	f.recompute()
	if got := f.person(pid).Avatar; got != "mxc://x/tg2" {
		t.Fatalf("after updates = %q", got)
	}
	// Splitting another identity off keeps the choice.
	if _, _, err := f.e.Split(f.ctx, pid, []int64{sig}); err != nil {
		t.Fatal(err)
	}
	pid = f.personOf(wa)
	if got := f.person(pid).Avatar; got != "mxc://x/tg2" {
		t.Fatalf("after split = %q", got)
	}
	// The user's own photo.
	if err := f.s.SetPersonPhoto(f.ctx, pid, &store.PhotoChoice{Blob: "mxc://most.local/own"}); err != nil {
		t.Fatal(err)
	}
	f.recompute()
	if got := f.person(pid).Avatar; got != "mxc://most.local/own" {
		t.Fatalf("own = %q", got)
	}
	// Automatic.
	if err := f.s.SetPersonPhoto(f.ctx, pid, nil); err != nil {
		t.Fatal(err)
	}
	f.recompute()
	if got := f.person(pid).Avatar; got != "mxc://x/wa2" {
		t.Fatalf("automatic again = %q", got)
	}
	if c, _ := f.s.PersonPhoto(f.ctx, pid); c != nil {
		t.Errorf("choice after Automatic = %+v", c)
	}
	// An identity that is not the person's is refused.
	if err := f.s.SetPersonPhoto(f.ctx, pid, &store.PhotoChoice{Identity: "signal/abc"}); err == nil {
		t.Error("another person's picture was accepted")
	}
}

func TestPersonPhotoRecomputedWhenLinked(t *testing.T) {
	for _, link := range []string{"manual", "automatic"} {
		t.Run(link, func(t *testing.T) {
			f := newFixture(t)
			card := f.ident("androidcontacts", "card", "Alice", "phone:+16135550123")
			chat := f.ident("messenger", "chat", "Ally")
			const cardPhoto = "mxc://x/card"
			const chatPhoto = "mxc://x/chat"
			readable := map[string]bool{chatPhoto: true}
			f.e.AvatarAvailable = func(uri string) bool { return readable[uri] }
			for identity, uri := range map[int64]string{card: cardPhoto, chat: chatPhoto} {
				if err := f.s.SetIdentityAvatar(f.ctx, identity, uri); err != nil {
					t.Fatal(err)
				}
			}
			f.recompute()
			if avatar := f.person(f.personOf(card)).Avatar; avatar != "" {
				t.Fatalf("unavailable picture was selected: %q", avatar)
			}
			if link == "manual" {
				if _, _, err := f.e.Merge(f.ctx, nil, []int64{card, chat}); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := f.s.AddIdentityKey(f.ctx, chat, "phone", "+16135550123"); err != nil {
					t.Fatal(err)
				}
				f.recompute()
			}
			person := f.personOf(card)
			if got := f.person(person); len(got.Identities) != 2 || got.Avatar != chatPhoto {
				t.Fatalf("merged contact has %d identities and picture %q", len(got.Identities), got.Avatar)
			}

			if err := f.s.SetPersonPhoto(f.ctx, person, &store.PhotoChoice{Identity: "messenger/chat"}); err != nil {
				t.Fatal(err)
			}
			readable[cardPhoto] = true
			f.recompute()
			if got := f.person(person).Avatar; got != chatPhoto {
				t.Fatalf("chosen photo was displaced by a newly available picture: %q", got)
			}
			if err := f.s.SetPersonPhoto(f.ctx, person, nil); err != nil {
				t.Fatal(err)
			}
			f.recompute()
			if got := f.person(person).Avatar; got != cardPhoto {
				t.Fatalf("automatic did not choose the now available contact photo: %q", got)
			}
		})
	}
}

// TestGroupPhoto: a group thread's chosen photo shows on its hub row, and Automatic restores the
// conversation's picture (views.md "Choose photo").
func TestGroupPhoto(t *testing.T) {
	f := newFixture(t)
	ctx := f.ctx
	_ = f.s.UpsertAccount(ctx, &store.Account{ID: "wa", Kind: "chat", Network: "whatsapp"})
	conv, _, _ := f.s.EnsureConversation(ctx, "!family", "wa", "group")
	_, _ = f.s.InsertItem(ctx, &store.Item{AccountID: "wa", ConversationID: conv, Kind: "message", NativeID: "!family/m", TS: 10, Summary: "x"}, false)
	if _, err := f.s.DB.Exec(`UPDATE most_conversation SET avatar = 'mxc://x/fam' WHERE id = ?`, conv); err != nil {
		t.Fatal(err)
	}
	f.recompute()
	avatar := func() string {
		t.Helper()
		threads, err := f.s.ListThreads(ctx, store.HubFilter{})
		if err != nil || len(threads) != 1 {
			t.Fatalf("threads = %v, %v", threads, err)
		}
		return threads[0].Avatar
	}
	if got := avatar(); got != "mxc://x/fam" {
		t.Fatalf("automatic = %q", got)
	}
	if err := f.s.SetGroupPhoto(ctx, []string{"!family"}, &store.PhotoChoice{Blob: "mxc://most.local/own"}); err != nil {
		t.Fatal(err)
	}
	if got := avatar(); got != "mxc://most.local/own" {
		t.Fatalf("chosen = %q", got)
	}
	if err := f.s.SetGroupPhoto(ctx, []string{"!family"}, nil); err != nil {
		t.Fatal(err)
	}
	if got := avatar(); got != "mxc://x/fam" {
		t.Fatalf("automatic again = %q", got)
	}
}
