package store

import (
	"context"
	"testing"
)

// TestSenderAuthLatest (data-model.md "Sender logos"): the latest verdict by message date wins per
// address and per domain, and a fail is remembered as the domain's last fail.
func TestSenderAuthLatest(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	rec := func(addr, result string, ts int64) {
		t.Helper()
		if err := s.RecordSenderAuth(ctx, addr, "bank.example", "bank.example", result, ts); err != nil {
			t.Fatal(err)
		}
	}
	rec("Alerts@Bank.example", "pass", 2000)
	rec("alerts@bank.example", "fail", 1000) // an older message read later
	st, err := s.LoadAuthState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if a := st.Senders["alerts@bank.example"]; a.Result != "pass" || a.TS != 2000 {
		t.Fatalf("sender = %+v", a)
	}
	d := st.Domains["bank.example"]
	if d.Result != "pass" || d.FailTS != 1000 {
		t.Fatalf("domain = %+v", d)
	}
	if !d.Blocked(2000) {
		t.Fatal("a fail within 30 days does not block the domain")
	}
	if d.Blocked(1000 + RecentFailMS + 1) {
		t.Fatal("an old fail still blocks the domain")
	}
	rec("other@bank.example", "fail", 3000)
	st, _ = s.LoadAuthState(ctx)
	if d = st.Domains["bank.example"]; d.Result != "fail" || !d.Blocked(3000+RecentFailMS+1) {
		t.Fatalf("latest fail = %+v", d)
	}
	// No verdict records nothing.
	if err = s.RecordSenderAuth(ctx, "x@y.example", "y.example", "y.example", "", 1); err != nil {
		t.Fatal(err)
	}
	if st, _ = s.LoadAuthState(ctx); len(st.Senders) != 2 {
		t.Fatalf("senders = %v", st.Senders)
	}
	// Settings: BIMI and website icons on by default.
	if ls, _ := s.LogoSettings(ctx); !ls.BIMI || !ls.Favicon {
		t.Fatalf("defaults = %+v", ls)
	}
	// An earlier explicit "on" stays on; turning off is stored as "0" and survives.
	if err := s.SetPref(ctx, "", PrefLogosFavicon, "1"); err != nil {
		t.Fatal(err)
	}
	if ls, _ := s.LogoSettings(ctx); !ls.Favicon {
		t.Fatalf("prior on = %+v", ls)
	}
	if err := s.SetLogoSettings(ctx, LogoSettings{BIMI: true, Favicon: false}); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Prefs(ctx, ""); p[PrefLogosFavicon] != "0" {
		t.Fatalf("explicit off stored as %q", p[PrefLogosFavicon])
	}
	if ls, _ := s.LogoSettings(ctx); ls.Favicon || !ls.BIMI {
		t.Fatalf("explicit off = %+v", ls)
	}
}
