package links

import "strings"

// confusables maps the common lookalikes of Latin letters and digits to them: a subset of Unicode's
// confusables data (UTS #39, confusables.txt) covering Cyrillic, Greek, Armenian,
// Latin variants and fullwidth forms, the ones homograph domains use (links.md "Suspicious links").
var confusables = map[rune]string{
	// Cyrillic
	'а': "a", 'с': "c", 'ԁ': "d", 'е': "e", 'ҽ': "e", 'ɡ': "g", 'һ': "h", 'і': "i", 'ӏ': "l",
	'ј': "j", 'к': "k", 'о': "o", 'р': "p", 'ԛ': "q", 'ѕ': "s",
	'у': "y", 'ү': "y", 'х': "x", 'ԝ': "w", 'ѵ': "v", 'ё': "e", 'ї': "i",
	// Greek
	'α': "a", 'ε': "e", 'η': "n", 'ι': "i", 'κ': "k", 'ν': "v", 'ο': "o", 'ρ': "p",
	'τ': "t", 'υ': "u", 'χ': "x", 'ω': "w", 'ϲ': "c", 'ϳ': "j", 'ϐ': "b",
	// Armenian
	'օ': "o", 'ս': "u", 'ց': "g", 'հ': "h", 'ո': "n", 'ք': "p", 'զ': "q", 'ա': "w",
	// Latin variants
	'ı': "i", 'ɩ': "i", 'ł': "l", 'ɑ': "a", 'ƅ': "b", 'ɗ': "d", 'ꮃ': "w", 'ʋ': "u",
	'ⅰ': "i", 'ⅼ': "l", 'ⅽ': "c", 'ⅾ': "d", 'ⅿ': "m",
	// ASCII lookalikes
	'0': "o", '1': "l", '|': "l",
}

// skeleton is a host's confusable skeleton: lowercased, fullwidth forms folded, each lookalike
// replaced by the Latin letter it imitates, and "rn" read as "m" and "vv" as "w". Two hosts with the
// same skeleton look alike.
func skeleton(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if r >= 0xFF01 && r <= 0xFF5E { // fullwidth ASCII
			r = r - 0xFF01 + '!'
		}
		if m, ok := confusables[r]; ok {
			b.WriteString(m)
		} else {
			b.WriteRune(r)
		}
	}
	out := b.String()
	out = strings.ReplaceAll(out, "rn", "m")
	out = strings.ReplaceAll(out, "vv", "w")
	return out
}
