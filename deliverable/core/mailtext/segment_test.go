package mailtext

import (
	"strings"
	"testing"
)

// Every fixture is fictional (Alice, Bob, example.com, +1 613 555 01xx).

func quoted(s *Segmented) string {
	var parts []string
	for _, b := range s.Blocks {
		parts = append(parts, b.Text)
	}
	return strings.Join(parts, "\n")
}

func TestSegmentGmailReply(t *testing.T) {
	s := Segment(Message{Subject: "Re: Lunch", InReplyTo: "<a@example.com>", HTML: `<div dir="ltr">Sounds good, see you at noon.<br><br>
<div class="gmail_signature" data-smartmail="gmail_signature">Bob Builder<br>Site Manager, Example Builders Inc.<br>+1 613 555 0142</div></div><br>
<div class="gmail_quote gmail_quote_container"><div dir="ltr" class="gmail_attr">On Tue, 3 Mar 2026 at 10:15, Alice &lt;alice@example.com&gt; wrote:<br></div>
<blockquote class="gmail_quote">Lunch tomorrow?<br>Alice</blockquote></div>`})
	if s.Kind() != "reply" || s.Client != ClientGmail {
		t.Fatalf("kind %q client %q", s.Kind(), s.Client)
	}
	if got := s.NewText(); !strings.Contains(got, "Sounds good") || strings.Contains(got, "Lunch tomorrow") {
		t.Errorf("new text %q", got)
	}
	sig := 0
	for _, l := range s.New() {
		if l.Region == RegionSignature && l.Text != "" {
			sig++
		}
	}
	if sig != 3 {
		t.Errorf("signature lines %d, want 3", sig)
	}
	if len(s.Blocks) != 1 || !strings.Contains(s.Blocks[0].Attribution, "wrote:") || !strings.Contains(s.Blocks[0].Text, "Lunch tomorrow") {
		t.Errorf("blocks %+v", s.Blocks)
	}
}

func TestSegmentGmailForward(t *testing.T) {
	s := Segment(Message{Subject: "Fwd: Invoice", HTML: `<div>FYI<br></div><br><div class="gmail_quote"><div class="gmail_attr">---------- Forwarded message ---------<br>From: <b>Carol</b> &lt;carol@example.com&gt;<br></div>Please pay by Friday.</div>`})
	if s.Kind() != "forward" || len(s.Blocks) == 0 || s.Blocks[0].Kind != RegionForward {
		t.Fatalf("kind %q blocks %+v", s.Kind(), s.Blocks)
	}
	if s.NewText() != "FYI" {
		t.Errorf("new %q", s.NewText())
	}
}

func TestSegmentOutlookWeb(t *testing.T) {
	s := Segment(Message{Subject: "RE: Contract", HTML: `<div class="elementToProof">Signed copy attached.</div>
<div id="Signature"><p>Alice Example<br>Counsel | Example Legal LLP</p></div>
<div id="appendonsend"></div><hr style="display:inline-block;width:98%">
<div id="divRplyFwdMsg" dir="ltr"><b>From:</b> Bob &lt;bob@example.com&gt;<br><b>Sent:</b> Monday, March 2, 2026 9:00 AM<br><b>To:</b> Alice<br><b>Subject:</b> Contract</div>
<div>Can you sign this?</div><div>Bob</div>`})
	if s.Client != ClientOutlook && s.Client != "" {
		t.Errorf("client %q", s.Client)
	}
	if got := s.NewText(); strings.Contains(got, "Can you sign") || !strings.Contains(got, "Signed copy") || !strings.Contains(got, "Counsel") {
		t.Errorf("new %q", got)
	}
	if !strings.Contains(quoted(s), "Can you sign") {
		t.Errorf("quoted %q", quoted(s))
	}
}

func TestSegmentOutlookDesktop(t *testing.T) {
	s := Segment(Message{Subject: "RE: Plans", HTML: `<div class="WordSection1"><p class="MsoNormal">Works for me.</p><p class="MsoNormal">Thanks,<br>Alice</p>
<div><div style="border:none;border-top:solid #E1E1E1 1.0pt;padding:3.0pt 0in 0in 0in"><p class="MsoNormal"><b>From:</b> Bob &lt;bob@example.com&gt; <br><b>Sent:</b> Friday, 6 March 2026 14:02<br><b>To:</b> Alice<br><b>Subject:</b> Plans</p></div></div>
<p class="MsoNormal">Shall we meet Monday?</p></div>`})
	if got := s.NewText(); strings.Contains(got, "Monday") || !strings.Contains(got, "Works for me") {
		t.Errorf("new %q", got)
	}
	if s.Kind() != "reply" {
		t.Errorf("kind %q", s.Kind())
	}
}

func TestSegmentOutlookPlainHeaderAndOriginal(t *testing.T) {
	for _, body := range []string{
		"Fine by me.\n\nAlice\n\n________________________________\nFrom: Bob <bob@example.com>\nSent: Monday, March 2, 2026 9:00 AM\nTo: Alice <alice@example.com>\nSubject: Budget\n\nNumbers attached.\n",
		"Fine by me.\n\nAlice\n\n-----Original Message-----\nFrom: Bob\nSent: Monday\nTo: Alice\nSubject: Budget\n\nNumbers attached.\n",
		"Fine by me.\n\nAlice\n\nVon: Bob <bob@example.com>\nGesendet: Montag, 2. März 2026 09:00\nAn: Alice\nBetreff: Budget\n\nNumbers attached.\n",
		"Fine by me.\n\nAlice\n\nOd: Bob <bob@example.com>\nOdoslané: pondelok 2. marca 2026 9:00\nKomu: Alice\nPredmet: Budget\n\nNumbers attached.\n",
	} {
		s := Segment(Message{Subject: "RE: Budget", Plain: body})
		if got := s.NewText(); got != "Fine by me.\n\nAlice" {
			t.Errorf("new %q for %q", got, body[:40])
		}
		if !strings.Contains(quoted(s), "Numbers attached") {
			t.Errorf("quoted %q", quoted(s))
		}
	}
}

func TestSegmentAppleMail(t *testing.T) {
	s := Segment(Message{Subject: "Re: Trip", HTML: `<html><body><div>Booked!</div><div><br></div><div id="AppleMailSignature">Sent from my iPhone</div><div><br><blockquote type="cite">On 4 Mar 2026, at 08:00, Bob &lt;bob@example.com&gt; wrote:<br><br></blockquote></div><blockquote type="cite"><div>Book the 9:40 train?</div></blockquote></body></html>`})
	if s.Client != ClientApple {
		t.Errorf("client %q", s.Client)
	}
	if got := s.NewText(); strings.Contains(got, "train") || !strings.HasPrefix(got, "Booked!") {
		t.Errorf("new %q", got)
	}
}

func TestSegmentThunderbird(t *testing.T) {
	s := Segment(Message{Subject: "Re: Draft", HTML: `<body><p>Looks fine.</p><div class="moz-signature">-- <br>Alice Example<br>https://alice.example.com</div><div class="moz-cite-prefix">On 05/03/2026 10:00, Bob wrote:<br></div><blockquote type="cite">Here is the draft.</blockquote></body>`})
	if s.Client != ClientThunderbird {
		t.Errorf("client %q", s.Client)
	}
	if got := s.NewText(); strings.Contains(got, "draft.") || !strings.Contains(got, "alice.example.com") {
		t.Errorf("new %q", got)
	}
	f := Segment(Message{Subject: "Fwd: Draft", HTML: `<body>See below.<div class="moz-forward-container">-------- Forwarded Message --------<br>Subject: Draft<br>Here is the draft.</div></body>`})
	if f.Kind() != "forward" || strings.Contains(f.NewText(), "draft") {
		t.Errorf("forward kind %q new %q", f.Kind(), f.NewText())
	}
}

func TestSegmentYahoo(t *testing.T) {
	s := Segment(Message{Subject: "Re: Photos", HTML: `<div>Lovely, thanks!</div><div id="ymail_android_signature">Sent from Yahoo Mail on Android</div><div class="yahoo_quoted" id="yahoo_quoted_1234"><div>On Mon, Mar 2, 2026 at 9:00, Bob wrote:</div><div>Here are the photos.</div></div>`})
	if s.Client != ClientYahoo {
		t.Errorf("client %q", s.Client)
	}
	if got := s.NewText(); strings.Contains(got, "Here are") {
		t.Errorf("new %q", got)
	}
	mobile := false
	for _, l := range s.New() {
		mobile = mobile || l.Region == RegionMobile
	}
	if !mobile {
		t.Error("yahoo mobile signature not marked")
	}
}

func TestSegmentPlainQuotingAndNesting(t *testing.T) {
	s := Segment(Message{Subject: "Re: Re: Plan", Plain: "Agreed.\n\nOn Mon, 2 Mar 2026, Bob <bob@example.com> wrote:\n> Let's do it.\n>\n> > Shall we?\n> > Alice\n"})
	if s.NewText() != "Agreed." {
		t.Errorf("new %q", s.NewText())
	}
	deep := false
	for _, l := range s.Lines {
		deep = deep || l.Depth == 2
	}
	if !deep {
		t.Error("nested quote depth not kept")
	}
	// Inline replies: the text between quotes is new.
	in := Segment(Message{Subject: "Re: Q", Plain: "Bob wrote:\n> Question one?\nAnswer one.\n> Question two?\nAnswer two.\n"})
	if got := in.NewText(); got != "Answer one.\nAnswer two." {
		t.Errorf("inline new %q", got)
	}
}

func TestSegmentLocalisedAttribution(t *testing.T) {
	for _, attr := range []string{
		"On Mon, 2 Mar 2026 at 09:00, Bob <bob@example.com> wrote:",
		"Am Mo., 2. März 2026 um 09:00 Uhr schrieb Bob <bob@example.com>:",
		"po 2. 3. 2026 o 9:00 Bob <bob@example.com> napísal(a):",
		"Dňa 2. 3. 2026 o 9:00 Bob napísal(a):",
		"po 2. 3. 2026 v 9:00 odesílatel Bob <bob@example.com> napsal:",
		"Dne 2. 3. 2026 v 9:00 Bob napsal(a):",
		"Le lun. 2 mars 2026 à 09:00, Bob <bob@example.com> a écrit :",
		"El lun, 2 mar 2026 a las 9:00, Bob (<bob@example.com>) escribió:",
	} {
		s := Segment(Message{Plain: "Thanks!\n\n" + attr + "\nOriginal text here.\n"})
		if s.NewText() != "Thanks!" || !s.Reply {
			t.Errorf("%q: new %q reply %v", attr, s.NewText(), s.Reply)
		}
	}
	// A wrapped attribution line.
	s := Segment(Message{Plain: "Yes.\n\nOn Mon, 2 Mar 2026 at 09:00, Bob Builder <\nbob@example.com> wrote:\nOld text.\n"})
	if s.NewText() != "Yes." {
		t.Errorf("wrapped: new %q", s.NewText())
	}
}

func TestSegmentFirstEmail(t *testing.T) {
	s := Segment(Message{Subject: "Hello", Plain: "Hi Alice,\n\nNice to meet you.\n\nBob\n"})
	if s.Kind() != "first" || len(s.Blocks) != 0 {
		t.Errorf("kind %q blocks %d", s.Kind(), len(s.Blocks))
	}
	// A sentence that merely ends in a colon is not an attribution.
	s = Segment(Message{Subject: "Hello", Plain: "Here is what I wrote:\nline one\n"})
	if s.NewText() != "Here is what I wrote:\nline one" {
		t.Errorf("new %q", s.NewText())
	}
}

func TestSegmentForwardSeparators(t *testing.T) {
	for _, sep := range []string{
		"---------- Forwarded message ---------",
		"Begin forwarded message:",
		"-------- Weitergeleitete Nachricht --------",
		"---------- Preposlaná správa ---------",
		"---------- Přeposlaná zpráva ---------",
		"Anfang der weitergeleiteten Nachricht:",
	} {
		s := Segment(Message{Subject: "Fwd: x", Plain: "See below.\n\n" + sep + "\nFrom: Carol\nBody.\n"})
		if s.NewText() != "See below." || s.Kind() != "forward" {
			t.Errorf("%q: new %q kind %q", sep, s.NewText(), s.Kind())
		}
	}
}
