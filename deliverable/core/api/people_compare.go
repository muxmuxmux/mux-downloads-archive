package api

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"most/core/graph"
	"most/core/graph/geo"
	"most/core/people"
	"most/core/sources/gphotos"
	"most/core/store"
)

type comparePeopleParams struct {
	PersonIDs []int64 `json:"person_ids"`
	ProfileID string  `json:"profile_id"`
}

type compareSource struct {
	Source  string `json:"source"`
	Network string `json:"network"`
	Label   string `json:"label,omitempty"`
}

type compareDetail struct {
	Kind    string          `json:"kind"`
	Value   string          `json:"value"`
	Sources []compareSource `json:"sources"`
}

type comparePerson struct {
	ID        int64           `json:"id"`
	Name      string          `json:"name"`
	Photo     string          `json:"photo,omitempty"`
	Networks  []string        `json:"networks,omitempty"`
	Details   []compareDetail `json:"details,omitempty"`
	photoKeys []string
}

type compareLinkKind struct {
	Kind     string   `json:"kind"`
	Count    int      `json:"count"`
	Evidence []string `json:"evidence"`
}

type compareLink struct {
	A     int64             `json:"a"`
	B     int64             `json:"b"`
	Kinds []compareLinkKind `json:"kinds"`
}

type compareMutual struct {
	Person      comparePerson `json:"person"`
	SelectedIDs []int64       `json:"selected_ids"`
	Links       []compareLink `json:"links"`
}

type compareGroup struct {
	ConversationID int64   `json:"conversation_id"`
	Title          string  `json:"title"`
	Network        string  `json:"network"`
	Avatar         string  `json:"avatar,omitempty"`
	SelectedIDs    []int64 `json:"selected_ids"`
	CurrentIDs     []int64 `json:"current_ids"`
	ObservedIDs    []int64 `json:"observed_ids"`
}

type compareMatch struct {
	PersonID int64           `json:"person_id"`
	Sources  []compareSource `json:"sources"`
}

type compareSharedDetail struct {
	Kind        string         `json:"kind"`
	Value       string         `json:"value"`
	SelectedIDs []int64        `json:"selected_ids"`
	Matches     []compareMatch `json:"matches"`
}

type comparePlaces struct {
	PersonID int64                  `json:"person_id"`
	Places   []graph.PersonMapPlace `json:"places"`
}

type comparePeopleResult struct {
	People                 []comparePerson       `json:"people"`
	DirectLinks            []compareLink         `json:"direct_links"`
	MutualPeople           []compareMutual       `json:"mutual_people"`
	SharedGroups           []compareGroup        `json:"shared_groups"`
	SharedDetails          []compareSharedDetail `json:"shared_details"`
	Places                 []comparePlaces       `json:"places"`
	GraphProjectionLimited bool                  `json:"graph_projection_limited"`
}

const compareProjectionMaxPeople = 50

var errCompareProfile = errors.New("the active profile changed")
var errComparePerson = errors.New("a selected person is unavailable in the active profile")

func (c *Core) checkCompareProfile(ctx context.Context, profile string) error {
	prefs, err := c.reads.Prefs(ctx, "")
	if err != nil {
		return err
	}
	active := prefs["profile.active"]
	if active == "" {
		active = store.GlobalProfile
	}
	if profile != active {
		return errCompareProfile
	}
	if profile == store.EverythingProfile || profile == store.GlobalProfile {
		return nil
	}
	p, err := c.reads.GetProfile(ctx, profile)
	if err == nil && p == nil {
		return errCompareProfile
	}
	return err
}

func compareSelection(ids []int64) (map[int64]bool, error) {
	selected := make(map[int64]bool, len(ids))
	for _, id := range ids {
		if id <= 0 || selected[id] {
			return nil, errors.New("select two or more distinct people")
		}
		selected[id] = true
	}
	if len(selected) < 2 {
		return nil, errors.New("select two or more distinct people")
	}

	return selected, nil
}

func (c *Core) comparePeople(ctx context.Context, p comparePeopleParams) (*comparePeopleResult, error) {
	if err := c.checkCompareProfile(ctx, p.ProfileID); err != nil {
		return nil, err
	}
	selected, err := compareSelection(p.PersonIDs)
	if err != nil {
		return nil, err
	}

	scope, err := c.newCompareScope(ctx, p.ProfileID)
	if err != nil {
		return nil, err
	}
	known := scope.known
	graphOn := c.graph != nil && c.graph.On()
	out := &comparePeopleResult{
		People: []comparePerson{}, DirectLinks: []compareLink{}, MutualPeople: []compareMutual{},
		SharedGroups: []compareGroup{}, SharedDetails: []compareSharedDetail{}, Places: []comparePlaces{},
	}
	for _, id := range p.PersonIDs {
		if !known[id] {
			return nil, errComparePerson
		}
		person, err := c.compareContact(ctx, p.ProfileID, scope, id)
		if err != nil {
			return nil, err
		}
		out.People = append(out.People, person)
		places, err := c.comparePlacesFor(ctx, person)
		if err != nil {
			return nil, err
		}
		out.Places = append(out.Places, comparePlaces{id, places})
	}
	out.SharedDetails = compareCommonDetails(out.People)

	evidence, err := c.compareConversationEvidence(ctx, scope.newChatScope, p.PersonIDs)
	if err != nil {
		return nil, err
	}
	links := compareLinkSet{}
	for _, record := range evidence {
		out.addConversationEvidence(links, record, p.PersonIDs, selected, known)
	}
	if graphOn {
		manual, err := c.graph.ManualConnections(ctx, p.ProfileID)
		if err != nil {
			return nil, err
		}
		for _, link := range manual {
			a, b := link.A.ID, link.B.ID
			if known[a] && known[b] && (selected[a] || selected[b]) {
				links.add(a, b, graph.SourceManualConnection, link.Label)
			}
		}
	}
	out.projectCompanies(links)
	if err := c.finishCompareLinks(ctx, p, scope, selected, out, links); err != nil {
		return nil, err
	}
	if err := c.checkCompareScope(ctx, p.ProfileID, scope); err != nil {
		return nil, err
	}
	return out, nil
}

// Keep complete selected group membership while limiting inferred pair links.
func (out *comparePeopleResult) addConversationEvidence(links compareLinkSet, record compareEvidence,
	order []int64, selected, known map[int64]bool) {
	isGroup := record.kind == graph.EdgeGroup || record.kind == "email_group"
	if isGroup {
		group := compareGroup{record.id, record.title, record.network, record.avatar, []int64{}, []int64{}, []int64{}}
		for _, id := range order {
			current, member := record.members[id]
			if !member {
				continue
			}
			group.SelectedIDs = append(group.SelectedIDs, id)
			if current {
				group.CurrentIDs = append(group.CurrentIDs, id)
			} else {
				group.ObservedIDs = append(group.ObservedIDs, id)
			}
		}
		if len(group.SelectedIDs) > 1 {
			out.SharedGroups = append(out.SharedGroups, group)
		}
	}
	if record.kind == "email_group" {
		return // Email links cite the exact item rather than everyone in the thread.
	}
	ids := make([]int64, 0, min(len(record.members), compareProjectionMaxPeople))
	for id := range record.members {
		if !known[id] {
			continue
		}
		if len(ids) == compareProjectionMaxPeople {
			out.GraphProjectionLimited = true
			return
		}
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for i, a := range ids {
		for _, b := range ids[i+1:] {
			if selected[a] || selected[b] {
				links.add(a, b, record.kind, record.title)
			}
		}
	}
}

func (out *comparePeopleResult) projectCompanies(links compareLinkSet) {
	for _, detail := range out.SharedDetails {
		if detail.Kind != "company" {
			continue
		}
		if len(detail.SelectedIDs) > compareProjectionMaxPeople {
			out.GraphProjectionLimited = true
			continue
		}
		for i, a := range detail.SelectedIDs {
			for _, b := range detail.SelectedIDs[i+1:] {
				links.add(a, b, graph.EdgeOrg, detail.Value)
			}
		}
	}
}

func (c *Core) compareContact(ctx context.Context, profile string, scope compareScope, id int64) (comparePerson, error) {
	summaries, err := c.peopleReads.Summaries(ctx, []int64{id})
	if err != nil {
		return comparePerson{}, err
	}
	identities := scope.identities(summaries[id])
	if len(identities) == 0 {
		return comparePerson{}, errComparePerson
	}
	return c.compareContactProjection(ctx, profile, scope, summaries[id], identities)
}

func (c *Core) compareContactProjection(ctx context.Context, profile string, scope compareScope, summary *people.PersonSummary, identities []*people.IdentityInfo) (comparePerson, error) {
	details, err := c.contactDetails(ctx, summary.ID, profile, identities)
	if err != nil {
		return comparePerson{}, err
	}
	safe := scope.safeIdentities(identities)
	person := c.compareHeader(scope, summary, identities, safe, c.compareSavedName(summary, safe))
	person.Details = []compareDetail{}
	for _, identity := range safe {
		if identity.Network == gphotos.Network {
			person.photoKeys = append(person.photoKeys, identity.NativeID)
		}
	}
	sharedIdentity := map[int64]bool{}
	for _, identity := range identities {
		sharedIdentity[identity.ID] = scope.sharedIdentity(identity)
	}
	for _, row := range details.Rows {
		// Keep the value from an included source, as rows can group display variants.
		visible := compareDetail{Kind: row.Kind, Sources: []compareSource{}}
		for _, src := range row.Sources {
			if src.accountID == "" && src.Network != "most" && sharedIdentity[src.IdentityID] {
				continue
			}
			if visible.Value == "" {
				visible.Value = src.Value
			}
			s := compareSource{Source: src.Collection, Network: src.Network, Label: src.Label}
			if s.Source == "" {
				s.Source = src.Network
			}
			if !slices.Contains(visible.Sources, s) {
				visible.Sources = append(visible.Sources, s)
			}
		}
		if visible.Value == "" {
			continue
		}
		if row.Kind == "name" && person.Name == "" {
			person.Name = visible.Value
		}
		person.Details = append(person.Details, visible)
	}
	if person.Name == "" {
		person.Name = "Unnamed contact"
	}
	return person, nil
}

func compareCommonDetails(persons []comparePerson) []compareSharedDetail {
	byValue := map[string]*compareSharedDetail{}
	var order []string
	for _, person := range persons {
		for _, detail := range person.Details {
			if detail.Kind == "custom" || detail.Kind == "note" {
				continue
			}
			key := contactDetailKey(store.ContactDetailValue{Kind: detail.Kind, Value: detail.Value})
			match := byValue[key]
			if match == nil {
				match = &compareSharedDetail{Kind: detail.Kind, Value: detail.Value}
				byValue[key] = match
				order = append(order, key)
			}
			// Matches are accumulated in person order and deduplicated within each person.
			if len(match.SelectedIDs) == 0 || match.SelectedIDs[len(match.SelectedIDs)-1] != person.ID {
				match.SelectedIDs = append(match.SelectedIDs, person.ID)
				match.Matches = append(match.Matches, compareMatch{person.ID, detail.Sources})
			}
		}
	}
	out := []compareSharedDetail{}
	for _, key := range order {
		if item := byValue[key]; len(item.SelectedIDs) > 1 {
			out = append(out, *item)
		}
	}
	return out
}

func (c *Core) comparePlacesFor(ctx context.Context, person comparePerson) ([]graph.PersonMapPlace, error) {
	out := []graph.PersonMapPlace{}
	seen := map[int]int{}
	add := func(value, source, evidence string, ts int64) {
		city, ok := geo.Locate(value)
		if !ok {
			return
		}
		if index, exists := seen[city.ID]; exists {
			if source == gphotos.Network {
				out[index].HasPhotoEvidence = true
				out[index].SupportingEvidence = append(out[index].SupportingEvidence, graph.Evidence{Source: source, Label: evidence, TS: ts})
			}
			return
		}
		seen[city.ID] = len(out)
		out = append(out, graph.PersonMapPlace{
			ID: fmt.Sprintf("compare/%d/%d", person.ID, city.ID), Label: city.Name,
			City: city.Name, Region: city.Region, Country: city.Country, Lat: city.Lat, Lon: city.Lon,
			Precision: graph.PrecisionCity, Approximate: true, Source: source, Evidence: evidence,
			TS: ts, Primary: len(out) == 0, HasPhotoEvidence: source == gphotos.Network,
		})
	}
	for _, detail := range person.Details {
		if detail.Kind == "city" || detail.Kind == "postal" {
			add(detail.Value, detail.Sources[0].Network, detail.Value, 0)
		}
	}
	if len(person.photoKeys) > 0 && c.graph != nil && c.graph.On() && c.graph.SourceOn(ctx, graph.SourceGPhotos) {
		cities, err := gphotos.TaggedCities(ctx, c.reads, person.photoKeys)
		if err != nil {
			return nil, err
		}
		for _, city := range cities {
			label := "1 photo"
			if city.Count > 1 {
				label = fmt.Sprintf("%d photos", city.Count)
			}
			add(city.Name, gphotos.Network, label, city.Last)
		}
	}
	return out, nil
}

type compareLinkKey struct{ a, b int64 }
type compareLinkSet map[compareLinkKey]map[string]*compareLinkKind

func (links compareLinkSet) add(a, b int64, kind, title string) {
	key := compareLinkKey{min(a, b), max(a, b)}
	if links[key] == nil {
		links[key] = map[string]*compareLinkKind{}
	}
	value := links[key][kind]
	if value == nil {
		value = &compareLinkKind{Kind: kind, Evidence: []string{}}
		links[key][kind] = value
	}
	value.Count++
	if title != "" && !slices.Contains(value.Evidence, title) {
		value.Evidence = append(value.Evidence, title)
	}
}

func (c *Core) finishCompareLinks(ctx context.Context, p comparePeopleParams, scope compareScope, selected map[int64]bool,
	out *comparePeopleResult, links compareLinkSet) error {
	mutuals := map[int64]map[int64]compareLink{}
	for key, kinds := range links {
		row := compareLink{A: key.a, B: key.b, Kinds: []compareLinkKind{}}
		for _, kind := range kinds {
			slices.Sort(kind.Evidence)
			row.Kinds = append(row.Kinds, *kind)
		}
		slices.SortFunc(row.Kinds, func(a, b compareLinkKind) int { return strings.Compare(a.Kind, b.Kind) })
		if selected[key.a] && selected[key.b] {
			out.DirectLinks = append(out.DirectLinks, row)
			continue
		}
		a, b := key.a, key.b
		if !selected[a] {
			a, b = b, a
		}
		if mutuals[b] == nil {
			mutuals[b] = map[int64]compareLink{}
		}
		mutuals[b][a] = row
	}
	slices.SortFunc(out.DirectLinks, func(a, b compareLink) int {
		if a.A == b.A {
			return compareID(a.B, b.B)
		}
		return compareID(a.A, b.A)
	})
	for id, links := range mutuals {
		if len(links) < 2 {
			continue
		}
		person, err := c.compareContact(ctx, p.ProfileID, scope, id)
		if errors.Is(err, errComparePerson) {
			continue
		}
		if err != nil {
			return err
		}
		person.Details = nil
		row := compareMutual{Person: person, SelectedIDs: []int64{}, Links: []compareLink{}}
		for _, selectedID := range p.PersonIDs {
			if link, exists := links[selectedID]; exists {
				row.SelectedIDs = append(row.SelectedIDs, selectedID)
				row.Links = append(row.Links, link)
			}
		}
		out.MutualPeople = append(out.MutualPeople, row)
	}
	slices.SortFunc(out.MutualPeople, func(a, b compareMutual) int {
		if len(a.SelectedIDs) != len(b.SelectedIDs) {
			return len(b.SelectedIDs) - len(a.SelectedIDs)
		}
		return compareID(a.Person.ID, b.Person.ID)
	})
	return nil
}

func compareID(a, b int64) int {
	if a == b {
		return 0
	}
	if a < b {
		return -1
	}
	return 1
}
