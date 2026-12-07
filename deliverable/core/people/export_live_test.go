package people

import (
	"testing"

	"most/core/store"
)

// contactWithExport is a contact (card and chat) the user merged with an imported export record.
func (f *fixture) contactWithExport(exportID int64) (card, chat int64) {
	f.t.Helper()
	card = f.ident("androidcontacts", "device/erin", "Erin", "phone:+16135550111")
	chat = f.chatIdent("whatsapp:1", "whatsapp", "16135550111", "Erin", "phone:+16135550111")
	f.recompute()
	if _, _, err := f.e.Merge(f.ctx, []int64{f.personOf(card)}, []int64{exportID}); err != nil {
		f.t.Fatal(err)
	}
	f.recompute()
	if f.personOf(card) != f.personOf(exportID) || f.personOf(card) != f.personOf(chat) {
		f.t.Fatal("fixture contact did not hold the export record")
	}
	return card, chat
}

// A live record of the same person on the export's network is suggested against a contact that
// holds the imported export record: the export does not count as that live network.
func TestLiveRecordSuggestedAgainstContactHoldingItsExport(t *testing.T) {
	cases := []struct {
		name, network, exportNetwork, exportID string
	}{
		{"LinkedIn", "linkedin", "linkedin", "owner/" + liAccount + "/erin"},
		{"Instagram", "instagram", store.InstagramExportNetwork, "owner/instagram:me/erin"},
		{"Facebook", "messenger", store.FacebookExportNetwork, "owner/messenger:me/erin"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			var exportRecord int64
			if tc.network == "linkedin" {
				exportRecord = f.importConnections(liAccount, [3]string{"erin", "Erin Example", "erin-example"})["erin"]
			} else {
				exportRecord = f.dirIdent(store.FileImportAccountID(tc.network+":me"), store.OriginDirectory, "friend",
					tc.exportNetwork, tc.exportID, "Erin Example")
			}
			card, _ := f.contactWithExport(exportRecord)
			// The live record the user chats with, and a namesake known only from a search.
			live := f.chatIdent(tc.network+":me", tc.network, "live-erin", "Erin Example")
			namesake := f.dirIdent(tc.network+":me", store.OriginSearch, "", tc.network, "search-erin", "Erin Example")
			f.recompute()
			if !f.suggested(card, live) {
				t.Errorf("the live %s record was not suggested against the contact holding its export", tc.name)
			}
			if f.suggested(card, namesake) {
				t.Errorf("a %s namesake known only from search was suggested", tc.name)
			}
		})
	}
}

// The user's case: a first-degree LinkedIn chat partner with the exact full name of the export
// connection already merged into the contact is suggested; once its public slug is known, it joins.
func TestFirstDegreeLinkedInChatJoinsContactHoldingItsConnection(t *testing.T) {
	f := newFixture(t)
	exportRecord := f.importConnections(liAccount, [3]string{"erin", "Erin Example", "erin-example"})["erin"]
	card, _ := f.contactWithExport(exportRecord)
	live := f.chatIdent(liAccount, "linkedin", "ACoAAErin1", "Erin Example")
	if err := f.s.SetIdentityExtraField(f.ctx, live, store.ConnectionDegreeField, 1); err != nil {
		t.Fatal(err)
	}
	f.recompute()
	if !f.suggested(card, live) {
		t.Fatal("the first-degree chat partner was not suggested against the contact")
	}
	// A percent-encoded public slug still matches the export's profile URL.
	if err := f.s.SetIdentityHandle(f.ctx, live, "Erin%2DExample"); err != nil {
		t.Fatal(err)
	}
	f.recompute()
	if f.personOf(live) != f.personOf(card) {
		t.Fatal("the live record did not join the contact through its public slug")
	}
}

// An export record and a network record that share an email address join automatically.
func TestExportAndNetworkRecordShareEmailJoin(t *testing.T) {
	f := newFixture(t)
	exportRecord := f.dirIdent(store.FileImportAccountID(liAccount), store.OriginDirectory, "connection",
		"linkedin", "owner/"+liAccount+"/erin", "Erin Example", [2]string{"email", "erin@example.com"})
	mail := f.ident("gmail", "erin@example.com", "Erin Example", "email:erin@example.com")
	f.recompute()
	if f.personOf(exportRecord) != f.personOf(mail) {
		t.Fatal("an export record and an email identity with the same address did not join")
	}
}
