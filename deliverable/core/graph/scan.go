package graph

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"most/core/store"

	"most/core/graph/geo"
)

// Sources that read items already in the main store (graph.md "Facts from text", "Network emails,
// statuses and events"). All are off by default; each keeps its own cursor, so turning one on
// later reads history back from the start.

const (
	SourceTextMessages = "text.messages"
	SourceTextEmail    = "text.email"
	SourceNetworkMail  = "mail.networks"
	SourceStatus       = "wa.status"
	SourceEventMail    = "mail.events"
)

// Predicates of these sources.
const (
	PredLivesIn          = "lives_in"
	PredLifeEvent        = "life_event"
	PredJobChange        = "job_change"
	PredWorkAnniversary  = "work_anniversary"
	PredPosted           = "posted"
	PredAttends          = "attends"
	KindFact             = "fact"
	maxSmallGroup        = 10
	scanBatch            = 3000
	recentDays           = 14
	textConfidence       = 0.6
	textExtractorVersion = 1
)

func init() {
	Sources = append(Sources,
		Source{ID: SourceTextMessages, Name: "Facts from your messages", Group: "Your messages and mail",
			Reads: "The text of 1:1 and small-group (up to 10 people) messages people send you, read on this device by fixed rules.",
			Gives: "Moves, new jobs, engagements and weddings, and birthdays, each with the message it came from.",
			Class: "green", Handling: "ingest", Hosts: []string{}, Needs: "Nothing", DefaultOn: true, Stored: true},
		Source{ID: SourceTextEmail, Name: "Facts from your emails", Group: "Your messages and mail",
			Reads: "The subject and text of emails people send you, read on this device by the same rules.",
			Gives: "The same facts, from email.", Class: "green", Handling: "ingest", Hosts: []string{}, Needs: "Gmail", DefaultOn: true, Stored: true},
		Source{ID: SourceNetworkMail, Name: "Network emails", Group: "Network emails and notifications",
			Reads: "The emails LinkedIn, Facebook and Instagram already send you, read by their subjects.",
			Gives: "New positions, work anniversaries, birthdays, posts and stories, as links to the network's own app.",
			Class: "green", Handling: "pointer", Hosts: []string{}, Needs: "Gmail", DefaultOn: true, Stored: true},
		Source{ID: SourceSignalStories, Name: "Signal stories", Group: "Stories and statuses",
			Reads: "Stories delivered to this linked Signal account.", Gives: "Personal and group stories for 24 hours.",
			Class: "green", Handling: "ingest", Hosts: []string{}, Needs: "Signal", DefaultOn: true, Stored: true},
		Source{ID: SourceStatus, Name: "WhatsApp statuses", Group: "Stories and statuses",
			Reads: "The statuses WhatsApp already delivers to its status chat: text, photos and videos of the last 24 hours.",
			Gives: "Each person's current statuses on their profile, played without a seen receipt.", Class: "green",
			Handling: "ingest", Hosts: []string{}, Needs: "WhatsApp", DefaultOn: true, Stored: true},
		Source{ID: SourceEventMail, Name: "Event emails", Group: "Event feeds",
			Reads: "Registration and ticket emails from Luma, Eventbrite, Meetup and Partiful, and Facebook's \"is going to\" emails.",
			Gives: "Events you and your people are going to.", Class: "green", Handling: "pointer", Hosts: []string{},
			Needs: "Gmail", DefaultOn: true, Stored: true},
	)
	Predicates = append(Predicates,
		Predicate{ID: PredLivesIn, Label: "Lives in", Sensitivity: "private", Trust: []string{"user", SourceContacts, SourceTextMessages, SourceTextEmail}},
		Predicate{ID: PredLifeEvent, Label: "Life event", Many: true, Sensitivity: "normal"},
		Predicate{ID: PredJobChange, Label: "New position", Many: true, Sensitivity: "normal"},
		Predicate{ID: PredWorkAnniversary, Label: "Work anniversary", Many: true, Sensitivity: "normal"},
		Predicate{ID: PredPosted, Label: "Posted", Many: true, Sensitivity: "normal"},
		Predicate{ID: PredAttends, Label: "Going to", Many: true, Sensitivity: "normal"},
	)
	// Facts from text and email rank below the card.
	for i := range Predicates {
		switch Predicates[i].ID {
		case PredBornOn, PredWorksAt:
			Predicates[i].Trust = append(Predicates[i].Trust, SourceNetworkMail, SourceTextMessages, SourceTextEmail)
		}
	}
	SignalKinds = append(SignalKinds, SignalKind{ID: KindFact, Label: "Work and life", Source: SourceTextMessages,
		Actions: []string{"confirm", "reject", "dismiss"}})
	RegisterMoments(recentFactMoments)
}

// scanItem is one item a scanning source reads.
type scanItem struct {
	bulk      bool
	id        int64
	native    string
	kind      string
	ts        int64
	fromMe    bool
	payload   string
	summary   string
	convID    int64
	convKind  string
	convNat   string
	members   int
	network   string // the sender identity's network
	senderNat string
}

func (it *scanItem) senderAnchor() string {
	if it.network == "" {
		return ""
	}
	return it.network + "/" + it.senderNat
}

// body is a message's text, or an email's subject and text.
func (it *scanItem) body() (subject, text, fromAddr, fromName string) {
	if it.kind == "email" {
		var p struct {
			Subject string `json:"subject"`
			Text    string `json:"text"`
			From    struct {
				Name string `json:"name"`
				Addr string `json:"addr"`
			} `json:"from"`
		}
		_ = json.Unmarshal([]byte(it.payload), &p)
		return p.Subject, p.Text, strings.ToLower(p.From.Addr), p.From.Name
	}
	var p struct {
		Body string `json:"body"`
	}
	_ = json.Unmarshal([]byte(it.payload), &p)
	if p.Body == "" {
		p.Body = it.summary
	}
	return "", p.Body, "", ""
}

// finding is one fact a source found in an item.
type finding struct {
	subject string // identity anchor
	claim   newClaim
	pointer string
	phrase  string
}

// ScanPass reads the next batch of items for every enabled scanning source. It returns whether
// anything new was learned.
func (g *Graph) ScanPass(ctx context.Context) (bool, error) {
	if g.State() != StateOn {
		return false, nil
	}
	learned := false
	var scanErr error
	for _, src := range []string{SourceTextMessages, SourceTextEmail, SourceNetworkMail, SourceStatus, SourceEventMail} {
		if !g.SourceOn(ctx, src) {
			continue
		}
		n, err := g.scanSource(ctx, src)
		if err != nil {
			scanErr = errors.Join(scanErr, fmt.Errorf("%s: %w", src, err))
			if ctx.Err() != nil {
				break
			}
			continue
		}
		learned = learned || n > 0
	}
	if learned {
		g.dropMoments()
	}
	return learned, scanErr
}

func (g *Graph) scanSource(ctx context.Context, src string) (int, error) {
	db, err := g.conn(true)
	if err != nil {
		return 0, err
	}
	cur, err := metaGet(ctx, db, "scan/"+src)
	if err != nil {
		return 0, err
	}
	var cursor int64
	_, _ = fmt.Sscan(cur, &cursor)
	kind := "email"
	since := g.now().AddDate(-historyYears, 0, 0).UnixMilli()
	switch src {
	case SourceTextMessages:
		kind = "message"
	case SourceStatus:
		kind, since = store.KindStory, g.now().Add(-storyWindow).UnixMilli()
	}
	rows, err := g.main.QueryContext(ctx, `SELECT it.id, it.native_id, it.kind, it.ts, it.from_me, it.payload, it.summary,
			c.id, c.kind, c.native_id, (SELECT COUNT(*) FROM most_conversation_identity ci WHERE ci.conversation_id = c.id),
			COALESCE(si.network, ''), COALESCE(si.native_id, ''), (it.kind = 'email' AND `+store.BulkMailItem+`)
		FROM most_item it JOIN most_conversation c ON c.id = it.conversation_id
		LEFT JOIN most_identity si ON si.id = it.sender_identity_id
		WHERE it.id > ? AND it.kind = ? AND it.relation_type = '' AND it.ts >= ?
		ORDER BY it.id LIMIT ?`, cursor, kind, since, scanBatch)
	if err != nil {
		return 0, err
	}
	var items []scanItem
	for rows.Next() {
		var it scanItem
		if err = rows.Scan(&it.id, &it.native, &it.kind, &it.ts, &it.fromMe, &it.payload, &it.summary, &it.convID, &it.convKind,
			&it.convNat, &it.members, &it.network, &it.senderNat, &it.bulk); err != nil {
			rows.Close()
			return 0, err
		}
		items = append(items, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if len(items) == 0 {
		return 0, nil
	}
	var names *nameIndex
	if src == SourceNetworkMail || src == SourceEventMail {
		if names, err = g.loadNames(ctx); err != nil {
			return 0, err
		}
	}
	rejected, err := g.rejectedClaims(ctx)
	if err != nil {
		return 0, err
	}
	hidden, err := g.hiddenAnchors(ctx)
	if err != nil {
		return 0, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	learned := 0
	birthdayWishes := map[string][]int64{}
	for i := range items {
		it := &items[i]
		var found []finding
		switch src {
		case SourceTextMessages, SourceTextEmail:
			found = textFindings(it, birthdayWishes)
		case SourceNetworkMail:
			found = networkMailFindings(it, names)
		case SourceStatus:
			found = statusFindings(it)
		case SourceEventMail:
			found = eventMailFindings(it, names)
		}
		for _, f := range found {
			if f.subject == "" || hidden[f.subject] || rejected[rejectKey(f.subject, f.claim.Predicate, f.claim.valueJSON())] {
				continue
			}
			obsID, isNew, err := addObservation(ctx, tx, &Observation{Source: src, SourceRef: "item:" + it.native, PointerURL: f.pointer,
				Handling: sourceByID(src).Handling, ObservedTS: it.ts, Extractor: src, ExtractorVersion: textExtractorVersion,
				Raw: map[string]any{"item": it.native, "conversation_id": it.convID, "phrase": f.phrase, "predicate": f.claim.Predicate}})
			if err != nil {
				return 0, err
			}
			if !isNew {
				continue
			}
			subject, err := ensureEntity(ctx, tx, EntityIdentity, f.subject, "")
			if err != nil {
				return 0, err
			}
			if _, err = insertClaim(ctx, tx, subject, f.claim, obsID, it.ts); err != nil {
				return 0, err
			}
			learned++
		}
	}
	// Birthdays from wishes: the same day in two or more years (graph.md "Facts from text").
	if src == SourceTextMessages || src == SourceTextEmail {
		n, err := g.wishBirthdays(ctx, tx, src, birthdayWishes, hidden, rejected)
		if err != nil {
			return 0, err
		}
		learned += n
	}
	if err = metaSetTx(ctx, tx, "scan/"+src, fmt.Sprint(items[len(items)-1].id)); err != nil {
		return 0, err
	}
	return learned, tx.Commit()
}

// insertClaim adds a new active claim supported by one observation.
func insertClaim(ctx context.Context, db execer, subject int64, c newClaim, obsID, ts int64) (int64, error) {
	var object any
	if c.Object != 0 {
		object = c.Object
	}
	res, err := db.ExecContext(ctx, `INSERT INTO g_claim (subject, predicate, object, value, qualifiers, valid_from, method, confidence, status, created_ts)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, subject, c.Predicate, object, c.valueJSON(), c.qualifiersJSON(), ts, c.Method, c.Confidence, StatusActive, ts)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	_, err = db.ExecContext(ctx, `INSERT INTO g_claim_evidence (claim_id, observation_id, role) VALUES (?, ?, 'supports')`, id, obsID)
	return id, err
}

// metaSet on a transaction.
func metaSetTx(ctx context.Context, db execer, key, value string) error {
	_, err := db.ExecContext(ctx, `INSERT INTO g_meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// ---- facts from text ----

var (
	reMoved = regexp.MustCompile(`(?i)\b(?:i(?:'ve| have)? (?:just |finally )?moved to|i live in|i'm (?:now )?based in|i am (?:now )?based in|presťahoval[a]? som sa do|bývam (?:teraz )?v)\s+([\p{L}][\p{L} .'-]{1,40})`)
	reJob   = regexp.MustCompile(`\b(?i:i (?:just |finally )?(?:started|joined)(?: working)?(?: at)?|my first day at|i got a job at|i(?:'m| am) now working at|nastúpil[a]? som (?:do|na|k)|začal[a]? som robiť (?:v|pre|na))\s+([\p{Lu}0-9][\p{L}0-9&.'-]*(?:\s+[\p{Lu}0-9][\p{L}0-9&.'-]*){0,3})`)
	reLife  = regexp.MustCompile(`(?i)\b(we got engaged|i got engaged|we(?:'re| are) engaged|we got married|i got married|we(?:'re| are) married now|zasnúbili sme sa|zobrali sme sa|vzali sme sa)\b`)
	reMyBD  = regexp.MustCompile(`(?i)\b(it'?s my birthday|today is my birthday|mám (?:dnes )?narodeniny)\b`)
	reWish  = regexp.MustCompile(`(?i)\b(happy birthday|happy bday|všetko najlepšie|vsetko najlepsie|k narodeninám)\b`)
	stopJob = map[string]bool{"a": true, "the": true, "my": true, "this": true, "it": true, "today": true, "yesterday": true,
		"work": true, "working": true, "and": true, "new": true, "job": true}
)

// textFindings reads one message or email. Statements count only from the other person; the
// user's own messages are read only for birthday wishes.
func textFindings(it *scanItem, wishes map[string][]int64) []finding {
	if it.bulk {
		return nil
	}
	if it.kind == "message" && (it.members > maxSmallGroup+1 || it.convKind == store.KindStoryFeed) {
		return nil
	}
	subject, text, _, _ := it.body()
	if subject != "" {
		text = subject + "\n" + text
	}
	if len(text) > 4000 {
		text = text[:4000]
	}
	if it.fromMe {
		// A wish in a 1:1: remember the day for the other person (the conversation's other member).
		if it.kind == "message" && it.members <= 2 && reWish.MatchString(text) {
			wishes[convKey(it)] = append(wishes[convKey(it)], it.ts)
		}
		return nil
	}
	who := it.senderAnchor()
	if who == "" {
		return nil
	}
	var out []finding
	if m := reMoved.FindStringSubmatch(text); m != nil {
		if p, ok := geo.Locate(trimPlace(m[1])); ok {
			out = append(out, finding{subject: who, phrase: m[0], claim: newClaim{Predicate: PredLivesIn,
				Value: map[string]any{"city": p.Name, "country": p.Country}, Method: MethodInferred, Confidence: textConfidence}})
		}
	}
	if m := reJob.FindStringSubmatch(text); m != nil {
		org := strings.TrimRight(strings.TrimSpace(m[1]), ".,!")
		if org != "" && !stopJob[strings.ToLower(strings.Fields(org)[0])] {
			out = append(out, finding{subject: who, phrase: m[0], claim: newClaim{Predicate: PredWorksAt,
				Value: map[string]any{"org": org}, Method: MethodInferred, Confidence: textConfidence}})
		}
	}
	if m := reLife.FindStringSubmatch(text); m != nil {
		kind := "married"
		if strings.Contains(strings.ToLower(m[1]), "engag") || strings.Contains(strings.ToLower(m[1]), "zasnúb") {
			kind = "engaged"
		}
		out = append(out, finding{subject: who, phrase: m[0], claim: newClaim{Predicate: PredLifeEvent,
			Value: map[string]any{"kind": kind}, Method: MethodInferred, Confidence: textConfidence}})
	}
	if m := reMyBD.FindStringSubmatch(text); m != nil {
		t := time.UnixMilli(it.ts)
		out = append(out, finding{subject: who, phrase: m[0], claim: newClaim{Predicate: PredBornOn,
			Value: map[string]any{"month": int(t.Month()), "day": t.Day()}, Method: MethodInferred, Confidence: textConfidence}})
	}
	return out
}

func convKey(it *scanItem) string { return fmt.Sprint(it.convID) }

func trimPlace(s string) string {
	s = strings.TrimSpace(s)
	for _, stop := range []string{" and ", " for ", " last ", " this ", " next ", " in ", " a ", " with ", " since ", " a "} {
		if i := strings.Index(strings.ToLower(s), stop); i > 0 {
			s = s[:i]
		}
	}
	return strings.TrimRight(s, " .,!?")
}

// wishBirthdays adds a birthday for the other person of a 1:1 when the user wished them on the same
// day in two or more years.
func (g *Graph) wishBirthdays(ctx context.Context, tx execer, src string, wishes map[string][]int64, hidden, rejected map[string]bool) (int, error) {
	n := 0
	for conv, tss := range wishes {
		// Add earlier wishes already recorded for this conversation.
		key := "wish/" + src + "/" + conv
		var prev []int64
		if raw, _ := metaGetTx(ctx, tx, key); raw != "" {
			_ = json.Unmarshal([]byte(raw), &prev)
		}
		all := append(prev, tss...)
		b, _ := json.Marshal(all)
		if err := metaSetTx(ctx, tx, key, string(b)); err != nil {
			return n, err
		}
		years := map[string]map[int]bool{}
		for _, ts := range all {
			t := time.UnixMilli(ts).In(g.loc())
			md := fmt.Sprintf("%02d-%02d", int(t.Month()), t.Day())
			if years[md] == nil {
				years[md] = map[int]bool{}
			}
			years[md][t.Year()] = true
		}
		for md, ys := range years {
			if len(ys) < 2 {
				continue
			}
			var other string
			if err := g.main.QueryRowContext(ctx, `SELECT i.network || '/' || i.native_id FROM most_conversation_identity ci
				JOIN most_identity i ON i.id = ci.identity_id WHERE ci.conversation_id = ? LIMIT 1`, conv).Scan(&other); err != nil {
				continue
			}
			var m, d int
			_, _ = fmt.Sscanf(md, "%d-%d", &m, &d)
			c := newClaim{Predicate: PredBornOn, Value: map[string]any{"month": m, "day": d}, Method: MethodInferred, Confidence: textConfidence}
			if hidden[other] || rejected[rejectKey(other, PredBornOn, c.valueJSON())] {
				continue
			}
			obsID, isNew, err := addObservation(ctx, tx, &Observation{Source: src, SourceRef: "wishes:" + conv, ObservedTS: g.now().UnixMilli(),
				Extractor: src + ".wishes", ExtractorVersion: textExtractorVersion, Raw: map[string]any{"day": md, "years": len(ys)}})
			if err != nil {
				return n, err
			}
			if !isNew {
				continue
			}
			subject, err := ensureEntity(ctx, tx, EntityIdentity, other, "")
			if err != nil {
				return n, err
			}
			if _, err = insertClaim(ctx, tx, subject, c, obsID, g.now().UnixMilli()); err != nil {
				return n, err
			}
			n++
		}
	}
	return n, nil
}

func metaGetTx(ctx context.Context, db execer, key string) (string, error) {
	var v string
	err := db.QueryRowContext(ctx, `SELECT value FROM g_meta WHERE key = ?`, key).Scan(&v)
	if err != nil {
		return "", nil
	}
	return v, nil
}

// ---- network emails ----

// nameIndex finds a person by an exact, unique full name.
type nameIndex struct {
	byName map[string][]string // folded name → identity anchors of distinct persons
}

func (g *Graph) loadNames(ctx context.Context) (*nameIndex, error) {
	rows, err := g.main.QueryContext(ctx, `SELECT p.id, p.display_name, MIN(i.network || '/' || i.native_id) FROM most_person p
		JOIN most_person_identity pi ON pi.person_id = p.id JOIN most_identity i ON i.id = pi.identity_id
		WHERE p.is_self = 0 AND p.tier IN ('engaged', 'card') GROUP BY p.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ix := &nameIndex{byName: map[string][]string{}}
	for rows.Next() {
		var id int64
		var name, anchor string
		if err = rows.Scan(&id, &name, &anchor); err != nil {
			return nil, err
		}
		if k := geo.Fold(name); strings.Contains(k, " ") {
			ix.byName[k] = append(ix.byName[k], anchor)
		}
	}
	return ix, rows.Err()
}

func (ix *nameIndex) find(name string) string {
	if ix == nil {
		return ""
	}
	if a := ix.byName[geo.Fold(name)]; len(a) == 1 {
		return a[0]
	}
	return ""
}

type mailRule struct {
	re   *regexp.Regexp
	pred string
	what string
}

var (
	networkSenders = map[string]string{"linkedin.com": "linkedin", "facebookmail.com": "facebook", "mail.instagram.com": "instagram"}
	networkPointer = map[string]string{"linkedin": "https://www.linkedin.com/notifications/", "facebook": "https://www.facebook.com/notifications",
		"instagram": "https://www.instagram.com/"}
	networkLabel = map[string]string{"linkedin": "LinkedIn", "facebook": "Facebook", "instagram": "Instagram"}
	name         = `([\p{Lu}][\p{L}'.-]+(?:\s+[\p{Lu}][\p{L}'.-]+){1,3})`
	mailRules    = map[string][]mailRule{
		"linkedin": {
			{regexp.MustCompile(`^Congratulate ` + name + ` on starting a new position(?: as (.+?))?(?: at (.+?))?$`), PredJobChange, ""},
			{regexp.MustCompile(`^` + name + ` started a new position(?: as (.+?))?(?: at (.+?))?$`), PredJobChange, ""},
			{regexp.MustCompile(`^Congratulate ` + name + ` on (\d+) years? at (.+?)$`), PredWorkAnniversary, ""},
			{regexp.MustCompile(`^Wish ` + name + ` a happy birthday`), PredBornOn, ""},
			{regexp.MustCompile(`^` + name + ` (?:posted|shared a post)`), PredPosted, "post"},
		},
		"facebook": {
			{regexp.MustCompile(`^` + name + `'s birthday is today`), PredBornOn, ""},
			{regexp.MustCompile(`^Today is ` + name + `'s birthday`), PredBornOn, ""},
			{regexp.MustCompile(`^` + name + ` added to (?:their|his|her) story`), PredPosted, "story"},
			{regexp.MustCompile(`^` + name + ` is going to (.+?)$`), PredAttends, ""},
			{regexp.MustCompile(`^` + name + ` posted`), PredPosted, "post"},
		},
		"instagram": {
			{regexp.MustCompile(`^` + name + ` added to (?:their|his|her) story`), PredPosted, "story"},
			{regexp.MustCompile(`^` + name + ` (?:shared a post|posted)`), PredPosted, "post"},
		},
	}
)

func senderNetwork(addr string) string {
	_, domain, ok := strings.Cut(addr, "@")
	if !ok {
		return ""
	}
	for d, n := range networkSenders {
		if domain == d || strings.HasSuffix(domain, "."+d) {
			return n
		}
	}
	return ""
}

func networkMailFindings(it *scanItem, names *nameIndex) []finding {
	subject, _, from, _ := it.body()
	net := senderNetwork(from)
	if net == "" || it.fromMe {
		return nil
	}
	subject = strings.TrimSpace(subject)
	for _, r := range mailRules[net] {
		m := r.re.FindStringSubmatch(subject)
		if m == nil {
			continue
		}
		who := names.find(m[1])
		if who == "" {
			return nil
		}
		c := newClaim{Method: MethodStated, Confidence: 0.9, Predicate: r.pred, Qualifiers: map[string]any{"network": net}}
		t := time.UnixMilli(it.ts)
		switch r.pred {
		case PredJobChange:
			c.Value = map[string]any{}
			if len(m) > 2 && m[2] != "" {
				c.Value["title"] = strings.TrimSpace(m[2])
			}
			if len(m) > 3 && m[3] != "" {
				c.Value["org"] = strings.TrimSpace(m[3])
			}
		case PredWorkAnniversary:
			c.Value = map[string]any{"years": m[2], "org": strings.TrimSpace(m[3])}
		case PredBornOn:
			c.Value = map[string]any{"month": int(t.Month()), "day": t.Day()}
		case PredPosted:
			c.Value = map[string]any{"what": r.what, "at": it.ts}
		case PredAttends:
			c.Value = map[string]any{"event": strings.TrimSpace(m[2])}
		}
		return []finding{{subject: who, claim: c, pointer: networkPointer[net], phrase: subject}}
	}
	return nil
}

// ---- WhatsApp statuses ----

func statusFindings(it *scanItem) []finding {
	if it.fromMe || it.convKind != store.KindStoryFeed || it.network != "whatsapp" || it.senderAnchor() == "" {
		return nil
	}
	return []finding{{subject: it.senderAnchor(), pointer: "whatsapp://", claim: newClaim{Predicate: PredPosted,
		Value: map[string]any{"what": "status", "at": it.ts}, Qualifiers: map[string]any{"network": "whatsapp"},
		Method: MethodObserved, Confidence: 1}}}
}

// ---- event emails ----

var (
	eventSenders = []string{"lu.ma", "luma-mail.com", "eventbrite.com", "meetup.com", "partiful.com"}
	eventRules   = []*regexp.Regexp{
		regexp.MustCompile(`(?i)^you(?:'re| are) registered for (.+?)$`),
		regexp.MustCompile(`(?i)^your tickets? for (.+?)$`),
		regexp.MustCompile(`(?i)^registration confirmed:?\s*(.+?)$`),
		regexp.MustCompile(`(?i)^you(?:'re| are) going to (.+?)$`),
		regexp.MustCompile(`(?i)^order confirmation for (.+?)$`),
		regexp.MustCompile(`(?i)^you(?:'re| are) in[!:]? (.+?)$`),
	}
)

// SelfAnchor is the subject of the user's own claims.
const SelfAnchor = "self/me"

func eventMailFindings(it *scanItem, names *nameIndex) []finding {
	subject, _, from, _ := it.body()
	if it.fromMe {
		return nil
	}
	subject = strings.TrimSpace(subject)
	_, domain, _ := strings.Cut(from, "@")
	platform := ""
	for _, d := range eventSenders {
		if domain == d || strings.HasSuffix(domain, "."+d) {
			platform = d
		}
	}
	if platform != "" {
		for _, re := range eventRules {
			if m := re.FindStringSubmatch(subject); m != nil {
				ev := strings.TrimRight(strings.TrimSpace(m[1]), "!.")
				return []finding{{subject: SelfAnchor, phrase: subject, claim: newClaim{Predicate: PredAttends,
					Value: map[string]any{"event": ev}, Qualifiers: map[string]any{"platform": platform}, Method: MethodStated, Confidence: 1}}}
			}
		}
		return nil
	}
	if senderNetwork(from) == "facebook" {
		if m := regexp.MustCompile(`^` + name + ` is going to (.+?)$`).FindStringSubmatch(subject); m != nil {
			if who := names.find(m[1]); who != "" {
				return []finding{{subject: who, phrase: subject, pointer: networkPointer["facebook"], claim: newClaim{Predicate: PredAttends,
					Value: map[string]any{"event": strings.TrimSpace(m[2])}, Qualifiers: map[string]any{"platform": "facebook"},
					Method: MethodStated, Confidence: 0.9}}}
			}
		}
	}
	return nil
}

// ---- the user's word on facts ----

func rejectKey(subject, pred, value string) string { return subject + "|" + pred + "|" + value }

// rejectedClaims replays Not right: subject, predicate and value never derived again.
func (g *Graph) rejectedClaims(ctx context.Context) (map[string]bool, error) {
	db, err := g.conn(false)
	if err != nil {
		return map[string]bool{}, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT args FROM g_user_op WHERE kind = 'reject'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var raw string
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		var a struct {
			Subject, Predicate, Value string
		}
		_ = json.Unmarshal([]byte(raw), &a)
		out[rejectKey(a.Subject, a.Predicate, a.Value)] = true
	}
	return out, rows.Err()
}

// actOnFact handles Confirm and Not right on a fact card or moment ("fact:<claim id>").
func (g *Graph) actOnFact(ctx context.Context, claimID int64, action string) error {
	db, err := g.conn(false)
	if err != nil {
		return err
	}
	var subject, pred, value string
	if err = db.QueryRowContext(ctx, `SELECT e.key, c.predicate, c.value FROM g_claim c JOIN g_entity e ON e.id = c.subject WHERE c.id = ?`,
		claimID).Scan(&subject, &pred, &value); err != nil {
		return errUnknown("fact", fmt.Sprint(claimID))
	}
	args := map[string]any{"subject": subject, "predicate": pred, "value": value, "claim": claimID}
	switch action {
	case "confirm":
		if _, err = db.ExecContext(ctx, `UPDATE g_claim SET confidence = 1 WHERE id = ?`, claimID); err != nil {
			return err
		}
	case "reject":
		if _, err = db.ExecContext(ctx, `UPDATE g_claim SET status = ?, valid_to = ? WHERE id = ?`, StatusRejected, g.now().UnixMilli(), claimID); err != nil {
			return err
		}
	}
	return g.appendOp(ctx, action, args)
}

// ---- moments and Recently ----

// factMoments are moments for claims from text, network emails, statuses and event emails, newer
// than since, optionally only for some subjects.
func (g *Graph) factMoments(ctx context.Context, since int64, anchors []string, hidden map[string]bool) ([]Moment, error) {
	db, err := g.conn(true)
	if err != nil {
		return nil, nil
	}
	srcs := []string{SourceTextMessages, SourceTextEmail, SourceNetworkMail, SourceStatus, SourceEventMail}
	q := `SELECT c.id, e.key, c.predicate, c.value, c.qualifiers, c.method, c.confidence, o.source, o.observed_ts, o.pointer_url, o.raw
		FROM g_claim c JOIN g_entity e ON e.id = c.subject JOIN g_claim_evidence ev ON ev.claim_id = c.id
		JOIN g_observation o ON o.id = ev.observation_id
		WHERE c.status = 'active' AND o.source IN (` + placeholders(len(srcs)) + `) AND o.observed_ts >= ?`
	args := []any{}
	for _, s := range srcs {
		args = append(args, s)
	}
	args = append(args, since)
	if anchors != nil {
		if len(anchors) == 0 {
			return nil, nil
		}
		q += ` AND e.key IN (` + placeholders(len(anchors)) + `)`
		for _, a := range anchors {
			args = append(args, a)
		}
	}
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	type row struct {
		id                                int64
		subject, pred, value, quals, meth string
		conf                              float64
		source                            string
		ts                                int64
		pointer, raw                      string
	}
	var rs []row
	seen := map[int64]bool{}
	for rows.Next() {
		var r row
		if err = rows.Scan(&r.id, &r.subject, &r.pred, &r.value, &r.quals, &r.meth, &r.conf, &r.source, &r.ts, &r.pointer, &r.raw); err != nil {
			rows.Close()
			return nil, err
		}
		if !seen[r.id] {
			seen[r.id] = true
			rs = append(rs, r)
		}
	}
	rows.Close()
	var subjects []string
	for _, r := range rs {
		subjects = append(subjects, r.subject)
	}
	pids := g.personsOfAnchors(ctx, dedupe(subjects))
	ps, err := g.loadPeople(ctx, pids, nil)
	if err != nil {
		return nil, err
	}
	var out []Moment
	for _, r := range rs {
		p := ps.byAnchor[r.subject]
		if p == nil || p.self || p.hidden(hidden) || r.pred == PredBornOn {
			continue // birthdays from text feed the birthday cards instead
		}
		c := &claim{predicate: r.pred, method: r.meth}
		_ = json.Unmarshal([]byte(r.value), &c.value)
		_ = json.Unmarshal([]byte(r.quals), &c.qualifiers)
		line := factLine(c)
		if line == "" {
			continue
		}
		var raw struct {
			Item           string `json:"item"`
			ConversationID int64  `json:"conversation_id"`
			Phrase         string `json:"phrase"`
		}
		_ = json.Unmarshal([]byte(r.raw), &raw)
		src := factSource(r.source, c)
		why := []Evidence{{Source: r.source, Label: src, TS: r.ts, Note: quote(raw.Phrase)}}
		actions := []string{"dismiss"}
		if r.meth == MethodInferred && r.conf < 1 {
			actions = []string{"confirm", "reject", "dismiss"}
		}
		out = append(out, Moment{PersonID: p.ID, Key: fmt.Sprintf("%s:%d", KindFact, r.id), Kind: KindFact, TS: r.ts, Line: line,
			Source: src, Why: why, PointerURL: r.pointer, Actions: actions, ConversationID: raw.ConversationID})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].TS < out[j].TS })
	return out, nil
}

func dedupe(s []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range s {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

func quote(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if len(s) > 120 {
		s = s[:120] + "…"
	}
	return "“" + s + "”"
}

// factLine says a fact in one line.
func factLine(c *claim) string {
	net := networkLabel[c.qual("network")]
	switch c.predicate {
	case PredLivesIn:
		return "Moved to " + c.str("city")
	case PredWorksAt:
		return "Started at " + c.str("org")
	case PredLifeEvent:
		if c.str("kind") == "engaged" {
			return "Got engaged"
		}
		return "Got married"
	case PredJobChange:
		s := "New position"
		if t := c.str("title"); t != "" {
			s += ": " + t
		}
		if o := c.str("org"); o != "" {
			s += " at " + o
		}
		return s
	case PredWorkAnniversary:
		return fmt.Sprintf("%s years at %s", c.str("years"), c.str("org"))
	case PredPosted:
		switch c.str("what") {
		case "status":
			return "Posted a status"
		case "story":
			return "Added to their story on " + net
		}
		return "Posted on " + net
	case PredAttends:
		return "Going to " + c.str("event")
	}
	return ""
}

func factSource(source string, c *claim) string {
	switch source {
	case SourceTextMessages:
		return "From their message"
	case SourceTextEmail:
		return "From their email"
	case SourceNetworkMail:
		return "From " + networkLabel[c.qual("network")] + "'s email"
	case SourceStatus:
		return "From WhatsApp"
	case SourceEventMail:
		if p := c.qual("platform"); p != "" && p != "facebook" {
			return "From your " + p + " email"
		}
		return "From Facebook's email"
	}
	return sourceName(source)
}

// recentFactMoments are the last 14 days' fact moments, for the hub's lines and Recently.
func recentFactMoments(ctx context.Context, g *Graph, day0 time.Time, hidden map[string]bool) ([]Moment, error) {
	ms, err := g.factMoments(ctx, day0.AddDate(0, 0, -recentDays).UnixMilli(), nil, hidden)
	if err != nil {
		return nil, err
	}
	var out []Moment
	for _, m := range ms {
		if m.PersonID != 0 {
			out = append(out, m)
		}
	}
	return out, nil
}
