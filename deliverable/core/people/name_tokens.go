package people

import (
	"sort"
	"strings"
	"unicode"
)

// Person-name words for suggestions (people.md "Suggestions"): nameWords without the words that
// only annotate a name, with nickname forms folded together for the reordered-name pass.

// annotationWords annotate a name rather than name the person: a network or source, or a label.
var annotationWords = map[string]bool{
	"linkedin": true, "whatsapp": true, "facebook": true, "messenger": true, "instagram": true,
	"telegram": true, "signal": true, "gmail": true, "viber": true, "skype": true, "slack": true,
	"work": true, "home": true, "mobile": true, "cell": true, "office": true, "private": true,
	"personal": true, "business": true,
}

// personNameWords are a person name's comparable words: nameWords without annotation words. A
// name made only of annotation words keeps them, so it still has a name.
func personNameWords(name string) []string {
	words := nameWords(name)
	out := words[:0:0]
	for _, w := range words {
		if !annotationWords[w] {
			out = append(out, w)
		}
	}
	if len(out) == 0 {
		return words
	}
	return out
}

// nicknameGroups are forms of one given name. Each group folds to its first word. A word belongs
// to one group only.
var nicknameGroups = [][]string{
	// English
	{"ann", "anne", "annie"},
	{"robert", "bob", "bobby", "rob", "robbie"},
	{"william", "bill", "billy", "will", "willy"},
	{"michael", "mike", "mikey"},
	{"katherine", "catherine", "kate", "katie", "kathy", "cathy"},
	{"elizabeth", "liz", "lizzie", "beth", "betty"},
	{"james", "jim", "jimmy", "jamie"},
	{"thomas", "tom", "tommy"},
	{"david", "dave", "davey"},
	{"daniel", "dan", "danny"},
	{"joseph", "joe", "joey"},
	{"christopher", "chris"},
	{"alexander", "alex"},
	{"matthew", "matt"},
	{"nicholas", "nick", "nicky"},
	{"samuel", "sam", "sammy"},
	{"anthony", "tony"},
	{"jennifer", "jen", "jenny"},
	{"stephen", "steven", "steve"},
	{"benjamin", "ben", "benny"},
	{"andrew", "andy", "drew"},
	{"richard", "rick", "ricky", "dick"},
	{"edward", "eddie", "ted"},
	{"susan", "sue", "susie"},
	{"margaret", "maggie", "meg", "peggy"},
	{"patricia", "patty", "trish"},
	{"jonathan", "jon", "jonny"},
	{"timothy", "tim", "timmy"},
	// Slovak diminutives (accents are already folded)
	{"jan", "janko", "jano"},
	{"peter", "peto", "petko"},
	{"jozef", "jozo", "jozko"},
	{"michal", "miso", "misko"},
	{"martin", "mato", "matko"},
	{"tomas", "tomi", "tomasko"},
	{"juraj", "juro", "jurko"},
	{"stefan", "stevo", "stefko"},
	{"lukas", "luky", "lukasko"},
	{"zuzana", "zuza", "zuzka"},
	{"katarina", "katka"},
	{"maria", "majka", "marienka"},
	{"lucia", "lucka"},
	{"jana", "janka"},
	{"anna", "anka", "anicka"},
	{"alzbeta", "betka"},
	{"veronika", "verka"},
	{"michaela", "misa"},
}

var nicknameOf = func() map[string]string {
	m := map[string]string{}
	for _, g := range nicknameGroups {
		for _, w := range g {
			if _, dup := m[w]; dup {
				panic("nickname in two groups: " + w)
			}
			m[w] = g[0]
		}
	}
	return m
}()

// canonicalWord folds a nickname form to its group's first word.
func canonicalWord(w string) string {
	if c, ok := nicknameOf[w]; ok {
		return c
	}
	return w
}

// canonicalWords are a name's words with nickname forms folded, sorted and unique.
func canonicalWords(words []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, w := range words {
		if c := canonicalWord(w); !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	sort.Strings(out)
	return out
}

// tokenMatch is how two names share words in the reordered-name pass.
type tokenMatch struct {
	// shared are the canonical words both names have; fuzzy is a word pair one letter apart.
	shared []string
	fuzzy  [2]string
	// varied says a nickname form or a spelling made a word match.
	varied bool
	// pairs are the matched words as each name writes them, for the reason.
	pairs [][2]string
}

func (m tokenMatch) count() int {
	if m.fuzzy[0] != "" {
		return len(m.shared) + 1
	}
	return len(m.shared)
}

// matchTokens compares two names' words: shared canonical words, plus at most one pair of words of
// at least four letters one edit apart.
func matchTokens(a, b []string) tokenMatch {
	var m tokenMatch
	byCanon := map[string]string{}
	for _, w := range b {
		byCanon[canonicalWord(w)] = w
	}
	used := map[string]bool{}
	var restA []string
	for _, w := range a {
		c := canonicalWord(w)
		if bw, ok := byCanon[c]; ok && !used[c] {
			used[c] = true
			m.shared = append(m.shared, c)
			m.pairs = append(m.pairs, [2]string{w, bw})
			if bw != w {
				m.varied = true
			}
			continue
		}
		restA = append(restA, w)
	}
	var restB []string
	for _, w := range b {
		if !used[canonicalWord(w)] {
			restB = append(restB, w)
		}
	}
	for _, x := range restA {
		if len(x) < 4 {
			continue
		}
		for _, y := range restB {
			if len(y) >= 4 && editDistance(x, y, 1) <= 1 {
				m.fuzzy, m.varied = [2]string{x, y}, true
				m.pairs = append(m.pairs, [2]string{x, y})
				sort.Strings(m.shared)
				return m
			}
		}
	}
	sort.Strings(m.shared)
	return m
}

// tokenReason says why two names matched in the reordered-name pass.
func tokenReason(m tokenMatch) string {
	if m.varied {
		for _, p := range m.pairs {
			if p[0] != p[1] {
				return "Similar names: " + titleWord(p[0]) + " and " + titleWord(p[1])
			}
		}
	}
	words := make([]string, len(m.pairs))
	for i, p := range m.pairs {
		words[i] = titleWord(p[0])
	}
	return "Same names in a different order: " + strings.Join(words, ", ")
}

func titleWord(w string) string {
	r := []rune(w)
	if len(r) == 0 {
		return w
	}
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}
