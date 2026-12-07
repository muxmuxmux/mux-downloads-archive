package graph

import (
	"context"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Card facts (graph.md "Card facts"): the extra fields of each phone contact card, handed to Graph
// by the contacts source only while Graph is on.

const (
	cardExtractor        = "card"
	cardExtractorVersion = 1
)

// CardEvent is one dated event on a contact card.
type CardEvent struct {
	// Type is birthday, anniversary or other.
	Type  string `json:"type"`
	Label string `json:"label,omitempty"`
	// Date as the address book writes it: YYYY-MM-DD, --MM-DD, or a few looser forms.
	Date string `json:"date"`
}

// CardAddress is one postal address on a contact card, as written there.
type CardAddress struct {
	Formatted string `json:"formatted,omitempty"`
	City      string `json:"city,omitempty"`
	Region    string `json:"region,omitempty"`
	Country   string `json:"country,omitempty"`
	Label     string `json:"label,omitempty"`
}

// ContactCard is one contact card's Graph fields.
type ContactCard struct {
	// NativeID is the card identity's native_id, e.g. "device/<lookup key>".
	NativeID  string        `json:"native_id"`
	Events    []CardEvent   `json:"events,omitempty"`
	Addresses []CardAddress `json:"addresses,omitempty"`
	Company   string        `json:"company,omitempty"`
	Title     string        `json:"title,omitempty"`
	// Labels are the contact groups the user made that the card is in ("Family").
	Labels []string `json:"labels,omitempty"`
}

// CardResult says what a card ingest changed.
type CardResult struct {
	Cards   int `json:"cards"`
	Changed int `json:"changed"`
	Removed int `json:"removed"`
}

// IngestCards records one complete read of an address book (network, e.g. androidcontacts): a
// card whose fields changed gets a new observation and its claims are reconciled, and the
// observations of cards no longer in the list are deleted with what they alone supported. It does
// nothing while Graph is off or paused, or the source is switched off.
func (g *Graph) IngestCards(ctx context.Context, network, accountID string, cards []ContactCard) (*CardResult, error) {
	res := &CardResult{}
	db, err := g.conn(true)
	if err != nil {
		return res, nil
	}
	if !g.SourceOn(ctx, SourceContacts) {
		return res, nil
	}
	hidden, err := g.hiddenAnchors(ctx)
	if err != nil {
		return res, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return res, err
	}
	defer func() { _ = tx.Rollback() }()
	nowMS := g.now().UnixMilli()
	keep := map[string]bool{}
	for i := range cards {
		c := &cards[i]
		if strings.TrimSpace(c.NativeID) == "" {
			continue
		}
		anchor := network + "/" + c.NativeID
		if keep[anchor] {
			continue
		}
		keep[anchor] = true
		res.Cards++
		if hidden[anchor] {
			continue // Hide from Graph: nothing new is learned about them
		}
		raw := normalizeCard(c)
		obsID, isNew, err := addObservation(ctx, tx, &Observation{Source: SourceContacts, AccountID: accountID, SourceRef: anchor,
			ObservedTS: nowMS, Extractor: cardExtractor, ExtractorVersion: cardExtractorVersion, Raw: raw})
		if err != nil {
			return res, err
		}
		if !isNew {
			continue
		}
		subject, err := ensureEntity(ctx, tx, EntityIdentity, anchor, "")
		if err != nil {
			return res, err
		}
		derived, err := cardClaims(ctx, tx, raw)
		if err != nil {
			return res, err
		}
		changed, err := reconcileClaims(ctx, tx, subject, SourceContacts, anchor, obsID, derived, nowMS)
		if err != nil {
			return res, err
		}
		if changed {
			res.Changed++
		}
	}
	// Cards gone from the address book take their observations, and the claims only they held.
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT source_ref FROM g_observation WHERE source = ? AND source_ref LIKE ?`,
		SourceContacts, network+"/%")
	if err != nil {
		return res, err
	}
	var gone []string
	for rows.Next() {
		var ref string
		if err = rows.Scan(&ref); err != nil {
			rows.Close()
			return res, err
		}
		if !keep[ref] {
			gone = append(gone, ref)
		}
	}
	rows.Close()
	for _, ref := range gone {
		if _, err = deleteObservations(ctx, tx, `source = ? AND source_ref = ?`, SourceContacts, ref); err != nil {
			return res, err
		}
		res.Removed++
	}
	g.dropMoments()
	return res, tx.Commit()
}

// normalizeCard is the observation's raw payload: trimmed, with dates parsed and lists sorted, so
// a card read twice gives the same payload.
func normalizeCard(c *ContactCard) *ContactCard {
	out := &ContactCard{NativeID: c.NativeID, Company: strings.TrimSpace(c.Company), Title: strings.TrimSpace(c.Title)}
	for _, l := range c.Labels {
		if l = strings.Join(strings.Fields(l), " "); l != "" && !slices.Contains(out.Labels, l) {
			out.Labels = append(out.Labels, l)
		}
	}
	slices.Sort(out.Labels)
	for _, e := range c.Events {
		t := strings.ToLower(strings.TrimSpace(e.Type))
		if t != "birthday" && t != "anniversary" {
			t = "other"
		}
		if _, _, _, ok := ParseCardDate(e.Date); !ok {
			continue
		}
		out.Events = append(out.Events, CardEvent{Type: t, Label: strings.TrimSpace(e.Label), Date: strings.TrimSpace(e.Date)})
	}
	sort.Slice(out.Events, func(i, j int) bool {
		a, b := out.Events[i], out.Events[j]
		if a.Type != b.Type {
			return a.Type < b.Type
		}
		if a.Date != b.Date {
			return a.Date < b.Date
		}
		return a.Label < b.Label
	})
	for _, a := range c.Addresses {
		a = CardAddress{Formatted: strings.TrimSpace(a.Formatted), City: strings.TrimSpace(a.City), Region: strings.TrimSpace(a.Region),
			Country: strings.TrimSpace(a.Country), Label: strings.TrimSpace(a.Label)}
		if a.Formatted == "" && a.City == "" && a.Country == "" {
			continue
		}
		out.Addresses = append(out.Addresses, a)
	}
	sort.Slice(out.Addresses, func(i, j int) bool {
		return out.Addresses[i].Formatted+out.Addresses[i].City < out.Addresses[j].Formatted+out.Addresses[j].City
	})
	return out
}

// cardClaims derives the claims of one normalized card.
func cardClaims(ctx context.Context, db execer, c *ContactCard) ([]newClaim, error) {
	var out []newClaim
	for _, l := range c.Labels {
		out = append(out, newClaim{Predicate: PredLabelled, Value: map[string]any{"label": l}, Method: MethodStated, Confidence: 1})
	}
	birthday := false
	for _, e := range c.Events {
		y, m, d, _ := ParseCardDate(e.Date)
		v := map[string]any{"month": m, "day": d}
		if y > 0 {
			v["year"] = y
		}
		switch e.Type {
		case "birthday":
			if birthday {
				continue // one birthday per card; the first (sorted) wins
			}
			birthday = true
			out = append(out, newClaim{Predicate: PredBornOn, Value: v, Method: MethodStated, Confidence: 1})
		default:
			q := map[string]any{"type": e.Type}
			if e.Label != "" {
				q["label"] = e.Label
			}
			out = append(out, newClaim{Predicate: PredAnniversaryOn, Value: v, Qualifiers: q, Method: MethodStated, Confidence: 1})
		}
	}
	for _, a := range c.Addresses {
		v := map[string]any{}
		for k, s := range map[string]string{"formatted": a.Formatted, "city": a.City, "region": a.Region, "country": a.Country} {
			if s != "" {
				v[k] = s
			}
		}
		var q map[string]any
		if a.Label != "" {
			q = map[string]any{"label": a.Label}
		}
		out = append(out, newClaim{Predicate: PredLivesAt, Value: v, Qualifiers: q, Method: MethodStated, Confidence: 1})
	}
	if c.Company != "" {
		org, err := ensureEntity(ctx, db, EntityOrg, NormalizeOrg(c.Company), c.Company)
		if err != nil {
			return nil, err
		}
		v := map[string]any{"org": c.Company}
		if c.Title != "" {
			v["title"] = c.Title
		}
		out = append(out, newClaim{Predicate: PredWorksAt, Object: org, Value: v, Method: MethodStated, Confidence: 1})
	}
	return out, nil
}

var orgSuffix = regexp.MustCompile(`(?i)[,.]?\s+(inc|inc\.|llc|ltd|ltd\.|gmbh|s\.r\.o\.|sro|a\.s\.|corp|corp\.|co\.)$`)

// NormalizeOrg is an org entity's key: lowercased, spaces folded, a legal suffix dropped, so
// "Stripe, Inc." and "stripe" are one org.
func NormalizeOrg(name string) string {
	s := strings.Join(strings.Fields(name), " ")
	for {
		t := orgSuffix.ReplaceAllString(s, "")
		if t == s {
			break
		}
		s = t
	}
	return strings.ToLower(strings.TrimSpace(s))
}

var (
	isoDate      = regexp.MustCompile(`^(\d{4})-(\d{1,2})-(\d{1,2})`)
	yearlessDate = regexp.MustCompile(`^--(\d{1,2})-?(\d{1,2})$`)
	compactDate  = regexp.MustCompile(`^(\d{4})(\d{2})(\d{2})$`)
	dottedDate   = regexp.MustCompile(`^(\d{1,2})\.\s*(\d{1,2})\.\s*(\d{4})$`)
	slashDate    = regexp.MustCompile(`^(\d{1,2})/(\d{1,2})/(\d{4})$`)
)

// ParseCardDate reads a contact card's date, including recognizable legacy display formats
// (graph.md "Card facts"). Years before 1900 (including placeholders such as 1604) are unknown.
func ParseCardDate(s string) (year, month, day int, ok bool) {
	s = strings.TrimSpace(s)
	m := isoDate.FindStringSubmatch(s)
	if m == nil {
		m = compactDate.FindStringSubmatch(s)
	}
	if m == nil {
		if y := yearlessDate.FindStringSubmatch(s); y != nil {
			m = []string{y[0], "0", y[1], y[2]}
		}
	}
	if m != nil {
		year, _ = strconv.Atoi(m[1])
		month, _ = strconv.Atoi(m[2])
		day, _ = strconv.Atoi(m[3])
	} else {
		year, month, day = parseDisplayCardDate(s)
	}
	if month < 1 || month > 12 || day < 1 || day > daysIn(month) {
		return 0, 0, 0, false
	}
	if year < 1900 {
		year = 0
	}
	return year, month, day, true
}

func parseDisplayCardDate(s string) (year, month, day int) {
	if m := dottedDate.FindStringSubmatch(s); m != nil {
		day, _ = strconv.Atoi(m[1])
		month, _ = strconv.Atoi(m[2])
		year, _ = strconv.Atoi(m[3])
		return year, month, day
	}
	if m := slashDate.FindStringSubmatch(s); m != nil {
		first, _ := strconv.Atoi(m[1])
		second, _ := strconv.Atoi(m[2])
		year, _ = strconv.Atoi(m[3])
		switch {
		case first > 12 || first == second:
			return year, second, first
		case second > 12:
			return year, first, second
		default:
			return 0, 0, 0
		}
	}
	for _, layout := range []string{"2 January 2006", "2 Jan 2006", "January 2, 2006", "Jan 2, 2006"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.Year(), int(t.Month()), t.Day()
		}
	}
	return 0, 0, 0
}

func daysIn(month int) int {
	switch month {
	case 2:
		return 29
	case 4, 6, 9, 11:
		return 30
	}
	return 31
}
