package mailtext

import (
	"strings"
	"testing"
)

func detectPlain(t *testing.T, body string, from Sender, h History) *Signature {
	t.Helper()
	s := Segment(Message{Plain: body})
	var seen Seen
	if h != nil {
		seen = h.Seen
	}
	return Detect(s.New(), from, seen)
}

var bob = Sender{Name: "Bob Builder", Addr: "bob@example.com"}

func TestSignatureDelimiter(t *testing.T) {
	sig := detectPlain(t, "See you then.\n\n-- \nBob Builder\nSite Manager\nExample Builders Inc.\n+1 613 555 0142\n", bob, nil)
	if sig == nil || len(sig.Lines) != 4 || !has(sig.Signals, "delimiter") || !has(sig.Signals, "name") {
		t.Fatalf("sig %+v", sig)
	}
	if sig.Confidence < 0.7 {
		t.Errorf("confidence %.2f", sig.Confidence)
	}
}

func TestSignatureSignOffs(t *testing.T) {
	for _, off := range []string{"Best regards,", "Thanks,", "Kind regards", "Mit freundlichen Grüßen", "Viele Grüße",
		"S pozdravom", "S pozdravem", "Ďakujem,", "Děkuji", "Cordialement,", "Saludos,", "Met vriendelijke groet,", "Pozdrawiam"} {
		sig := detectPlain(t, "Please find the plan attached.\n\n"+off+"\nBob Builder\nExample Builders Inc.\n", bob, nil)
		if sig == nil || sig.SignOff == "" || sig.Lines[0] != "Bob Builder" {
			t.Errorf("%q: sig %+v", off, sig)
		}
	}
}

func TestSignatureNoneInPlainMessage(t *testing.T) {
	for _, body := range []string{
		"Sounds good, see you at noon.",
		"Thanks!",
		"Can you send me the file before Friday? I need it for the meeting with the client.\n\nThanks!",
		"Hi,\n\nhere is the list:\napples\npears\n\nand that is all, I think, for now and the rest of the week.",
	} {
		if sig := detectPlain(t, body, bob, nil); sig != nil {
			t.Errorf("%q: unexpected %+v", body, sig)
		}
	}
}

func TestSignatureShortBlock(t *testing.T) {
	sig := detectPlain(t, "The truck arrives on Monday morning, please make sure the gate is open.\n\nBob Builder\nbob@example.com | +1 613 555 0142\n", bob, nil)
	if sig == nil || !has(sig.Signals, "short_block") || len(sig.Lines) != 2 {
		t.Fatalf("sig %+v", sig)
	}
}

func TestSignatureMobileAndDisclaimerExcluded(t *testing.T) {
	body := "On my way.\n\nBob Builder\nExample Builders Inc. | +1 613 555 0142\n\n" +
		"CONFIDENTIALITY NOTICE: This e-mail and any attachments are confidential and intended solely for the use of the individual to whom it is addressed. If you have received this e-mail in error, please notify the sender.\n\nSent from my iPhone\n"
	s := Segment(Message{Plain: body})
	tail := TailOf(s.New())
	if tail.Mobile != "Sent from my iPhone" || !tail.Disclaimer {
		t.Fatalf("tail mobile %q disclaimer %v", tail.Mobile, tail.Disclaimer)
	}
	sig := DetectTail(tail, bob, nil)
	if sig == nil || len(sig.Lines) != 2 || strings.Contains(strings.Join(sig.Lines, " "), "CONFIDENTIAL") {
		t.Fatalf("sig %+v", sig)
	}
	// A message that is only a mobile signature has none.
	if sig := detectPlain(t, "Yes\n\nSent from my iPhone", bob, nil); sig != nil {
		t.Errorf("mobile-only: %+v", sig)
	}
	for _, m := range []string{"Sent from my iPhone", "Get Outlook for Android", "Sent from Yahoo Mail on Android", "Odoslané z iPhonu",
		"Odesláno z iPhonu", "Von meinem iPhone gesendet", "Sent from Mail for Windows"} {
		if !IsMobileSignature(m) {
			t.Errorf("%q not a mobile signature", m)
		}
	}
}

func TestSignatureHTMLMarker(t *testing.T) {
	s := Segment(Message{HTML: `<div>Done.</div><div class="gmail_signature">Alice Example<br>Counsel, Example Legal LLP<br>www.example.com</div>`})
	sig := Detect(s.New(), Sender{Name: "Alice Example", Addr: "alice@example.com"}, nil)
	if sig == nil || !has(sig.Signals, "marker") || len(sig.Lines) != 3 {
		t.Fatalf("sig %+v", sig)
	}
}

// TestSignatureRepetition: the same closing lines across a sender's emails make the signature,
// even without any delimiter, and raise the confidence with each email.
func TestSignatureRepetition(t *testing.T) {
	h := History{}
	bodies := []string{
		"Can we move the delivery to Tuesday, the crane is booked on Monday already.\nBob\nExample Builders | Site office 613 555 0142",
		"Delivery confirmed for Tuesday, thanks for sorting the crane out so quickly for us.\nBob\nExample Builders | Site office 613 555 0142",
		"The invoice is attached, please forward it to accounting when you get a moment.\nBob\nExample Builders | Site office 613 555 0142",
	}
	var last *Signature
	var confs []float64
	for _, b := range bodies {
		s := Segment(Message{Plain: b})
		tail := TailOf(s.New())
		last = DetectTail(tail, bob, h.Seen)
		if last != nil {
			confs = append(confs, last.Confidence)
		}
		h.Observe(tail)
	}
	if last == nil || last.Repeats != 2 || !has(last.Signals, "repeated") || len(last.Lines) != 2 {
		t.Fatalf("last %+v", last)
	}
	if len(confs) < 2 || confs[len(confs)-1] <= confs[0] || last.Confidence < 0.75 {
		t.Errorf("confidences %v", confs)
	}
	// The fingerprint is the same for the same lines in any message.
	s := Segment(Message{Plain: "Another one, completely different body text here for the test.\nBob\nExample Builders | Site office 613 555 0142"})
	if again := Detect(s.New(), bob, h.Seen); again == nil || again.Fingerprint != last.Fingerprint {
		t.Errorf("fingerprint %+v vs %q", again, last.Fingerprint)
	}
}

// TestSignatureNotFromQuote: a signature inside the quoted history is someone else's and is never
// read as the sender's.
func TestSignatureNotFromQuote(t *testing.T) {
	sig := detectPlain(t, "Ok, will do.\n\nOn Mon, 2 Mar 2026, Carol <carol@example.com> wrote:\n> Please call me.\n> --\n> Carol Example\n> +1 613 555 0199\n", bob, nil)
	if sig != nil {
		t.Errorf("quoted signature read as the sender's: %+v", sig)
	}
	s := Segment(Message{HTML: `<div>Agreed.</div><div class="gmail_quote"><div class="gmail_attr">On Mon, Carol wrote:</div><blockquote class="gmail_quote">Call me.<div class="gmail_signature">Carol Example<br>+1 613 555 0199</div></blockquote></div>`})
	if sig := Detect(s.New(), bob, nil); sig != nil {
		t.Errorf("quoted html signature read: %+v", sig)
	}
}

func TestLineHashFolds(t *testing.T) {
	if LineHash("Bob Builder, CTO") != LineHash("  bob builder  cto ") || LineHash("Šéf") != LineHash("sef") {
		t.Error("line hash does not fold case, accents and punctuation")
	}
	if LineHash("---") != "" {
		t.Error("punctuation-only line has a hash")
	}
}
