// Package feedback builds the redacted feedback report (login-and-health.md "Feedback"). It is the
// Go port of the app's FeedbackRedaction.kt and FeedbackReport.kt, with the same patterns,
// defaults and placeholders, so a report built by Core reads like one built by the app.
package feedback

import (
	"regexp"
	"strings"
)

// Placeholders that replace masked values.
const (
	Secret = "<redacted>"
	Email  = "<email>"
	Phone  = "<phone>"
	Text   = "<message text>"
	Name   = "<name>"
	ID     = "<id>"
)

// secretKeys are field names whose values are secrets, in JSON ("key":"v"), key=value and
// "key: value" forms.
const secretKeys = `(?:[A-Za-z0-9_-]*(?:passw(?:or)?d|passwd|secret|token|api[_-]?key|apikey|cookie|session[_-]?(?:id|key)?` +
	`|private[_-]?key|credential|signature|pickle|recovery[_-]?code|code[_-]?verifier|otp|pin[_-]?code)` +
	`[A-Za-z0-9_-]*|auth|sid|ssid|csrf|xsrf|jwt|bearer)`

// textKeys are JSON fields that carry message or email text. zerolog's own "message" is the log
// text, not a body.
const textKeys = `(?:body|formatted_body|text|content|caption|snippet|preview|subject|html|plain|draft|quote|reply_text)`

// nameKeys name a person; idKeys identify an account, chat or contact. Bridge IDs often embed a
// phone number (a WhatsApp ghost's ID is the number itself).
const (
	nameKeys = `(?:[a-z_]*(?:name|nick|nickname|displayname|username|handle))`
	idKeys   = `(?:[a-z_]*_(?:id|ids|mxid|jid|receiver|pointer|key)|jid|mxid|sender|recipient|recipients` +
		`|room|room_id|user|chat|phone|number|address|addresses|to|from|cc|bcc|participant|participants|login|account)`
)

var (
	jsonSecret   = regexp.MustCompile(`(?i)("` + secretKeys + `"\s*:\s*)("(?:\\.|[^"\\])*"|-?\d+)`)
	headerSecret = regexp.MustCompile(`(?i)\b((?:proxy-)?authorization|set-cookie|cookie|x-[a-z0-9-]*(?:token|key|auth)[a-z0-9-]*)(\s*[:=]\s*)([^\r\n"]+)`)
	bearer       = regexp.MustCompile(`(?i)\b(Bearer|Basic|Token)\s+[A-Za-z0-9._~+/=-]{8,}`)
	jwt          = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{5,}`)
	urlUserInfo  = regexp.MustCompile(`(://)[^/\s:@]+:[^/\s@]+@`)
	email        = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}|[A-Za-z0-9._%+-]+@s\.whatsapp\.net`)
	telURI       = regexp.MustCompile(`(?i)\b(tel|sms|smsto):[+\d][\d().\s-]{4,}`)
	jsonText     = regexp.MustCompile(`(?i)("` + textKeys + `"\s*:\s*)"(?:\\.|[^"\\])*"`)
	jsonName     = regexp.MustCompile(`(?i)("` + nameKeys + `"\s*:\s*)"(?:\\.|[^"\\])*"`)
	jsonID       = regexp.MustCompile(`(?i)("` + idKeys + `"\s*:\s*)("(?:\\.|[^"\\])*"|\d+|\[[^\]]*\])`)
	// opaqueRun is a run of the characters long opaque strings (API keys, session blobs) use.
	opaqueRun = regexp.MustCompile(`[A-Za-z0-9+/_=-]+`)
)

// RE2 has no lookaround. The Kotlin patterns with a lookbehind are matched here with the context
// check done in code: group 1 is the span the Kotlin pattern matches, a trailing `(?:[^0-9]|$)`
// stands in for a `(?!\d)` lookahead, and before() is the lookbehind on the character before
// group 1. A rejected start is retried one character later, as a lookbehind failure would be.
var (
	// (?<![A-Za-z0-9_-])KEY(sep)(value)
	kvSecret = lookRule{
		re:     regexp.MustCompile(`(?i)(` + secretKeys + `)(\s*[=:]\s*)(\\?"(?:[^"\\]|\\[^"])*\\?"|'[^']*'|[^\s&,;"'}<>)\\]+)`),
		before: func(c byte) bool { return !isKeyChar(c) },
		repl:   func(s string, m []int) string { return s[m[2]:m[3]] + s[m[4]:m[5]] + Secret },
		end:    func(m []int) int { return m[7] },
	}
	// (?<![\w+])\+\d(?:[\s().-]?\d){6,14}(?!\d)
	phoneIntl = lookRule{
		re:     regexp.MustCompile(`(\+\d(?:[\s().-]?\d){6,14})(?:[^0-9]|$)`),
		before: func(c byte) bool { return !isWord(c) && c != '+' },
		repl:   func(string, []int) string { return Phone },
	}
	// (?<![\w+])\(?\d{3}\)?[\s.-]\d{3}[\s.-]\d{4}(?!\d)
	phoneNANP = lookRule{
		re:     regexp.MustCompile(`(\(?\d{3}\)?[\s.-]\d{3}[\s.-]\d{4})(?:[^0-9]|$)`),
		before: func(c byte) bool { return !isWord(c) && c != '+' },
		repl:   func(string, []int) string { return Phone },
	}
	// (?<=[_@])\+?\d{8,15}(?!\d): numbers embedded in network identifiers, such as a WhatsApp or
	// SMS ghost's user ID.
	idDigits = lookRule{
		re:          regexp.MustCompile(`(\+?\d{8,15})(?:[^0-9]|$)`),
		before:      func(c byte) bool { return c == '_' || c == '@' },
		needsBefore: true,
		repl:        func(string, []int) string { return Phone },
	}
)

func isWord(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_'
}

func isKeyChar(c byte) bool { return isWord(c) || c == '-' }

// Redact masks secrets always, and phone numbers, emails, names, identifiers and message text
// unless includePersonal.
func Redact(text string, includePersonal bool) string {
	s := text
	s = replaceGroups(jsonSecret, s, func(s string, m []int) string { return s[m[2]:m[3]] + `"` + Secret + `"` })
	s = replaceGroups(headerSecret, s, func(s string, m []int) string { return s[m[2]:m[3]] + s[m[4]:m[5]] + Secret })
	s = replaceGroups(bearer, s, func(s string, m []int) string { return s[m[2]:m[3]] + " " + Secret })
	s = jwt.ReplaceAllLiteralString(s, Secret)
	s = replaceGroups(urlUserInfo, s, func(s string, m []int) string { return s[m[2]:m[3]] + Secret + "@" })
	s = kvSecret.replace(s)
	s = replaceOpaque(s)
	if !includePersonal {
		s = replaceGroups(jsonText, s, func(s string, m []int) string { return s[m[2]:m[3]] + `"` + Text + `"` })
		s = replaceGroups(jsonName, s, func(s string, m []int) string { return s[m[2]:m[3]] + `"` + Name + `"` })
		s = replaceGroups(jsonID, s, func(s string, m []int) string { return s[m[2]:m[3]] + `"` + ID + `"` })
		s = email.ReplaceAllLiteralString(s, Email)
		s = replaceGroups(telURI, s, func(s string, m []int) string { return s[m[2]:m[3]] + ":" + Phone })
		s = phoneIntl.replace(s)
		s = phoneNANP.replace(s)
		s = idDigits.replace(s)
	}
	return s
}

// replaceGroups replaces every match with repl, which sees the submatch indexes.
func replaceGroups(re *regexp.Regexp, s string, repl func(s string, m []int) string) string {
	all := re.FindAllStringSubmatchIndex(s, -1)
	if len(all) == 0 {
		return s
	}
	var b strings.Builder
	last := 0
	for _, m := range all {
		b.WriteString(s[last:m[0]])
		b.WriteString(repl(s, m))
		last = m[1]
	}
	b.WriteString(s[last:])
	return b.String()
}

// lookRule is a pattern with a lookbehind on the character before group 1.
type lookRule struct {
	re *regexp.Regexp
	// before reports whether the character before the match allows it.
	before func(c byte) bool
	// needsBefore is a positive lookbehind: a match at the start of the text is rejected.
	needsBefore bool
	repl        func(s string, m []int) string
	// end is where the replaced span ends; nil means the end of group 1.
	end func(m []int) int
}

func (r lookRule) allowed(s string, at int) bool {
	if at == 0 {
		return !r.needsBefore
	}
	return r.before(s[at-1])
}

func (r lookRule) replace(s string) string {
	var b strings.Builder
	last, pos := 0, 0
	for pos <= len(s) {
		m := r.re.FindStringSubmatchIndex(s[pos:])
		if m == nil {
			break
		}
		for i := range m {
			if m[i] >= 0 {
				m[i] += pos
			}
		}
		start := m[2]
		if !r.allowed(s, start) {
			pos = start + 1
			continue
		}
		end := m[3]
		if r.end != nil {
			end = r.end(m)
		}
		b.WriteString(s[last:start])
		b.WriteString(r.repl(s, m))
		last, pos = end, end
		if end == start {
			pos++
		}
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// replaceOpaque masks long opaque strings that mix letters and digits. It matches the Kotlin
// pattern (?<![A-Za-z0-9+/_=-])(?!/)(?=…[0-9])(?=…[A-Za-z])[A-Za-z0-9+/_=-]{40,}: a whole
// run of those characters, at least 40 long, not starting with '/', with a digit and a letter.
func replaceOpaque(s string) string {
	return replaceGroups(opaqueRun, s, func(s string, m []int) string {
		run := s[m[0]:m[1]]
		if len(run) < 40 || run[0] == '/' || !strings.ContainsAny(run, "0123456789") ||
			!strings.ContainsFunc(run, func(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' }) {
			return run
		}
		return Secret
	})
}
