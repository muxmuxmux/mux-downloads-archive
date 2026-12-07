package replies

import (
	"strings"
	"unicode"
)

// Cheap language detection for short texts (suggested-replies.md "The reply bank"): letters only
// some languages use, and a short list of distinctive words per language. "" when nothing decides.

var langWords = map[string][]string{
	"sk": {"ano", "nie", "dobre", "jasne", "ahoj", "cau", "dakujem", "dik", "diky", "vdaka", "prosim", "idem", "mam", "som", "uz",
		"este", "tak", "neviem", "jj", "hej", "pekne", "dobru", "noc", "rano", "zajtra", "dnes", "kedy", "kde", "co", "ako", "preco",
		"budem", "mozem", "vies", "nevadi", "presne", "ved", "teda", "aj", "ja", "ty", "sa", "si", "ze", "mi", "ti", "ma", "ta",
		"nemam", "nemas", "pridem", "pockaj", "lubim", "neskor", "potom", "ozvem", "vecer", "fajn", "jasnacka", "urcite",
		"prepac", "rozumiem", "dobry", "den", "zdravim", "ahojte", "nazdar", "ide", "ides", "mas", "bude", "chces",
		"chcem", "nemozem", "nestihnem", "stihnem", "velmi", "len", "alebo", "ani", "mozno", "kto", "kolko", "trochu"},
	"cs": {"dekuji", "dekuju", "jo", "jasne", "dobre", "ne", "nevim", "jsem", "jsi", "taky", "ted", "uz", "jdu", "zitra", "dneska",
		"proc", "kdy", "kde", "co", "jak", "mam", "muzu", "neni", "fakt", "diky", "ahoj", "cau"},
	"en": {"yes", "yeah", "yep", "the", "you", "i", "is", "are", "thanks", "thank", "okay", "sure", "sorry", "good", "great", "nice",
		"cool", "love", "see", "later", "sounds", "will", "what", "when", "where", "how", "why", "can", "do", "did", "it", "me", "my",
		"we", "on", "in", "at", "of", "for", "with", "not", "just", "omw", "np", "ty", "thx", "morning", "night", "hello", "hi", "hey",
		"bye", "welcome", "problem", "worries", "way", "coming", "home", "time", "today", "tomorrow", "tonight", "be", "have", "that",
		"this", "too", "yup", "nope", "nah", "maybe", "idk", "dont", "know", "im", "its", "awesome", "perfect", "right", "there",
		"go", "get", "your", "lol", "all", "will", "would", "could", "should", "was", "were", "and", "but", "so"},
	"de": {"ja", "nein", "danke", "gut", "bitte", "ich", "du", "und", "nicht", "das", "ist", "hallo", "tschuss", "genau", "klar",
		"morgen", "heute", "schon", "auch", "noch", "mal", "doch"},
}

// langIndex maps a folded word to the languages that use it.
var langIndex = func() map[string][]string {
	m := map[string][]string{}
	for l, ws := range langWords {
		for _, w := range ws {
			m[w] = append(m[w], l)
		}
	}
	return m
}()

// DetectLang guesses the language of a short text: "sk", "cs", "en", "de", "ru", "uk", "mn" or "".
func DetectLang(text string) string {
	score := map[string]float64{}
	cyr := 0
	for _, r := range strings.ToLower(text) {
		switch {
		case strings.ContainsRune("ľĺŕôäď", r):
			score["sk"] += 3
		case strings.ContainsRune("ěřů", r):
			score["cs"] += 3
		case strings.ContainsRune("čšžťňýáíéú", r):
			score["sk"] += 1
			score["cs"] += 1
		case strings.ContainsRune("öüß", r):
			score["de"] += 2
		case strings.ContainsRune("өү", r):
			score["mn"] += 5
		case strings.ContainsRune("іїєґ", r):
			score["uk"] += 5
		case unicode.Is(unicode.Cyrillic, r):
			cyr++
		}
	}
	if cyr > 0 {
		best, bs := "ru", 0.0
		for _, l := range []string{"mn", "uk"} {
			if score[l] > bs {
				best, bs = l, score[l]
			}
		}
		return best
	}
	for _, w := range strings.FieldsFunc(fold(text), func(r rune) bool { return !unicode.IsLetter(r) && r != '\'' }) {
		w = strings.ReplaceAll(w, "'", "")
		langs := langIndex[w]
		for _, l := range langs {
			// A word several languages share counts less.
			score[l] += 1 / float64(len(langs))
		}
	}
	// Slovak wins a tie with Czech: the two share most short words.
	if score["sk"] > 0 && score["sk"] == score["cs"] {
		score["sk"] += 0.01
	}
	best, bs, tie := "", 0.0, false
	for _, l := range []string{"sk", "cs", "en", "de"} {
		switch {
		case score[l] > bs:
			best, bs, tie = l, score[l], false
		case score[l] == bs && bs > 0:
			tie = true
		}
	}
	if tie || bs < 0.5 {
		return ""
	}
	return best
}

// SameLang reports whether a reply in language reply fits a conversation in language conv. A reply
// with no language fits any; Czech and Slovak count as one.
func SameLang(reply, conv string) bool {
	if reply == "" || conv == "" || reply == conv {
		return true
	}
	return (reply == "sk" && conv == "cs") || (reply == "cs" && conv == "sk")
}

// MajorityLang is the most common non-empty language of several texts, or "".
func MajorityLang(texts []string) string {
	count := map[string]int{}
	for _, t := range texts {
		if l := DetectLang(t); l != "" {
			if l == "cs" {
				l = "sk"
			}
			count[l]++
		}
	}
	best, bn := "", 0
	for _, l := range []string{"sk", "en", "de", "ru", "uk", "mn"} {
		if count[l] > bn {
			best, bn = l, count[l]
		}
	}
	return best
}
