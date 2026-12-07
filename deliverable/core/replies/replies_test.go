package replies

import (
	"fmt"
	"math"
	"testing"
	"time"
)

var t0 = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

func TestKeyNormalises(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"Ok", "ok"},
		{"  OK!!! ", "ok"},
		{"okkk", "ok"},
		{"Okay.", "okay"},
		{"Ďakujem", "dakujem"},
		{"ďakujem!", "dakujem"},
		{"Díky", "diky"},
		{"You're welcome", "youre welcome"},
		{"hahahaha", "haha"},
		{"Hehe", "haha"},
		{"😂😂😂", "😂"},
		{"👍🏽", "👍"},
		{"❤️", "❤"},
		{"see  you", "se you"},
		{":D", ":d"},
		{"...", ""},
	} {
		if got := Key(c.in); got != c.want {
			t.Errorf("Key(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestEligible(t *testing.T) {
	for _, c := range []struct {
		in   string
		want bool
	}{
		{"ok", true},
		{"Sounds good!", true},
		{"👍", true},
		{"ďakujem pekne", true},
		{"Call me at +1 613 555 0142", false},
		{"Your code is 123456", false},
		{"alice@example.com", false},
		{"see https://example.com", false},
		{"check example.com", false},
		{"see you at 7", false},
		{"one two three four five six seven", false},
		{"this message is definitely longer than forty characters", false},
		{"line one\nline two", false},
		{"   ", false},
		{"?!", false},
	} {
		if got := Eligible(c.in); got != c.want {
			t.Errorf("Eligible(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}

func add(b *Bank, id, text string, ts time.Time) *BankGroup {
	return b.Add(Sent{NativeID: id, Text: text, TS: ts, Contact: "conv:a"})
}

func TestGroupingVariantsAndSynonyms(t *testing.T) {
	b := NewBank(60*24*time.Hour, nil)
	for i, s := range []string{"Ok", "ok", "okay", "Okay!", "k", "okkk", "OK", "ok"} {
		add(b, fmt.Sprint("ok", i), s, t0.Add(time.Duration(i)*time.Minute))
	}
	for i, s := range []string{"Ďakujem", "dakujem", "dík", "Diky", "vďaka"} {
		add(b, fmt.Sprint("sk", i), s, t0)
	}
	for i, s := range []string{"thanks", "Thx", "thank you"} {
		add(b, fmt.Sprint("en", i), s, t0)
	}
	// Close variants by edit distance; short ones never merge by distance.
	add(b, "d1", "Sounds good", t0)
	add(b, "d2", "sounds goood!", t0)
	add(b, "d3", "Sound good", t0)
	add(b, "s1", "on", t0)
	if len(b.Groups) != 5 {
		names := []string{}
		for n := range b.Groups {
			names = append(names, n)
		}
		t.Fatalf("groups = %v, want ok, dakujem, thanks, sounds good, on", names)
	}
	ok := b.Groups["ok"]
	if ok.Uses != 8 || ok.Intent != IntentAck || ok.Lang != "" {
		t.Fatalf("ok group = %+v", ok.Group)
	}
	// The display form is the variant used most, with its casing ("ok" twice beats the rest).
	if ok.Text != "ok" {
		t.Fatalf("display = %q", ok.Text)
	}
	sk := b.Groups["dakujem"]
	if sk == nil || sk.Uses != 5 || sk.Lang != "sk" || sk.Intent != IntentThanks {
		t.Fatalf("Slovak thanks = %+v", sk)
	}
	if en := b.Groups["thanks"]; en.Uses != 3 || en.Lang != "en" {
		t.Fatalf("English thanks = %+v", en.Group)
	}
	if sg := b.Groups["sounds god"]; sg == nil || sg.Uses != 3 {
		t.Fatalf("sounds good = %+v", sg)
	}
}

func TestDisplayKeepsCasingAndEmoji(t *testing.T) {
	b := NewBank(60*24*time.Hour, nil)
	add(b, "1", "Okay!", t0)
	add(b, "2", "Okay!", t0.Add(time.Minute))
	add(b, "3", "okay", t0.Add(2*time.Minute))
	add(b, "4", "👍🏽", t0)
	add(b, "5", "👍", t0)
	add(b, "6", "👍🏽", t0.Add(time.Minute))
	if g := b.Groups["ok"]; g.Text != "Okay!" {
		t.Fatalf("display = %q", g.Text)
	}
	if g := b.Groups["👍"]; g.Text != "👍🏽" || g.Uses != 3 {
		t.Fatalf("thumbs = %+v", g.Group)
	}
}

func TestEligibilityThreshold(t *testing.T) {
	b := NewBank(60*24*time.Hour, nil)
	add(b, "1", "Sure thing", t0)
	m := b.Model()
	if got := m.StateOf(&b.Groups["sure thing"].Group, t0); got != StateSingle {
		t.Fatalf("one use: %s", got)
	}
	if len(m.Candidates(t0, 20)) != 0 {
		t.Fatal("a single use is not a candidate")
	}
	add(b, "2", "sure thing!", t0.Add(time.Hour))
	m = b.Model()
	if c := m.Candidates(t0.Add(time.Hour), 20); len(c) != 1 || c[0].Norm != "sure thing" {
		t.Fatalf("two uses: %d candidates", len(c))
	}
	// The same message counts once.
	if add(b, "2", "sure thing!", t0.Add(time.Hour)) != nil || b.Groups["sure thing"].Uses != 2 {
		t.Fatal("a message counted twice")
	}
}

func TestDecayAndFading(t *testing.T) {
	hl := 60 * 24 * time.Hour
	if got := Decay(1, t0, t0.Add(hl), hl); math.Abs(got-0.5) > 1e-9 {
		t.Fatalf("one half-life: %v", got)
	}
	s, ts := AddUse(0, time.Time{}, t0, hl)
	s, ts = AddUse(s, ts, t0.Add(hl), hl)
	if math.Abs(s-1.5) > 1e-9 || !ts.Equal(t0.Add(hl)) {
		t.Fatalf("two uses: %v at %v", s, ts)
	}
	// An older use added later counts as if in order.
	s2, ts2 := AddUse(0, time.Time{}, t0.Add(hl), hl)
	s2, ts2 = AddUse(s2, ts2, t0, hl)
	if math.Abs(s2-s) > 1e-9 || !ts2.Equal(ts) {
		t.Fatalf("out of order: %v", s2)
	}

	b := NewBank(hl, nil)
	add(b, "1", "Cool cool", t0)
	add(b, "2", "cool cool", t0)
	g := &b.Groups["col col"].Group
	m := b.Model()
	if m.StateOf(g, t0.Add(hl)) != StateCandidate {
		t.Fatal("score 1 after one half-life is a candidate")
	}
	if m.StateOf(g, t0.Add(3*hl)) != StateFaded {
		t.Fatal("score 0.25 has faded")
	}
	// Used again, it comes back, and its history was kept.
	add(b, "3", "cool cool", t0.Add(3*hl))
	if m = b.Model(); m.StateOf(g, t0.Add(3*hl)) != StateCandidate || g.Uses != 3 {
		t.Fatalf("back: %s, %d uses", m.StateOf(g, t0.Add(3*hl)), g.Uses)
	}
	// A shorter half-life recomputes every score from the uses.
	b.Recompute(hl / 2)
	if got := Decay(g.Score, g.ScoreTS, t0.Add(3*hl), hl/2); math.Abs(got-(1+2*math.Pow(0.5, 6))) > 1e-9 {
		t.Fatalf("recomputed: %v", got)
	}
}

func TestPinAndSuppress(t *testing.T) {
	b := NewBank(60*24*time.Hour, nil)
	for i := 0; i < 3; i++ {
		add(b, fmt.Sprint(i), "ok", t0)
	}
	g := b.Groups["ok"]
	b.SetSuppressed(g, true)
	m := b.Model()
	if len(m.Candidates(t0, 20)) != 0 || m.StateOf(&g.Group, t0) != StateDeleted {
		t.Fatal("a deleted group is no candidate")
	}
	// New uses do not bring it back.
	add(b, "9", "OK", t0)
	if b.Model().StateOf(&g.Group, t0) != StateDeleted {
		t.Fatal("a deleted group came back")
	}
	// Pinning the same phrase restores it, pinned.
	p, err := b.Pin("Okay :)")
	if err != nil || p != g || !g.Pinned || g.Suppressed || g.Text != "Okay :)" {
		t.Fatalf("pin: %+v %v", g.Group, err)
	}
	// A pinned phrase never used is a candidate at once and never fades.
	q, _ := b.Pin("Talk soon")
	m = b.Model()
	far := t0.Add(10 * 365 * 24 * time.Hour)
	if m.StateOf(&q.Group, far) != StatePinned || len(m.Candidates(far, 10)) != 2 {
		t.Fatal("pinned replies are always candidates")
	}
	if !b.Unpin(q) || b.Groups[q.Norm] != nil {
		t.Fatal("an unused pin is removed when unpinned")
	}
	if _, err := b.Pin(" !! "); err == nil {
		t.Fatal("empty phrase pinned")
	}
}

// bank builds a bank with history: what the user answered to which messages.
func rankBank() *Bank {
	b := NewBank(60*24*time.Hour, nil)
	n := 0
	use := func(text string, times int, lang string, answered ...string) {
		for i := 0; i < times; i++ {
			n++
			var f []string
			if answered != nil {
				f = append([]string{}, answered...)
			}
			b.Add(Sent{NativeID: fmt.Sprint("m", n), Text: text, TS: t0.Add(-time.Duration(n) * time.Hour), Contact: "conv:bob", Answered: f})
		}
	}
	use("Ok", 30, "", FNoQ)
	use("okay", 5, "", FNoQ)
	use("👍", 12, "", FNoQ)
	use("Yes", 8, "", FQuestion, FYesNo)
	use("No", 6, "", FQuestion, FYesNo)
	use("haha", 15, "", FNoQ, FPhoto)
	use("You're welcome", 4, "", FNoQ, FThanks)
	use("Thanks!", 10, "", FNoQ, FFile)
	use("Hi", 5, "", FNoQ, FGreet)
	use("Áno", 7, "", FQuestion, FYesNo)
	use("Nie", 5, "", FQuestion, FYesNo)
	use("Ďakujem", 9, "", FNoQ)
	use("Nemáš za čo", 3, "", FNoQ, FThanks)
	use("Super", 6, "", FPhoto)
	return b
}

func texts(s []Suggestion) []string {
	out := make([]string, len(s))
	for i, x := range s {
		out[i] = x.Text
	}
	return out
}

func has(s []Suggestion, text string) bool {
	for _, x := range s {
		if x.Text == text {
			return true
		}
	}
	return false
}

func TestRankQuestionGetsYesNo(t *testing.T) {
	m := rankBank().Model()
	got := m.Rank(Incoming{Text: "Are you coming tonight?", Lang: "en", TS: t0}, Context{Contact: "conv:bob"}, t0, Options{N: 20, Show: 3})
	if !has(got, "Yes") || !has(got, "No") {
		t.Fatalf("yes/no question: %v", texts(got))
	}
	if len(got[0].Why) == 0 {
		t.Fatal("no reasons")
	}
	sk := m.Rank(Incoming{Text: "Prídeš večer?", Lang: "sk", TS: t0}, Context{}, t0, Options{N: 20, Show: 3})
	if !has(sk, "Áno") || !has(sk, "Nie") || has(sk, "Yes") {
		t.Fatalf("Slovak yes/no question: %v", texts(sk))
	}
}

func TestRankThanksGetsWelcome(t *testing.T) {
	m := rankBank().Model()
	got := m.Rank(Incoming{Text: "Thanks a lot!", Lang: "en", TS: t0}, Context{}, t0, Options{N: 20, Show: 3})
	if len(got) == 0 || got[0].Text != "You're welcome" {
		t.Fatalf("thanks: %v", texts(got))
	}
	if has(got, "Thanks!") {
		t.Fatalf("thanks answered with thanks: %v", texts(got))
	}
	sk := m.Rank(Incoming{Text: "Ďakujem veľmi pekne", Lang: "sk", TS: t0}, Context{}, t0, Options{N: 20, Show: 3})
	if len(sk) == 0 || sk[0].Text != "Nemáš za čo" {
		t.Fatalf("Slovak thanks: %v", texts(sk))
	}
}

func TestRankLanguageMatches(t *testing.T) {
	m := rankBank().Model()
	for _, s := range m.Rank(Incoming{Text: "Ahoj, ako sa máš?", Lang: "sk", TS: t0}, Context{}, t0, Options{N: 30, Show: 5}) {
		if g := groupOf(m, s.GroupID, s.Text); g.Lang == "en" {
			t.Fatalf("English %q in a Slovak chat", s.Text)
		}
	}
	for _, s := range m.Rank(Incoming{Text: "how was it", Lang: "en", TS: t0}, Context{}, t0, Options{N: 30, Show: 5}) {
		if g := groupOf(m, s.GroupID, s.Text); g.Lang == "sk" {
			t.Fatalf("Slovak %q in an English chat", s.Text)
		}
	}
}

func groupOf(m *Model, id int64, text string) *Group {
	for _, g := range m.Groups {
		if g.Text == text {
			return g
		}
	}
	return nil
}

func TestRankIsDiverseAndSkipsLastSent(t *testing.T) {
	m := rankBank().Model()
	got := m.Rank(Incoming{Text: "I'll be there", Lang: "en", TS: t0}, Context{}, t0, Options{N: 30, Show: 3})
	intents := map[string]bool{}
	for _, s := range got {
		if intents[s.Intent] {
			t.Fatalf("two of %s: %v", s.Intent, texts(got))
		}
		intents[s.Intent] = true
	}
	if !has(got, "Ok") || has(got, "okay") {
		t.Fatalf("statement: %v", texts(got))
	}
	// Never what the user just sent: "ok" was his last message, so no "Ok" again.
	again := m.Rank(Incoming{Text: "I'll be there", Lang: "en", TS: t0}, Context{LastMine: Key("OK!")}, t0, Options{N: 30, Show: 3})
	if has(again, "Ok") {
		t.Fatalf("repeated the last reply: %v", texts(again))
	}
	photo := m.Rank(Incoming{MsgType: "m.image", Lang: "en", TS: t0}, Context{}, t0, Options{N: 30, Show: 2})
	if !has(photo, "haha") && !has(photo, "Super") {
		t.Fatalf("photo: %v", texts(photo))
	}
}

func TestFeatures(t *testing.T) {
	f := func(text string) map[string]bool {
		out := map[string]bool{}
		for _, x := range (Incoming{Text: text}).Features() {
			out[x] = true
		}
		return out
	}
	if g := f("Are you free tomorrow?"); !g[FYesNo] || !g[FTime] || g[FOpen] {
		t.Fatalf("yes/no with time: %v", g)
	}
	if g := f("Kedy prídeš?"); !g[FOpen] || g[FYesNo] {
		t.Fatalf("open question: %v", g)
	}
	if g := f("Ahoj"); !g[FGreet] || !g[FNoQ] {
		t.Fatalf("greeting: %v", g)
	}
	if g := f("Sorry, running late"); !g[FSorry] || !g[FLate] {
		t.Fatalf("late apology: %v", g)
	}
	if g := f("už idem"); !g[FOnMyWay] {
		t.Fatalf("on my way: %v", g)
	}
	if g := (Incoming{MsgType: "m.location", Reaction: true, TS: time.Date(2026, 1, 1, 23, 0, 0, 0, time.UTC), SinceMyLast: 48 * time.Hour}).Features(); fmt.Sprint(g) != "[loc react tod:night gap:long]" {
		t.Fatalf("kind, reaction, night, long gap: %v", g)
	}
}

func TestDetectLang(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"Ďakujem", "sk"},
		{"dakujem", "sk"},
		{"ahoj", "sk"},
		{"Thanks!", "en"},
		{"See you tomorrow", "en"},
		{"ok", ""},
		{"👍", ""},
		{"Děkuji", "cs"},
		{"Привет", "ru"},
		{"Сайн байна уу, өглөө", "mn"},
	} {
		if got := DetectLang(c.in); got != c.want {
			t.Errorf("DetectLang(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// BenchmarkRank measures one suggestion pass over 30 candidates in a bank of 3,000 groups.
func BenchmarkRank(b *testing.B) {
	bank := rankBank()
	for i := 0; i < 3000; i++ {
		bank.Add(Sent{NativeID: fmt.Sprint("x", i), Text: fmt.Sprintf("phrase %c%c%c", 'a'+i%26, 'a'+i/26%26, 'a'+i/676%26), TS: t0,
			Contact: fmt.Sprint("conv:", i%40), Answered: []string{FNoQ, "tod:day"}})
		bank.Add(Sent{NativeID: fmt.Sprint("y", i), Text: fmt.Sprintf("phrase %c%c%c", 'a'+i%26, 'a'+i/26%26, 'a'+i/676%26), TS: t0,
			Contact: "conv:bob", Answered: []string{FQuestion, FYesNo}})
	}
	m := bank.Model()
	in := Incoming{Text: "Are you coming tonight?", Lang: "en", TS: t0, SinceMyLast: 3 * time.Hour}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = m.Rank(in, Context{Contact: "conv:bob", LastMine: "ok"}, t0, Options{N: 30, Show: 3})
	}
}

// TestRankIsFast keeps a pass well under the 5 ms budget, with room for a slow phone.
func TestRankIsFast(t *testing.T) {
	r := testing.Benchmark(BenchmarkRank)
	if per := time.Duration(r.NsPerOp()); per > time.Millisecond {
		t.Fatalf("Rank takes %v per message", per)
	}
}
