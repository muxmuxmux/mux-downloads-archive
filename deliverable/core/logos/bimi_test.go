package logos

import (
	"errors"
	"testing"
)

func TestParseBIMI(t *testing.T) {
	r, err := ParseBIMI([]string{"some other record", "v=BIMI1; l=https://bank.example/logo.svg; a=https://bank.example/vmc.pem"})
	if err != nil || r.Logo != "https://bank.example/logo.svg" || r.Evidence != "https://bank.example/vmc.pem" {
		t.Fatalf("record = %+v, %v", r, err)
	}
	for _, c := range []struct {
		txts []string
		want error
	}{
		{nil, ErrNoRecord},
		{[]string{"v=spf1 -all"}, ErrNoRecord},
		{[]string{"v=BIMI1; l=; a=;"}, ErrNoRecord},                          // declines to publish
		{[]string{"v=BIMI1; l=https://bank.example/logo.svg"}, ErrBadRecord}, // no evidence
		{[]string{"v=BIMI1; l=http://bank.example/logo.svg; a=https://bank.example/a.pem"}, ErrBadRecord}, // not https
		{[]string{"v=BIMI1; l=https://a.example/l.svg; a=https://a.example/a.pem", "v=BIMI1; l=https://b.example/l.svg; a=https://b.example/a.pem"}, ErrBadRecord},
	} {
		if _, err := ParseBIMI(c.txts); !errors.Is(err, c.want) {
			t.Errorf("ParseBIMI(%q) = %v, want %v", c.txts, err, c.want)
		}
	}
}

func TestParseDMARC(t *testing.T) {
	for _, c := range []struct {
		txts     []string
		enforced bool
	}{
		{[]string{"v=DMARC1; p=reject; rua=mailto:d@bank.example"}, true},
		{[]string{"v=DMARC1; p=quarantine; pct=100"}, true},
		{[]string{"v=DMARC1; p=Quarantine"}, true},
		{[]string{"v=DMARC1; p=quarantine; pct=50"}, false},
		{[]string{"v=DMARC1; p=none"}, false},
		{[]string{"v=DMARC1; p=reject", "v=DMARC1; p=reject"}, false}, // several records are none
		{nil, false},
		{[]string{"v=DMARC1; p=reject; pct=x"}, false},
	} {
		if got := ParseDMARC(c.txts).Enforced(); got != c.enforced {
			t.Errorf("ParseDMARC(%q).Enforced() = %v", c.txts, got)
		}
	}
}

func TestOrgDomain(t *testing.T) {
	for in, want := range map[string]string{
		"mail.bank.example": "bank.example", "Bank.Example.": "bank.example", "shop.example.co.uk": "example.co.uk",
		"co.uk": "", "192.0.2.1": "", "": "", "localhost": "",
	} {
		if got := OrgDomain(in); got != want {
			t.Errorf("OrgDomain(%q) = %q, want %q", in, got, want)
		}
	}
}
