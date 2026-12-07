package people

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// NameMatch rates a folded display name against a folded query.
type NameMatch int

const (
	NameNoMatch NameMatch = iota
	NameSubstring
	NameTypo
	NameWordPrefix
	NamePrefix
	NameExact
)

const (
	minTypoWord  = 4
	twoTyposFrom = 8
	maxTypoWord  = 64
)

type foldedNameQuery struct {
	text      string
	terms     []string
	allowTypo bool
}

func newFoldedNameQuery(query string) foldedNameQuery {
	terms := searchNameWords(query)
	allowTypo := false
	if isNameText(query) {
		for _, term := range terms {
			if utf8.RuneCountInString(term) >= minTypoWord {
				allowTypo = true
				break
			}
		}
	}
	return foldedNameQuery{query, terms, allowTypo}
}

// MatchFoldedName rates two strings already normalized with Fold. Typo matching is
// limited to name-shaped text so addresses and provider identifiers remain literal.
func MatchFoldedName(name, query string) NameMatch {
	return newFoldedNameQuery(query).match(name)
}

// MatchFoldedTitle also matches joined title words, starting at a word boundary.
// It keeps numeric title parts literal and never expands identifier-like queries.
func MatchFoldedTitle(title, query string) NameMatch {
	if !titleSearchText(title) || !titleSearchText(query) {
		return literalPersonMatch(title, query)
	}
	grade := MatchFoldedName(title, query)
	if grade >= NameWordPrefix {
		return grade
	}
	words := searchNameWords(title)
	terms := searchNameWords(query)
	joined := strings.Join(words, "")
	compactedQuery := strings.Join(terms, "")
	var suffixes []string
	for offset, i := 0, 0; i < len(words); i++ {
		suffixes = append(suffixes, joined[offset:])
		offset += len(words[i])
	}
	if match := matchJoinedTitleTerm(compactedQuery, suffixes); match >= NameWordPrefix {
		return match
	} else {
		grade = max(grade, match)
	}
	if len(terms) > 1 {
		// A title can contain other words, including numbers, between compact query terms.
		all := NameWordPrefix
		for _, term := range terms {
			all = min(all, matchJoinedTitleTerm(term, suffixes))
			if all == NameNoMatch {
				break
			}
		}
		grade = max(grade, all)
	}
	return grade
}

func titleSearchText(s string) bool {
	if len(s) == 0 || len(s) > 512 || strings.ContainsAny(s, "@:/\\+#*%?") {
		return false
	}
	return strings.ContainsFunc(s, unicode.IsLetter)
}

func matchJoinedTitleTerm(term string, suffixes []string) NameMatch {
	grade := NameNoMatch
	allowTypo := !strings.ContainsFunc(term, unicode.IsNumber)
	for _, suffix := range suffixes {
		if strings.HasPrefix(suffix, term) {
			return NameWordPrefix
		}
		if !allowTypo || grade == NameTypo {
			continue
		}
		if at := strings.IndexFunc(suffix, unicode.IsNumber); at >= 0 {
			suffix = suffix[:at]
		}
		if typoJoinedTitlePrefix(term, suffix) {
			grade = NameTypo
		}
	}
	return grade
}

func typoJoinedTitlePrefix(term, suffix string) bool {
	n := utf8.RuneCountInString(term)
	if n < minTypoWord || n > maxTypoWord {
		return false
	}
	maxEdits := allowedTypoEdits(n)
	word := []rune(suffix)
	for width := min(n+maxEdits, len(word), maxTypoWord); width >= n-maxEdits; width-- {
		if editDistance(term, string(word[:width]), maxEdits) <= maxEdits {
			return true
		}
	}
	return false
}

func (q foldedNameQuery) match(name string) NameMatch {
	if q.text == "" || name == "" {
		return NameNoMatch
	}
	if name == q.text {
		return NameExact
	}
	if strings.HasPrefix(name, q.text) {
		return NamePrefix
	}
	if len(q.terms) == 0 {
		return NameNoMatch
	}
	words := searchNameWords(name)
	allowTypo := q.allowTypo && isNameText(name)
	usedTypo := false
	for _, term := range q.terms {
		prefix := false
		for _, word := range words {
			if strings.HasPrefix(word, term) {
				prefix = true
				break
			}
		}
		if prefix {
			continue
		}
		typo := false
		if allowTypo {
			for _, word := range words {
				if typoNamePrefix(term, word) {
					typo = true
					break
				}
			}
		}
		if !typo {
			if strings.Contains(name, q.text) {
				return NameSubstring
			}
			return NameNoMatch
		}
		usedTypo = true
	}
	if usedTypo {
		return NameTypo
	}
	return NameWordPrefix
}

func searchNameWords(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
}

func isNameText(s string) bool {
	if len(s) == 0 || len(s) > 512 {
		return false
	}
	for _, r := range s {
		switch {
		case unicode.IsLetter(r), unicode.IsSpace(r):
		case r == '\'' || r == '’' || r == 'ʼ' || r == '-':
		default:
			return false
		}
	}
	return true
}

// A typo while still typing may match the same-length start of the word.
func typoNamePrefix(term, word string) bool {
	n := utf8.RuneCountInString(term)
	if n < minTypoWord || n > maxTypoWord {
		return false
	}
	maxEdits := allowedTypoEdits(n)
	width := utf8.RuneCountInString(word)
	if width <= maxTypoWord && editDistance(term, word, maxEdits) <= maxEdits {
		return true
	}
	if width > n {
		i := 0
		for offset := range word {
			if i == n {
				return editDistance(term, word[:offset], maxEdits) <= maxEdits
			}
			i++
		}
	}
	return false
}

func allowedTypoEdits(n int) int {
	if n >= twoTyposFrom {
		return 2
	}
	return 1
}

// editDistance is the Damerau–Levenshtein (optimal string alignment) distance of a and b, or max+1
// as soon as it must exceed max.
func editDistance(a, b string, max int) int {
	ar, br := []rune(a), []rune(b)
	if len(ar) > maxTypoWord || len(br) > maxTypoWord {
		return max + 1
	}
	if d := len(ar) - len(br); d > max || -d > max {
		return max + 1
	}
	var rows [3][maxTypoWord + 1]int
	prev2, prev, cur := rows[0][:len(br)+1], rows[1][:len(br)+1], rows[2][:len(br)+1]
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ar); i++ {
		cur[0] = i
		rowMin := cur[0]
		for j := 1; j <= len(br); j++ {
			cost := 1
			if ar[i-1] == br[j-1] {
				cost = 0
			}
			v := min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
			if i > 1 && j > 1 && ar[i-1] == br[j-2] && ar[i-2] == br[j-1] {
				v = min(v, prev2[j-2]+1)
			}
			cur[j] = v
			rowMin = min(rowMin, v)
		}
		if rowMin > max {
			return max + 1
		}
		prev2, prev, cur = prev, cur, prev2
	}
	return prev[len(br)]
}
