package mailtext

import (
	"testing"

	"most/core/people"
)

func fieldsOf(t *testing.T, body string, from Sender) map[string][]Field {
	t.Helper()
	people.SetDefaultRegion("CA")
	sig := detectPlain(t, body, from, nil)
	if sig == nil {
		t.Fatalf("no signature in %q", body)
	}
	out := map[string][]Field{}
	for _, f := range Extract(sig, from) {
		out[f.Type] = append(out[f.Type], f)
	}
	return out
}

func one(t *testing.T, fs map[string][]Field, typ, value string) Field {
	t.Helper()
	for _, f := range fs[typ] {
		if f.Value == value {
			return f
		}
	}
	t.Errorf("no %s %q in %+v", typ, value, fs[typ])
	return Field{}
}

func TestExtractEnglishSignature(t *testing.T) {
	fs := fieldsOf(t, "See attached.\n\nBest regards,\nBob Builder\nSite Manager | Example Builders Inc.\n"+
		"T: +1 613 555 0142 | M: (613) 555-0143 | F: 613.555.0144\n"+
		"bob.b@example.org\nwww.example.com | linkedin.com/in/bob-builder | https://x.com/bobbuilds | github.com/bobbuilds\n"+
		"123 Main Street, Ottawa, ON K1A 0B1\n", bob)
	one(t, fs, FieldName, "Bob Builder")
	one(t, fs, FieldTitle, "Site Manager")
	one(t, fs, FieldCompany, "Example Builders Inc.")
	if f := one(t, fs, FieldPhone, "+16135550142"); f.Label != PhoneWork && f.Label != PhoneOther {
		t.Errorf("T: label %q", f.Label)
	}
	if f := one(t, fs, FieldPhone, "+16135550143"); f.Label != PhoneMobile {
		t.Errorf("M: label %q", f.Label)
	}
	if f := one(t, fs, FieldPhone, "+16135550144"); f.Label != PhoneFax {
		t.Errorf("F: label %q", f.Label)
	}
	one(t, fs, FieldEmail, "bob.b@example.org")
	one(t, fs, FieldWebsite, "example.com")
	one(t, fs, FieldLinkedIn, "linkedin.com/in/bob-builder")
	one(t, fs, FieldX, "@bobbuilds")
	one(t, fs, FieldGitHub, "bobbuilds")
	if f := one(t, fs, FieldLocation, "123 Main Street, Ottawa, ON K1A 0B1"); f.Label != PrecisionAddress {
		t.Errorf("location precision %q", f.Label)
	}
}

func TestExtractSenderAddressIsNotAnotherEmail(t *testing.T) {
	fs := fieldsOf(t, "Ok.\n\n-- \nBob Builder\nbob@example.com\n+1 613 555 0142\n", bob)
	if len(fs[FieldEmail]) != 0 {
		t.Errorf("sender's own address returned: %+v", fs[FieldEmail])
	}
}

func TestExtractSlovakAndGermanSignatures(t *testing.T) {
	sk := Sender{Name: "Alica Príkladová", Addr: "alice@example.com"}
	fs := fieldsOf(t, "Posielam podklady.\n\nS pozdravom\nAlica Príkladová\nkonateľka\nPríklad s.r.o.\nHlavná 12\n811 01 Bratislava\n"+
		"mobil: 0912 123 456\nIČO: 12345678\n", sk)
	one(t, fs, FieldTitle, "konateľka")
	one(t, fs, FieldCompany, "Príklad s.r.o.")
	if f := one(t, fs, FieldPhone, "+421912123456"); f.Label != PhoneMobile {
		t.Errorf("mobil label %q", f.Label)
	}
	for _, f := range fs[FieldPhone] {
		if f.Value == "+42112345678" || f.Value == "+112345678" {
			t.Errorf("company ID read as a phone: %+v", f)
		}
	}
	if f := one(t, fs, FieldLocation, "Hlavná 12, 811 01 Bratislava"); f.Label != PrecisionAddress {
		t.Errorf("precision %q", f.Label)
	}

	de := Sender{Name: "Bernd Beispiel", Addr: "bob@example.com"}
	fs = fieldsOf(t, "Anbei die Unterlagen.\n\nMit freundlichen Grüßen\nBernd Beispiel\nGeschäftsführer\nBeispiel GmbH\n"+
		"Berlin, Germany\nTel.: 030 123456\nHandy: 0151 23456789\nwww.beispiel.de\n", de)
	one(t, fs, FieldTitle, "Geschäftsführer")
	one(t, fs, FieldCompany, "Beispiel GmbH")
	one(t, fs, FieldPhone, "+4930123456")
	if f := one(t, fs, FieldPhone, "+4915123456789"); f.Label != PhoneMobile {
		t.Errorf("Handy label %q", f.Label)
	}
	one(t, fs, FieldWebsite, "beispiel.de")
}

func TestExtractTitleAtCompanyAndCityCountry(t *testing.T) {
	carol := Sender{Name: "Carol Example", Addr: "carol@example.net"}
	fs := fieldsOf(t, "Thanks for the intro.\n\nCheers,\nCarol Example\nHead of Design at Example Studio\nLisbon, Portugal\n", carol)
	one(t, fs, FieldTitle, "Head of Design")
	one(t, fs, FieldCompany, "Example Studio")
	if f := one(t, fs, FieldLocation, "Lisbon, Portugal"); f.Label != PrecisionCity {
		t.Errorf("precision %q", f.Label)
	}
	// "VP, Product" is one title, not a title and a company.
	fs = fieldsOf(t, "Noted.\n\n--\nCarol Example\nVP, Product\nExample Labs\n", carol)
	one(t, fs, FieldTitle, "VP, Product")
	for _, f := range fs[FieldCompany] {
		if f.Value == "Product" {
			t.Errorf("department read as company")
		}
	}
}

func TestExtractNoPhoneFromDatesAndShortNumbers(t *testing.T) {
	fs := fieldsOf(t, "See you.\n\n--\nBob Builder\nOffice hours 9-17, 2026-03-02\nRef 12345\n", bob)
	if len(fs[FieldPhone]) != 0 {
		t.Errorf("phones from dates or references: %+v", fs[FieldPhone])
	}
}

func TestFieldConfidenceRises(t *testing.T) {
	if !(FieldConfidence(0.6, 1) < FieldConfidence(0.6, 3) && FieldConfidence(0.6, 3) < FieldConfidence(0.6, 7)) {
		t.Error("confidence does not rise with repetitions")
	}
	if FieldConfidence(0.6, 1) != 0.6 {
		t.Errorf("one sighting %v", FieldConfidence(0.6, 1))
	}
}

func TestAutomatedAddress(t *testing.T) {
	for _, a := range []string{"noreply@example.com", "no-reply@example.com", "notifications@example.com", "info@example.com", "support+x@example.com"} {
		if !AutomatedAddress(a) {
			t.Errorf("%s not automated", a)
		}
	}
	if AutomatedAddress("bob.builder@example.com") {
		t.Error("a person's address read as automated")
	}
}
