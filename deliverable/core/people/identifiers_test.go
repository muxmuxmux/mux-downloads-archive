package people

import (
	"strings"
	"testing"
)

func TestCanonicalKey(t *testing.T) {
	cases := map[string]string{
		"https://www.linkedin.com/in/Erin-Example/":       "linkedin:erin-example",
		"ca.linkedin.com/in/erin-example":                 "linkedin:erin-example",
		"https://www.linkedin.com/company/example":        "",
		"https://instagram.com/erin.example":              "instagram:erin.example",
		"https://twitter.com/@ErinExample":                "x:erinexample",
		"x.com/erin_example?s=20":                         "x:erin_example",
		"https://github.com/erin-example":                 "github:erin-example",
		"https://old.reddit.com/user/erin_example":        "reddit:erin_example",
		"https://t.me/erin_example":                       "telegram:erin_example",
		"https://m.facebook.com/erin.example":             "facebook:erin.example",
		"https://www.facebook.com/profile.php?id=1000123": "facebook:id:1000123",
		"https://matrix.to/#/@erin:example.org":           "matrix:@erin:example.org",
		"@Erin:example.org":                               "matrix:@erin:example.org",
		"xmpp:Erin@example.org/phone":                     "xmpp:erin@example.org",
		"https://example.com/erin":                        "",
		"not a link":                                      "",
	}
	for in, want := range cases {
		if got := CanonicalKey(in); got != want {
			t.Errorf("CanonicalKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLiveKey(t *testing.T) {
	cases := []struct{ network, native, handle, want string }{
		{"linkedin", "ACoAAErin1", "erin-example", "linkedin:erin-example"},
		{"linkedin", "ACoAAErin1", "ACoAAErin1", ""},
		{"instagram", "178", "instagram:Erin.Example", "instagram:erin.example"},
		{"messenger", "100", "erin.example", "facebook:erin.example"},
		{"github", "Erin-Example", "", "github:erin-example"},
		{"matrix", "@erin:example.org", "", "matrix:@erin:example.org"},
		{"xmpp", "erin@example.org", "", "xmpp:erin@example.org"},
		{"whatsapp", "16135550111", "", ""},
	}
	for _, c := range cases {
		if got := liveKey(c.network, c.native, c.handle); got != c.want {
			t.Errorf("liveKey(%s, %s, %s) = %q, want %q", c.network, c.native, c.handle, got, c.want)
		}
	}
}

func TestScanKeys(t *testing.T) {
	got := ScanKeys([]string{"https://www.linkedin.com/in/Alice-Example?fromQR=1", "https://example.com/x"}, "messenger", "100004", "carol.example")
	want := []string{"linkedin:alice-example", "facebook:carol.example", "facebook:id:100004"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v, want %v", got, want)
	}
	if k := ScanKeys(nil, "x", "", "@Alice_Example"); len(k) != 1 || k[0] != "x:alice_example" {
		t.Fatalf("x handle: %v", k)
	}
	if k := ScanKeys(nil, "matrix", "@Alice:Example.org", ""); len(k) != 1 || k[0] != "matrix:@alice:example.org" {
		t.Fatalf("matrix: %v", k)
	}
}
