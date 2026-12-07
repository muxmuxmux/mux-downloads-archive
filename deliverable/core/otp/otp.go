// Package otp finds one-time codes (verification, login and 2FA codes) in incoming messages
// (views.md "One-time codes"). It is pure: no I/O, no logging. Callers must never log a Code's
// value or the text it came from (safety.md).
package otp

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Input is one incoming message.
type Input struct {
	// Text is the message's full plain text (an email's plain text, a chat message's body).
	Text string
	// Subject is an email's subject; empty for chats.
	Subject string
	// Sender is the sender's native ID: an email address, a phone number, an SMS sender ID or a
	// network user ID (Telegram's service account is "777000").
	Sender string
	// SenderName is the sender's display name.
	SenderName string
	// Network is the item's network ("gmessages", "gmail", "whatsapp", "telegram", …).
	Network string
	// Title is the conversation's title.
	Title string
	// Calendar marks an email with a text/calendar part.
	Calendar bool
	// Attachments are an email's attachment file names and MIME types; an .ics or text/calendar
	// attachment makes it calendar mail.
	Attachments []string
}

// Confidence levels. Only High codes are copied automatically.
const (
	High   = "high"
	Medium = "medium"
)

// Code is a detected one-time code.
type Code struct {
	// Value is what is copied: "123456" for "123-456" or "G-123456".
	Value string `json:"code"`
	// Display is Value grouped for reading: "123 456".
	Display string `json:"display"`
	// Issuer is the service the code is for ("Revolut", "Google"), or "".
	Issuer string `json:"issuer,omitempty"`
	// ExpiresIn is the validity the message states, in seconds; 0 when it states none.
	ExpiresIn int `json:"expires_in,omitempty"`
	// Confidence is High or Medium.
	Confidence string `json:"confidence"`
	// TelegramLogin marks Telegram's own login code, which is never copied automatically.
	TelegramLogin bool `json:"telegram_login,omitempty"`
	// Score is the candidate's score; a code is offered at Threshold or more.
	Score int `json:"score"`
	// Match is the code as the message writes it ("123-456"), for highlighting.
	Match string `json:"match"`
	// Keyword is the code word nearest the code, as the message writes it ("verification code").
	Keyword string `json:"keyword"`
	// Distance is how many characters lie between the keyword and the code.
	Distance int `json:"distance"`
	// Reasons name what else raised or lowered the score ("says not to share it").
	Reasons []string `json:"reasons,omitempty"`
}

// Why is the source view's line: "“code” right next to it · from no-reply@example.com · score 8"
// (views.md "One-time codes").
func (c *Code) Why(sender string) string {
	where := "near it"
	switch {
	case c.Distance <= 3:
		where = "right next to it"
	case c.Distance <= keywordReach:
		where = fmt.Sprintf("%d characters away", c.Distance)
	}
	parts := []string{fmt.Sprintf("“%s” %s", strings.TrimSpace(c.Keyword), where)}
	if sender != "" {
		parts = append(parts, "from "+sender)
	}
	parts = append(parts, fmt.Sprintf("score %d", c.Score))
	return strings.Join(parts, " · ")
}

// Score thresholds (views.md "One-time codes"): a code is offered at Threshold or more, and is
// high confidence at highScore or more.
const (
	highScore = 6
	Threshold = 4
	// keywordReach is how far (in characters) a code may be from its keyword.
	keywordReach = 40
	sameLineNear = 32
	// emailReach is how much of an email's text is read, in characters, after its subject.
	emailReach = 1000
	// shortMessage and longMessage bound a chat message that raises or lowers the score.
	shortMessage = 160
	longMessage  = 600
)

// strongKeywords name a code. Matching is case- and diacritic-insensitive on word starts; a keyword
// in suffixOK may also end a compound word ("Bestätigungscode", "passcode") and take the
// inflections listed for it ("kódu", "kódom").
var strongKeywords = []string{
	"code", "codes", "passcode", "otp", "2fa", "pin", "tan", "mtan", "smstan",
	"one-time password", "one time password", "one-time pin", "one time pin",
	"kod", // sk, cs, pl, hu (folded from kód)
	"jednorazove heslo",
	"codigo", "codice", "einmalpasswort", "einmalcode",
	"verification", "one-time", "overovaci",
}

// weakKeywords also name things that are not codes (a card PIN, a dial-in PIN, a bank TAN list, an
// email verification link): they count for less.
var weakKeywords = map[string]bool{"pin": true, "tan": true, "verification": true, "one-time": true, "overovaci": true}

// inflections are the endings a keyword may take (Slavic and Hungarian cases, plurals).
var inflections = map[string][]string{
	"kod":  {"u", "om", "y", "ov", "em", "ot", "ja", "od", "ok", "a"},
	"code": {"s"},
	"pin":  {"u", "om", "y", "s"},
	"otp":  {"s"},
	"tan":  {"s"},
}

// compoundPrefixes are the words a keyword may end in a compound ("Bestätigungscode", "passcode",
// "SMS-kód"); "postcode" and "barcode" are not codes.
var compoundPrefixes = map[string][]string{
	"code": {"pass", "bestatigungs", "sicherheits", "verifizierungs", "anmelde", "zugangs", "einmal", "login", "sms", "auth", "otp", "verification", "security", "sms-", "otp-"},
	"kod":  {"sms", "sms-", "pin", "pin-", "overovaci", "bezpecnostny", "autorizacny", "prihlasovaci", "jednorazovy"},
}

// notCodeWords before a keyword make it some other kind of code ("promo code", "tracking code").
var notCodeWords = map[string]bool{
	"promo": true, "discount": true, "coupon": true, "voucher": true, "gift": true, "referral": true,
	"invite": true, "invitation": true, "tracking": true, "booking": true, "postal": true, "zip": true,
	"post": true, "area": true, "country": true, "dial": true, "qr": true, "bar": true, "source": true,
	"zlavovy": true, "zlavovy,": true, "promo-": true, "darcekovy": true, "kupon": true, "kuponovy": true,
	"rabatt": true, "gutschein": true, "slevovy": true, "postovy": true, "sledovaci": true, "rezervacny": true,
	"rezervacni": true, "error": true, "status": true, "dress": true, "color": true, "colour": true,
	"swift": true, "bic": true, "bank": true, "sort": true, "product": true, "item": true, "your promo": true,
	// Booking and meeting codes are not sign-in codes (AOSP's detector dropped "confirmation" too).
	"confirmation": true, "reservation": true, "order": true, "conference": true, "meeting": true, "participant": true,
}

// contextWords make a code more likely; each counts once, as a prefix of a word.
var contextWords = []string{
	"verif", "confirm", "authent", "authoriz", "authoris", "autoriz", "sign in", "sign-in", "log in",
	"login", "log-in", "security", "secure", "2-step", "two-factor", "two-step",
	"overen", "overov", "prihlas", "bezpecn", "potvrd", "autoriz",
	"ovEreni", "prihlasen", "bestatig", "sicherheit", "anmeld", "verifizier",
	"verificac", "confirmac", "seguridad", "verificat", "securite", "connexion", "accesso",
	"weryfik", "logowan", "ellenorz", "megerosit", "bejelentkez",
}

// dontShare and expiry phrases add confidence.
var dontShare = []string{
	"do not share", "don't share", "dont share", "never share", "do not give", "don't give",
	"do not forward", "not share this", "nikomu", "neposkytujte", "nezdielajte", "nepreposielajte",
	"nesdelujte", "nesdilejte", "nicht weiter", "niemandem", "no compartas", "ne partagez",
	"non condividere", "nie udostepniaj", "ne add meg", "ne oszd meg",
}

// rejectWords before a number mark it as an order, account, tracking or phone number.
var rejectWords = []string{
	"order", "objednav", "objednáv", "invoice", "faktur", "tracking", "track", "zasielk", "zasilk",
	"parcel", "package", "shipment", "awb", "ref", "reference", "variabil", "vs", "ks", "ss",
	"iban", "account", "ucet", "uctu", "ucte", "konto", "booking", "rezervac", "reservation",
	"ticket", "case", "no.", "nr.", "c.", "cislo", "number", "invoice", "receipt", "uctenk",
	"tel", "tel.", "phone", "call", "volaj", "infolink", "hotline", "fax", "mobil",
	"ending in", "ends in", "ending", "koncia", "konci", "konciac", "končiac", "končí", "endet",
	"card", "karta", "karty", "karte", "bestellung", "sendung", "pedido", "commande", "zamowien",
	"room", "flight", "let", "seat", "gate", "postcode", "psc", "zip",
}

// currencies right before or after a number mark it as an amount.
var currencies = []string{"€", "$", "£", "¥", "eur", "usd", "czk", "kc", "gbp", "chf", "huf", "pln", "ft", "zl", ",-"}

var (
	// candidateRe finds codes: a letter prefix ("G-123456"), grouped digits ("123-456",
	// "123 456", "12 34 56"), plain digits, then uppercase alphanumerics with digits.
	candidateRe = regexp.MustCompile(`[A-Z]{1,3}-\d{4,8}|\d{3,4}[- ]\d{3,4}|\d{2} \d{2} \d{2}|\d{4,8}|[A-Z0-9]{4,10}`)
	// expiryRe finds a stated validity in folded text.
	expiryRe = regexp.MustCompile(`(?:valid|expir|within|platn|plati|gultig|gilt|vyprs|valido|valable|vale|wazn|ervenyes|lejar|caduc|next|nasledujuc|pristich|nasledujic|dalsich)[^\d\n]{0,24}?(\d{1,3})\s*(seconds?|secs?|sekund\w*|sec\b|s\b|minutes?|mins?|minut\w*|minuten|minutos|perc\w*|hours?|hrs?|hodin\w*|hod\b|stunden?|horas?|h\b|min\b)`)
	// expiryAfterRe finds "10 minutes" followed by a validity word ("10 perc múlva lejár", "for the next 10 minutes").
	issuerYourRe   = regexp.MustCompile(`(?:[Yy]our|is your|is the)\s+((?:[\p{Lu}0-9][\p{L}\p{N}&.'+\-]*)(?:\s+[\p{Lu}0-9][\p{L}\p{N}&.'+\-]*){0,2})\s+(?:(?:verification|security|login|sign-in|sign in|one-time|confirmation|authentication|account|access|2FA|two-factor)\s+)?(?:code|passcode|PIN|OTP|password)`)
	issuerForRe    = regexp.MustCompile(`(?i:code|kód|kod|pin|otp|código|codice|passcode)\s+(?i:for|pre|pro|für|fur|para|pour|per|dla|na|do)\s+(?:(?i:your|the|vaše|váš|vas|svoj|tvoj)\s+)?((?:[\p{Lu}0-9][\p{L}\p{N}&.'+\-]*)(?:\s+[\p{Lu}0-9][\p{L}\p{N}&.'+\-]*){0,2})`)
	issuerAfterRe  = regexp.MustCompile(`((?:[\p{Lu}][\p{L}\p{N}&.'+\-]*)(?:\s+[\p{Lu}][\p{L}\p{N}&.'+\-]*){0,2})\s+(?i:verification code|security code|login code|sign-in code|code|kód|kod|kód pre|overovací kód|bezpečnostný kód)\b`)
	issuerPrefixRe = regexp.MustCompile(`(?m)^\s*[\[<(]?([\p{Lu}][\p{L}\p{N}&.'+\-]*(?:\s[\p{Lu}][\p{L}\p{N}&.'+\-]*){0,2})[\]>)]?\s*[:\-]\s`)
	bracketRe      = regexp.MustCompile(`\[([\p{L}\p{N}][\p{L}\p{N}&.'+\- ]{1,28})\]`)
)

// prefixIssuers are the services behind code prefixes.
var prefixIssuers = map[string]string{"G": "Google", "FB": "Facebook", "IG": "Instagram", "MS": "Microsoft"}

// timeWords before a four-digit number make it a time of day.
var timeWords = map[string]bool{"o": true, "at": true, "um": true, "around": true, "okolo": true, "until": true,
	"till": true, "by": true, "from": true, "before": true, "after": true, "pred": true, "po": true, "od": true, "ab": true, "bis": true}

// notIssuers are words the issuer patterns catch that name no service.
var notIssuers = map[string]bool{
	"code": true, "kód": true, "kod": true, "your": true, "the": true, "this": true, "verification": true,
	"login": true, "security": true, "pin": true, "otp": true, "váš": true, "vaš": true, "tvoj": true,
	"overovací": true, "prihlasovací": true, "jednorazový": true, "bezpečnostný": true, "use": true,
	"enter": true, "zadajte": true, "zadejte": true, "please": true, "prosím": true, "dear": true,
	"hello": true, "hi": true, "ahoj": true, "dobrý": true, "subject": true, "re": true, "fwd": true,
	"note": true, "important": true, "dôležité": true, "warning": true, "upozornenie": true, "sms": true,
	"your verification": true, "one-time": true, "a": true, "new": true, "nový": true, "to": true,
	"telegram login": false, "authentication": true, "confirmation": true, "account": true, "it": true,
	"is": true, "valid": true, "platný": true, "expires": true, "tento": true, "this code": true,
}

type span struct{ start, end int } // rune indices

type candidate struct {
	value, display string
	prefix         string
	span           span
	keyword        span
	alnum          bool
	score          int
	distance       int
}

// Detect returns the message's one-time code, or nil when it has none that is likely enough.
func Detect(in Input) *Code {
	c := Score(in)
	if c == nil || c.Score < Threshold {
		return nil
	}
	return c
}

// Score returns the message's best code candidate with its score, whatever the score, or nil when
// there is no candidate at all, or the message is calendar mail or a meeting invitation.
func Score(in Input) *Code {
	email := IsEmail(in)
	body := normalize(in.Text)
	if email {
		body = firstRunes(body, emailReach)
	}
	text := body
	if in.Subject != "" {
		text = normalize(in.Subject) + "\n" + text
	}
	if strings.TrimSpace(text) == "" {
		return nil
	}
	if CalendarMail(in) {
		return nil
	}
	orig := []rune(text)
	folded := foldRunes(orig)
	fs := string(folded)
	if meeting(fs) {
		return nil
	}

	keywords := findKeywords(folded)
	if len(keywords) == 0 {
		return nil
	}
	var reasons []string
	lengthAdj := 0
	if !email {
		switch n := utf8.RuneCountInString(strings.TrimSpace(body)); {
		case n <= shortMessage:
			lengthAdj = 1
			reasons = append(reasons, "a short message")
		case n > longMessage:
			lengthAdj = -1
			reasons = append(reasons, "a long message")
		}
	} else if in.Subject != "" {
		sub := foldRunes([]rune(normalize(in.Subject)))
		for _, k := range findKeywords(sub) {
			if !weakKeyword(sub, k) {
				lengthAdj = 1
				reasons = append(reasons, "a code word in the subject")
				break
			}
		}
	}
	notCodes, orderMsg := trackingNumbers(in, text)
	if orderMsg {
		reasons = append(reasons, "an order, delivery or booking message")
	}
	ctxBonus := 0
	for _, w := range contextWords {
		if hasWordPrefix(folded, fold(w)) {
			ctxBonus = 1
			reasons = append(reasons, "speaks of signing in or verifying")
			break
		}
	}
	shareBonus := 0
	for _, w := range dontShare {
		if strings.Contains(fs, fold(w)) {
			shareBonus = 1
			reasons = append(reasons, "says not to share it")
			break
		}
	}
	expiresIn := expiry(fs)
	if expiresIn > 0 && shareBonus == 0 {
		shareBonus = 1
		reasons = append(reasons, "says how long it is valid")
	}
	senderBonus := 0
	if codeSender(in) {
		senderBonus = 1
		reasons = append(reasons, "a sender that sends codes")
	}
	orderAdj := 0
	if orderMsg {
		orderAdj = -2
	}

	cands := candidates(text, orig, folded)
	var kept []*candidate
	for _, c := range cands {
		if rejected(c, orig, folded, keywords) || notCodes[c.value] {
			continue
		}
		d, sameLine, kw := nearestKeyword(c.span, keywords, orig)
		if d > keywordReach {
			continue
		}
		c.distance, c.keyword = d, kw
		switch {
		case sameLine && d <= sameLineNear:
			c.score += 3
		default:
			c.score += 2
		}
		if weakKeyword(folded, kw) {
			c.score--
		}
		if !c.alnum && len(c.value) == 6 {
			c.score++
		}
		if c.alnum {
			c.score--
		}
		if aloneOrBold(c.span, orig) {
			c.score++
		}
		c.score += ctxBonus + shareBonus + senderBonus + lengthAdj + orderAdj
		kept = append(kept, c)
	}
	if len(kept) == 0 {
		return nil
	}
	distinct := map[string]bool{}
	for _, c := range kept {
		distinct[c.value] = true
	}
	var best *candidate
	for _, c := range kept {
		if len(distinct) > 1 {
			c.score--
		}
		if best == nil || c.score > best.score || (c.score == best.score && c.distance < best.distance) {
			best = c
		}
	}
	if len(distinct) > 1 {
		reasons = append(reasons, "more than one number")
	}
	code := &Code{Value: best.value, Display: best.display, ExpiresIn: expiresIn, Confidence: Medium,
		Score: best.score, Match: string(orig[best.span.start:best.span.end]), Distance: best.distance,
		Keyword: keywordText(orig, folded, best.keyword), Reasons: reasons}
	if best.score >= highScore {
		code.Confidence = High
	}
	code.TelegramLogin = in.Network == "telegram" && in.Sender == "777000"
	code.Issuer = issuer(in, text, best)
	return code
}

// normalize maps typographic spaces and dashes to ASCII and drops zero-width characters.
func normalize(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case '\u200b', '\u200c', '\u200d', '\u2060', '\ufeff', '\u00ad':
			continue
		case '\u00a0', '\u2002', '\u2003', '\u2009', '\u202f', '\u2007', '\u2008', '\u200a':
			b.WriteRune(' ')
		case '\u2010', '\u2011', '\u2012', '\u2013', '\u2014', '\u2212':
			b.WriteRune('-')
		case '\r':
			continue
		case '\t':
			b.WriteRune(' ')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// fold lower-cases and strips Latin diacritics, rune for rune.
func fold(s string) string { return string(foldRunes([]rune(s))) }

func foldRunes(rs []rune) []rune {
	out := make([]rune, len(rs))
	for i, r := range rs {
		r = unicode.ToLower(r)
		if m, ok := baseLetter[r]; ok {
			r = m
		}
		if r == '’' || r == '‘' {
			r = '\''
		}
		out[i] = r
	}
	return out
}

var baseLetter = func() map[rune]rune {
	m := map[rune]rune{}
	add := func(base rune, variants string) {
		for _, v := range variants {
			m[v] = base
		}
	}
	add('a', "áàâäãåāăąǎ")
	add('c', "çćčĉċ")
	add('d', "ďđ")
	add('e', "éèêëēĕėęě")
	add('g', "ğĝġģ")
	add('i', "íìîïīĭįı")
	add('l', "ĺľłļ")
	add('n', "ñńňņ")
	add('o', "óòôöõőōŏø")
	add('r', "ŕřŗ")
	add('s', "śšşŝș")
	add('t', "ťţț")
	add('u', "úùûüůűūŭų")
	add('y', "ýÿ")
	add('z', "źžż")
	return m
}()

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// findKeywords returns the spans of strong keywords in folded text.
func findKeywords(f []rune) []span {
	var out []span
	fs := string(f)
	for _, kw := range strongKeywords {
		k := []rune(kw)
		for from := 0; ; {
			i := strings.Index(fs[from:], kw)
			if i < 0 {
				break
			}
			byteStart := from + i
			start := utf8.RuneCountInString(fs[:byteStart])
			end := start + len(k)
			from = byteStart + len(kw)
			if start > 0 && isWordRune(f[start-1]) || start > 0 && f[start-1] == '-' {
				// Inside a word: only a known compound counts.
				ws := start
				for ws > 0 && (isWordRune(f[ws-1]) || f[ws-1] == '-') {
					ws--
				}
				ok := false
				for _, p := range compoundPrefixes[kw] {
					if string(f[ws:start]) == p {
						ok = true
					}
				}
				if !ok {
					continue
				}
			} else if notCodeWords[previousWord(f, start)] {
				continue
			}
			// The word may end here or take an inflection.
			wordEnd := end
			for wordEnd < len(f) && unicode.IsLetter(f[wordEnd]) {
				wordEnd++
			}
			if wordEnd > end {
				rest := string(f[end:wordEnd])
				ok := false
				for _, suf := range inflections[kw] {
					if rest == suf {
						ok = true
						break
					}
				}
				if !ok {
					continue
				}
			}
			if notCodeAfter[nextWord(f, wordEnd)] {
				continue
			}
			out = append(out, span{start, wordEnd})
		}
	}
	return out
}

// notCodeAfter after a keyword make it some other kind of code ("kód zľavy", "código promocional").
var notCodeAfter = map[string]bool{
	"zlavy": true, "zlava": true, "kuponu": true, "poukazu": true, "poukazky": true, "objednavky": true,
	"zasielky": true, "zasilky": true, "slevy": true, "promocional": true, "promo": true, "sconto": true,
	"rabattcode": true, "zlavovy": true, "chyby": true, "erroru": true, "produktu": true, "tovaru": true,
}

// nextWord is the folded word after position i, or "".
func nextWord(f []rune, i int) string {
	st := i
	for st < len(f) && (f[st] == ' ' || f[st] == '-') {
		st++
	}
	e := st
	for e < len(f) && isWordRune(f[e]) {
		e++
	}
	return string(f[st:e])
}

// previousWord is the folded word before position i, or "".
func previousWord(f []rune, i int) string {
	e := i
	for e > 0 && (f[e-1] == ' ' || f[e-1] == '-') {
		e--
	}
	st := e
	for st > 0 && isWordRune(f[st-1]) {
		st--
	}
	return string(f[st:e])
}

// hasWordPrefix reports whether a word in f starts with p.
func hasWordPrefix(f []rune, p string) bool {
	fs := string(f)
	for from := 0; ; {
		i := strings.Index(fs[from:], p)
		if i < 0 {
			return false
		}
		start := utf8.RuneCountInString(fs[:from+i])
		if start == 0 || !isWordRune(f[start-1]) {
			return true
		}
		from += i + len(p)
	}
}

// candidates finds code-like tokens with clean edges.
func candidates(text string, orig, folded []rune) []*candidate {
	var out []*candidate
	for _, m := range candidateRe.FindAllStringIndex(text, -1) {
		start := utf8.RuneCountInString(text[:m[0]])
		end := start + utf8.RuneCountInString(text[m[0]:m[1]])
		if start > 0 && isWordRune(orig[start-1]) || end < len(orig) && isWordRune(orig[end]) {
			continue
		}
		raw := string(orig[start:end])
		c := &candidate{span: span{start, end}}
		switch {
		case strings.Contains(raw, "-") && unicode.IsLetter([]rune(raw)[0]):
			i := strings.Index(raw, "-")
			c.prefix, c.value = raw[:i], raw[i+1:]
		case isDigits(strings.NewReplacer("-", "", " ", "").Replace(raw)):
			c.value = strings.NewReplacer("-", "", " ", "").Replace(raw)
		default:
			// Uppercase letters and digits: at least two digits and one letter.
			digits, letters := 0, 0
			for _, r := range raw {
				if unicode.IsDigit(r) {
					digits++
				} else {
					letters++
				}
			}
			if digits < 2 || letters == 0 {
				continue
			}
			c.value, c.alnum = raw, true
		}
		c.display = display(c.value, c.alnum)
		out = append(out, c)
	}
	return out
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func display(v string, alnum bool) string {
	if alnum {
		return v
	}
	switch len(v) {
	case 6:
		return v[:3] + " " + v[3:]
	case 8:
		return v[:4] + " " + v[4:]
	}
	return v
}

// rejected reports whether a candidate is an amount, date, phone, order or tracking number, part of
// a link or address, or a card fragment.
func rejected(c *candidate, orig, folded []rune, keywords []span) bool {
	s, e := c.span.start, c.span.end
	// Part of a longer number: a date (12.11.2026), a decimal (12,50), a phone (+421 905 123 456),
	// a time or an IBAN.
	if partOfNumber(orig, s, e) {
		return true
	}
	// A year, unless right after a keyword.
	if !c.alnum && len(c.value) == 4 && c.value >= "1900" && c.value <= "2099" {
		d, _, _ := nearestKeyword(c.span, keywords, orig)
		if d > 12 {
			return true
		}
	}
	// A time of day after "at", "o", "um": "o 1800", "at 0930".
	if !c.alnum && len(c.value) == 4 && c.value[:2] <= "23" && c.value[2:] <= "59" && timeWords[previousWord(folded, s)] {
		return true
	}
	// Inside a link or an email address, or a hashtag / mention.
	ts, te := s, e
	for ts > 0 && !unicode.IsSpace(orig[ts-1]) {
		ts--
	}
	for te < len(orig) && !unicode.IsSpace(orig[te]) {
		te++
	}
	token := string(folded[ts:te])
	if strings.Contains(token, "://") || strings.Contains(token, "www.") || strings.Contains(token, "@") ||
		strings.Contains(token, "/") || strings.Contains(token, "=") || strings.Contains(token, "_") {
		return true
	}
	if s > 0 && (orig[s-1] == '#' || orig[s-1] == '+') {
		return true
	}
	// Next to a currency, or a card fragment ("**** 1234", "xx1234").
	left := strings.TrimRight(string(folded[max(0, s-6):s]), " ")
	right := strings.TrimLeft(string(folded[e:min(len(folded), e+6)]), " ")
	for _, cur := range currencies {
		cr := []rune(cur)
		if strings.HasSuffix(left, cur) {
			lr := []rune(left)
			before := len(lr) - len(cr) - 1
			if !unicode.IsLetter(cr[0]) || before < 0 || !unicode.IsLetter(lr[before]) {
				return true
			}
		}
		if strings.HasPrefix(right, cur) {
			after := []rune(right)[len(cr):]
			if len(after) == 0 || !unicode.IsLetter(after[0]) {
				return true
			}
		}
	}
	if strings.HasSuffix(left, "**") || strings.HasSuffix(left, "xx") || strings.HasSuffix(left, "•") {
		return true
	}
	// A reject word nearer than any keyword, on the same line, before the number.
	lineStart := s
	for lineStart > 0 && orig[lineStart-1] != '\n' {
		lineStart--
	}
	winStart := max(lineStart, s-28)
	window := folded[winStart:s]
	nearestReject := -1
	ws := string(window)
	for _, w := range rejectWords {
		fw := fold(w)
		for from := 0; ; {
			i := strings.Index(ws[from:], fw)
			if i < 0 {
				break
			}
			at := utf8.RuneCountInString(ws[:from+i])
			from += i + len(fw)
			if at > 0 && isWordRune(window[at-1]) {
				continue
			}
			endAt := at + len([]rune(fw))
			if endAt < len(window) && unicode.IsLetter(window[endAt]) && !strings.HasSuffix(fw, ".") && len([]rune(fw)) <= 3 {
				continue
			}
			pos := winStart + at
			if pos > nearestReject {
				nearestReject = pos
			}
		}
	}
	if nearestReject >= 0 {
		nearestKw := -1
		for _, k := range keywords {
			if k.end <= s && k.start >= lineStart && k.start > nearestKw {
				nearestKw = k.start
			}
		}
		if nearestReject > nearestKw {
			return true
		}
	}
	return false
}

// partOfNumber reports whether the digits at [s,e) continue into more digits across '.', ',', ':',
// '/', '-' or a phone-style space.
func partOfNumber(orig []rune, s, e int) bool {
	digit := func(i int) bool { return i >= 0 && i < len(orig) && unicode.IsDigit(orig[i]) }
	sep := func(r rune) bool { return r == '.' || r == ',' || r == ':' || r == '/' || r == '-' }
	if s >= 2 && sep(orig[s-1]) && digit(s-2) {
		return true
	}
	if e+1 < len(orig) && sep(orig[e]) && digit(e+1) {
		return true
	}
	// A space-separated group of 2-4 digits next to it: a phone number or a long reference.
	group := func(from, step int) int {
		n := 0
		for i := from; i >= 0 && i < len(orig) && unicode.IsDigit(orig[i]); i += step {
			n++
		}
		return n
	}
	if s >= 2 && orig[s-1] == ' ' && digit(s-2) {
		n := group(s-2, -1)
		if n >= 2 && n <= 4 {
			return true
		}
	}
	if e+1 < len(orig) && orig[e] == ' ' && digit(e+1) {
		n := group(e+1, 1)
		after := e + 1 + n
		if n >= 2 && n <= 4 && (after >= len(orig) || !unicode.IsLetter(orig[after])) {
			return true
		}
	}
	return false
}

// nearestKeyword is the distance in characters to the nearest keyword, whether it is on the same
// line, and the keyword.
func nearestKeyword(c span, keywords []span, orig []rune) (int, bool, span) {
	best, same, at := 1<<30, false, span{}
	for _, k := range keywords {
		var d, from, to int
		if k.end <= c.start {
			d, from, to = c.start-k.end, k.end, c.start
		} else if k.start >= c.end {
			d, from, to = k.start-c.end, c.end, k.start
		} else {
			continue // the candidate is inside the keyword
		}
		sl := !strings.ContainsRune(string(orig[from:to]), '\n')
		if d < best || d == best && sl {
			best, same, at = d, sl, k
		}
	}
	return best, same, at
}

// aloneOrBold reports a code alone on its line or set in bold (*123456*).
func aloneOrBold(c span, orig []rune) bool {
	if c.start > 0 && orig[c.start-1] == '*' && c.end < len(orig) && orig[c.end] == '*' {
		return true
	}
	ls, le := c.start, c.end
	for ls > 0 && orig[ls-1] != '\n' {
		ls--
	}
	for le < len(orig) && orig[le] != '\n' {
		le++
	}
	line := strings.Trim(string(orig[ls:le]), " .*:")
	return line == string(orig[c.start:c.end])
}

// codeSender reports a sender that sends codes: an SMS sender ID or short code, a no-reply or
// security address, or Telegram's service account and Verification Codes chat.
func codeSender(in Input) bool {
	s := strings.ToLower(in.Sender)
	switch in.Network {
	case "telegram":
		return s == "777000" || strings.EqualFold(in.Title, "Verification Codes")
	case "gmail", "outlook", "imap", "pop3":
		local, _, _ := strings.Cut(s, "@")
		for _, w := range []string{"noreply", "no-reply", "no_reply", "donotreply", "do-not-reply", "security", "verify", "verification", "account", "accounts", "auth", "otp", "login", "signin"} {
			if strings.Contains(local, w) {
				return true
			}
		}
	case "gmessages":
		id := strings.TrimPrefix(s, "+")
		if isDigits(id) && len(id) >= 3 && len(id) <= 6 {
			return true // a short code
		}
		if !isDigits(id) && id != "" {
			return true // an alphanumeric sender ID
		}
		t := strings.TrimPrefix(strings.ReplaceAll(in.Title, " ", ""), "+")
		if in.Sender == "" && t != "" && !isDigits(t) {
			return true
		}
	}
	return false
}

// expiry returns the stated validity in seconds, or 0.
func expiry(fs string) int {
	m := expiryRe.FindStringSubmatch(fs)
	if m == nil {
		return 0
	}
	n := 0
	for _, r := range m[1] {
		n = n*10 + int(r-'0')
	}
	if n == 0 {
		return 0
	}
	unit := m[2]
	switch {
	case strings.HasPrefix(unit, "stund"), strings.HasPrefix(unit, "h"):
		return n * 3600
	case strings.HasPrefix(unit, "s"):
		return n
	default:
		return n * 60
	}
}

// issuer names the service the code is for.
func issuer(in Input, text string, c *candidate) string {
	if v, ok := prefixIssuers[c.prefix]; ok {
		return v
	}
	if in.Network == "telegram" && in.Sender == "777000" {
		return "Telegram"
	}
	for _, re := range []*regexp.Regexp{issuerYourRe, issuerForRe, bracketRe, issuerPrefixRe, issuerAfterRe} {
		for _, m := range re.FindAllStringSubmatch(text, -1) {
			if name := cleanIssuer(m[1]); name != "" {
				return name
			}
		}
	}
	switch in.Network {
	case "gmail", "outlook", "imap", "pop3":
		if n := cleanIssuer(in.SenderName); n != "" && !strings.Contains(strings.ToLower(n), "reply") {
			return n
		}
		if _, domain, ok := strings.Cut(in.Sender, "@"); ok {
			parts := strings.Split(domain, ".")
			if len(parts) >= 2 {
				d := parts[len(parts)-2]
				if len(d) <= 3 && len(parts) >= 3 {
					d = parts[len(parts)-3] // accounts.example.co.uk
				}
				if d != "" {
					return strings.ToUpper(d[:1]) + d[1:]
				}
			}
		}
		return ""
	case "gmessages":
		t := strings.TrimPrefix(strings.ReplaceAll(in.Title, " ", ""), "+")
		if isDigits(t) {
			return ""
		}
	}
	return cleanIssuer(in.Title)
}

var foldedNotIssuers = func() map[string]bool {
	m := map[string]bool{}
	for k, v := range notIssuers {
		if v {
			m[fold(k)] = true
		}
	}
	for _, k := range []string{"overovaci", "prihlasovaci", "jednorazovy", "bezpecnostny", "autorizacny", "tvuj", "vas",
		"vase", "tvoj", "dein", "ihr", "ihre", "tu", "votre", "ton", "il", "tuo", "twoj", "az", "a", "ellenorzo",
		"kod", "kodu", "code", "codigo", "codice", "potvrdzovaci", "potvrzovaci", "sms", "pin", "nikdy", "nikomu"} {
		m[k] = true
	}
	return m
}()

func notIssuer(s string) bool { return foldedNotIssuers[fold(s)] }

func cleanIssuer(s string) string {
	s = strings.TrimSpace(strings.Trim(strings.TrimSpace(s), ".:,;-'\"[]()<>"))
	if s == "" || utf8.RuneCountInString(s) > 30 || isDigits(strings.ReplaceAll(s, " ", "")) {
		return ""
	}
	if notIssuer(s) {
		return ""
	}
	first, _, _ := strings.Cut(s, " ")
	if notIssuer(first) {
		return ""
	}
	for _, kw := range strongKeywords {
		if fold(s) == kw {
			return ""
		}
	}
	return s
}
