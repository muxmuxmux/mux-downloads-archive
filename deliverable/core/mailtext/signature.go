package mailtext

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Signature detection (email.md "Signatures"): within the author's new text, find the block that
// closes it, with a confidence from its structure, its position and how often the same lines end
// the sender's other emails.

// Sender is who wrote the message.
type Sender struct {
	Name string
	Addr string
}

// Seen tells how many earlier emails of the same sender ended with a line, by its hash.
type Seen func(hash string) int

// Signature is the signature found in one message.
type Signature struct {
	// Lines are the signature's lines, in order, without the sign-off and blank lines.
	Lines []string
	// Hashes are the lines' hashes (LineHash), parallel to Lines.
	Hashes []string
	// SignOff is the closing line above it ("Best regards,"), "" when none.
	SignOff string
	// Signals name what found it: marker, delimiter, signoff, short_block, repeated, name, contact.
	Signals []string
	// Structural is the confidence from structure and position alone, 0 to 1.
	Structural float64
	// Repeats is how many of the sender's earlier emails ended with the same lines.
	Repeats int
	// Confidence combines structure, position and repetition, 0 to 1.
	Confidence float64
	// Fingerprint names the signature across emails: a hash of its sorted line hashes.
	Fingerprint string
}

// Tail is the end of a message's new text that signatures are looked for in, with what was taken
// off it.
type Tail struct {
	// Lines are the last lines of the new text, blank lines kept, mobile signatures and
	// disclaimers removed.
	Lines []Line
	// Hashes are the non-blank lines' hashes, for the sender's history of endings.
	Hashes []string
	// Mobile is the mobile signature that was removed ("Sent from my iPhone"), "" when none.
	Mobile string
	// Disclaimer is true when a legal disclaimer was removed.
	Disclaimer bool
}

const (
	tailLines   = 20
	maxSigLines = 12
	longLine    = 90
)

var (
	mobileRes = regexp.MustCompile(`(?i)^(sent from my \S.*|sent from (my )?(iphone|ipad|android|samsung|galaxy|mobile|phone|huawei|xiaomi|pixel|blackberry).*|sent from (mail|outlook) for (windows|ios|android|mac).*|get outlook for (ios|android).*|sent from outlook( for (ios|android))?.*|sent from yahoo mail.*|sent with proton ?mail.*|sent from proton mail.*|sent via .{1,40}|sent from gmail mobile|sent on the go|odoslané z (môjho )?(iphonu|ipadu|iphone|androidu|mobilu|telef[óo]nu|outlooku).*|odesláno z (mého )?(iphonu|ipadu|iphone|androidu|mobilu|telefonu|outlooku).*|odoslan[éa] z .{1,40}|odesl[áa]no z .{1,40}|von meinem (iphone|ipad|smartphone|samsung|handy|android).*gesendet.*|gesendet von meinem .{1,40}|gesendet mit .{1,40}|envoyé de mon .{1,40}|enviado desde mi .{1,40}|inviato da .{1,30}(iphone|android|mobile).*|verzonden vanaf mijn .{1,40}|wysłane z .{1,40})\.?$`)

	disclaimerRe = regexp.MustCompile(`(?i)(confidential|intended (solely )?(only )?for the (use of the )?(individual|addressee|recipient)|intended recipient|privileged|disclaimer|if you (have )?received this (e-?mail|message|communication) in error|unauthori[sz]ed (use|review|disclosure)|virus|please consider the environment|think before you print|before printing this|vertraulich|nicht der richtige adressat|dôvern|určen[ée] výhradne|důvěrn|určen[aáý] výhradně|tento e-?mail|táto správa|tato zpráva|this (e-?mail|message) (and any|is|may)|any views or opinions|liability|gdpr|personal data|osobn[ýé]ch údajov|osobních údajů)`)

	// signOffRe matches a whole closing line, optionally followed by a comma or dash and a short name.
	signOffRe = regexp.MustCompile(`(?i)^(best( regards| wishes)?|kind regards|warm(est)? regards|regards|many thanks|thanks( a lot| again| so much)?|thank you( very much)?|thx|cheers|sincerely( yours)?|yours( sincerely| truly)?|all the best|br|kr|rgds|take care|talk soon|warmly|warm wishes|best wishes|(wishing|with) (you|everyone|you all|all)? ?(the )?(very )?(best|all the best|warm regards|best wishes)|speak soon|have a (nice|great|good) (day|weekend)|mit freundlichen gr(ü|ue)(ß|ss)en|freundliche gr(ü|ue)(ß|ss)e|viele gr(ü|ue)(ß|ss)e|beste gr(ü|ue)(ß|ss)e|liebe gr(ü|ue)(ß|ss)e|herzliche gr(ü|ue)(ß|ss)e|gr(ü|ue)(ß|ss)e|lg|vg|mfg|danke( sch(ö|oe)n)?|vielen dank|s pozdravom|s pozdravem|s pozdravom a prianím pekného dňa|pekný deň|hezký den|pozdravujem|zdravím|zdravim|pozdrav|ďakujem|dakujem|ďakujem pekne|vďaka|děkuji|dekuji|díky|diky|s úctou|s úctou a pozdravom|cordialement|bien (à vous|cordialement)|merci( beaucoup)?|saludos( cordiales)?|un saludo|atentamente|gracias|cordiali saluti|distinti saluti|saluti|grazie|met vriendelijke groet(en)?|groeten|bedankt|pozdrawiam|z poważaniem|dziękuję|med vänlig hälsning|vänliga hälsningar|med venlig hilsen|mvh|hilsen|atenciosamente|obrigad[oa]|abraços)\s*[,.!-]*\s*([-–—,]?\s*\p{Lu}[\p{L}.'-]*(\s+\p{Lu}[\p{L}.'-]*)?)?\s*$`)

	footerRe = regexp.MustCompile(`(?i)(unsubscribe|opt.?out|receiving this (e-?mail|message|notification)|this (e-?mail|message) was sent (to|by)|email (settings|preferences)|privacy (policy|statement)|manage (your )?(preferences|notifications|subscription)|view (it )?(in|this email in) (your )?browser|do not .?reply|don't .?reply|mailbox is not monitored|no-?reply|automated (message|e-?mail)|all rights reserved|©|\(c\) 20\d\d|download the app|reply to this e-?mail|tracking number|order (number|#|id)|items in this shipment|get the app|odhlásiť|odhlásit|abbestellen|abmelden)`)

	delimiterRe = regexp.MustCompile(`^\s*(--|-- |—|__)\s*$`)
	phoneishRe  = regexp.MustCompile(`(\+|00)?\d[\d\s().\-/]{6,}\d`)
	urlishRe    = regexp.MustCompile(`(?i)(https?://|www\.)\S+|\b[a-z0-9-]+(\.[a-z0-9-]+)*\.(com|org|net|io|co|sk|cz|de|at|ch|uk|eu|ca|us|fr|es|it|nl|pl|hu|info|biz|dev|app|ai|tech|me)\b`)
	emailishRe  = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
)

// IsMobileSignature reports a mobile client's stock signature ("Sent from my iPhone").
func IsMobileSignature(s string) bool {
	return mobileRes.MatchString(strings.TrimSpace(s))
}

// IsSignOff reports a closing line ("Best regards,", "S pozdravom", "Viele Grüße").
func IsSignOff(s string) bool {
	s = strings.TrimSpace(s)
	return len(s) <= 60 && signOffRe.MatchString(s)
}

// NormalizeLine is the form lines are compared in across emails: case, accents, punctuation and
// spacing folded.
func NormalizeLine(s string) string {
	var b strings.Builder
	space := false
	for _, r := range norm.NFKD.String(strings.ToLower(s)) {
		switch {
		case unicode.Is(unicode.Mn, r):
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '@' || r == '+':
			if space && b.Len() > 0 {
				b.WriteByte(' ')
			}
			space = false
			b.WriteRune(r)
		default:
			space = true
		}
	}
	return b.String()
}

// LineHash is a short hash of a line's normalized form, "" for a line with nothing in it. Only
// hashes of lines are kept across emails, never the lines.
func LineHash(s string) string {
	n := NormalizeLine(s)
	if n == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("mailtext/line\x00" + n))
	return hex.EncodeToString(sum[:8])
}

// TailOf is the end of a message's new text with mobile signatures and disclaimers taken off.
func TailOf(newLines []Line) *Tail {
	t := &Tail{}
	lines := append([]Line(nil), newLines...)
	trimBlank := func() {
		for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1].Text) == "" {
			lines = lines[:len(lines)-1]
		}
	}
	for changed := true; changed; {
		changed = false
		trimBlank()
		if len(lines) == 0 {
			break
		}
		last := strings.TrimSpace(lines[len(lines)-1].Text)
		if lines[len(lines)-1].Region == RegionMobile || IsMobileSignature(last) {
			if t.Mobile == "" {
				t.Mobile = last
			}
			lines = lines[:len(lines)-1]
			changed = true
			continue
		}
		// The last paragraph, when it is a disclaimer.
		start := len(lines) - 1
		for start > 0 && strings.TrimSpace(lines[start-1].Text) != "" {
			start--
		}
		para := joinText(lines[start:])
		if isDisclaimer(para) {
			t.Disclaimer = true
			lines = lines[:start]
			changed = true
			continue
		}
		// A disclaimer often starts on a line of its own inside the last paragraph.
		for i := start; i < len(lines); i++ {
			if isDisclaimer(joinText(lines[i:])) && len(joinText(lines[i:])) >= 160 && i > start {
				t.Disclaimer = true
				lines = lines[:i]
				changed = true
				break
			}
		}
	}
	// Mobile signatures can sit above the quoted history and a trailing blank, or above a name.
	for i := len(lines) - 1; i >= 0 && i >= len(lines)-4; i-- {
		if IsMobileSignature(lines[i].Text) || lines[i].Region == RegionMobile {
			if t.Mobile == "" {
				t.Mobile = strings.TrimSpace(lines[i].Text)
			}
			lines = append(lines[:i], lines[i+1:]...)
		}
	}
	trimBlank()
	if n := countNonEmpty(lines); n > tailLines {
		cut, seen := len(lines), 0
		for cut > 0 && seen < tailLines {
			cut--
			if strings.TrimSpace(lines[cut].Text) != "" {
				seen++
			}
		}
		lines = lines[cut:]
	}
	t.Lines = lines
	for _, l := range lines {
		if h := LineHash(l.Text); h != "" {
			t.Hashes = append(t.Hashes, h)
		}
	}
	return t
}

func joinText(lines []Line) string {
	var parts []string
	for _, l := range lines {
		if s := strings.TrimSpace(l.Text); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, " ")
}

func countNonEmpty(lines []Line) int {
	n := 0
	for _, l := range lines {
		if strings.TrimSpace(l.Text) != "" {
			n++
		}
	}
	return n
}

// isDisclaimer reports legal boilerplate: long, with the words disclaimers use.
func isDisclaimer(s string) bool {
	if len(s) < 100 {
		return false
	}
	return len(disclaimerRe.FindAllStringIndex(s, 3)) >= 1 && (len(s) >= 160 || len(disclaimerRe.FindAllStringIndex(s, 3)) >= 2)
}

// Detect finds the signature at the end of a message's new text. seen may be nil (no history).
// It returns nil when there is none.
func Detect(newLines []Line, sender Sender, seen Seen) *Signature {
	return DetectTail(TailOf(newLines), sender, seen)
}

// DetectTail is Detect on an already computed tail.
func DetectTail(t *Tail, sender Sender, seen Seen) *Signature {
	lines := t.Lines
	if countNonEmpty(lines) == 0 {
		return nil
	}
	start, structural, signals := structuralStart(lines, sender)
	repStart, repeats := repeatedStart(lines, seen)
	sig := &Signature{}
	switch {
	case start < 0 && repStart < 0:
		return nil
	case start < 0:
		start, structural = repStart, 0.2
		sig.Signals = append(sig.Signals, "repeated")
	case repStart >= 0:
		sig.Signals = append(signals, "repeated")
		if repStart < start {
			start = repStart
		}
	default:
		sig.Signals = signals
	}
	// Body text never belongs to it: start after the last long line and after the last sign-off.
	for i := len(lines) - 1; i >= start; i-- {
		s := strings.TrimSpace(lines[i].Text)
		if bodyish(s) {
			start = i + 1
			break
		}
	}
	for i := len(lines) - 1; i > start; i-- {
		if IsSignOff(lines[i].Text) && countNonEmpty(lines[i+1:]) > 0 {
			start = i
			break
		}
	}
	// Leading sign-off and blank lines are not part of the block.
	for start < len(lines) {
		s := strings.TrimSpace(lines[start].Text)
		if s == "" || delimiterRe.MatchString(lines[start].Text) {
			start++
			continue
		}
		if IsSignOff(s) {
			sig.SignOff = s
			start++
			continue
		}
		break
	}
	for _, l := range lines[start:] {
		s := strings.TrimSpace(l.Text)
		if s == "" || delimiterRe.MatchString(l.Text) {
			continue
		}
		sig.Lines = append(sig.Lines, s)
		sig.Hashes = append(sig.Hashes, LineHash(s))
	}
	limit := maxSigLines
	if has(sig.Signals, "marker") || has(sig.Signals, "delimiter") {
		limit += 4
	}
	if len(sig.Lines) == 0 || len(sig.Lines) > limit {
		return nil
	}
	for _, l := range sig.Lines {
		if footerRe.MatchString(l) {
			// A sender's mailing footer, not a person's signature.
			return nil
		}
	}
	if sig.SignOff != "" && !has(sig.Signals, "signoff") {
		sig.Signals = append(sig.Signals, "signoff")
		structural = math.Max(structural, 0.3)
	}
	// Structure: contact details and the sender's name raise it.
	contact := false
	for _, s := range sig.Lines {
		if phoneishRe.MatchString(s) || urlishRe.MatchString(s) || emailishRe.MatchString(s) {
			contact = true
		}
	}
	if contact {
		sig.Signals = append(sig.Signals, "contact")
		structural += 0.1
	}
	if nameLine(sig.Lines, sender) >= 0 {
		sig.Signals = append(sig.Signals, "name")
		structural += 0.1
	}
	if len(sig.Lines) > maxSigLines {
		structural -= 0.15
	}
	if len(sig.Lines) == 1 && !contact {
		// A bare name under a sign-off is a closing, not much of a signature.
		structural -= 0.1
	}
	sig.Structural = clamp(structural, 0.05, 0.9)
	sig.Repeats = repeats
	sig.Confidence = Confidence(sig.Structural, repeats)
	sig.Fingerprint = Fingerprint(sig.Hashes)
	return sig
}

// Confidence combines a structural confidence with the number of earlier emails that ended the
// same way: each repetition halves the remaining doubt.
func Confidence(structural float64, repeats int) float64 {
	c := 1 - (1-structural)*math.Pow(0.5, float64(repeats))
	return clamp(c, 0, 0.99)
}

// Fingerprint names a signature by its lines' hashes, in any order.
func Fingerprint(hashes []string) string {
	hs := append([]string(nil), hashes...)
	sort.Strings(hs)
	sum := sha256.Sum256([]byte(strings.Join(hs, ",")))
	return hex.EncodeToString(sum[:8])
}

func clamp(f, lo, hi float64) float64 {
	return math.Max(lo, math.Min(hi, f))
}

func has(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// structuralStart finds the signature's first line from its structure, bottom up: a client's
// signature container, the "-- " delimiter, a sign-off, or a trailing block of short lines. It
// returns -1 when none applies.
func structuralStart(lines []Line, sender Sender) (int, float64, []string) {
	// A client's signature container, as the last run of signature lines.
	end := len(lines) - 1
	for end >= 0 && strings.TrimSpace(lines[end].Text) == "" {
		end--
	}
	if end >= 0 && lines[end].Region == RegionSignature {
		i := end
		for i > 0 && (lines[i-1].Region == RegionSignature || (strings.TrimSpace(lines[i-1].Text) == "" && i > 1 && lines[i-2].Region == RegionSignature)) {
			i--
		}
		return i, 0.55, []string{"marker"}
	}
	nonEmptyFrom := func(i int) int {
		n := 0
		for _, l := range lines[i:] {
			if strings.TrimSpace(l.Text) != "" {
				n++
			}
		}
		return n
	}
	// The "-- " delimiter.
	for i := len(lines) - 1; i >= 0; i-- {
		if delimiterRe.MatchString(lines[i].Text) {
			if n := nonEmptyFrom(i + 1); n > 0 && n <= maxSigLines+4 {
				return i, 0.55, []string{"delimiter"}
			}
			break
		}
	}
	// A sign-off within the last lines, the lowest one.
	window := 0
	for i := len(lines) - 1; i >= 0 && window < maxSigLines; i-- {
		s := strings.TrimSpace(lines[i].Text)
		if s == "" {
			continue
		}
		window++
		if IsSignOff(s) {
			if nonEmptyFrom(i+1) == 0 {
				// "Thanks!" as the last line: no signature under it.
				break
			}
			return i, 0.35, []string{"signoff"}
		}
		if bodyish(s) {
			break
		}
	}
	// A trailing block of short lines after a blank line, carrying contact details or the name.
	i := len(lines) - 1
	n := 0
	contact := false
	for i >= 0 {
		s := strings.TrimSpace(lines[i].Text)
		if s == "" {
			break
		}
		if len(s) > 60 && !(phoneishRe.MatchString(s) || emailishRe.MatchString(s) || urlishRe.MatchString(s)) {
			return -1, 0, nil
		}
		if phoneishRe.MatchString(s) || emailishRe.MatchString(s) || urlishRe.MatchString(s) {
			contact = true
		}
		n++
		i--
		if n > 8 {
			return -1, 0, nil
		}
	}
	if i < 0 || n < 2 {
		// The whole message is the block: it is the message, not a signature.
		return -1, 0, nil
	}
	block := make([]string, 0, n)
	for _, l := range lines[i+1:] {
		block = append(block, strings.TrimSpace(l.Text))
	}
	if contact || nameLine(block, sender) >= 0 {
		return i + 1, 0.2, []string{"short_block"}
	}
	return -1, 0, nil
}

// repeatedStart finds the first line of the run of lines at the end that also ended the sender's
// earlier emails: from the bottom up, lines seen before, allowing one unseen line between them. It
// returns -1 when fewer than two lines (or one line with contact details) repeat, and the number of
// earlier emails the run repeats in.
func repeatedStart(lines []Line, seen Seen) (int, int) {
	if seen == nil {
		return -1, 0
	}
	start, gap := -1, 0
	var counts []int
	contact := false
	for i := len(lines) - 1; i >= 0; i-- {
		s := strings.TrimSpace(lines[i].Text)
		if s == "" {
			continue
		}
		if bodyish(s) {
			break
		}
		n := seen(LineHash(s))
		if n > 0 {
			start, gap = i, 0
			counts = append(counts, n)
			if phoneishRe.MatchString(s) || emailishRe.MatchString(s) || urlishRe.MatchString(s) {
				contact = true
			}
			continue
		}
		gap++
		if gap > 1 {
			break
		}
	}
	if len(counts) < 2 && !(len(counts) == 1 && contact) {
		return -1, 0
	}
	sort.Ints(counts)
	return start, counts[len(counts)/2]
}

// nameLine is the index of the line that names the sender, -1 for none: a short line near the top
// whose words all appear in the sender's display name, or that holds every word of it. With
// several, the fullest name wins ("Michele Love" over "Mrs. Love"). A line that reads as an
// organisation never names a person.
func nameLine(lines []string, sender Sender) int {
	want := nameWords(sender.Name)
	local := strings.ToLower(sender.Addr)
	if at := strings.IndexByte(local, '@'); at > 0 {
		local = local[:at]
	}
	best, bestWords := -1, 0
	for i, s := range lines {
		if i > 5 {
			break
		}
		if teamRe.MatchString(s) || orgish(stripName(s)) || strings.ContainsAny(stripName(s), "@0123456789") || urlishRe.MatchString(stripName(s)) {
			continue
		}
		got := nameWords(stripName(s))
		if len(got) == 0 || len(got) > 5 || len(s) > 80 {
			continue
		}
		ok := (len(want) > 0 && subset(got, want)) || (len(want) > 1 && subset(want, got))
		if !ok && len(got) >= 2 {
			// A word of the line in the address's local part ("bob.builder@").
			for _, w := range got {
				if len(w) >= 3 && strings.Contains(local, w) {
					ok = true
				}
			}
		}
		if ok && len(got) > bestWords {
			best, bestWords = i, len(got)
		}
	}
	return best
}

var orgWords = regexp.MustCompile(`(?i)\b(inc|llc|ltd|gmbh|group|services?|company|university|school|institute|foundation|centre|center|department|office|clinic|hospital|bank|store|shop|restaurant|hotel|academy|club|association)\b`)

// orgish reports a line that names an organisation rather than a person.
func orgish(s string) bool {
	return orgWords.MatchString(s) || len(strings.Fields(s)) > 4
}

// stripName drops what follows a name on its line: "Bob Builder | CTO", "Bob Builder, PhD".
func stripName(s string) string {
	for _, sep := range []string{" | ", " · ", " – ", " — ", " - ", " / ", "|", ", ", " ("} {
		if i := strings.Index(s, sep); i > 0 {
			s = s[:i]
		}
	}
	return s
}

var teamRe = regexp.MustCompile(`(?i)\b(team|tím|tým|crew|staff|support|customer|service)\b`)

var titleWords = map[string]bool{"ing": true, "mgr": true, "bc": true, "dr": true, "phd": true, "mba": true, "msc": true,
	"bsc": true, "rndr": true, "judr": true, "mudr": true, "prof": true, "doc": true, "mr": true, "mrs": true, "ms": true,
	"jr": true, "sr": true, "dipl": true, "csc": true, "pmp": true}

func nameWords(s string) []string {
	var out []string
	for _, w := range strings.Fields(NormalizeLine(s)) {
		if titleWords[w] || len(w) < 2 {
			continue
		}
		out = append(out, w)
	}
	return out
}

// History is a sender's endings: for each line hash, how many of their emails ended with it.
type History map[string]int

// Seen is the history as a Seen func.
func (h History) Seen(hash string) int { return h[hash] }

// Observe counts a message's tail lines, each once per message.
func (h History) Observe(t *Tail) {
	done := map[string]bool{}
	for _, x := range t.Hashes {
		if !done[x] {
			done[x] = true
			h[x]++
		}
	}
}

func subset(a, b []string) bool {
	if len(a) == 0 {
		return false
	}
	set := map[string]bool{}
	for _, w := range b {
		set[w] = true
	}
	for _, w := range a {
		if !set[w] {
			return false
		}
	}
	return true
}

// Personal reports whether a signature is a person's, so its details may be kept (email.md
// "Signatures", Who): the user writes to the sender, or the signature names the sender.
func Personal(sig *Signature, correspondent bool) bool {
	return sig != nil && (correspondent || has(sig.Signals, "name"))
}

// bodyish reports a line of running text: longer than longLine once its links, addresses and
// numbers are left out, so a long line of contact details still counts as a signature line.
func bodyish(s string) bool {
	if len(s) <= longLine {
		return false
	}
	rest := urlishRe.ReplaceAllString(emailishRe.ReplaceAllString(phoneishRe.ReplaceAllString(s, ""), ""), "")
	return len(strings.TrimSpace(rest)) > 70
}
