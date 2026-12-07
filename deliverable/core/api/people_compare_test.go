package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"most/core/graph"
	"most/core/knowledge"
	"most/core/sources/gphotos"
	"most/core/store"
)

func TestPeopleCompareScopesEveryEvidenceSource(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	const workAccount = "telegram:1"
	const privateAccount = "telegram:personal-fixture"
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	type fixturePerson struct {
		person, identity int64
		native, mxid     string
	}
	makePerson := func(network, native, name string) fixturePerson {
		t.Helper()
		p, _ := netPerson(t, c, network, name, native, "Fixture message")
		i := fixturePerson{person: p, native: native, mxid: "@" + native + ":most.local"}
		must(c.Store.DB.QueryRowContext(ctx, "SELECT id FROM most_identity WHERE network=? AND native_id=?", network, native).Scan(&i.identity))
		_, err := c.Store.DB.ExecContext(ctx, "UPDATE most_identity SET mxid=? WHERE id=?", i.mxid, i.identity)
		must(err)
		must(c.Store.AddIdentitySource(ctx, i.identity, network+":1", store.OriginDirectory, "friend", 0))
		return i
	}
	a := makePerson("telegram", "compare-a", "Alice Fixture")
	b := makePerson("telegram", "compare-b", "Bob Fixture")
	cel := makePerson("telegram", "compare-c", "Cel Fixture")
	d := makePerson("telegram", "compare-d", "Dana Fixture")
	x := makePerson("whatsapp", "compare-x", "Excluded Fixture")
	private := &store.Account{ID: privateAccount, Kind: "chat", Network: "telegram"}
	must(c.Store.UpsertAccount(ctx, private))

	work, err := c.Store.CreateProfile(ctx, "Fixture Work", "", "")
	must(err)
	must(c.Store.SetAccountMember(ctx, work.ID, workAccount, true))
	must(c.Store.SetPref(ctx, "", "profile.active", work.ID))
	for i, p := range []fixturePerson{a, b, cel} {
		facts := []knowledge.Fact{
			{Predicate: "contact.name", ValueType: "text", Value: []string{"Alice Fixture", "Bob Fixture", "Cel Fixture"}[i]},
			{Predicate: "employment.company", ValueType: "text", Value: "Example Studio"},
			{Predicate: "profile.location", ValueType: "text", Value: "Toronto, Canada"},
		}
		_, err := c.Store.RecordProviderProfile(ctx, workAccount, "telegram", p.native, facts)
		must(err)
		must(c.Store.AddIdentitySource(ctx, p.identity, privateAccount, store.OriginDirectory, "friend", 0))
		_, err = c.Store.RecordProviderProfile(ctx, privateAccount, "telegram", p.native,
			[]knowledge.Fact{{Predicate: "employment.company", ValueType: "text", Value: "Private Employer"}, {Predicate: "profile.location", ValueType: "text", Value: "London, United Kingdom"}})
		must(err)
	}
	makeGroup := func(account, title string, people ...fixturePerson) (int64, string) {
		t.Helper()
		room := "!" + strings.ReplaceAll(title, " ", "-") + ":most.local"
		id, _, err := c.Store.EnsureConversation(ctx, room, account, "group")
		must(err)
		_, err = c.Store.DB.ExecContext(ctx, "UPDATE most_conversation SET title=? WHERE id=?", title, id)
		must(err)
		for _, p := range people {
			must(c.Store.AddConversationIdentity(ctx, id, p.identity))
		}
		return id, room
	}
	groupID, room := makeGroup(workAccount, "Public Fixture Group", a, b, cel, d)
	makeGroup(privateAccount, "Private Fixture Group", a, b, cel, d, x)
	excludedConv, _ := makeGroup(workAccount, "Excluded Fixture Group", a, b, cel, d)
	must(c.Store.ExcludeThread(ctx, store.ConversationThreadID(excludedConv), work.ID, true))
	membership := func(room string, p fixturePerson, status string) {
		t.Helper()
		must(c.Store.PutState(ctx, &store.StateEvent{RoomID: room, Type: "m.room.member", StateKey: p.mxid,
			Content: json.RawMessage(fmt.Sprintf(`{"membership":"%s"}`, status)), TS: c.now().UnixMilli()}))
	}
	membership(room, a, "join")
	membership(room, b, "leave")
	membership(room, d, "join")
	must(c.setGraphConnection(manualConnectionParams{ProfileID: work.ID, PersonID: a.person, OtherID: b.person, Label: "Project partners"}, false))
	must(c.setGraphConnection(manualConnectionParams{ProfileID: store.EverythingProfile, PersonID: a.person, OtherID: b.person, Label: "Private manual proof"}, false))

	// The item belongs to another account even though its conversation is visible.
	mixed := &store.Item{AccountID: privateAccount, ConversationID: groupID, Kind: "email",
		NativeID: "$compare-private-email", Summary: "Private Fixture Email", TS: c.now().UnixMilli()}
	_, err = c.Store.InsertItem(ctx, mixed, false)
	must(err)
	for _, p := range []fixturePerson{a, b, d} {
		must(c.Store.AddItemIdentity(ctx, mixed.ID, p.identity, "to"))
	}
	mailID, _, err := c.Store.EnsureConversation(ctx, "compare-saved-email", workAccount, "email")
	must(err)
	_, err = c.Store.DB.ExecContext(ctx, "UPDATE most_conversation SET title=?, thread_kind='group' WHERE id=?",
		"Public Fixture Mail Group", mailID)
	must(err)
	// Two separately addressed items show observed membership in the same email group.
	// Only a shared item can establish a direct email link.
	for i, p := range []fixturePerson{a, b} {
		msg := &store.Item{AccountID: workAccount, ConversationID: mailID, Kind: "email",
			NativeID: fmt.Sprintf("$compare-email-%d", i), Summary: "Fixture email", TS: c.now().UnixMilli()}
		_, err = c.Store.InsertItem(ctx, msg, false)
		must(err)
		must(c.Store.AddItemIdentity(ctx, msg.ID, p.identity, "to"))
	}
	wanted := []int64{b.person, a.person, cel.person}
	params := comparePeopleParams{PersonIDs: wanted, ProfileID: work.ID}
	raw := call(t, c, "people.compare", params)
	if bytes.Contains(raw, []byte(":null")) {
		t.Fatal("compare response contains a null field")
	}
	for _, forbidden := range []string{"Private Employer", "London", "Private Fixture", "Private manual proof", "Excluded Fixture"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("response contains forbidden evidence %q", forbidden)
		}
	}
	var out comparePeopleResult
	must(json.Unmarshal(raw, &out))
	if len(out.People) != 3 || len(out.SharedGroups) != 2 || len(out.MutualPeople) != 1 || len(out.DirectLinks) != 3 ||
		len(out.Places) != 3 {
		t.Fatalf("unexpected compare result: %+v", out)
	}
	for i, person := range out.People {
		if person.ID != wanted[i] || person.Name != []string{"Bob Fixture", "Alice Fixture", "Cel Fixture"}[i] || out.Places[i].PersonID != person.ID || len(out.Places[i].Places) != 1 ||
			out.Places[i].Places[0].City != "Toronto" || !out.Places[i].Places[0].Approximate {
			t.Fatalf("bad selected order or place: %+v %+v", person, out.Places[i])
		}
	}
	shared := out.SharedGroups[1]
	if shared.ConversationID != groupID || shared.ConversationID == excludedConv || !slices.Equal(shared.SelectedIDs, wanted) ||
		!slices.Equal(shared.CurrentIDs, []int64{a.person}) || !slices.Equal(shared.ObservedIDs, []int64{b.person, cel.person}) {
		t.Fatalf("membership lost or misclassified: %+v", shared)
	}
	mailGroup := out.SharedGroups[0]
	if mailGroup.ConversationID != mailID || !slices.Equal(mailGroup.SelectedIDs, wanted[:2]) ||
		!slices.Equal(mailGroup.ObservedIDs, wanted[:2]) || len(mailGroup.CurrentIDs) != 0 ||
		slices.ContainsFunc(out.DirectLinks, func(link compareLink) bool {
			return slices.ContainsFunc(link.Kinds, func(kind compareLinkKind) bool { return kind.Kind == graph.EdgeThread })
		}) {
		t.Fatalf("email group invented current membership or item-level relationship: %+v", mailGroup)
	}
	mutual := out.MutualPeople[0]
	if mutual.Person.ID != d.person || !slices.Equal(mutual.SelectedIDs, wanted) || len(mutual.Links) != 3 {
		t.Fatalf("mutual person count: %+v", mutual)
	}
	if !slices.ContainsFunc(out.SharedDetails, func(row compareSharedDetail) bool {
		return row.Kind == "company" && slices.Equal(row.SelectedIDs, wanted) && len(row.Matches) == 3 &&
			len(row.Matches[0].Sources) == 1 && row.Matches[0].Sources[0].Source == "telegram.profile"
	}) {
		t.Fatalf("shared typed details or provenance missing: %+v", out.SharedDetails)
	}
	if !slices.ContainsFunc(out.DirectLinks, func(link compareLink) bool {
		return slices.ContainsFunc(link.Kinds, func(k compareLinkKind) bool {
			return k.Kind == graph.SourceManualConnection && slices.Equal(k.Evidence, []string{"Project partners"})
		})
	}) {
		t.Fatal("exact-profile manual proof missing")
	}
	for _, bad := range []comparePeopleParams{
		{wanted, ""},
		{wanted, store.EverythingProfile},
		{wanted, store.GlobalProfile},
		{[]int64{a.person, x.person}, work.ID},
		{[]int64{a.person, a.person}, work.ID},
	} {
		if failure := callErr(c, "people.compare", bad); failure == "" {
			t.Fatalf("unavailable compare was accepted: %+v", bad)
		}
	}
	call(t, c, "graph.hide_person", map[string]any{"person_id": d.person})
	must(json.Unmarshal(call(t, c, "people.compare", params), &out))
	if len(out.MutualPeople) != 0 {
		t.Fatalf("hidden people appeared as mutual contacts: %+v", out.MutualPeople)
	}
}

func TestPeopleCompareEmptyEvidenceUsesArrays(t *testing.T) {
	c, _ := newBareCore(t)
	a, _ := netPerson(t, c, "telegram", "Alice Fixture", "compare-empty-a", "Fixture")
	b, _ := netPerson(t, c, "telegram", "Bob Fixture", "compare-empty-b", "Fixture")
	raw := call(t, c, "people.compare", comparePeopleParams{[]int64{a, b}, store.GlobalProfile})
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"direct_links", "mutual_people", "shared_groups", "shared_details"} {
		if string(fields[key]) != "[]" {
			t.Errorf("expected empty array for %s, got %s", key, fields[key])
		}
	}
	if bytes.Contains(raw, []byte(":null")) {
		t.Fatal("empty compare evidence contains a null field")
	}
}

func TestPeopleCompareLargeAggregatesKeepSelectionWithoutCliques(t *testing.T) {
	const total = 5_000
	order := make([]int64, 0, total)
	selected := make(map[int64]bool, total)
	members := make(map[int64]bool, total)
	persons := make([]comparePerson, 0, total)
	for id := int64(1); id <= total; id++ {
		order = append(order, id)
		selected[id] = true
		members[id] = id%2 == 0
		persons = append(persons, comparePerson{ID: id, Details: []compareDetail{
			{Kind: "company", Value: "Example Studio"},
			{Kind: "company", Value: "example studio"},
		}})
	}
	group := compareEvidence{id: 4, title: "Fixture Large Group", kind: graph.EdgeGroup, members: members}
	out := &comparePeopleResult{SharedDetails: compareCommonDetails(persons)}
	links := compareLinkSet{}
	out.addConversationEvidence(links, group, order, selected, selected)
	out.projectCompanies(links)
	if !out.GraphProjectionLimited || len(links) != 0 {
		t.Fatalf("large aggregates projected %d links, disclosure %t", len(links), out.GraphProjectionLimited)
	}
	if len(out.SharedGroups) != 1 || len(out.SharedGroups[0].CurrentIDs) != total/2 ||
		len(out.SharedGroups[0].ObservedIDs) != total/2 || !slices.Equal(out.SharedGroups[0].SelectedIDs, order) {
		t.Fatal("large group did not preserve all selected membership")
	}
	if len(out.SharedDetails) != 1 || !slices.Equal(out.SharedDetails[0].SelectedIDs, order) ||
		len(out.SharedDetails[0].Matches) != total {
		t.Fatal("large company did not preserve distinct selected members")
	}
	// Neither a large aggregate nor its disclosure suppresses independent exact evidence.
	links.add(1, 2, graph.SourceManualConnection, "Fixture exact relationship")
	out.addConversationEvidence(links, compareEvidence{id: 5, title: "Fixture Small Group",
		kind: graph.EdgeGroup, members: map[int64]bool{1: true, 2: true, 3: false}}, order, selected, selected)
	if len(links) != 3 || links[compareLinkKey{1, 2}][graph.SourceManualConnection] == nil ||
		links[compareLinkKey{1, 2}][graph.EdgeGroup] == nil {
		t.Fatal("independent group or manual links were lost")
	}
}

func TestPeopleCompareProjectionThresholdExcludesUnavailablePeople(t *testing.T) {
	members := map[int64]bool{}
	for id := int64(1); id <= 100; id++ {
		members[id] = true
	}
	out := &comparePeopleResult{}
	links := compareLinkSet{}
	selected := map[int64]bool{1: true, 2: true}
	out.addConversationEvidence(links, compareEvidence{id: 1, title: "Fixture Group", kind: graph.EdgeGroup, members: members},
		[]int64{1, 2}, selected, selected)
	if out.GraphProjectionLimited || len(links) != 1 {
		t.Fatalf("unavailable people affected projection: links %d, disclosure %t", len(links), out.GraphProjectionLimited)
	}
}

func TestCompareCandidatesIncludeScopedPhotoContactsAndSafePictures(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(gphotos.EnsureAccount(ctx, c.Store))
	picture := func(content string) string {
		t.Helper()
		hash, err := c.blobs.Put([]byte(content))
		must(err)
		return string(c.blobs.URI(hash))
	}

	photoIdentity := func(key, name string) int64 {
		t.Helper()
		id, _, err := c.Store.EnsureIdentity(ctx, gphotos.Network, key, "")
		must(err)
		must(c.Store.SetIdentityName(ctx, id, name))
		return id
	}
	photoID := photoIdentity("celeste example", "Céleste Example")
	photoIdentity("unnamed/fixture-face", "Unknown Fixture")
	photo := picture("synthetic saved photo crop")
	_, err := gphotos.SetFace(ctx, c.Store, "celeste example", photo, 0, 0)
	must(err)
	_, err = c.Store.DB.ExecContext(ctx, `INSERT INTO most_gphotos_photo (id,photo_key,title,taken_ts,updated_ts,city,lat1,lon1)
		VALUES (1,'fixture','Synthetic trip',471,471,'Ottawa',45.4,-75.7)`)
	must(err)
	_, err = c.Store.DB.ExecContext(ctx, "INSERT INTO most_gphotos_tag (photo_id,name_key) VALUES (1,'celeste example')")
	must(err)
	_, err = c.people.Recompute(ctx)
	must(err)
	var personID int64
	must(c.Store.DB.QueryRowContext(ctx, "SELECT person_id FROM most_person_identity WHERE identity_id=?", photoID).Scan(&personID))

	visiblePerson, _ := netPerson(t, c, "telegram", "Public Fixture", "compare-visible", "Fixture")
	hiddenPerson, _ := netPerson(t, c, "whatsapp", "Private Fixture", "compare-hidden", "Fixture")
	hiddenPhoto := picture("synthetic other profile photo")
	visiblePhoto := picture("synthetic visible provider photo")
	var visibleID, hiddenID int64
	must(c.Store.DB.QueryRowContext(ctx, "SELECT id FROM most_identity WHERE network='telegram' AND native_id='compare-visible'").Scan(&visibleID))
	must(c.Store.DB.QueryRowContext(ctx, "SELECT id FROM most_identity WHERE network='whatsapp' AND native_id='compare-hidden'").Scan(&hiddenID))
	must(c.Store.SetIdentityAvatar(ctx, visibleID, visiblePhoto))
	must(c.Store.SetIdentityAvatar(ctx, hiddenID, hiddenPhoto))
	must(c.Store.AddIdentitySource(ctx, visibleID, "telegram:1", store.OriginDirectory, "friend", 0))
	must(c.Store.AddIdentitySource(ctx, hiddenID, "whatsapp:1", store.OriginDirectory, "friend", 0))
	merged, _, err := c.people.Merge(ctx, []int64{hiddenPerson, visiblePerson}, nil)
	must(err)
	// A global winning identity choice must fall back to a profile-visible picture.
	must(c.Store.SetPersonPhoto(ctx, merged, &store.PhotoChoice{Identity: "whatsapp/compare-hidden"}))
	_, err = c.people.Recompute(ctx)
	must(err)

	profile, err := c.Store.CreateProfile(ctx, "Scoped photo fixture", "", "")
	must(err)
	must(c.Store.SetAccountMember(ctx, profile.ID, "telegram:1", true))
	must(c.Store.SetAccountMember(ctx, profile.ID, gphotos.AccountID, true))
	must(c.Store.SetPref(ctx, "", "profile.active", profile.ID))
	find := func(query string) []comparePerson {
		t.Helper()
		var out []comparePerson
		must(json.Unmarshal(call(t, c, "people.compare_candidates", compareCandidateParams{ProfileID: profile.ID, Query: query}), &out))
		return out
	}
	if out := find("celeste example"); len(out) != 1 || out[0].ID != personID || out[0].Photo != photo ||
		!slices.Equal(out[0].Networks, []string{gphotos.Network}) {
		t.Fatalf("legacy photo-only picker result = %+v", out)
	}
	if out := find("unknown fixture"); len(out) != 0 {
		t.Fatalf("unnamed face appeared: %+v", out)
	}
	if out := find("celsete example"); len(out) != 1 || out[0].ID != personID {
		t.Fatalf("typo missed a Photos-only person: %+v", out)
	}
	for _, query := range []string{"private fixture", "pirvate fixture"} {
		if out := find(query); len(out) != 0 {
			t.Fatalf("out-of-profile alias appeared for %q: %+v", query, out)
		}
	}
	if out := find("public fixture"); len(out) != 1 || out[0].ID != merged || out[0].Photo != visiblePhoto {
		t.Fatalf("profile picture inherited private choice: %+v", out)
	}
	_, err = c.people.Rename(ctx, personID, "Saved Example")
	must(err)
	if out := find("saved example"); len(out) != 1 || out[0].Name != "Saved Example" {
		t.Fatalf("scoped manual name is unavailable: %+v", out)
	}
	override := picture("synthetic manual profile picture")
	must(c.Store.SetPersonPhoto(ctx, personID, &store.PhotoChoice{Blob: override}))
	params := comparePeopleParams{ProfileID: profile.ID, PersonIDs: []int64{personID, merged}}
	var compared comparePeopleResult
	must(json.Unmarshal(call(t, c, "people.compare", params), &compared))
	if len(compared.People) != 2 || compared.People[0].Photo != override || compared.People[1].Photo != visiblePhoto ||
		len(compared.Places) != 2 || len(compared.Places[0].Places) != 1 {
		t.Fatalf("Compare picture or photo place missing: %+v", compared)
	}
	place := compared.Places[0].Places[0]
	if place.Source != gphotos.Network || place.Label != "Ottawa" || place.Precision != graph.PrecisionCity ||
		!place.HasPhotoEvidence || place.Evidence != "1 photo" || place.TS != 471 {
		t.Fatalf("Compare photo place lacks coarse provenance: %+v", place)
	}
	must(c.graph.SetSourceOn(ctx, graph.SourceGPhotos, false))
	must(json.Unmarshal(call(t, c, "people.compare", params), &compared))
	if len(compared.Places[0].Places) != 0 {
		t.Fatalf("disabled Graph Photos source returned a place: %+v", compared.Places)
	}
	must(c.Store.SetAccountMember(ctx, profile.ID, gphotos.AccountID, false))
	if out := find("celeste example"); len(out) != 0 || callErr(c, "people.compare", params) == "" {
		t.Fatalf("out-of-profile Photos contact still accessible: %+v", out)
	}
	must(c.Store.SetAccountMember(ctx, profile.ID, gphotos.AccountID, true))
	_, err = c.Store.SetAccountState(ctx, gphotos.AccountID, "LOGGED_OUT", "", "", "")
	must(err)
	if out := find("celeste example"); len(out) != 0 || callErr(c, "people.compare", params) == "" {
		t.Fatalf("logged-out Photos contact still accessible: %+v", out)
	}
}

func TestCompareCandidatesRankNamesAndKeepIdentifiersLiteral(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(gphotos.EnsureAccount(ctx, c.Store))
	names := []string{"Alaxandra Moss", "Alexandra Moss", "Alexandra Moss Studios", "nightjar@literal.example", "Cobalt Test"}
	ids := map[string]int64{}
	for i, name := range names {
		id, _, err := c.Store.EnsureIdentity(ctx, gphotos.Network, fmt.Sprintf("rank-fixture-%d", i), "")
		must(err)
		must(c.Store.SetIdentityName(ctx, id, name))
		ids[name] = id
	}
	contact := ids["Cobalt Test"]
	must(c.Store.AddIdentityKey(ctx, contact, "email", "paperwing@literal.example"))
	must(c.Store.AddIdentityKey(ctx, contact, "phone", "+16135550122"))
	must(c.Store.SetIdentityExtraField(ctx, contact, "handle", "cedarmouse"))
	_, err := c.people.Recompute(ctx)
	must(err)
	for name, identity := range ids {
		var personID int64
		must(c.Store.DB.QueryRowContext(ctx, "SELECT person_id FROM most_person_identity WHERE identity_id=?", identity).Scan(&personID))
		ids[name] = personID
	}
	lookUp := func(query string, included ...int64) []string {
		t.Helper()
		var result []comparePerson
		must(json.Unmarshal(call(t, c, "people.compare_candidates", compareCandidateParams{
			ProfileID: store.GlobalProfile, Query: query, IncludeIDs: included,
		}), &result))
		names := make([]string, 0, len(result))
		for _, person := range result {
			names = append(names, person.Name)
		}
		return names
	}
	for _, tc := range []struct {
		query string
		want  []string
	}{
		{"alexandra moss", []string{"Alexandra Moss", "Alexandra Moss Studios", "Alaxandra Moss"}},
		{"paperwing@literal", []string{"Cobalt Test"}},
		{"+16135550122", []string{"Cobalt Test"}},
		{"cedarmouse", []string{"Cobalt Test"}},
		{"nightjar@literal", []string{"nightjar@literal.example"}},
		{"paperiwng@literal", nil},
		{"+16135550121", nil},
		{"cedramouse", nil},
		{"ngihtjar", nil},
	} {
		if got := lookUp(tc.query); !slices.Equal(got, tc.want) {
			t.Errorf("%q matched %v, want %v", tc.query, got, tc.want)
		}
	}
	if got := lookUp("unrelated typed search", ids[names[0]], ids[names[1]]); !slices.Equal(got, names[:2]) {
		t.Fatalf("hydration changed the selected ID order: %v", got)
	}
}
