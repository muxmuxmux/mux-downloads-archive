package otp

import (
	"regexp"
	"unicode"
	"unicode/utf8"
)

// Some multipart emails join a numeric code to the next sentence in the plain-text part.
// The digits still have to pass the usual detector in the separately rendered HTML text.
var joinedCode = regexp.MustCompile(`: *([0-9]{4,8})\p{Lu}\p{Ll}`)

// ConfirmEmailAlternative accepts a code only if both parts show the same digits at a code label.
// readVisible returns just the visible text from the cached, local HTML alternative.
func ConfirmEmailAlternative(in Input, readVisible func() string) (string, *Code) {
	if !IsEmail(in) {
		return "", nil
	}
	body := firstRunes(normalize(in.Text), emailReach)
	matches := joinedCode.FindAllStringSubmatchIndex(body, -1)
	if len(matches) == 0 {
		return "", nil
	}
	orig := []rune(body)
	folded := foldRunes(orig)
	if CalendarMail(in) || meeting(fold(normalize(in.Subject))+"\n"+string(folded)) {
		return "", nil
	}
	keywords := findKeywords(folded)
	notCodes, _ := trackingNumbers(in, normalize(in.Subject)+"\n"+body)
	digits := map[string]bool{}
	for _, m := range matches {
		end := utf8.RuneCountInString(body[:m[0]])
		for end > 0 && unicode.IsSpace(folded[end-1]) && folded[end-1] != '\n' {
			end--
		}
		for _, k := range keywords {
			if k.end != end || weakKeyword(folded, k) {
				continue
			}
			start := utf8.RuneCountInString(body[:m[2]])
			value := body[m[2]:m[3]]
			c := &candidate{value: value, span: span{start, start + len(value)}}
			if !notCodes[value] && !rejected(c, orig, folded, keywords) {
				digits[value] = true
			}
			break
		}
	}
	if len(digits) == 0 {
		return "", nil
	}
	in.Text = readVisible()
	if in.Text == "" {
		return "", nil
	}
	code := Detect(in)
	if code == nil || !digits[code.Value] {
		return "", nil
	}
	return in.Text, code
}
