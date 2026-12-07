package links

import (
	"strings"
	"testing"
)

func codes(v Verdict) string {
	var cs []string
	for _, r := range v.Reasons {
		cs = append(cs, r.Code)
	}
	return strings.Join(cs, ",")
}

// The table of links.md "Suspicious links", with fictional addresses only.
func TestCheckTable(t *testing.T) {
	cases := []struct {
		name, href, text string
		opt              Options
		kind             string
		blocked          bool
		codes            string // the reasons' codes, in order
		final            string
		textDomain       string
	}{
		{name: "match", href: "https://example.com/account", text: "https://example.com", kind: KindWeb},
		{name: "match without scheme", href: "https://example.com/a", text: "example.com", kind: KindWeb, textDomain: "example.com"},
		{name: "plain words claim nothing", href: "https://notgoogle.example/x", text: "Click here", kind: KindWeb},
		{name: "mismatch", href: "https://notgoogle.example/login", text: "https://google.com", kind: KindWeb, codes: "text_mismatch", textDomain: "google.com"},
		{name: "mismatch bare domain", href: "https://example.net/", text: "example.com", kind: KindWeb, codes: "text_mismatch"},
		{name: "mismatch in brackets", href: "https://evil.example/", text: "<https://www.bank.example/>", kind: KindWeb, codes: "text_mismatch"},
		{name: "subdomain ok", href: "https://mail.example.com/inbox", text: "www.example.com", kind: KindWeb},
		{name: "deep subdomain ok", href: "http://a.b.c.example.com/", text: "example.com/help", kind: KindWeb},
		{name: "psl co.uk same site", href: "https://shop.example.co.uk/", text: "example.co.uk", kind: KindWeb},
		{name: "psl co.uk different site", href: "https://other.co.uk/", text: "example.co.uk", kind: KindWeb, codes: "text_mismatch"},
		{name: "psl private suffix", href: "https://alice.github.io/", text: "bob.github.io", kind: KindWeb, codes: "text_mismatch"},
		{name: "file name is no domain", href: "https://files.example/f", text: "report.txt", kind: KindWeb},
		{name: "version is no domain", href: "https://files.example/f", text: "v2.1", kind: KindWeb},
		{name: "email text is no claim", href: "https://help.example/", text: "support@bank.example", kind: KindWeb},
		{name: "punycode idn", href: "https://xn--mnchen-3ya.example/", text: "", kind: KindWeb, codes: "idn"},
		{name: "mixed script", href: "https://xn--pple-43d.example/", text: "", kind: KindWeb, codes: "mixed_script"},
		{name: "cyrillic lookalike of text", href: "https://xn--pple-43d.example/", text: "https://apple.example", kind: KindWeb, codes: "mixed_script,lookalike_text"},
		{name: "all-cyrillic lookalike", href: "https://xn--80ak6aa92e.com/", text: "", kind: KindWeb, codes: "lookalike"},
		{name: "unicode href", href: "https://аpple.example/", text: "", kind: KindWeb, codes: "mixed_script"},
		{name: "ascii lookalike rn", href: "https://rnicrosoft.example/", text: "https://microsoft.example", kind: KindWeb, codes: "lookalike_text"},
		{name: "ip host", href: "http://192.0.2.7/login", kind: KindWeb, codes: "ip_host"},
		{name: "decimal ip host", href: "http://3221225991/", kind: KindWeb, codes: "ip_host"},
		{name: "hex ip host", href: "http://0xc0.0.2.7/", kind: KindWeb, codes: "ip_host"},
		{name: "ipv6 host", href: "http://[2001:db8::1]/", kind: KindWeb, codes: "ip_host"},
		{name: "ip text and href match", href: "http://192.0.2.7/x", text: "http://192.0.2.7", kind: KindWeb, codes: "ip_host"},
		{name: "userinfo", href: "https://google.com@evil.example/", text: "", kind: KindWeb, codes: "userinfo"},
		{name: "userinfo with text", href: "https://google.com@evil.example/", text: "google.com", kind: KindWeb, codes: "userinfo,text_mismatch"},
		{name: "port", href: "https://example.com:8443/", kind: KindWeb, codes: "port"},
		{name: "port 443 fine", href: "https://example.com:443/", kind: KindWeb},
		{name: "javascript", href: "javascript:alert(1)", kind: KindBlocked, blocked: true, codes: "blocked_scheme"},
		{name: "javascript with tab", href: "java\tscript:alert(1)", kind: KindBlocked, blocked: true, codes: "blocked_scheme"},
		{name: "data", href: "data:text/html;base64,PHNjcmlwdD4=", kind: KindBlocked, blocked: true, codes: "blocked_scheme"},
		{name: "file", href: "file:///sdcard/x", kind: KindBlocked, blocked: true, codes: "blocked_scheme"},
		{name: "relative", href: "/account", kind: KindBlocked, blocked: true, codes: "no_address"},
		{name: "mailto safe", href: "mailto:alice@example.com", kind: KindMail},
		{name: "tel safe", href: "tel:+16135550101", kind: KindPhone},
		{name: "geo safe", href: "geo:45.42,-75.69", kind: KindMap},
		{name: "app scheme", href: "market://details?id=com.example", kind: KindApp, codes: "app_scheme"},
		{name: "www without scheme", href: "www.example.com", kind: KindWeb},
		{name: "google redirect", href: "https://www.google.com/url?q=https://shop.example/deal&sa=D", text: "", kind: KindWeb, final: "https://shop.example/deal"},
		{name: "google co.uk redirect", href: "https://www.google.co.uk/url?url=https%3A%2F%2Fshop.example%2F", kind: KindWeb, final: "https://shop.example/"},
		{name: "safelinks matches text", href: "https://eur01.safelinks.protection.outlook.com/?url=https%3A%2F%2Fwww.bank.example%2Flogin&data=x", text: "https://bank.example", kind: KindWeb, final: "https://www.bank.example/login"},
		{name: "safelinks hides mismatch", href: "https://eur01.safelinks.protection.outlook.com/?url=https%3A%2F%2Fevil.example%2F", text: "https://bank.example", kind: KindWeb, codes: "text_mismatch", final: "https://evil.example/"},
		{name: "facebook redirect", href: "https://l.facebook.com/l.php?u=https%3A%2F%2Fnews.example%2Fstory&h=AT0", kind: KindWeb, final: "https://news.example/story"},
		{name: "nested redirects", href: "https://www.google.com/url?q=" + "https%3A%2F%2Fl.facebook.com%2Fl.php%3Fu%3Dhttps%253A%252F%252Fnews.example%252F", kind: KindWeb, final: "https://news.example/"},
		{name: "proofpoint v2", href: "https://urldefense.proofpoint.com/v2/url?u=https-3A__shop.example_a&d=x", kind: KindWeb, final: "https://shop.example/a"},
		{name: "generic tracker", href: "https://mail.example.net/track/click?url=https%3A%2F%2Fshop.example%2F", kind: KindWeb, final: "https://shop.example/"},
		{name: "login next is no redirect", href: "https://accounts.example/login?next=https%3A%2F%2Fother.example%2F", kind: KindWeb},
		{name: "redirect to ip", href: "https://www.google.com/url?q=http://192.0.2.9/", kind: KindWeb, codes: "ip_host", final: "http://192.0.2.9/"},
		{name: "dmarc fail", href: "https://bank.example/", text: "Sign in", opt: Options{SenderFailed: true, SenderDomain: "bank.example"}, kind: KindWeb, codes: "sender_failed"},
		{name: "dmarc fail elevates", href: "https://example.com:8443/", opt: Options{SenderFailed: true, SenderDomain: "bank.example"}, kind: KindWeb, codes: "port,sender_failed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := Check(c.href, c.text, c.opt)
			if v.Kind != c.kind || v.Blocked != c.blocked {
				t.Fatalf("kind %q blocked %v, want %q %v", v.Kind, v.Blocked, c.kind, c.blocked)
			}
			if got := codes(v); got != c.codes {
				t.Fatalf("reasons %q, want %q (%+v)", got, c.codes, v.Reasons)
			}
			if v.Final != c.final {
				t.Fatalf("final %q, want %q", v.Final, c.final)
			}
			if c.textDomain != "" && v.TextDomain != c.textDomain {
				t.Fatalf("text domain %q, want %q", v.TextDomain, c.textDomain)
			}
			if c.opt.SenderFailed {
				for _, r := range v.Reasons {
					if !r.Danger {
						t.Fatalf("reason %q not dangerous in a failed email", r.Code)
					}
				}
			}
		})
	}
}

func TestDisplayForms(t *testing.T) {
	v := Check("https://xn--mnchen-3ya.example/a", "", Options{})
	if v.Host != "xn--mnchen-3ya.example" || v.DisplayHost != "münchen.example" || v.DisplayDomain != "münchen.example" {
		t.Fatalf("forms %q %q %q", v.Host, v.DisplayHost, v.DisplayDomain)
	}
	v = Check("https://www.shop.example.co.uk/", "", Options{})
	if v.Domain != "example.co.uk" {
		t.Fatalf("domain %q", v.Domain)
	}
}

func TestReasonsInPlainWords(t *testing.T) {
	v := Check("https://notgoogle.example/", "https://google.com", Options{})
	if len(v.Reasons) != 1 || v.Reasons[0].Text != "The link text says google.com, but the link opens notgoogle.example." || !v.Reasons[0].Danger {
		t.Fatalf("%+v", v.Reasons)
	}
	v = Check("https://google.com@evil.example/", "", Options{})
	if !strings.Contains(v.Reasons[0].Text, "evil.example") {
		t.Fatalf("%+v", v.Reasons)
	}
}

func TestSkeleton(t *testing.T) {
	for _, c := range [][2]string{{"аpple.example", "apple.example"}, {"pаypаl.example", "paypal.example"}, {"rnicrosoft.example", "microsoft.example"}, {"examp1e.com", "example.com"}} {
		if skeleton(c[0]) != skeleton(c[1]) {
			t.Fatalf("%q and %q differ: %q %q", c[0], c[1], skeleton(c[0]), skeleton(c[1]))
		}
	}
	if skeleton("münchen.example") == skeleton("munchen.example") {
		t.Fatal("ü is not a lookalike")
	}
}
