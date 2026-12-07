package graph

import (
	"context"
	"strings"
)

// The registries (graph.md "Registries"): everything that varies is an entry described as data.

// Source is one place Graph learns from. The settings screen is generated from these entries.
type Source struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Group string `json:"group"`
	// Reads says in plain words what the source reads.
	Reads string `json:"reads"`
	// Gives says what the user gets from it.
	Gives string `json:"gives"`
	// Class is green for every source built so far: local, sanctioned, no added account risk.
	Class string `json:"class"`
	// Handling is ingest (the content already reaches most) or pointer (only that it exists).
	Handling string `json:"handling"`
	// Hosts lists every host the source contacts; empty means it contacts nothing.
	Hosts []string `json:"hosts"`
	// Needs names the permission or account it needs.
	Needs     string `json:"needs"`
	DefaultOn bool   `json:"default_on"`
	// Stored is true when the source's knowledge is kept in graph.db (and Forget deletes it);
	// false when Graph computes it from the main store each time.
	Stored bool `json:"stored"`
	// Enabled is the user's switch, filled in for the settings screen.
	Enabled bool `json:"enabled"`
}

// Source IDs.
const (
	SourceContacts    = "androidcontacts"
	SourceCalendar    = "calendar"
	SourceHistory     = "history"
	SourceFileExports = "file_exports"
	// SourceGitHub is the GitHub people pass (github.md "People from GitHub"): its state lives in
	// each GitHub account's source state in most.db, which Graph reads.
	SourceGitHub = "github.people"
)

// Sources is the source registry.
var Sources = []Source{
	{ID: SourceContacts, Name: "Phone contacts", Group: "Contacts and calendar",
		Reads: "The birthday, anniversary and other dates, postal addresses, company and job title on each phone contact card.",
		Gives: "Birthdays and anniversaries in Today; addresses and employers on profiles.",
		Class: "green", Handling: "ingest", Hosts: []string{}, Needs: "Phone contacts on", DefaultOn: true, Stored: true},
	{ID: SourceCalendar, Name: "Phone calendar", Group: "Contacts and calendar",
		Reads: "The events mux already holds from your phone calendar, and who attends them.",
		Gives: "Upcoming events with your people in Today.",
		Class: "green", Handling: "ingest", Hosts: []string{}, Needs: "Phone calendar on", DefaultOn: true},
	{ID: SourceGitHub, Name: "GitHub people", Group: "Contacts and calendar",
		Reads: "Through each GitHub account: your non-fork repositories and who commits, opens pull requests and reviews in them, your organizations, their members and teams, and those people's public profiles and avatars. Paced at a tenth of GitHub's limits.",
		Gives: "Co-contributors and teammates with their profiles and pictures, and links between them.",
		Class: "green", Handling: "ingest", Hosts: []string{"api.github.com", "avatars.githubusercontent.com"}, Needs: "GitHub, through a signed-in account",
		DefaultOn: true, Stored: true},
	{ID: SourceFileExports, Name: "Account data exports", Group: "Contacts and calendar",
		Reads: "The connection dates and work details in LinkedIn imports, friendship dates in Messenger imports, and follow dates in Instagram imports.",
		Gives: "Relationship dates and work details on profiles.",
		Class: "green", Handling: "ingest", Hosts: []string{}, Needs: "A file imported through Settings → Import", DefaultOn: true},
	{ID: SourceHistory, Name: "Conversation rhythm", Group: "Your messages and mail",
		Reads: "When you and each person talked, and who wrote last. Only times and directions, never what was said.",
		Gives: "Reconnect: people you are drifting apart from.",
		Class: "green", Handling: "ingest", Hosts: []string{}, Needs: "Nothing", DefaultOn: true},
}

func sourceByID(id string) *Source {
	for i := range Sources {
		if Sources[i].ID == id {
			return &Sources[i]
		}
	}
	return nil
}

// Predicate is one kind of fact.
type Predicate struct {
	ID string `json:"id"`
	// Label names the fact on a profile.
	Label string `json:"label"`
	// Many is true when a subject can hold several at once (addresses), false for one (a birthday).
	Many bool `json:"many"`
	// Sensitivity is normal or private.
	Sensitivity string `json:"sensitivity"`
	// Trust orders sources, most trusted first.
	Trust []string `json:"trust"`
}

// Predicate IDs.
const (
	PredBornOn         = "born_on"
	PredAnniversaryOn  = "anniversary_on"
	PredLivesAt        = "lives_at"
	PredWorksAt        = "works_at"
	PredConnectedSince = "connected_since"
	PredLabelled       = "labelled"
)

// Predicates is the predicate registry.
var Predicates = []Predicate{
	{ID: PredBornOn, Label: "Birthday", Sensitivity: "normal", Trust: []string{"user", SourceContacts}},
	{ID: PredAnniversaryOn, Label: "Anniversary", Many: true, Sensitivity: "normal", Trust: []string{"user", SourceContacts}},
	{ID: PredLivesAt, Label: "Address", Many: true, Sensitivity: "private", Trust: []string{"user", SourceContacts}},
	{ID: PredWorksAt, Label: "Work", Sensitivity: "normal", Trust: []string{"user", SourceContacts, SourceFileExports}},
	{ID: PredLabelled, Label: "Contact label", Many: true, Sensitivity: "normal", Trust: []string{"user", SourceContacts}},
	{ID: PredConnectedSince, Label: "Connected since", Many: true, Sensitivity: "normal", Trust: []string{SourceFileExports}},
}

func predicateByID(id string) *Predicate {
	for i := range Predicates {
		if Predicates[i].ID == id {
			return &Predicates[i]
		}
	}
	return nil
}

// trustRank is a source's place in a predicate's trust order; lower is more trusted.
func trustRank(pred, source string) int {
	if p := predicateByID(pred); p != nil {
		for i, s := range p.Trust {
			if s == source {
				return i
			}
		}
		return len(p.Trust)
	}
	return 99
}

// SignalKind is one kind of card.
type SignalKind struct {
	ID      string   `json:"id"`
	Label   string   `json:"label"`
	Source  string   `json:"source"`
	Actions []string `json:"actions"`
}

// Signal kinds.
const (
	KindBirthday    = "birthday"
	KindAnniversary = "anniversary"
	KindEvent       = "event"
	KindFading      = "fading"
)

// SignalKinds is the signal-kind registry.
var SignalKinds = []SignalKind{
	{ID: KindBirthday, Label: "Birthdays", Source: SourceContacts, Actions: []string{"message", "dismiss", "hide_person"}},
	{ID: KindAnniversary, Label: "Anniversaries", Source: SourceContacts, Actions: []string{"message", "dismiss", "hide_person"}},
	{ID: KindEvent, Label: "Events with people", Source: SourceCalendar, Actions: []string{"open", "dismiss"}},
	{ID: KindFading, Label: "Reconnect", Source: SourceHistory, Actions: []string{"message", "snooze", "fine", "hide_person"}},
}

func signalKind(id string) *SignalKind {
	for i := range SignalKinds {
		if SignalKinds[i].ID == id {
			return &SignalKinds[i]
		}
	}
	return nil
}

// SourceList is the registry with the user's switches, for the settings screen.
func (g *Graph) SourceList(ctx context.Context) []Source {
	out := make([]Source, len(Sources))
	copy(out, Sources)
	for i := range out {
		out[i].Enabled = g.SourceOn(ctx, out[i].ID)
		if out[i].ID == SourceICS {
			out[i].Hosts = g.FeedHosts(ctx)
		}
	}
	return out
}

// SourceOn reports whether a source runs: Graph is on and the source's switch is on.
func (g *Graph) SourceOn(ctx context.Context, id string) bool {
	src := sourceByID(id)
	if src == nil {
		return false
	}
	db, err := g.conn(false)
	if err != nil {
		return false
	}
	v, err := metaGet(ctx, db, "source/"+id)
	if err != nil || v == "" {
		return src.DefaultOn
	}
	return v == "on"
}

// SetSourceOn sets a source's switch.
func (g *Graph) SetSourceOn(ctx context.Context, id string, on bool) error {
	if sourceByID(id) == nil {
		return errUnknown("source", id)
	}
	db, err := g.conn(false)
	if err != nil {
		return err
	}
	v := "off"
	if on {
		v = "on"
	}
	g.dropRhythm()
	if id == SourceGeocode {
		// Turning exact addresses off deletes every point found (graph.md "Exact addresses").
		if !on {
			if err := clearGeocodes(ctx, db); err != nil {
				return err
			}
		}
	}
	if id == SourceGeocode || id == SourceContacts || id == SourceCalendar {
		defer g.gen.Add(1) // invalidate cached map points and graph links for these sources
	}
	return metaSet(ctx, db, "source/"+id, v)
}

type unknownErr struct{ what, id string }

func (e unknownErr) Error() string { return "unknown " + e.what + " " + strings.TrimSpace(e.id) }

func errUnknown(what, id string) error { return unknownErr{what, id} }
