package gphotos

import (
	"context"
	"testing"

	"most/core/people"
	"most/core/store"
)

// TestFacesNeeded: a person with no picture is offered their phone photos where they are alone
// first, then group photos by fewest people; a group photo a face was cut from for someone else is
// marked claimed, and once a person has a picture they are not offered. The counts say who has
// solo photos, only group photos or none on the phone.
func TestFacesNeeded(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	importBytes(t, st, "takeout-fc-001.tgz", tgz(t, library()))
	if _, err := MatchLocal(ctx, st, []LocalImage{
		{ID: "1", URI: "content://media/external/images/media/1", Name: "IMG_0001.jpg", Size: 3000, Taken: t2019 * 1000},
		{ID: "3", URI: "content://media/external/images/media/3", Name: "IMG_0003(1).jpg", Size: 1000, Taken: t2026 * 1000},
	}); err != nil {
		t.Fatal(err)
	}
	recompute := func() {
		t.Helper()
		if _, err := people.NewEngine(st).Recompute(ctx); err != nil {
			t.Fatal(err)
		}
	}
	recompute()
	jobs, stats, err := FacesNeeded(ctx, st, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Alice is alone in IMG_0003 and with Bob in IMG_0001; Bob is only in group photos; Carol's
	// photo is not on the phone.
	if stats != (FaceStats{NoPicture: 3, Solo: 1, MultiOnly: 1, NoLocal: 1}) {
		t.Errorf("stats %+v", stats)
	}
	byName := map[string]FaceJob{}
	for _, j := range jobs {
		byName[j.NativeID] = j
	}
	alice, bob := byName["alice ford"], byName["bob roe"]
	if len(jobs) != 2 || alice.URI != "content://media/external/images/media/3" || len(alice.Candidates) != 2 ||
		alice.Candidates[0].Tagged != 1 || alice.Candidates[1].Tagged != 2 ||
		len(bob.Candidates) != 1 || bob.Candidates[0].URI != "content://media/external/images/media/1" {
		t.Fatalf("%+v", jobs)
	}
	if alice.Candidates[0].Taken != t2026*1000 || alice.Candidates[1].Claimed {
		t.Errorf("%+v", alice.Candidates)
	}
	group := bob.Candidates[0].PhotoID
	// Bob's picture is cut from one face of the group photo, which then gives nobody else a face.
	ok, err := SetFace(ctx, st, "bob roe", "mxc://most.local/face", group, group)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if ok, _ = SetFace(ctx, st, "bob roe", "mxc://most.local/other", 0, 0); ok {
		t.Error("a picture replaced")
	}
	recompute()
	jobs, stats, _ = FacesNeeded(ctx, st, 0)
	// Alice is still offered both photos (the claimed group photo only as a whole), Bob no longer.
	if len(jobs) != 1 || jobs[0].NativeID != "alice ford" || len(jobs[0].Candidates) != 2 || !jobs[0].Candidates[1].Claimed {
		t.Errorf("after: %+v", jobs)
	}
	if stats != (FaceStats{NoPicture: 2, Solo: 1, NoLocal: 1}) {
		t.Errorf("stats after %+v", stats)
	}
}

// TestShuffleFaceAndLogoOnlyPeople (google-photos.md "Every Google Photos name is a person"):
// Shuffle skips the photo the picture came from, so the pass offers the next one, and starts over
// once every photo was skipped; a person whose only picture is an automatic sender logo still gets
// a face, while one with a real picture does not.
func TestShuffleFaceAndLogoOnlyPeople(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	importBytes(t, st, "takeout-fc-001.tgz", tgz(t, library()))
	if _, err := MatchLocal(ctx, st, []LocalImage{
		{ID: "1", URI: "content://media/external/images/media/1", Name: "IMG_0001.jpg", Size: 3000, Taken: t2019 * 1000},
		{ID: "3", URI: "content://media/external/images/media/3", Name: "IMG_0003(1).jpg", Size: 1000, Taken: t2026 * 1000},
	}); err != nil {
		t.Fatal(err)
	}
	recompute := func() {
		t.Helper()
		if _, err := people.NewEngine(st).Recompute(ctx); err != nil {
			t.Fatal(err)
		}
	}
	recompute()
	personOf := func(native string) int64 {
		t.Helper()
		var id int64
		if err := st.DB.QueryRowContext(ctx, `SELECT pi.person_id FROM most_identity i JOIN most_person_identity pi ON pi.identity_id = i.id
			WHERE i.network = ? AND i.native_id = ?`, Network, native).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	aliceJob := func() *FaceJob {
		t.Helper()
		jobs, _, err := FacesNeeded(ctx, st, 0)
		if err != nil {
			t.Fatal(err)
		}
		for i := range jobs {
			if jobs[i].NativeID == "alice ford" {
				return &jobs[i]
			}
		}
		return nil
	}
	first := aliceJob()
	solo, group := first.Candidates[0].PhotoID, first.Candidates[1].PhotoID
	// The choice is stable: the same photos give the same first candidate.
	if again := aliceJob(); again.Candidates[0].PhotoID != solo {
		t.Fatal("the first candidate changed between passes")
	}
	if ok, err := SetFace(ctx, st, "alice ford", "mxc://most.local/alice-solo", solo, solo); err != nil || !ok {
		t.Fatal(ok, err)
	}
	recompute()
	if aliceJob() != nil {
		t.Fatal("a person with a face is offered again")
	}
	alice := personOf("alice ford")
	if ok, err := ShuffleFace(ctx, st, alice); err != nil || !ok {
		t.Fatal(ok, err)
	}
	recompute()
	next := aliceJob()
	if next == nil || len(next.Candidates) != 1 || next.Candidates[0].PhotoID != group {
		t.Fatalf("after shuffle: %+v", next)
	}
	// A whole group picture (no face claim) still records its source for the next shuffle.
	if ok, err := SetFace(ctx, st, "alice ford", "mxc://most.local/alice-group", 0, group); err != nil || !ok {
		t.Fatal(ok, err)
	}
	recompute()
	if ok, err := ShuffleFace(ctx, st, alice); err != nil || !ok {
		t.Fatal(ok, err)
	}
	recompute()
	if cycle := aliceJob(); cycle == nil || len(cycle.Candidates) != 2 || cycle.Candidates[0].PhotoID != solo {
		t.Fatalf("every photo skipped: the cycle starts again from the best: %+v", cycle)
	}
	if ok, _ := ShuffleFace(ctx, st, alice); ok {
		t.Error("nothing to shuffle without a picture")
	}

	// Bob's only picture is an automatic sender logo: he is still offered a face.
	bob := personOf("bob roe")
	if err := st.SetSenderLogo(ctx, &store.SenderLogo{OrgDomain: "shop.example", Kind: store.LogoFavicon, Status: store.LogoOK, Blob: "mxc://most.local/logo"}); err != nil {
		t.Fatal(err)
	}
	offered := func() bool {
		t.Helper()
		jobs, _, err := FacesNeeded(ctx, st, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, j := range jobs {
			if j.NativeID == "bob roe" {
				return true
			}
		}
		return false
	}
	for avatar, want := range map[string]bool{"mxc://most.local/logo": true, "mxc://most.local/contact-photo": false} {
		if _, err := st.DB.ExecContext(ctx, `UPDATE most_person SET avatar = ? WHERE id = ?`, avatar, bob); err != nil {
			t.Fatal(err)
		}
		if got := offered(); got != want {
			t.Errorf("person picture %s: offered = %v, want %v", avatar, got, want)
		}
	}
}
