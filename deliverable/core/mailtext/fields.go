package mailtext

import (
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"github.com/nyaruka/phonenumbers"

	"most/core/graph/geo"
	"most/core/people"
)

// Field extraction (email.md "Signature fields"): the contact details a signature holds, each with
// a confidence from how it was found. Repetition across emails raises it later (FieldConfidence).

// Field types.
const (
	FieldName     = "name"
	FieldTitle    = "title"
	FieldCompany  = "company"
	FieldPhone    = "phone"
	FieldEmail    = "email"
	FieldWebsite  = "website"
	FieldLinkedIn = "linkedin"
	FieldX        = "x"
	FieldGitHub   = "github"
	FieldLocation = "location"
)

// Phone labels.
const (
	PhoneMobile = "mobile"
	PhoneWork   = "work"
	PhoneDirect = "direct"
	PhoneFax    = "fax"
	PhoneOther  = "phone"
)

// Location precisions.
const (
	PrecisionAddress = "address"
	PrecisionCity    = "city"
)

// Field is one contact detail found in a signature.
type Field struct {
	Type string `json:"type"`
	// Value is the normalized value: an E.164 number, a lowercased address, a URL without its
	// scheme, the text of a name, title, company or place.
	Value string `json:"value"`
	// Label is a phone's type (mobile, work, direct, fax, phone) or a location's precision.
	Label string `json:"label,omitempty"`
	// Hash is the hash of the signature line it came from (LineHash).
	Hash string `json:"hash"`
	// Confidence is how sure the extraction is for this one signature, 0 to 1.
	Confidence float64 `json:"confidence"`
}

// FieldConfidence is a field's confidence once it was seen in the signatures of n of the sender's
// emails: each further email halves the remaining doubt.
func FieldConfidence(base float64, n int) float64 {
	if n < 1 {
		n = 1
	}
	return Confidence(base, n-1)
}

var automatedLocal = regexp.MustCompile(`(?i)^(no-?reply|do-?not-?reply|donotreply|notifications?|notify|alerts?|mailer(-daemon)?|bounces?|postmaster|newsletters?|news|info|support|help|helpdesk|service|customerservice|billing|invoices?|receipts?|orders?|updates?|marketing|hello|team|contact|sales|admin|system|automated|calendar|reminders?|digest|feedback|accounts?|security|verify|jobs|careers)([+._-].*)?$`)

// AutomatedAddress reports an address that is a role or a machine (noreply@, notifications@,
// info@), whose footers are not a person's signature.
func AutomatedAddress(addr string) bool {
	at := strings.LastIndexByte(addr, '@')
	if at <= 0 {
		return true
	}
	return automatedLocal.MatchString(addr[:at]) || people.IsGitHubSystemAddress(addr)
}

var (
	phoneLabelRe = regexp.MustCompile(`(?i)^\W*(tel(efon|efón|éfono|ephone)?|phone|ph|t|m|mob(il|ile|ilný|ilní)?|cell(ular)?|c|handy|gsm|fax|f|direct|dir|d|office|o|work|w|p|kancelária|kancelář|mobilný|mobilní|zentrale|büro)\s*(\.|:|-|\))?\s*(\(?[a-z]{0,6}\)?\s*:)?\s*$`)
	phoneRunRe   = regexp.MustCompile(`(\+|00)?\(?\d[\d\s().\-/]{5,}\d`)
	nonPhoneLine = regexp.MustCompile(`(?i)\b(i[čc]o|di[čc]|i[čc]\s*dph|dic|vat|tax|ust-?id|reg(istration)?\.?\s*(no|number|nr|č)|company\s*(no|number)|iban|swift|bic|account|ú[čc]et|konto|obchodn[ýy] register|handelsregister|hrb|zapísan[áa]|vložka|spisov|amtsgericht|license|licence|lic\.|isbn|po box|p\.o\. box)\b`)
	emailRe      = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	urlRe        = regexp.MustCompile(`(?i)\b((?:https?://)?(?:www\.)?[a-z0-9](?:[a-z0-9-]*[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]*[a-z0-9])?)*\.(?:com|org|net|io|co|sk|cz|de|at|ch|uk|eu|ca|us|fr|es|it|nl|pl|hu|be|se|no|dk|fi|ie|pt|info|biz|dev|app|ai|tech|me|tv|studio|design|agency|law|xyz|online|site|store|shop|cloud|global|group|consulting|company)(?:/[^\s<>()|,;"']*)?)`)
	companyRe    = regexp.MustCompile(`(?i)(\b(inc|llc|llp|ltd|limited|corp|corporation|gmbh|ag|kg|ohg|plc|pty|s\.?\s?r\.?\s?o|a\.\s?s|spol|k\.\s?s|v\.\s?o\.\s?s|s\.?a|s\.?l|b\.?v|n\.?v|sp\.\s?z\s?o\.?\s?o|oy|ab|as|aps|srl|sas|sarl|e\.?\s?v|co)\.?$|\b(group|holding|partners|associates|consulting|solutions|technologies|systems|studio|agency|labs|foundation|university|univerzita|institute|hospital|bank|ministry)\b)`)
	titleRe      = regexp.MustCompile(`(?i)\b(ceo|cto|cfo|coo|cmo|cio|cpo|vp|svp|evp|founder|co-?founder|owner|partner|president|chair(man|woman)?|director|manager|head|lead|chief|officer|engineer|developer|programmer|architect|designer|consultant|advisor|adviser|analyst|specialist|coordinator|administrator|assistant|associate|executive|representative|accountant|attorney|lawyer|counsel|solicitor|paralegal|recruiter|editor|writer|journalist|producer|photographer|teacher|lecturer|professor|researcher|scientist|doctor|physician|nurse|therapist|agent|broker|realtor|secretary|intern|student|technician|supervisor|principal|dean|riaditeľ(ka)?|konateľ(ka)?|manažér(ka)?|vedúc[ia]|ředitel(ka)?|jednatel(ka)?|manažer(ka)?|vedoucí|obchodn[ýíá]|referent(ka)?|účtovník|účetní|geschäftsführer(in)?|leiter(in)?|berater(in)?|inhaber(in)?|vertrieb|projektleiter(in)?|entwickler(in)?|sachbearbeiter(in)?|directeur|directrice|gérant|gerente|director[a]?|responsable)\b`)
	postalRe     = regexp.MustCompile(`(?i)(\b\d{3}\s?\d{2}\b|\b\d{4,5}\b|\b[a-z]\d[a-z]\s?\d[a-z]\d\b|\b[a-z]{1,2}\d[a-z\d]?\s?\d[a-z]{2}\b)`)
	streetRe     = regexp.MustCompile(`(?i)(\d+[a-z]?\s+\p{L}[\p{L}.'-]+(\s+\p{L}[\p{L}.'-]+){0,4}\s+(st|street|ave|avenue|rd|road|blvd|boulevard|dr|drive|ln|lane|way|ct|court|pl|place|sq|square|pkwy|hwy|cres|crescent|terrace)\b\.?|\p{L}[\p{L}.'-]+(\s+\p{L}[\p{L}.'-]+){0,3}\s+\d+[a-z]?(/\d+[a-z]?)?\b|\p{L}+(straße|strasse|gasse|weg|platz|allee|ulica|ulice|námestie|náměstí|cesta|trieda|třída|nábrežie|nábřeží)\s*\d+)`)
	labelPrefix  = regexp.MustCompile(`(?i)^\s*((address|adresa|anschrift|adresse|addr|office|sídlo|location|a)\s*[:.]|(address|adresa|anschrift|adresse)\s+)\s*`)
	splitRe      = regexp.MustCompile(`\s*(\||•|·|∙|◦|▪|\s{3,}|\t|;)\s*`)
)

// Extract reads the fields of a signature. sender's address is never returned as an "other
// email"; region hints for numbers come from the sender's domain and the signature's own country.
func Extract(sig *Signature, sender Sender) []Field {
	if sig == nil {
		return nil
	}
	var out []Field
	add := func(f Field) {
		for _, g := range out {
			if g.Type == f.Type && g.Value == f.Value {
				return
			}
		}
		out = append(out, f)
	}
	used := make([]bool, len(sig.Lines))
	// Locations first: their country hints the numbers.
	locs := locations(sig.Lines, used)
	hints := regionHints(sender.Addr, locs)
	for _, f := range locs {
		add(f)
	}
	for i, line := range sig.Lines {
		h := sig.Hashes[i]
		for _, m := range emailRe.FindAllString(line, -1) {
			used[i] = true
			e := people.NormalizeEmail(m)
			if e == "" || people.MatchEmail(e) == people.MatchEmail(sender.Addr) || AutomatedAddress(e) {
				continue
			}
			add(Field{Type: FieldEmail, Value: e, Hash: h, Confidence: 0.8})
		}
		rest := emailRe.ReplaceAllString(line, " ")
		for _, f := range links(rest, h) {
			used[i] = true
			add(f)
		}
		rest = urlRe.ReplaceAllString(rest, " ")
		if !nonPhoneLine.MatchString(line) {
			for _, f := range phones(rest, h, hints) {
				used[i] = true
				add(f)
			}
		}
	}
	for _, f := range people3(sig, sender, used) {
		add(f)
	}
	return out
}

// regionHints are the regions a number without a country code is tried in: the signature's
// country, the sender's country-code domain, then the user's default region.
func regionHints(addr string, locs []Field) []string {
	var out []string
	seen := map[string]bool{}
	push := func(r string) {
		r = strings.ToUpper(r)
		if r != "" && !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	for _, f := range locs {
		if p, ok := geo.Locate(f.Value); ok {
			push(p.Country)
		}
		parts := strings.Split(f.Value, ",")
		if cc := geo.CountryCode(strings.TrimSpace(parts[len(parts)-1])); cc != "" {
			push(cc)
		}
	}
	if dot := strings.LastIndexByte(addr, '.'); dot > 0 {
		tld := addr[dot+1:]
		switch tld {
		case "uk":
			push("GB")
		case "com", "org", "net", "io", "co", "eu", "info", "biz", "dev", "app", "ai", "me":
		default:
			if len(tld) == 2 && geo.CountryName(tld) != "" {
				push(tld)
			}
		}
	}
	push(people.DefaultRegion())
	return out
}

// phones finds the numbers on a line with their labels ("T:", "mobile", "fax:").
func phones(line, hash string, hints []string) []Field {
	var out []Field
	for _, part := range splitRe.Split(line, -1) {
		locs := phoneRunRe.FindAllStringIndex(part, -1)
		prevEnd := 0
		for _, loc := range locs {
			raw := strings.TrimSpace(part[loc[0]:loc[1]])
			label := phoneLabel(part[prevEnd:loc[0]])
			if label == "" {
				// "613 555 0142 (mobile)".
				after := part[loc[1]:]
				if end := strings.IndexAny(after, ",;"); end >= 0 {
					after = after[:end]
				}
				label = phoneLabel(strings.Trim(after, " ()"))
			}
			prevEnd = loc[1]
			digits := 0
			for _, r := range raw {
				if unicode.IsDigit(r) {
					digits++
				}
			}
			if digits < 7 || digits > 15 || (label == "" && digits < 9 && !strings.HasPrefix(raw, "+")) {
				continue
			}
			if looksLikeDate(raw) {
				continue
			}
			e164, international := normalizePhone(raw, hints)
			if e164 == "" {
				continue
			}
			conf := 0.6
			if label != "" {
				conf = 0.8
			}
			if !international {
				conf -= 0.1
			}
			if label == "" {
				label = PhoneOther
				if t := numberType(e164); t == phonenumbers.MOBILE {
					label = PhoneMobile
				}
			}
			out = append(out, Field{Type: FieldPhone, Value: e164, Label: label, Hash: hash, Confidence: conf})
		}
	}
	return out
}

var dateRe = regexp.MustCompile(`^\d{1,4}[./-]\d{1,2}[./-]\d{1,4}$`)

func looksLikeDate(s string) bool {
	return dateRe.MatchString(strings.ReplaceAll(s, " ", ""))
}

func phoneLabel(before string) string {
	before = strings.TrimSpace(before)
	// Only the last word or two before the number.
	words := strings.Fields(before)
	if len(words) > 2 {
		words = words[len(words)-2:]
	}
	s := strings.ToLower(strings.Join(words, " "))
	if s == "" || !phoneLabelRe.MatchString(s) {
		return ""
	}
	s = strings.Trim(s, " :.-()")
	switch {
	case strings.HasPrefix(s, "f"):
		return PhoneFax
	case strings.HasPrefix(s, "m") || strings.HasPrefix(s, "c") || strings.HasPrefix(s, "handy") || strings.HasPrefix(s, "gsm"):
		return PhoneMobile
	case strings.HasPrefix(s, "d"):
		return PhoneDirect
	case strings.HasPrefix(s, "o") || strings.HasPrefix(s, "w") || strings.HasPrefix(s, "k") || strings.HasPrefix(s, "z") || strings.HasPrefix(s, "b"):
		return PhoneWork
	}
	return PhoneOther
}

// normalizePhone reads a number with the shared phone normalisation: written with its country code
// as it is, otherwise only when it is a valid number in one of the hinted regions.
func normalizePhone(raw string, hints []string) (string, bool) {
	raw = strings.NewReplacer("(0)", "", "(", "", ")", "").Replace(raw)
	if people.HasCountryCode(raw) {
		e := people.NormalizePhone(raw, "")
		if e == "" {
			return "", true
		}
		if num, err := phonenumbers.Parse(e, "ZZ"); err != nil || !phonenumbers.IsValidNumber(num) {
			return "", true
		}
		return e, true
	}
	for _, r := range hints {
		if e := people.NormalizePhoneValid(raw, r); e != "" {
			return e, false
		}
		// North America shares one plan: a US number written in a Canadian signature.
		if r == "US" || r == "CA" {
			other := map[string]string{"US": "CA", "CA": "US"}[r]
			if e := people.NormalizePhoneValid(raw, other); e != "" {
				return e, false
			}
		}
	}
	return "", false
}

func numberType(e164 string) phonenumbers.PhoneNumberType {
	num, err := phonenumbers.Parse(e164, "ZZ")
	if err != nil {
		return phonenumbers.UNKNOWN
	}
	return phonenumbers.GetNumberType(num)
}

// IsMobileNumber reports a number that libphonenumber knows to be a mobile number. Numbers it
// cannot tell apart (all of North America's are fixed-line-or-mobile) are not.
func IsMobileNumber(e164 string) bool {
	return numberType(e164) == phonenumbers.MOBILE
}

var skipHosts = map[string]bool{"aka.ms": true, "outlook.com": true, "office.com": true, "microsoft.com": true,
	"google.com": true, "goo.gl": true, "bit.ly": true, "apple.com": true, "gmail.com": true, "yahoo.com": true,
	"zoom.us": true, "calendly.com": true, "facebook.com": true, "instagram.com": true, "youtube.com": true,
	"tiktok.com": true, "wa.me": true, "t.me": true, "maps.app.goo.gl": true, "mailchimp.com": true}

// links classifies the URLs on a line: LinkedIn, X and GitHub profiles, and websites.
func links(line, hash string) []Field {
	var out []Field
	for _, m := range urlRe.FindAllString(line, -1) {
		s := strings.TrimRight(m, ".")
		withScheme := s
		if !strings.Contains(s, "://") {
			withScheme = "https://" + s
		}
		u, err := url.Parse(withScheme)
		if err != nil || u.Host == "" {
			continue
		}
		host := strings.TrimPrefix(strings.ToLower(u.Host), "www.")
		path := strings.Trim(u.Path, "/")
		first := path
		if i := strings.IndexByte(path, '/'); i >= 0 {
			first = path[:i]
		}
		switch {
		case host == "linkedin.com" || strings.HasSuffix(host, ".linkedin.com"):
			if strings.HasPrefix(path, "in/") && len(path) > 3 {
				out = append(out, Field{Type: FieldLinkedIn, Value: "linkedin.com/" + strings.ToLower(strings.TrimSuffix(path, "/")), Hash: hash, Confidence: 0.85})
			}
		case host == "twitter.com" || host == "x.com":
			if first != "" && !strings.ContainsAny(first, "?#") && first != "intent" && first != "share" && first != "home" {
				out = append(out, Field{Type: FieldX, Value: "@" + strings.ToLower(first), Hash: hash, Confidence: 0.8})
			}
		case host == "github.com":
			if first != "" && !strings.Contains(path, "/") {
				out = append(out, Field{Type: FieldGitHub, Value: strings.ToLower(first), Hash: hash, Confidence: 0.8})
			}
		case skipHosts[host] || strings.HasSuffix(host, ".google.com") || strings.HasSuffix(host, ".microsoft.com"):
		case regexp.MustCompile(`(?i)\.(png|jpe?g|gif|pdf|svg|webp)$`).MatchString(path):
		default:
			conf := 0.7
			if !strings.Contains(m, "://") && !strings.HasPrefix(strings.ToLower(m), "www.") {
				conf = 0.55
			}
			out = append(out, Field{Type: FieldWebsite, Value: host, Hash: hash, Confidence: conf})
		}
	}
	return out
}

// locations finds a postal address or a "City, Country" line, joining a street line above and a
// country line below. used marks the lines it took.
func locations(lines []string, used []bool) []Field {
	var out []Field
	for i, raw := range lines {
		line := labelPrefix.ReplaceAllString(raw, "")
		if emailRe.MatchString(line) || urlRe.MatchString(line) || len(line) > 120 {
			continue
		}
		for _, part := range splitRe.Split(line, -1) {
			if f, ok := placeOf(part, lines, i, used); ok {
				f.Hash = LineHash(raw)
				out = append(out, f)
				used[i] = true
				return out
			}
		}
	}
	return out
}

func placeOf(part string, lines []string, i int, used []bool) (Field, bool) {
	part = strings.TrimSpace(part)
	if part == "" || phoneRunRe.MatchString(part) && !postalRe.MatchString(part) {
		return Field{}, false
	}
	comma := strings.Split(part, ",")
	lastPart := strings.TrimSpace(comma[len(comma)-1])
	// A postal code with a city.
	if postalRe.MatchString(part) {
		place, ok := geo.Locate(part)
		if !ok {
			return Field{}, false
		}
		value := part
		street := streetRe.MatchString(part)
		for j := i - 1; j >= 0 && j >= i-2; j-- {
			above := strings.TrimSpace(lines[j])
			if used[j] || emailRe.MatchString(above) || urlRe.MatchString(above) || len(above) > 60 {
				break
			}
			if !(streetRe.MatchString(above) || suiteRe.MatchString(above)) || (digitsIn(above) > 6 && !suiteRe.MatchString(above)) {
				break
			}
			value = above + ", " + value
			used[j] = true
			if streetRe.MatchString(above) && !suiteRe.MatchString(above) {
				street = true
			}
		}
		if i+1 < len(lines) && geo.CountryCode(strings.TrimSpace(lines[i+1])) != "" {
			value += ", " + strings.TrimSpace(lines[i+1])
			used[i+1] = true
		}
		if digitsIn(value) > 12 {
			return Field{}, false
		}
		_ = place
		prec, conf := PrecisionCity, 0.6
		if street {
			prec, conf = PrecisionAddress, 0.7
		}
		return Field{Type: FieldLocation, Value: value, Label: prec, Confidence: conf}, true
	}
	// "City, Country" or "City, ON".
	if len(comma) >= 2 && len(part) <= 60 && digitsIn(part) == 0 {
		first := strings.TrimSpace(comma[0])
		cc := geo.CountryCode(lastPart)
		if cc == "" && len(lastPart) == 2 && strings.ToUpper(lastPart) == lastPart {
			for _, c := range []string{"US", "CA"} {
				if geo.RegionAbbrev(lastPart, c) != "" {
					if _, ok := geo.City(first, c); ok {
						cc = c
					}
				}
			}
		}
		if cc != "" {
			if _, ok := geo.City(first, cc); ok && len(strings.Fields(first)) <= 3 {
				return Field{Type: FieldLocation, Value: part, Label: PrecisionCity, Confidence: 0.55}, true
			}
		}
	}
	return Field{}, false
}

var suiteRe = regexp.MustCompile(`(?i)^(suite|unit|floor|fl\.|apt\.?|room|ste\.?|#)\s*\d+\w*$`)

func digitsIn(s string) int {
	n := 0
	for _, r := range s {
		if unicode.IsDigit(r) {
			n++
		}
	}
	return n
}

// people3 finds the name, title and company among the lines no contact detail took.
func people3(sig *Signature, sender Sender, used []bool) []Field {
	var out []Field
	nameAt := nameLine(sig.Lines, sender)
	conf := 0.85
	if nameAt > 0 {
		// The sender's display name further down is their organisation's ("Bob Builder" over
		// "Example Builders", sent from the shop's mailbox) when the first line is a person's name.
		if first := strings.TrimSpace(stripName(sig.Lines[0])); looksLikeName(first) && !orgish(first) && !teamRe.MatchString(first) &&
			len(strings.Fields(first)) >= 2 && len(strings.Fields(first)) <= 4 &&
			!overlap(nameWords(first), nameWords(stripName(sig.Lines[nameAt]))) && !strings.ContainsAny(sig.Lines[nameAt], "@:") {
			org := strings.TrimSpace(sig.Lines[nameAt])
			if len(strings.Fields(org)) <= 6 && digitsIn(org) == 0 {
				out = append(out, Field{Type: FieldCompany, Value: org, Hash: sig.Hashes[nameAt], Confidence: 0.6})
				used[nameAt] = true
			}
			nameAt, conf = 0, 0.6
		}
	}
	if nameAt < 0 && len(sig.Lines) > 1 {
		// No line names the sender (a shared mailbox): a person's name on the first line.
		if first := strings.TrimSpace(stripName(sig.Lines[0])); looksLikeName(first) && !orgish(first) && !teamRe.MatchString(first) &&
			len(strings.Fields(first)) >= 2 && len(strings.Fields(first)) <= 4 {
			nameAt, conf = 0, 0.55
		}
	}
	if nameAt >= 0 {
		name := strings.TrimSpace(stripName(sig.Lines[nameAt]))
		if looksLikeName(name) {
			out = append(out, Field{Type: FieldName, Value: name, Hash: sig.Hashes[nameAt], Confidence: conf})
		}
		// "Bob Builder | CTO, Example Inc."
		if rest := strings.TrimSpace(strings.TrimPrefix(sig.Lines[nameAt], stripName(sig.Lines[nameAt]))); rest != "" {
			rest = strings.TrimLeft(rest, " |·–—-/,")
			out = append(out, titleCompany(rest, sig.Hashes[nameAt], true)...)
		}
		used[nameAt] = true
	}
	// The lines right under the name (or at the top when no name was found): title, then company.
	from := nameAt + 1
	for i := from; i < len(sig.Lines) && i < from+3; i++ {
		if used[i] {
			continue
		}
		s := strings.TrimSpace(sig.Lines[i])
		if s == "" || digitsIn(s) > 0 || len(s) > 80 || emailRe.MatchString(s) || urlRe.MatchString(s) || IsSignOff(s) {
			continue
		}
		fs := titleCompany(s, sig.Hashes[i], i == from && nameAt >= 0)
		if len(fs) > 0 {
			used[i] = true
			out = append(out, fs...)
		}
	}
	// Keep one of each.
	seen := map[string]bool{}
	var kept []Field
	for _, f := range out {
		if seen[f.Type] {
			continue
		}
		seen[f.Type] = true
		kept = append(kept, f)
	}
	return kept
}

var atRe = regexp.MustCompile(`(?i)^(.+?)\s+(?:at|@|bei|v|vo|ve|chez|en|bij|w)\s+(.+)$`)

// titleCompany splits "CTO at Example Inc", "CTO, Example Inc", "CTO | Example" or reads one
// line as a title or a company.
func titleCompany(s, hash string, underName bool) []Field {
	s = strings.TrimSpace(strings.Trim(s, ",|"))
	if s == "" {
		return nil
	}
	for _, sep := range []string{" | ", ", ", " · ", " – ", " — ", " - "} {
		if i := strings.Index(s, sep); i > 0 {
			a, b := strings.TrimSpace(s[:i]), strings.TrimSpace(s[i+len(sep):])
			if sep == ", " && !companyRe.MatchString(b) {
				// "VP, Product Partnerships" is one title; a comma names a company only with its
				// legal form.
				if titleRe.MatchString(a) {
					return []Field{{Type: FieldTitle, Value: s, Hash: hash, Confidence: 0.7}}
				}
				continue
			}
			if titleRe.MatchString(a) && !companyRe.MatchString(a) && b != "" && !titleRe.MatchString(b) && isPlaceName(b) {
				return []Field{{Type: FieldTitle, Value: a, Hash: hash, Confidence: 0.7}}
			}
			if titleRe.MatchString(a) && !companyRe.MatchString(a) && b != "" && !titleRe.MatchString(b) {
				cc := 0.6
				if companyRe.MatchString(b) {
					cc = 0.75
				}
				return []Field{{Type: FieldTitle, Value: a, Hash: hash, Confidence: 0.75}, {Type: FieldCompany, Value: b, Hash: hash, Confidence: cc}}
			}
		}
	}
	if m := atRe.FindStringSubmatch(s); m != nil && titleRe.MatchString(m[1]) && looksLikeOrg(m[2]) {
		return []Field{{Type: FieldTitle, Value: m[1], Hash: hash, Confidence: 0.75}, {Type: FieldCompany, Value: m[2], Hash: hash, Confidence: 0.65}}
	}
	switch {
	case companyRe.MatchString(s) && len(strings.Fields(s)) <= 8:
		return []Field{{Type: FieldCompany, Value: s, Hash: hash, Confidence: 0.75}}
	case titleRe.MatchString(s) && len(strings.Fields(s)) <= 8:
		return []Field{{Type: FieldTitle, Value: s, Hash: hash, Confidence: 0.75}}
	}
	return nil
}

// isPlaceName reports a country, a US or Canadian region, or a known city.
func isPlaceName(s string) bool {
	if geo.CountryCode(s) != "" {
		return true
	}
	for _, cc := range []string{"US", "CA"} {
		if geo.RegionAbbrev(s, cc) != "" {
			return true
		}
	}
	_, ok := geo.City(s, "")
	return ok
}

func looksLikeOrg(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 60 {
		return false
	}
	r := []rune(s)
	return unicode.IsUpper(r[0]) || unicode.IsDigit(r[0])
}

// looksLikeName is 1 to 5 words, each starting with a capital, no digits.
func looksLikeName(s string) bool {
	words := strings.Fields(s)
	if len(words) == 0 || len(words) > 5 || len(s) > 50 || digitsIn(s) > 0 {
		return false
	}
	for _, w := range words {
		r := []rune(strings.Trim(w, "(),."))
		if len(r) == 0 {
			continue
		}
		if !unicode.IsUpper(r[0]) && !titleWords[strings.ToLower(string(r))] && !particle[strings.ToLower(string(r))] {
			return false
		}
	}
	return true
}

var particle = map[string]bool{"van": true, "von": true, "de": true, "der": true, "da": true, "di": true, "del": true, "la": true, "le": true, "bin": true}

func overlap(a, b []string) bool {
	set := map[string]bool{}
	for _, w := range a {
		set[w] = true
	}
	for _, w := range b {
		if set[w] {
			return true
		}
	}
	return false
}
