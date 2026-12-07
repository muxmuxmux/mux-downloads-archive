package replies

import (
	"regexp"
	"strings"
	"time"
)

// Incoming is what the model sees of a message someone sent (suggested-replies.md "The decision
// model"). Its text is read for features and never stored.
type Incoming struct {
	Text string
	// MsgType is the Matrix msgtype ("m.text", "m.image", …) or "m.sticker".
	MsgType string
	// Reaction is set when their latest message is a reaction to the user's message.
	Reaction bool
	// TS is when it arrived, in the phone's time zone.
	TS time.Time
	// SinceMyLast is the time since the user's own last message in the conversation; 0 for none.
	SinceMyLast time.Duration
	// Lang is the conversation's language, or "".
	Lang string
	// NativeID names the message, for the shown notes; "" for a typed one (Try a message).
	NativeID string
}

// Feature names (also the keys of the learned counts).
const (
	FQuestion = "q"
	FYesNo    = "yn"
	FOpen     = "wh"
	FNoQ      = "noq"
	FGreet    = "greet"
	FThanks   = "thanks"
	FSorry    = "sorry"
	FTime     = "time"
	FOnMyWay  = "omw"
	FLate     = "late"
	FPhoto    = "photo"
	FFile     = "file"
	FLocation = "loc"
	FReaction = "react"
	FShort    = "short"
	FLong     = "long"
	FLink     = "link"
)

func keyed(words ...string) []string {
	out := make([]string, len(words))
	for i, w := range words {
		out[i] = Key(w)
	}
	return out
}

var (
	whWords = keyed("what", "when", "where", "who", "why", "how", "which", "whose", "whats", "wheres", "hows",
		"čo", "kedy", "kde", "kto", "prečo", "ako", "koľko", "aký", "aká", "aké", "akú", "kam", "odkiaľ", "kadiaľ", "čí", "načo",
		"was", "wann", "wo", "wer", "warum", "wie")
	ynStarts = keyed("are", "is", "do", "does", "did", "can", "could", "will", "would", "should", "have", "has", "shall", "want",
		"wanna", "u", "you", "r", "may", "am", "were", "was", "any", "anyone", "isn't", "aren't", "don't", "didn't", "won't",
		"ideš", "máš", "môžeš", "prídeš", "budeš", "chceš", "si", "stihneš", "vieš", "nemáš", "nechceš", "nejdeš", "pôjdeš",
		"môžem", "mám", "ideme", "pôjdeme", "dáme", "dáš", "smiem", "je", "sú", "bol", "bola", "bude", "máte", "idete", "či", "hej",
		"fakt", "naozaj", "ok", "okay", "takže", "tak")
	greetWords = keyed("hi", "hey", "hello", "heya", "ahoj", "čau", "čaw", "ahojte", "nazdar", "servus", "zdravím", "good morning",
		"dobré ráno", "dobrý deň", "dobry vecer", "dobrý večer", "morning", "yo", "hallo")
	thanksWords = keyed("thanks", "thank", "thx", "ďakujem", "dakujem", "ďakujeme", "dík", "díky", "diky", "vďaka", "vdaka",
		"danke", "dikes", "dakx")
	sorryWords = keyed("sorry", "sry", "apologies", "apologize", "prepáč", "prepac", "prepáčte", "sorráč", "sorki",
		"ospravedlňujem", "my bad", "pardon")
	timeWords = keyed("today", "tomorrow", "tonight", "yesterday", "morning", "evening", "afternoon", "weekend", "monday", "tuesday",
		"wednesday", "thursday", "friday", "saturday", "sunday", "later", "soon", "minutes", "min", "hour", "hours", "pm", "am",
		"dnes", "zajtra", "dnes večer", "večer", "ráno", "poobede", "víkend", "pondelok", "utorok", "streda", "štvrtok", "piatok",
		"sobota", "nedeľa", "hodín", "hodiny", "hodinu", "minút", "o chvíľu", "neskôr", "potom", "kedy", "when", "time", "čas")
	omwWords  = keyed("on my way", "omw", "on the way", "som na ceste", "už idem", "idem už", "už som na ceste", "be right there", "heading over")
	lateWords = keyed("late", "running late", "delayed", "delay", "meškám", "meskam", "mešká", "neskoro", "zdržím", "zdrzim", "nestíham", "nestiham")
	clockRE   = regexp.MustCompile(`\b\d{1,2}([:.]\d{2})?\s*(h|hod|pm|am)?\b`)
)

// containsPhrase reports whether key holds one of the phrases as whole words.
func containsPhrase(key string, phrases []string) bool {
	padded := " " + key + " "
	for _, p := range phrases {
		if p != "" && strings.Contains(padded, " "+p+" ") {
			return true
		}
	}
	return false
}

// Features lists the features of an incoming message: its kind, question shape, topic words,
// language, time of day and the time since the user's last reply.
func (in Incoming) Features() []string {
	var f []string
	switch in.MsgType {
	case "m.image", "m.video", "m.sticker":
		f = append(f, FPhoto)
	case "m.file", "m.audio":
		f = append(f, FFile)
	case "m.location":
		f = append(f, FLocation)
	}
	if in.Reaction {
		f = append(f, FReaction)
	}
	text := strings.TrimSpace(in.Text)
	if text != "" && (in.MsgType == "" || in.MsgType == "m.text" || in.MsgType == "m.notice" || in.MsgType == "m.emote") {
		key := Key(text)
		words := strings.Fields(key)
		question := strings.Contains(text, "?")
		first := ""
		if len(words) > 0 {
			first = words[0]
		}
		open := containsPhrase(first, whWords) || (len(words) > 1 && containsPhrase(words[1], whWords) && question)
		if open && !question && len(words) >= 2 {
			question = true
		}
		if question {
			f = append(f, FQuestion)
			if open {
				f = append(f, FOpen)
			} else if containsPhrase(first, ynStarts) || len(words) <= 6 {
				f = append(f, FYesNo)
			}
		} else {
			f = append(f, FNoQ)
		}
		switch n := len(strings.Fields(text)); {
		case n > 12 || len([]rune(text)) > 80:
			f = append(f, FLong)
		case n <= 3:
			f = append(f, FShort)
		}
		if urlRE.MatchString(text) {
			f = append(f, FLink)
		}
		if containsPhrase(key, greetWords) {
			f = append(f, FGreet)
		}
		if containsPhrase(key, thanksWords) {
			f = append(f, FThanks)
		}
		if containsPhrase(key, sorryWords) {
			f = append(f, FSorry)
		}
		if containsPhrase(key, timeWords) || clockRE.MatchString(text) {
			f = append(f, FTime)
		}
		if containsPhrase(key, omwWords) {
			f = append(f, FOnMyWay)
		}
		if containsPhrase(key, lateWords) {
			f = append(f, FLate)
		}
	}
	if in.Lang != "" {
		f = append(f, "lang:"+in.Lang)
	}
	if !in.TS.IsZero() {
		f = append(f, "tod:"+timeOfDay(in.TS.Hour()))
	}
	switch {
	case in.SinceMyLast <= 0:
	case in.SinceMyLast < time.Hour:
		f = append(f, "gap:recent")
	case in.SinceMyLast < 24*time.Hour:
		f = append(f, "gap:today")
	default:
		f = append(f, "gap:long")
	}
	return f
}

func timeOfDay(h int) string {
	switch {
	case h >= 5 && h < 11:
		return "morning"
	case h >= 11 && h < 17:
		return "day"
	case h >= 17 && h < 22:
		return "evening"
	}
	return "night"
}
