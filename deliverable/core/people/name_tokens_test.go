package people

import (
	"fmt"
	"strings"
	"testing"

	"most/core/store"
)

// reasonOf is the reason of the suggestion between two identities' persons, "" when none.
func (f *fixture) reasonOf(a, b int64) string {
	pa, pb := f.personOf(a), f.personOf(b)
	for _, s := range f.e.Suggestions() {
		if (s.PersonIDs[0] == pa && s.PersonIDs[1] == pb) || (s.PersonIDs[0] == pb && s.PersonIDs[1] == pa) {
			return s.Reason
		}
	}
	return ""
}

// One person written three ways: a named photo face "<Given> <Nickname>", a card and WhatsApp
// name "<Nickname+e> <Given> <Surname> LinkedIn", and a LinkedIn name "<Nickname> (<Given>)
// <Surname>". All three are suggested together, never joined.
func TestNameShapesSuggested(t *testing.T) {
	f := newFixture(t)
	face := f.dirIdent("gphotos:me", store.OriginDirectory, "photo", "gphotos", "face/1", "Meilin Ann")
	card := f.ident("androidcontacts", "device/1", "Anne Meilin Zhou LinkedIn", "phone:+16135550111")
	chat := f.chatIdent("whatsapp:1", "whatsapp", "16135550111", "Anne Meilin Zhou LinkedIn", "phone:+16135550111")
	li := f.dirIdent("linkedin:me", store.OriginDirectory, "connection", "linkedin", "meilin-zhou", "Ann (Meilin) Zhou")
	f.recompute()
	if f.personOf(card) != f.personOf(chat) {
		t.Fatal("card and WhatsApp share a phone and must be one person")
	}
	if f.personOf(li) == f.personOf(card) || f.personOf(face) == f.personOf(card) || f.personOf(face) == f.personOf(li) {
		t.Fatal("names alone joined persons")
	}
	if r := f.reasonOf(card, li); !strings.HasPrefix(r, "Similar names: Ann") {
		t.Fatalf("card–LinkedIn reason %q", r)
	}
	if !f.suggested(face, card) && !f.suggested(face, li) {
		t.Fatalf("the photo face is suggested with neither: %+v", f.e.Suggestions())
	}
}

// Words in a different order are suggested with the words named.
func TestNameReorderedReason(t *testing.T) {
	f := newFixture(t)
	a := f.chatIdent("telegram:1", "telegram", "201", "Zhou Meilin Ruth")
	b := f.chatIdent("whatsapp:1", "whatsapp", "16135550112", "Meilin Zhou Ida")
	f.recompute()
	if r := f.reasonOf(a, b); !strings.HasPrefix(r, "Same names in a different order: ") || !strings.Contains(r, "Meilin") {
		t.Fatalf("reason %q", r)
	}
}

// Slovak diminutives count as the same given name.
func TestNameSlovakDiminutive(t *testing.T) {
	f := newFixture(t)
	a := f.chatIdent("telegram:1", "telegram", "202", "Zuzka Hrabovská Nová")
	b := f.chatIdent("whatsapp:1", "whatsapp", "16135550113", "Zuzana Hrabovska")
	f.recompute()
	if !f.suggested(a, b) {
		t.Fatal("Zuzka and Zuzana not suggested")
	}
}

// Negatives: one shared word, words many people share, annotation words alone, and the same
// network never suggest.
func TestNameTokenNegatives(t *testing.T) {
	f := newFixture(t)
	oneWord := f.chatIdent("telegram:1", "telegram", "301", "Meilin Wu Ostrava")
	other := f.chatIdent("whatsapp:1", "whatsapp", "16135550121", "Meilin Zhou Brno")
	// Many people named John Smith something: the two words are not distinctive.
	for i := range commonNameWordPeople + 1 {
		f.chatIdent("signal:1", "signal", fmt.Sprint(400+i), fmt.Sprintf("John Smith Q%cx", 'a'+i))
	}
	js1 := f.chatIdent("telegram:1", "telegram", "302", "John Smith Boston")
	js2 := f.chatIdent("whatsapp:1", "whatsapp", "16135550122", "Smith John Paris")
	annot := f.chatIdent("telegram:1", "telegram", "303", "Work LinkedIn")
	annot2 := f.chatIdent("whatsapp:1", "whatsapp", "16135550123", "Home LinkedIn")
	f.recompute()
	if f.suggested(oneWord, other) {
		t.Fatal("one shared given name suggested")
	}
	if f.suggested(js1, js2) {
		t.Fatal("common words suggested")
	}
	if f.reasonOf(annot, annot2) != "" {
		t.Fatalf("annotation-only names %q", f.reasonOf(annot, annot2))
	}
}

func TestPersonNameWordsAndTokens(t *testing.T) {
	if got := strings.Join(personNameWords("Anne Meilin Zhou LinkedIn 📇"), " "); got != "anne meilin zhou" {
		t.Fatalf("words %q", got)
	}
	if got := strings.Join(personNameWords("Ann (Meilin) Zhou"), " "); got != "ann meilin zhou" {
		t.Fatalf("parenthesized %q", got)
	}
	m := matchTokens([]string{"ann", "meilin", "zhou"}, []string{"anne", "meilin", "zhou"})
	if m.count() != 3 || !m.varied {
		t.Fatalf("match %+v", m)
	}
	m = matchTokens([]string{"meilin", "zhoou"}, []string{"meilin", "zhou"})
	if m.count() != 2 || m.fuzzy[0] != "zhoou" {
		t.Fatalf("fuzzy %+v", m)
	}
	if tokenReason(matchTokens([]string{"zhou", "meilin"}, []string{"meilin", "zhou"})) != "Same names in a different order: Zhou, Meilin" {
		t.Fatal(tokenReason(matchTokens([]string{"zhou", "meilin"}, []string{"meilin", "zhou"})))
	}
}
