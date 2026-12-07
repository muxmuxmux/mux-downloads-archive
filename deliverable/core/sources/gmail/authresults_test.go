package gmail

import (
	"context"
	"fmt"
	"testing"
	"time"

	"most/core/store"
)

type senderAuthTestSink struct {
	testSink
	onArrival func(string)
}

func (s *senderAuthTestSink) AuthenticatedMailArrived(domain string) {
	s.onArrival(domain)
}

func TestAuthenticatedMailArrivalUsesStoredVerdict(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	accountID := AccountID(me)
	if err := st.UpsertAccount(ctx, &store.Account{ID: accountID, LoginID: me, Network: Network, Kind: "email"}); err != nil {
		t.Fatal(err)
	}
	var arrivals []string
	sink := &senderAuthTestSink{}
	sink.onArrival = func(domain string) {
		auth, err := st.LoadAuthState(ctx)
		if err != nil {
			t.Fatal(err)
		}
		address := "alerts@" + domain
		if auth.Senders[address].Result != "pass" || !auth.Bulk[address] || len(sink.added) == 0 {
			t.Fatal("arrival was published before the email and its authentication evidence")
		}
		arrivals = append(arrivals, domain)
	}
	a := New(Options{AccountID: accountID, Address: me, Store: st, Sink: sink})
	for i, sample := range []struct {
		domain, verdict string
		initial         bool
	}{
		{domain: "initial.example", verdict: "mx.google.com; dmarc=pass header.from=initial.example", initial: true},
		{domain: "delivery.example", verdict: "mx.google.com; dmarc=pass header.from=delivery.example"},
		{domain: "bad.example", verdict: "mx.google.com; dmarc=fail header.from=bad.example"},
		{domain: "absent.example"},
		{domain: "forged.example", verdict: "mx.not-google.example; dmarc=pass header.from=forged.example"},
		{domain: "misaligned.example", verdict: "mx.google.com; dmarc=pass header.from=other.example"},
	} {
		id := fmt.Sprint(i + 1)
		raw := mkMail("alerts@"+sample.domain, me, "", "Hello", id+"@example.test", "", "Text")
		if sample.verdict != "" {
			raw = append([]byte("Authentication-Results: "+sample.verdict+"\r\nPrecedence: bulk\r\n"), raw...)
		}
		if _, err := a.storeMessage(ctx, &meta{uid: uint32(i + 1), thrid: id, msgid: id, date: time.Now()},
			raw, false, sample.initial, 1); err != nil {
			t.Fatal(err)
		}
	}
	if len(arrivals) != 1 || arrivals[0] != "delivery.example" {
		t.Fatalf("arrival domains = %v", arrivals)
	}
}

// TestIsBulk (sender-logos.md "Automated senders"): List-Unsubscribe without List-Post, or
// Precedence bulk or junk; a discussion-list post is not bulk mail.
func TestIsBulk(t *testing.T) {
	for name, c := range map[string]struct {
		head string
		want bool
	}{
		"plain":       {"From: alice@brand.example\r\nSubject: hi\r\n", false},
		"unsubscribe": {"From: news@brand.example\r\nList-Unsubscribe: <https://brand.example/u>\r\n", true},
		"list post":   {"From: alice@brand.example\r\nList-Unsubscribe: <mailto:u@lists.example>\r\nList-Post: <mailto:l@lists.example>\r\n", false},
		"bulk":        {"From: a@brand.example\r\nPrecedence: Bulk\r\n", true},
		"junk":        {"From: a@brand.example\r\nPrecedence: junk\r\n", true},
		"list":        {"From: a@brand.example\r\nPrecedence: list\r\n", false},
		"in body":     {"From: a@brand.example\r\n\r\nList-Unsubscribe: <https://brand.example/u>\r\n", false},
	} {
		if got := IsBulk([]byte(c.head + "\r\nbody\r\n")); got != c.want {
			t.Errorf("%s: IsBulk = %v, want %v", name, got, c.want)
		}
	}
}

func TestAuthResults(t *testing.T) {
	gm := ParseAuthResults("mx.google.com;\r\n       dkim=pass header.i=@example.com header.s=s1;\r\n       spf=pass (google.com: domain of bounce@example.com designates 192.0.2.1 as permitted sender) smtp.mailfrom=bounce@example.com;\r\n       dmarc=pass (p=REJECT sp=REJECT dis=NONE) header.from=example.com")
	if gm.Server != "mx.google.com" || gm.DMARC != "pass" || gm.Domain != "example.com" {
		t.Fatalf("gmail: %+v", gm)
	}
	for _, c := range []struct {
		from string
		want bool
	}{{"orders@example.com", true}, {"news@mail.example.com", true}, {"x@example.net", false}, {"x@badexample.com", false}} {
		if got := gm.Authenticated("gmail", c.from); got != c.want {
			t.Errorf("%s: %v", c.from, got)
		}
	}
	if gm.Authenticated("outlook", "orders@example.com") {
		t.Error("Gmail's header on an Outlook account")
	}
	ms := ParseAuthResults("spf=pass (sender IP is 192.0.2.1) smtp.mailfrom=example.com; dkim=pass (signature was verified) header.d=example.com;dmarc=pass action=none header.from=example.com;compauth=pass reason=100")
	if ms.Server != "" || !ms.Authenticated("outlook", "a@example.com") || ms.Authenticated("gmail", "a@example.com") {
		t.Fatalf("outlook: %+v", ms)
	}
	if f := ParseAuthResults("mx.google.com; dmarc=fail (p=NONE) header.from=example.com"); f.Authenticated("gmail", "a@example.com") {
		t.Error("fail")
	}
	if ParseAuthResults("").Authenticated("gmail", "a@example.com") {
		t.Error("no header")
	}
}

func rawWith(headers string) []byte {
	return []byte(headers + "From: Bank <alerts@bank.example>\r\nSubject: Hi\r\n\r\nAuthentication-Results: mx.google.com; dmarc=pass header.from=evil.example\r\n")
}

// TestTopAuthResultOnly (sender-logos.md "Authenticated senders"): only the topmost header, and
// only Gmail's, counts; a forged header lower down is ignored.
func TestTopAuthResultOnly(t *testing.T) {
	raw := rawWith("Authentication-Results: mx.google.com;\r\n" +
		"       dkim=pass header.i=@bank.example header.s=s1 header.b=AbC;\r\n" +
		"       spf=pass (google.com: domain of bounce@mail.bank.example designates 192.0.2.1 as permitted sender) smtp.mailfrom=bounce@mail.bank.example;\r\n" +
		"       dmarc=pass (p=REJECT sp=REJECT dis=NONE) header.from=bank.example\r\n" +
		"Authentication-Results: forged.example; dmarc=fail header.from=bank.example\r\n")
	a := TopAuthResult(raw)
	if !a.Authenticated("gmail", "alerts@bank.example") || a.Outcome("gmail", "alerts@bank.example") != "pass" {
		t.Fatalf("verdict = %+v, want an aligned pass", a)
	}

	// A sender-written header on top (Gmail's below it) is not Gmail's: no verdict at all.
	raw = rawWith("Authentication-Results: mx.google.com.evil.example; dmarc=pass header.from=bank.example\r\n" +
		"Authentication-Results: mx.google.com; dmarc=fail header.from=bank.example\r\n")
	if a = TopAuthResult(raw); a.Outcome("gmail", "alerts@bank.example") != "" || a.Authenticated("gmail", "alerts@bank.example") {
		t.Fatalf("verdict = %+v from a non-Gmail topmost header", a)
	}

	// No Authentication-Results in the header block: the one in the body is not a header.
	if a = TopAuthResult(rawWith("")); a.DMARC != "" {
		t.Fatalf("verdict = %+v from the body", a)
	}
}

// TestAuthOutcomes: a pass for another domain is not a pass, failures are kept, a public suffix or a
// subdomain header.from is not aligned.
func TestAuthOutcomes(t *testing.T) {
	out := func(header, from string) string {
		return TopAuthResult(rawWith("Authentication-Results: "+header+"\r\n")).Outcome("gmail", from)
	}
	for _, c := range []struct{ header, from, want string }{
		{"mx.google.com; dkim=pass header.i=@relay.example;\r\n dmarc=pass (p=NONE) header.from=relay.example", "alerts@bank.example", "unaligned"},
		{"mx.google.com; spf=softfail smtp.mailfrom=x@bank.example; dmarc=fail (p=REJECT sp=REJECT dis=REJECT) header.from=bank.example", "alerts@bank.example", "fail"},
		{"mx.google.com; spf=pass smtp.mailfrom=x@bank.example", "alerts@bank.example", ""},
		{"mx.google.com; dmarc=pass header.from=bank.example", "news@mail.bank.example", "pass"},
		{"mx.google.com; dmarc=pass header.from=co.uk", "news@bank.co.uk", "unaligned"},
		{"mx.google.com; dmarc=pass header.from=mail.bank.example", "news@bank.example", "unaligned"},
		{"MX.Google.com; DMARC=Pass header.from=Bank.Example.", "Alerts@BANK.example", "pass"},
		{`mx.google.com 1; dkim=pass (2048-bit key) reason="good sig" header.d=bank.example; dmarc = pass header.from="bank.example"`, "a@bank.example", "pass"},
		// A comment never counts as a result.
		{"mx.google.com; spf=pass (dmarc=pass header.from=bank.example) smtp.mailfrom=x@bank.example", "a@bank.example", ""},
	} {
		if got := out(c.header, c.from); got != c.want {
			t.Errorf("%q for %s = %q, want %q", c.header, c.from, got, c.want)
		}
	}
}

// TestDKIMAlignedOutcome (sender-logos.md "Authenticated senders"): without a DMARC result, a
// passing DKIM signature aligned with the From domain authenticates website icons only.
func TestDKIMAlignedOutcome(t *testing.T) {
	for name, tc := range map[string]struct {
		header, from, want string
	}{
		"header.i aligned": {"mx.google.com; dkim=pass header.i=@mail.shop.example header.s=s1 header.b=abc; spf=pass; dmarc=none",
			"news@shop.example", OutcomeDKIMPass},
		"header.d aligned, no dmarc": {"mx.google.com; dkim=pass (2048-bit key) header.d=shop.example", "news@mail.shop.example", OutcomeDKIMPass},
		"other signer":               {"mx.google.com; dkim=pass header.i=@esp.example; dmarc=none", "news@shop.example", "none"},
		"failing dkim":               {"mx.google.com; dkim=fail header.i=@shop.example; dmarc=none", "news@shop.example", "none"},
		"dmarc fail wins":            {"mx.google.com; dkim=pass header.i=@shop.example; dmarc=fail header.from=shop.example", "news@shop.example", "fail"},
		"dmarc pass wins":            {"mx.google.com; dkim=pass header.i=@shop.example; dmarc=pass header.from=shop.example", "news@shop.example", "pass"},
		"untrusted server":           {"mx.attacker.example; dkim=pass header.d=shop.example", "news@shop.example", ""},
		"public suffix signer":       {"mx.google.com; dkim=pass header.d=co.uk; dmarc=none", "news@shop.co.uk", "none"},
	} {
		if got := ParseAuthResults(tc.header).Outcome(Network, tc.from); got != tc.want {
			t.Errorf("%s: outcome = %q, want %q", name, got, tc.want)
		}
	}
	if a := ParseAuthResults("mx.google.com; dkim=pass header.i=@one.example; dkim=pass header.d=two.example; dkim=neutral header.d=three.example"); len(a.DKIM) != 2 || a.DKIM[0] != "one.example" || a.DKIM[1] != "two.example" {
		t.Fatalf("dkim domains = %v", a.DKIM)
	}
}

func TestParseKeepsGraphBulkMailClassification(t *testing.T) {
	for _, tc := range []struct {
		header string
		bulk   bool
	}{
		{"List-Id: <news.example.com>\r\n", true},
		{"List-Unsubscribe: <https://example.com/unsubscribe>\r\n", true},
		{"Precedence: junk\r\n", true},
		{"Reply-To: Alice <alice@example.com>\r\n", false},
	} {
		raw := []byte("From: Alice <alice@example.com>\r\nSubject: Example mail\r\n" + tc.header + "\r\nMessage body.")
		p, err := Parse(raw)
		if err != nil || p.Bulk != tc.bulk {
			t.Fatalf("classification for %q: %+v, %v", tc.header, p, err)
		}
	}
}
