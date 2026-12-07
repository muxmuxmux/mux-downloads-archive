package replies

import "time"

// Msg is one chat message or reaction of a conversation, as the bank reads history.
type Msg struct {
	NativeID string
	FromMe   bool
	TS       time.Time
	Text     string
	MsgType  string
	Reaction bool
}

// ConvLang is a conversation's language: the most common detected language of its last 20
// messages (oldest first in msgs).
func ConvLang(msgs []Msg) string {
	langs := make([]string, len(msgs))
	for i, m := range msgs {
		langs[i] = msgLang(m)
	}
	return majorityOf(langs, len(msgs))
}

// msgLang is a message's detected language ("-" for one that is not text).
func msgLang(m Msg) string {
	if m.Reaction || (m.MsgType != "m.text" && m.MsgType != "") || m.Text == "" {
		return "-"
	}
	return DetectLang(m.Text)
}

// majorityOf is the most common language of the last 20 text messages before end.
func majorityOf(langs []string, end int) string {
	count := map[string]int{}
	seen := 0
	for i := end - 1; i >= 0 && seen < 20; i-- {
		l := langs[i]
		if l == "-" {
			continue
		}
		seen++
		if l == "cs" {
			l = "sk"
		}
		if l != "" {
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

// Walk turns one conversation's messages, oldest first, into the user's sent messages, each with
// the features of the message it answered: the latest message (or reaction) from someone else
// since the user's previous message, within PairWindow. Only the user's first message after it
// answers it. The language is the conversation's, from its last 20 messages before each reply.
func Walk(msgs []Msg, contact string, loc *time.Location) []Sent {
	if loc == nil {
		loc = time.Local
	}
	var out []Sent
	var langs []string
	var lastIn *Msg
	reacted := false
	var lastMine time.Time
	for i := range msgs {
		m := msgs[i]
		if !m.FromMe {
			if m.Reaction {
				reacted = true
				if lastIn == nil {
					lastIn = &msgs[i]
				}
				continue
			}
			lastIn, reacted = &msgs[i], false
			continue
		}
		if m.Reaction {
			continue
		}
		var answered []string
		answeredText := ""
		if lastIn != nil && m.TS.Sub(lastIn.TS) <= PairWindow {
			in := Incoming{Text: lastIn.Text, MsgType: lastIn.MsgType, Reaction: reacted, TS: lastIn.TS.In(loc)}
			if lastIn.Reaction {
				in.Text, in.MsgType = "", ""
			}
			if !lastMine.IsZero() {
				in.SinceMyLast = lastIn.TS.Sub(lastMine)
			}
			if langs == nil {
				langs = make([]string, len(msgs))
				for j, x := range msgs {
					langs[j] = msgLang(x)
				}
			}
			in.Lang = majorityOf(langs, i)
			answered = in.Features()
			answeredText = in.Text
			if contact != "" {
				answered = append(answered, ContactFeature(contact))
			}
		}
		lastIn, reacted, lastMine = nil, false, m.TS
		text := m.Text
		if m.MsgType != "m.text" {
			// Not a text: it still answered (a turn), but never enters the bank.
			if answered == nil {
				continue
			}
			text = ""
		}
		out = append(out, Sent{NativeID: m.NativeID, Text: text, TS: m.TS, Contact: contact, Answered: answered, AnsweredText: answeredText})
	}
	return out
}

// Latest describes the conversation's latest message from someone else for ranking, from its
// recent messages oldest first: the message, whether it may get suggestions at all (it is the
// latest, not the user's), and the context.
func Latest(msgs []Msg, contact string, loc *time.Location) (Incoming, Context, bool) {
	if loc == nil {
		loc = time.Local
	}
	var in Incoming
	ctx := Context{Contact: contact}
	if len(msgs) == 0 || msgs[len(msgs)-1].FromMe {
		return in, ctx, false
	}
	var lastMine *Msg
	var their *Msg
	reacted := false
	for i := len(msgs) - 1; i >= 0; i-- {
		m := &msgs[i]
		if m.FromMe {
			if !m.Reaction {
				lastMine = m
				break
			}
			continue
		}
		if m.Reaction {
			if their == nil {
				reacted = true
			}
			continue
		}
		if their == nil {
			their = m
		}
	}
	if their != nil {
		in = Incoming{Text: their.Text, MsgType: their.MsgType, TS: their.TS.In(loc), NativeID: their.NativeID}
	} else {
		last := msgs[len(msgs)-1]
		in = Incoming{TS: last.TS.In(loc), NativeID: last.NativeID}
	}
	in.Reaction = reacted
	in.Lang = ConvLang(msgs)
	if lastMine != nil {
		in.SinceMyLast = in.TS.Sub(lastMine.TS)
		if lastMine.MsgType == "m.text" {
			ctx.LastMine = Key(lastMine.Text)
		}
	}
	return in, ctx, true
}
