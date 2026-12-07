package gmail

import (
	"context"
	"strings"
	"testing"

	"most/core/store"
)

// A zero font size on a row of inline-block columns only closes the gaps between them: the columns
// set their own size and their text stays. A zero-size preheader with nothing resized stays hidden.
func TestZeroFontColumnsKeepTheirText(t *testing.T) {
	body := `<html><body><div style="font-size:0;line-height:0">Hidden preheader</div>` +
		`<div class="two-col" style="text-align:left;font-size:0;"><div style="display:inline-block">` +
		`<span style="font-size:14px">Tracking Number</span> <span style="font-size:14px">1Z999AA10123456784</span></div></div>` +
		`<p>Thanks for shopping.</p></body></html>`
	text, _ := Strip("", body)
	if !strings.Contains(text, "1Z999AA10123456784") || strings.Contains(text, "Hidden preheader") {
		t.Fatalf("text %q", text)
	}
}

func TestStripGmailQuoteHTML(t *testing.T) {
	html := `<div dir="ltr">Sounds good,<br>see you there.</div><br><div class="gmail_quote"><div class="gmail_attr">On Mon, Nadja wrote:<br></div><blockquote>Coffee at 10?</blockquote></div>`
	text, quoted := Strip("", html)
	if text != "Sounds good,\nsee you there." {
		t.Fatalf("text %q", text)
	}
	if !strings.Contains(quoted, "Coffee at 10?") {
		t.Fatalf("quoted %q", quoted)
	}
}

func TestStripPlainSignature(t *testing.T) {
	text, quoted := Strip("Thanks!\n\n-- \nBob\nACME Inc.", "")
	if text != "Thanks!" || !strings.Contains(quoted, "ACME") {
		t.Fatalf("%q / %q", text, quoted)
	}
}

func TestParseMultipartWithInvite(t *testing.T) {
	raw := "From: Nadja <nadja@example.com>\r\nTo: me@gmail.com\r\nSubject: =?UTF-8?Q?Caf=C3=A9?=\r\nMessage-ID: <x1@example.com>\r\n" +
		"MIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=b\r\n\r\n" +
		"--b\r\nContent-Type: text/plain; charset=iso-8859-1\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\nCaf=E9 at 10?\r\n" +
		"--b\r\nContent-Type: text/calendar; method=REQUEST\r\n\r\nBEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nUID:ev1@google.com\r\nDTSTART:20261120T100000Z\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n" +
		"--b\r\nContent-Type: application/pdf\r\nContent-Disposition: attachment; filename=menu.pdf\r\n\r\nPDFDATA\r\n--b--\r\n"
	p, err := Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if p.Subject != "Café" || strings.TrimSpace(p.PlainText) != "Café at 10?" || p.MessageID != "x1@example.com" {
		t.Fatalf("%+v", p)
	}
	if len(p.Calendars) != 1 || len(p.Attachments) != 1 || p.Attachments[0].Name != "menu.pdf" {
		t.Fatalf("parts: %d calendars, %+v", len(p.Calendars), p.Attachments)
	}
	if BaseSubject("Re: Fwd: RE: Plans") != "Plans" {
		t.Fatal("BaseSubject")
	}
}

func TestRenderInlinesCidAndSetsCSP(t *testing.T) {
	raw := "From: a@example.com\r\nSubject: x\r\nMIME-Version: 1.0\r\nContent-Type: multipart/related; boundary=b\r\n\r\n" +
		"--b\r\nContent-Type: text/html; charset=utf-8\r\n\r\n<p>Hi <img src=\"cid:logo1\"> <img src=\"https://tracker.example/p.gif\"></p>\r\n" +
		"--b\r\nContent-Type: image/png\r\nContent-ID: <logo1>\r\nContent-Transfer-Encoding: base64\r\n\r\niVBORw0KGgo=\r\n--b--\r\n"
	r, err := Render([]byte(raw), false)
	if err != nil {
		t.Fatal(err)
	}
	if r.Plain || !r.RemoteImages || !strings.Contains(r.HTML, "data:image/png;base64,iVBORw0KGgo=") {
		t.Fatalf("render: %+v", r)
	}
	if !strings.Contains(r.CSP, "img-src data:;") || !strings.Contains(r.CSP, "script-src 'none'") || !strings.Contains(r.CSP, "form-action 'none'") {
		t.Fatalf("csp %q", r.CSP)
	}
	if r, _ = Render([]byte(raw), true); !strings.Contains(r.CSP, "img-src data: https: http:") {
		t.Fatal("remote images not allowed when asked")
	}
	plain, _ := Render([]byte("From: a@example.com\r\nSubject: x\r\n\r\nSee https://example.com\r\n\r\n> old\r\n"), false)
	if !plain.Plain || plain.Text != "See https://example.com" {
		t.Fatalf("plain: %+v", plain)
	}
}

func TestSplitQuoted(t *testing.T) {
	cases := []struct{ name, html, main, quoted string }{
		{"gmail", `<div>New</div><div class="gmail_quote"><div class="gmail_attr">On Mon, A wrote:</div><blockquote>Old</blockquote></div>`, "New", "Old"},
		{"apple", `<div>New</div><blockquote type="cite">Old</blockquote>`, "New", "Old"},
		{"thunderbird", `<p>New</p><div class="moz-cite-prefix">On Mon, A wrote:</div><blockquote type="cite">Old</blockquote>`, "New", "Old"},
		{"outlook", `<div>New</div><hr><div id="divRplyFwdMsg">From: A</div><div>Old</div>`, "New", "Old"},
		{"yahoo", `<div>New</div><div class="yahoo_quoted">Old</div>`, "New", "Old"},
		{"nested", `<table><tr><td>New<div class="gmail_quote">Old</div></td></tr></table>`, "New", "Old"},
		{"plain blockquote stays", `<p>New</p><blockquote>A quotation</blockquote>`, "A quotation", ""},
		{"bare forward stays whole", `<div class="gmail_quote">---------- Forwarded message ---------<br>Old</div>`, "Old", ""},
	}
	for _, c := range cases {
		main, quoted := SplitQuoted(c.html)
		if !strings.Contains(main, c.main) || (c.quoted == "" && quoted != "") || (c.quoted != "" && (!strings.Contains(quoted, c.quoted) || strings.Contains(main, c.quoted))) {
			t.Errorf("%s: main %q quoted %q", c.name, main, quoted)
		}
	}
}

// HTML-only newsletters must summarize to clean text: no tags, styles, preheader junk or entities.
func TestSummariesOfHTMLOnlyEmails(t *testing.T) {
	newsletter := "From: Shop <news@shop.example>\r\nSubject: =?UTF-8?Q?Weekly_deals_=26_more?=\r\nMIME-Version: 1.0\r\n" +
		"Content-Type: text/html; charset=utf-8\r\n\r\n" +
		"<!DOCTYPE html><html><head><title>Deals</title><style>.x{color:red} @media (max-width:600px){.y{display:block}}</style></head><body>" +
		"<div style=\"display:none;max-height:0;overflow:hidden\">Preheader you never see &zwnj;&nbsp;&zwnj;&nbsp;‌‌‌</div>" +
		"<!--[if mso]><table><tr><td><![endif]-->" +
		"<table width=\"600\"><tr><td style=\"padding:16px\"><h1>Save 20%&nbsp;today</h1><p>Fish &amp; chips &#8211; only <b>this week</b>.</p>" +
		"<script>track()</script><img src=\"https://shop.example/hero.jpg\" alt=\"hero\"></td></tr></table></body></html>"
	p, err := Parse([]byte(newsletter))
	if err != nil {
		t.Fatal(err)
	}
	text, _ := Strip(p.PlainText, p.HTML)
	s := EmailSummary(p.Subject, text)
	if s != "Weekly deals & more — Save 20% today Fish & chips – only this week." {
		t.Fatalf("summary %q", s)
	}
	// HTML sent as text/plain is treated as HTML.
	disguised := "From: a@example.com\r\nSubject: Hi\r\nContent-Type: text/plain\r\n\r\n<html><body><div>Hello <b>there</b></div><p>Second&nbsp;line</p></body></html>"
	p, _ = Parse([]byte(disguised))
	text, _ = Strip(p.PlainText, p.HTML)
	if s = EmailSummary(p.Subject, text); s != "Hi — Hello there Second line" {
		t.Fatalf("disguised summary %q", s)
	}
	// A reply drops its quoted history and signature.
	reply := "From: a@example.com\r\nSubject: Re: Plans\r\nContent-Type: text/html\r\n\r\n<div>Sounds good</div><div class=\"gmail_quote\">On Mon, B wrote:<blockquote>Old text</blockquote></div>"
	p, _ = Parse([]byte(reply))
	text, _ = Strip(p.PlainText, p.HTML)
	if s = EmailSummary(p.Subject, text); s != "Re: Plans — Sounds good" {
		t.Fatalf("reply summary %q", s)
	}
	if got := strings.Join(strings.Fields(CleanText("<p>A &lt;tag&gt; &amp; <i>more</i></p>")), " "); got != "A <tag> & more" {
		t.Fatalf("clean %q", got)
	}
}

func TestResummarizeCleansStoredSummaries(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	convID, _, _ := st.EnsureConversation(ctx, "c1", "gmail:me@gmail.com", "email_thread")
	payload := `{"message_id":"x1","subject":"Deals","text":"<div>Save <b>20%</b></div>","seen":true}`
	it := &store.Item{AccountID: "gmail:me@gmail.com", ConversationID: convID, Kind: "email", NativeID: "n1", TS: 1,
		Summary: "<html><body><div>Save <b>20%</b>&nbsp;now</div></body></html>", Payload: []byte(payload), BlobRef: "raw1"}
	if _, err := st.InsertItem(ctx, it, false); err != nil {
		t.Fatal(err)
	}
	clean := &store.Item{AccountID: "gmail:me@gmail.com", ConversationID: convID, Kind: "email", NativeID: "n2", TS: 2, Summary: "Hi — all good", Payload: []byte(`{}`)}
	_, _ = st.InsertItem(ctx, clean, false)
	raw := "From: a@example.com\r\nSubject: Deals\r\nContent-Type: text/html\r\n\r\n<div style=\"display:none\">preheader</div><div>Save <b>20%</b>&nbsp;now</div>"
	n, err := Resummarize(ctx, st, func(ref string) ([]byte, error) { return []byte(raw), nil })
	if err != nil || n != 1 {
		t.Fatalf("resummarized %d, %v", n, err)
	}
	got, _ := st.GetItem(ctx, it.ID)
	if got.Summary != "Deals — Save 20% now" {
		t.Fatalf("summary %q", got.Summary)
	}
	if p, _ := DecodePayload(got.Payload); p.Text != "Save 20% now" {
		t.Fatalf("text %q", p.Text)
	}
	// Search finds the clean text.
	hits, _ := st.Search(ctx, "Save", 10)
	if len(hits) != 1 || strings.Contains(hits[0].Text, "<") {
		t.Fatalf("search %+v", hits)
	}
}

// Plain text holds angle brackets that are not HTML: <https://…> links, possibly cut off, and
// <name@host> addresses. They stay as text, without the brackets, in the summary.
func TestSummariesKeepPlainTextBrackets(t *testing.T) {
	cases := map[string]string{
		"Use the first setting<<https://c.gle/AbC123> to keep it.":         "Use the first setting https://c.gle/AbC123 to keep it.",
		"In Kith <https://www.example.com/url?q=https://github.com/x/Kith": "In Kith https://www.example.com/url?q=https://github.com/x/Kith",
		"Write to Ana <ana@example.com> or call.":                          "Write to Ana ana@example.com or call.",
		"Use a < b and c > d.":                                             "Use a < b and c > d.",
		"<p>Real <b>markup</b> goes</p>":                                   "Real markup goes",
	}
	for in, want := range cases {
		if got := EmailSummary("", in); strings.Join(strings.Fields(got), " ") != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestResummarizeUnwrapsBracketedLinks(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	convID, _, _ := st.EnsureConversation(ctx, "c1", "gmail:me@gmail.com", "email_thread")
	it := &store.Item{AccountID: "gmail:me@gmail.com", ConversationID: convID, Kind: "email", NativeID: "n1", TS: 1,
		Summary: "Using the first setting<<https://c.gle/AbC", Payload: []byte(`{"subject":"Privacy","text":"Using the first setting<<https://c.gle/AbC"}`)}
	if _, err := st.InsertItem(ctx, it, false); err != nil {
		t.Fatal(err)
	}
	if n, err := Resummarize(ctx, st, nil); err != nil || n != 1 {
		t.Fatalf("resummarized %d, %v", n, err)
	}
	got, _ := st.GetItem(ctx, it.ID)
	if got.Summary != "Privacy — Using the first setting https://c.gle/AbC" {
		t.Fatalf("summary %q", got.Summary)
	}
}

// A fintech-style newsletter: screen-tall wrappers, percentage-height tables, a hidden
// preheader and spacer rows. Only the styles that tie height to the view go.
func TestNeutralizeHeights(t *testing.T) {
	in := `<div style="min-height:100vh;background:#fff"><table width="600" height="100%" style="height:100%;width:600px">` +
		`<tr><td height="24" style="height:24px;line-height:24px">&nbsp;</td></tr>` +
		`<tr><td style="display:none;max-height:0;overflow:hidden">Preheader</td></tr>` +
		`<tr><td style='height: 50vh; padding:8px'>Body</td></tr></table></div>`
	out := NeutralizeHeights(in)
	for _, gone := range []string{"min-height", "100vh", `height="100%"`, "height:100%", "50vh"} {
		if strings.Contains(out, gone) {
			t.Errorf("%q survived: %s", gone, out)
		}
	}
	for _, kept := range []string{`height="24"`, "height:24px", "width:600px", "display:none", "max-height:0", "padding:8px", "background:#fff"} {
		if !strings.Contains(out, kept) {
			t.Errorf("%q was dropped: %s", kept, out)
		}
	}
	raw := "From: news@wealth.example\r\nSubject: Your statement\r\nContent-Type: text/html\r\n\r\n" + in
	r, err := Render([]byte(raw), false)
	if err != nil || strings.Contains(r.HTML, "100vh") {
		t.Fatalf("render keeps view-tall styles: %v %s", err, r.HTML)
	}
}
