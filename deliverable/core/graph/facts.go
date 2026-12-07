package graph

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

// Evidence is one row of Why do I see this? (graph.md "Today").
type Evidence struct {
	Source string `json:"source"`
	// Label says where it came from in plain words: "Phone contact card 'Nadja Ford'".
	Label string `json:"label"`
	// TS is when it was observed (read), 0 when not dated.
	TS int64 `json:"ts,omitempty"`
	// Note adds a detail: "41 conversations, usually every 9 days".
	Note   string `json:"note,omitempty"`
	Method string `json:"method,omitempty"`
}

// claim is one active claim with its evidence.
type claim struct {
	id         int64
	subject    string // anchor
	predicate  string
	value      map[string]any
	qualifiers map[string]any
	method     string
	confidence float64
	sources    []string
	refs       []string
	observed   int64 // the newest supporting observation
	evidence   []Evidence
}

func (c *claim) num(k string) int {
	if f, ok := c.value[k].(float64); ok {
		return int(f)
	}
	return 0
}

func (c *claim) str(k string) string {
	s, _ := c.value[k].(string)
	return s
}

func (c *claim) qual(k string) string {
	s, _ := c.qualifiers[k].(string)
	return s
}

// activeClaims reads the active claims of predicates, optionally only of some subjects.
func (g *Graph) activeClaims(ctx context.Context, predicates []string, anchors []string) ([]*claim, error) {
	db, err := g.conn(false)
	if err != nil {
		return nil, err
	}
	q := `SELECT c.id, e.key, c.predicate, c.value, c.qualifiers, c.method, c.confidence, o.source, o.source_ref, o.observed_ts
		FROM g_claim c JOIN g_entity e ON e.id = c.subject
		JOIN g_claim_evidence ev ON ev.claim_id = c.id AND ev.role = 'supports'
		JOIN g_observation o ON o.id = ev.observation_id
		WHERE c.status = 'active' AND c.predicate IN (` + placeholders(len(predicates)) + `)`
	args := make([]any, 0, len(predicates)+len(anchors))
	for _, p := range predicates {
		args = append(args, p)
	}
	if anchors != nil {
		if len(anchors) == 0 {
			return nil, nil
		}
		q += ` AND e.key IN (` + placeholders(len(anchors)) + `)`
		for _, a := range anchors {
			args = append(args, a)
		}
	}
	q += ` ORDER BY c.id`
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*claim
	byID := map[int64]*claim{}
	for rows.Next() {
		var id, ts int64
		var subject, pred, value, quals, method, source, ref string
		var confidence float64
		if err = rows.Scan(&id, &subject, &pred, &value, &quals, &method, &confidence, &source, &ref, &ts); err != nil {
			return nil, err
		}
		c := byID[id]
		if c == nil {
			c = &claim{id: id, subject: subject, predicate: pred, method: method, confidence: confidence}
			_ = json.Unmarshal([]byte(value), &c.value)
			_ = json.Unmarshal([]byte(quals), &c.qualifiers)
			byID[id] = c
			out = append(out, c)
		}
		c.sources = append(c.sources, source)
		c.refs = append(c.refs, ref)
		if ts > c.observed {
			c.observed = ts
		}
	}
	return out, rows.Err()
}

// describeEvidence fills each claim's evidence rows in plain words.
func describeEvidence(claims []*claim, ps *people) {
	for _, c := range claims {
		c.evidence = c.evidence[:0]
		seen := map[string]bool{}
		for i, src := range c.sources {
			ref := c.refs[i]
			if seen[src+ref] {
				continue
			}
			seen[src+ref] = true
			label := sourceName(src)
			if src == SourceContacts {
				name := ""
				if ps != nil {
					name = ps.name[ref]
				}
				if name != "" {
					label = fmt.Sprintf("Phone contact card '%s'", name)
				} else {
					label = "Phone contact card"
				}
			}
			c.evidence = append(c.evidence, Evidence{Source: src, Label: label, TS: c.observed, Method: c.method})
		}
	}
}

func sourceName(id string) string {
	if s := sourceByID(id); s != nil {
		return s.Name
	}
	return id
}

var methodRank = map[string]int{MethodStated: 0, MethodObserved: 1, MethodInferred: 2}

// resolve orders one person's claims of a predicate (graph.md "Resolving facts"): stated over
// observed over inferred, then the most trusted source, then the most recently observed.
func resolve(claims []*claim) []*claim {
	out := append([]*claim(nil), claims...)
	best := func(c *claim) int {
		r := 99
		for _, s := range c.sources {
			if t := trustRank(c.predicate, s); t < r {
				r = t
			}
		}
		return r
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if methodRank[a.method] != methodRank[b.method] {
			return methodRank[a.method] < methodRank[b.method]
		}
		if best(a) != best(b) {
			return best(a) < best(b)
		}
		if a.observed != b.observed {
			return a.observed > b.observed
		}
		return a.id < b.id
	})
	return out
}

// Fact is one resolved fact for a profile.
type Fact struct {
	Predicate string `json:"predicate"`
	Label     string `json:"label"`
	// Text is the value in words: "14 March 1988 (38)", "Staff Engineer at Stripe".
	Text    string     `json:"text"`
	Date    string     `json:"date,omitempty"`
	Sources []Evidence `json:"sources"`
	// Others are disagreeing values with their sources.
	Others []FactValue `json:"others,omitempty"`
}

// FactValue is one other value of a fact.
type FactValue struct {
	Text    string     `json:"text"`
	Date    string     `json:"date,omitempty"`
	Sources []Evidence `json:"sources"`
}

// PersonFacts is a person's resolved facts, for the contact profile. It is empty while Graph is
// off or paused, or the person is hidden from Graph.
func (g *Graph) PersonFacts(ctx context.Context, personID int64) ([]Fact, error) {
	return g.PersonFactsInScope(ctx, personID, nil, nil)
}

// PersonFactsInScope resolves the facts attached to authorized identity anchors and archive owners.
func (g *Graph) PersonFactsInScope(ctx context.Context, personID int64, anchors, accounts map[string]bool) ([]Fact, error) {
	if _, err := g.conn(true); err != nil {
		return []Fact{}, nil
	}
	ps, err := g.loadPeople(ctx, []int64{personID}, nil)
	if err != nil {
		return nil, err
	}
	p := ps.byID[personID]
	hidden, err := g.hiddenAnchors(ctx)
	if err != nil {
		return nil, err
	}
	if p == nil || p.hidden(hidden) {
		return []Fact{}, nil
	}
	if anchors != nil {
		person := *p
		person.anchors = slices.DeleteFunc(slices.Clone(p.anchors), func(anchor string) bool { return !anchors[anchor] })
		p = &person
	}
	photos, err := g.photoFacts(ctx, p)
	if err != nil {
		return nil, err
	}
	out, err := g.contactFacts(ctx, p, ps)
	if err != nil {
		return nil, err
	}
	exports, err := g.fileExportFacts(ctx, personID, accounts)
	if err != nil {
		return nil, err
	}
	return append(append(out, exports...), photos...), nil
}

func (g *Graph) contactFacts(ctx context.Context, p *Person, ps *people) ([]Fact, error) {
	if !g.SourceOn(ctx, SourceContacts) {
		return []Fact{}, nil
	}
	preds := []string{PredBornOn, PredAnniversaryOn, PredWorksAt, PredLivesAt}
	claims, err := g.activeClaims(ctx, preds, p.anchors)
	if err != nil {
		return nil, err
	}
	describeEvidence(claims, ps)
	today := g.now().In(g.loc())
	out := []Fact{}
	for _, pred := range preds {
		var list []*claim
		for _, c := range claims {
			if c.predicate == pred {
				list = append(list, c)
			}
		}
		if len(list) == 0 {
			continue
		}
		list = resolve(list)
		info := predicateByID(pred)
		// One fact per distinct value; a single-valued predicate shows the winner and lists the rest.
		type group struct {
			text string
			date string
			ev   []Evidence
		}
		var groups []*group
		byText := map[string]*group{}
		for _, c := range list {
			t := claimText(c, today)
			if t == "" {
				continue
			}
			gr := byText[t]
			if gr == nil {
				gr = &group{text: t, date: claimProfileDate(c)}
				byText[t] = gr
				groups = append(groups, gr)
			}
			gr.ev = append(gr.ev, c.evidence...)
		}
		if len(groups) == 0 {
			continue
		}
		if info.Many {
			for _, gr := range groups {
				out = append(out, Fact{Predicate: pred, Label: claimLabel(pred, list, gr.text, today), Text: gr.text, Date: gr.date, Sources: gr.ev})
			}
			continue
		}
		f := Fact{Predicate: pred, Label: info.Label, Text: groups[0].text, Date: groups[0].date, Sources: groups[0].ev}
		for _, gr := range groups[1:] {
			f.Others = append(f.Others, FactValue{Text: gr.text, Date: gr.date, Sources: gr.ev})
		}
		out = append(out, f)
	}
	return out, nil
}

func claimProfileDate(c *claim) string {
	if c.predicate != PredBornOn && c.predicate != PredAnniversaryOn {
		return ""
	}
	month, day, year := c.num("month"), c.num("day"), c.num("year")
	if month < 1 || month > 12 || day < 1 || day > 31 {
		return ""
	}
	if year <= 0 {
		return fmt.Sprintf("--%02d-%02d", month, day)
	}
	return fmt.Sprintf("%04d-%02d-%02d", year, month, day)
}

// claimLabel is the row label of a many-valued fact: an anniversary's own label, an address's.
func claimLabel(pred string, list []*claim, text string, today time.Time) string {
	for _, c := range list {
		if claimText(c, today) != text {
			continue
		}
		if l := c.qual("label"); l != "" {
			return strings.ToUpper(l[:1]) + l[1:]
		}
		if pred == PredAnniversaryOn && c.qual("type") == "other" {
			return "Date"
		}
	}
	return predicateByID(pred).Label
}

var monthNames = []string{"", "January", "February", "March", "April", "May", "June", "July", "August", "September",
	"October", "November", "December"}

// claimText is a claim's value in words.
func claimText(c *claim, today time.Time) string {
	switch c.predicate {
	case PredBornOn, PredAnniversaryOn:
		m, d, y := c.num("month"), c.num("day"), c.num("year")
		if m < 1 || m > 12 {
			return ""
		}
		s := fmt.Sprintf("%d %s", d, monthNames[m])
		if y > 0 {
			s += fmt.Sprintf(" %d", y)
			if c.predicate == PredBornOn {
				if age := ageOn(y, m, d, today); age >= 0 {
					s += fmt.Sprintf(" (%d)", age)
				}
			}
		}
		return s
	case PredWorksAt:
		org, title := c.str("org"), c.str("title")
		if title != "" && org != "" {
			return title + " at " + org
		}
		return org + title
	case PredLivesAt:
		if f := c.str("formatted"); f != "" {
			return strings.Join(strings.Fields(strings.ReplaceAll(f, "\n", ", ")), " ")
		}
		var parts []string
		for _, k := range []string{"city", "region", "country"} {
			if s := c.str(k); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ", ")
	}
	return ""
}

// ageOn is the age on a day of someone born on y-m-d.
func ageOn(y, m, d int, day time.Time) int {
	age := day.Year() - y
	if int(day.Month()) < m || (int(day.Month()) == m && day.Day() < d) {
		age--
	}
	return age
}
