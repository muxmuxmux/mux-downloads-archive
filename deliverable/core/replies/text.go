// Package replies is the learned suggested-reply model (suggested-replies.md): normalising and
// grouping the user's short sent replies, detecting their language and intent, the features of an
// incoming message, and the ranker that picks suggestions. It is pure: the store keeps the bank and
// the api package feeds it.
package replies

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Limits of an eligible reply (suggested-replies.md "The reply bank").
const (
	MaxRunes = 40
	MaxWords = 6
)

var (
	urlRE      = regexp.MustCompile(`(?i)(https?://|www\.|\b[a-z0-9-]+\.(com|org|net|sk|cz|io|me|eu|de|uk|app|ly)\b)`)
	emoticonRE = regexp.MustCompile(`^[:;=8xX][-o']?[)(DPpOo3/\\|*\]\[]+$`)
	laughRE    = regexp.MustCompile(`^(a?h[aeiou]){2,}h?$|^(x+d+)$|^(lo+l)+$`)
)

// Eligible reports whether a sent text may enter the reply bank: short, one line, and nothing that
// looks sensitive (digits, @, links).
func Eligible(text string) bool {
	t := strings.TrimSpace(text)
	if t == "" || strings.ContainsAny(t, "\n\r@") {
		return false
	}
	if utf8.RuneCountInString(t) > MaxRunes || len(strings.Fields(t)) > MaxWords {
		return false
	}
	for _, r := range t {
		if unicode.IsDigit(r) {
			return false
		}
	}
	if urlRE.MatchString(t) {
		return false
	}
	return Key(t) != ""
}

// isEmojiModifier is a rune that only varies an emoji: variation selectors, skin tones, the
// zero-width joiner and the keycap.
func isEmojiModifier(r rune) bool {
	return r == 0xFE0E || r == 0xFE0F || (r >= 0x1F3FB && r <= 0x1F3FF) || r == 0x200D || r == 0x20E3
}

// IsEmoji reports whether a rune is an emoji or pictograph.
func IsEmoji(r rune) bool {
	return (r >= 0x1F000 && r <= 0x1FAFF) || (r >= 0x2600 && r <= 0x27BF) || (r >= 0x2190 && r <= 0x21FF) ||
		(r >= 0x2B00 && r <= 0x2BFF) || r == 0x00A9 || r == 0x00AE || r == 0x203C || r == 0x2049 || r == 0x2122
}

// fold lowercases and strips diacritics ("Ďakujem" → "dakujem").
func fold(s string) string {
	var b strings.Builder
	for _, r := range norm.NFD.String(strings.ToLower(s)) {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		b.WriteRune(r)
	}
	return norm.NFC.String(b.String())
}

// Key is the normalised form of a text: case, whitespace, punctuation, emoji variants and
// diacritics ignored, repeated letters collapsed and laughter unified. "" for a text with nothing
// left.
func Key(text string) string {
	t := strings.TrimSpace(text)
	if emoticonRE.MatchString(t) {
		return strings.ToLower(t)
	}
	t = fold(t)
	var b strings.Builder
	var last rune = -1
	space := false
	for _, r := range t {
		switch {
		case isEmojiModifier(r):
			continue
		case unicode.IsSpace(r):
			space = b.Len() > 0
			continue
		case unicode.IsPunct(r):
			// Apostrophes join a word ("you're" is "youre"); other punctuation separates.
			if r != '\'' && r != '’' {
				space = b.Len() > 0
			}
			continue
		}
		if space {
			b.WriteRune(' ')
			last = ' '
			space = false
		}
		if r == last {
			continue
		}
		b.WriteRune(r)
		last = r
	}
	out := b.String()
	words := strings.Fields(out)
	for i, w := range words {
		if laughRE.MatchString(w) {
			words[i] = "haha"
		}
	}
	return strings.Join(words, " ")
}

// IsEmojiOnly reports whether a text holds only emoji (and spaces).
func IsEmojiOnly(text string) bool {
	seen := false
	for _, r := range text {
		switch {
		case unicode.IsSpace(r), isEmojiModifier(r):
		case IsEmoji(r):
			seen = true
		default:
			return false
		}
	}
	return seen
}

// Intent classes of a reply (suggested-replies.md "The reply bank").
const (
	IntentAffirmative = "affirmative"
	IntentNegative    = "negative"
	IntentAck         = "ack"
	IntentThanks      = "thanks"
	IntentWelcome     = "welcome"
	IntentGreeting    = "greeting"
	IntentFarewell    = "farewell"
	IntentApology     = "apology"
	IntentLaugh       = "laugh"
	IntentLove        = "love"
	IntentPraise      = "praise"
	IntentLater       = "later"
	IntentOnMyWay     = "onmyway"
	IntentUnsure      = "unsure"
	IntentEmoji       = "emoji"
	IntentOther       = "other"
)

// synonymSet is one group of the shipped synonym list: its forms, intent and language.
type synonymSet struct {
	intent, lang string
	forms        []string
}

// synonymSets is kept small and generic, in English and Slovak (suggested-replies.md). The first
// form names the group.
var synonymSets = []synonymSet{
	{IntentAck, "", []string{"ok", "okay", "k", "kk", "okey", "oki", "okie", "okej", "oukej", "okidoki"}},
	{IntentAck, "", []string{"👍", "👌"}},
	{IntentAffirmative, "en", []string{"yes", "yeah", "yep", "yup", "ya", "yea", "ye"}},
	{IntentAffirmative, "sk", []string{"áno", "hej", "jj", "jo", "ano"}},
	{IntentAffirmative, "sk", []string{"jasné", "jasne", "jasnačka", "jasnacka"}},
	{IntentNegative, "en", []string{"nope", "nah"}},
	// "no" is also a Slovak "yeah": as a reply it counts as English.
	{IntentNegative, "en", []string{"no"}},
	{IntentNegative, "sk", []string{"nie", "ne", "nee"}},
	{IntentThanks, "en", []string{"thanks", "thx", "thank you", "ty", "thank u", "tnx", "thanx", "thank you so much", "thanks a lot", "many thanks"}},
	{IntentThanks, "sk", []string{"ďakujem", "dík", "díky", "diky", "vďaka", "dakujeme", "ďakujeme", "dakujem pekne", "ďakujem pekne", "dikes", "dikec", "dakx", "dakujem velmi pekne"}},
	{IntentWelcome, "en", []string{"you're welcome", "np", "no problem", "no worries", "yw", "anytime", "no prob"}},
	{IntentWelcome, "sk", []string{"nemáš za čo", "nz", "rado sa stalo", "nemate za co", "nemáte za čo"}},
	{IntentGreeting, "en", []string{"hi", "hey", "hello", "heya", "hey there", "hiya"}},
	{IntentGreeting, "sk", []string{"ahoj", "čau", "čaw", "ahojte", "nazdar", "čauko", "cauky", "ahojky"}},
	{IntentGreeting, "sk", []string{"zdravím", "dobrý deň", "dobry den"}},
	{IntentGreeting, "en", []string{"good morning", "morning", "gm"}},
	{IntentGreeting, "sk", []string{"dobré ráno", "dobre rano"}},
	{IntentFarewell, "en", []string{"good night", "gn", "night", "nite", "goodnight", "night night"}},
	{IntentFarewell, "sk", []string{"dobrú noc", "dobrou noc", "dobrej noci"}},
	{IntentFarewell, "en", []string{"bye", "bye bye", "cya", "see you", "see ya", "see you later", "later"}},
	{IntentFarewell, "sk", []string{"maj sa", "majte sa", "maj sa pekne", "zatiaľ", "zatial"}},
	{IntentLaugh, "", []string{"haha", "lol", "lmao", "xd", "hehe", "rofl"}},
	{IntentLaugh, "", []string{"😂", "🤣", "😆"}},
	{IntentLove, "", []string{"❤", "🧡", "💛", "💚", "💙", "💜", "🖤", "🤍", "🤎", "♥", "😍", "🥰"}},
	{IntentApology, "en", []string{"sorry", "sry", "soz", "my bad", "sorry about that"}},
	{IntentApology, "sk", []string{"prepáč", "prepac", "sorráč", "sorki", "prepáčte"}},
	{IntentLater, "en", []string{"talk later", "ttyl", "talk to you later", "talk soon"}},
	{IntentLater, "sk", []string{"ozvem sa", "ozvem sa neskôr", "ozvem sa potom", "napíšem neskôr", "napisem neskor", "neskôr", "potom"}},
	{IntentOnMyWay, "en", []string{"on my way", "omw", "on the way", "coming", "be right there"}},
	{IntentOnMyWay, "sk", []string{"už idem", "idem", "som na ceste", "na ceste", "uz idem", "letím", "letim"}},
	{IntentUnsure, "en", []string{"idk", "i don't know", "dunno", "not sure", "no idea"}},
	{IntentUnsure, "sk", []string{"neviem", "netuším", "netusim", "neviem neviem", "ktovie"}},
	{IntentUnsure, "", []string{"hm", "hmm", "hmmm", "🤔"}},
}

// synonyms maps a key to its group's name, intent and language.
var synonyms = func() map[string]synonymSet {
	m := map[string]synonymSet{}
	for _, s := range synonymSets {
		name := Key(s.forms[0])
		for _, f := range s.forms {
			k := Key(f)
			if _, dup := m[k]; dup {
				continue
			}
			m[k] = synonymSet{intent: s.intent, lang: s.lang, forms: []string{name}}
		}
	}
	return m
}()

// Canonical is the group name of a key: its synonym set's first form, or the key itself.
func Canonical(key string) string {
	if s, ok := synonyms[key]; ok {
		return s.forms[0]
	}
	return key
}

// IsSynonym reports whether a key is in the shipped synonym list.
func IsSynonym(key string) bool {
	_, ok := synonyms[key]
	return ok
}

type intentRule struct {
	intent string
	prefix []string // the key starts with one of these words or phrases
	sub    []string // or contains one of these
}

// intentRules classify a reply outside the synonym list, in order.
var intentRules = []intentRule{
	{IntentThanks, nil, []string{"thank", "thx", "dakuj", "vdak", "dik"}},
	{IntentWelcome, []string{"youre welcome", "no problem", "nemas za co"}, nil},
	{IntentApology, []string{"sorry", "sory", "prepac", "ospravedl"}, nil},
	{IntentNegative, []string{"no", "nope", "nah", "nie", "not", "never", "ani nie", "asi nie", "uz nie", "este nie", "i cant", "cant", "nemozem", "nestihnem"}, nil},
	{IntentAffirmative, []string{"yes", "yeah", "yep", "sure", "of course", "definitely", "absolutely", "ano", "jasne", "hej", "urcite", "samozrejme", "jj", "jasnacka", "presne", "exactly", "i can", "mozem", "pridem", "stihnem", "sounds good", "deal"}, nil},
	{IntentGreeting, []string{"hi", "hey", "hello", "ahoj", "cau", "dobre rano", "dobry den", "good morning", "zdravim", "servus"}, nil},
	{IntentFarewell, []string{"good night", "dobru noc", "bye", "maj sa", "see you", "dovi"}, nil},
	{IntentLater, []string{"later", "talk later", "neskor", "potom", "ozvem", "napisem"}, nil},
	{IntentOnMyWay, []string{"on my way", "omw", "idem", "som na ceste", "coming"}, nil},
	{IntentUnsure, []string{"idk", "maybe", "mozno", "neviem", "not sure", "perhaps", "uvidime", "we'll see"}, nil},
	{IntentAck, []string{"ok", "okay", "alright", "got it", "fine", "noted", "understood", "dobre", "v poriadku", "rozumiem", "beriem", "platí", "plati", "fajn", "chapem"}, nil},
	{IntentLaugh, []string{"haha", "lol"}, nil},
	{IntentLove, []string{"love", "lubim", "miluj"}, nil},
	{IntentPraise, []string{"nice", "super", "great", "cool", "awesome", "wow", "pekn", "parad", "kras", "top", "perfekt", "perfect", "amazing", "skvel", "bomba", "hustr", "fantast"}, nil},
}

// keyedRules are intentRules with their phrases normalised like keys.
var keyedRules = func() []intentRule {
	out := make([]intentRule, len(intentRules))
	for i, r := range intentRules {
		out[i].intent = r.intent
		for _, p := range r.prefix {
			out[i].prefix = append(out[i].prefix, Key(p))
		}
		for _, p := range r.sub {
			out[i].sub = append(out[i].sub, Key(p))
		}
	}
	return out
}()

func hasWordPrefix(key, p string) bool {
	return key == p || strings.HasPrefix(key, p+" ")
}

// IntentOf classifies a reply by its key (and its text, for emoji).
func IntentOf(key, text string) string {
	if s, ok := synonyms[key]; ok {
		return s.intent
	}
	if IsEmojiOnly(text) {
		for _, r := range text {
			switch r {
			case '❤', '♥', 0x1F9E1, 0x1F49B, 0x1F49A, 0x1F499, 0x1F49C, 0x1F5A4, 0x1F90D, 0x1F90E, 0x1F60D, 0x1F970, 0x1F618:
				return IntentLove
			case 0x1F602, 0x1F923, 0x1F606:
				return IntentLaugh
			case 0x1F44D, 0x1F44C:
				return IntentAck
			case 0x1F64F:
				return IntentThanks
			}
		}
		return IntentEmoji
	}
	for _, r := range keyedRules {
		for _, p := range r.prefix {
			if hasWordPrefix(key, p) {
				return r.intent
			}
		}
		for _, s := range r.sub {
			if strings.Contains(key, s) {
				return r.intent
			}
		}
	}
	return IntentOther
}

// LangOfSynonym is the language the synonym list gives a key, or "" when it gives none.
func LangOfSynonym(key string) (string, bool) {
	s, ok := synonyms[key]
	if !ok {
		return "", false
	}
	return s.lang, true
}

// levenshtein is the edit distance between two strings, by runes, giving up past max.
func levenshtein(a, b string, max int) int {
	ra, rb := []rune(a), []rune(b)
	if d := len(ra) - len(rb); d > max || -d > max {
		return max + 1
	}
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		best := cur[0]
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
			best = min(best, cur[j])
		}
		if best > max {
			return max + 1
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}

// maxDistance is how many edits may separate two forms of one group: none below 5 letters, one
// from 5, two from 9.
func maxDistance(a, b string) int {
	n := min(utf8.RuneCountInString(a), utf8.RuneCountInString(b))
	switch {
	case n >= 9:
		return 2
	case n >= 5:
		return 1
	}
	return 0
}

// Close reports whether two group names are close variants by edit distance. Synonym-list groups
// and emoji never merge by distance.
func Close(a, b string) bool {
	if a == b {
		return true
	}
	if IsSynonym(a) || IsSynonym(b) || IsEmojiOnly(a) || IsEmojiOnly(b) {
		return false
	}
	m := maxDistance(a, b)
	if m == 0 {
		return false
	}
	// "not ok" and "ok" differ by a word: different meaning, not a variant.
	if len(strings.Fields(a)) != len(strings.Fields(b)) {
		return false
	}
	return levenshtein(a, b, m) <= m
}

// Grouper assigns keys to group names, joining a key to an existing close group.
type Grouper struct {
	names map[string]bool
	byLen map[int][]string
}

// NewGrouper starts from the existing group names.
func NewGrouper(names []string) *Grouper {
	g := &Grouper{names: map[string]bool{}, byLen: map[int][]string{}}
	for _, n := range names {
		g.Add(n)
	}
	return g
}

// Add records a group name.
func (g *Grouper) Add(name string) {
	if g.names[name] {
		return
	}
	g.names[name] = true
	n := utf8.RuneCountInString(name)
	g.byLen[n] = append(g.byLen[n], name)
}

// Assign names the group of a key: its synonym set, an existing group it equals or is close to,
// or a new group of its own. It reports whether the group is new.
func (g *Grouper) Assign(key string) (string, bool) {
	name := Canonical(key)
	if g.names[name] {
		return name, false
	}
	if !IsSynonym(key) {
		n := utf8.RuneCountInString(name)
		for d := 0; d <= 2; d++ {
			for _, l := range []int{n - d, n + d} {
				for _, other := range g.byLen[l] {
					if Close(name, other) {
						return other, false
					}
				}
				if d == 0 {
					break
				}
			}
		}
	}
	g.Add(name)
	return name, true
}
