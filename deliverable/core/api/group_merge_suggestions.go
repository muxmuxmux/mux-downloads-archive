package api

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"most/core/localmx"
	"most/core/people"
	"most/core/store"
)

type suggestedGroup struct {
	anchor  *store.Conversation
	rooms   []*store.Conversation
	natives []string
	roster  string
	seats   []string
	count   int
}

type groupSuggestionSnapshot struct {
	views  []*GroupSuggestionView
	groups map[int64]*suggestedGroup
}

func groupAnchor(conv *store.Conversation) int64 {
	if conv.ThreadGroupID != nil {
		return *conv.ThreadGroupID
	}
	return conv.ID
}

func (c *Core) groupSuggestionSnapshot(profileID string, hidden map[int64]bool) (*groupSuggestionSnapshot, error) {
	out := &groupSuggestionSnapshot{views: []*GroupSuggestionView{}, groups: map[int64]*suggestedGroup{}}
	scope, err := c.newChatSelectionScope(profileID)
	if err != nil {
		return nil, err
	}
	rooms, err := c.Store.GroupSuggestionRooms(c.ctx)
	if err != nil || len(rooms) < 2 {
		return out, err
	}
	havePortal, err := c.hasGroupPortalState()
	if err != nil {
		return nil, err
	}
	archived, err := c.Store.ArchivedThreads(c.ctx)
	if err != nil {
		return nil, err
	}
	excluded, err := c.people.GroupPairExclusions(c.ctx)
	if err != nil {
		return nil, err
	}
	accountCache := map[string]*store.Account{}
	byAnchor := map[int64][]*store.Conversation{}
	anchorOf := map[int64]int64{}
	for _, room := range rooms {
		anchor := groupAnchor(room)
		byAnchor[anchor] = append(byAnchor[anchor], room)
		anchorOf[room.ID] = anchor
	}
	buckets := map[string][]*suggestedGroup{}
	for anchor, leaves := range byAnchor {
		group, err := c.buildSuggestedGroup(anchor, leaves, scope, hidden, havePortal, accountCache, archived)
		if err != nil {
			return nil, err
		}
		if group != nil {
			out.groups[anchor] = group
			if group.roster != "" {
				buckets[group.roster] = append(buckets[group.roster], group)
			}
		}
	}
	seen := map[[2]int64]bool{}
	add := func(a, b *suggestedGroup, suggestionID, reason string, exact bool) {
		if a == nil || b == nil || a == b || groupsAreKeptApart(a, b, excluded) {
			return
		}
		if a.anchor.ID > b.anchor.ID {
			a, b = b, a
		}
		pair := [2]int64{a.anchor.ID, b.anchor.ID}
		if seen[pair] {
			return
		}
		seen[pair] = true
		view := &GroupSuggestionView{ID: suggestionID, Reason: reason, Conversations: []*store.Conversation{a.anchor, b.anchor}, ExactRoster: exact}
		if exact {
			view.MemberCount = a.count
		}
		view.ID = groupSuggestionID(profileID, a, b, suggestionID, exact)
		out.views = append(out.views, view)
	}
	for _, groups := range buckets {
		for i, a := range groups {
			for _, b := range groups[i+1:] {
				add(a, b, "", "Same joined members", true)
			}
		}
	}
	settings, err := c.Store.SuggestionSettings(c.ctx)
	if err != nil {
		return nil, err
	}
	if settings.IncludePossibleGroups {
		for _, legacy := range c.people.GroupSuggestions() {
			reason := legacy.Reason
			switch reason {
			case "Same members":
				reason = "Same saved contacts"
			case "All but one member in common":
				reason = "All but one saved contact in common"
			case "Same name, most members in common":
				reason = "Same name and most saved contacts in common"
			}
			add(out.groups[anchorOf[legacy.ConversationIDs[0]]], out.groups[anchorOf[legacy.ConversationIDs[1]]],
				legacy.ID, reason, false)
		}
	}
	slices.SortFunc(out.views, func(a, b *GroupSuggestionView) int {
		if a.ExactRoster != b.ExactRoster {
			if a.ExactRoster {
				return -1
			}
			return 1
		}
		ra := max(a.Conversations[0].LastActivityTS, a.Conversations[1].LastActivityTS)
		rb := max(b.Conversations[0].LastActivityTS, b.Conversations[1].LastActivityTS)
		if ra != rb {
			if ra > rb {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}

func (c *Core) buildSuggestedGroup(anchor int64, rooms []*store.Conversation, scope newChatScope, hidden map[int64]bool,
	havePortal bool, accountCache map[string]*store.Account, archived map[string]int64,
) (*suggestedGroup, error) {
	out := &suggestedGroup{rooms: rooms}
	fullyVerified := havePortal
	var lastTS int64
	for _, room := range rooms {
		if room.Archived || room.Request || room.Network == "" || !scope.conversation(room.ID) || !scope.account(room.AccountID) {
			return nil, nil
		}
		blocked, err := c.groupSuggestionRoomBlocked(room, havePortal)
		if err != nil || blocked {
			return nil, err
		}
		out.natives = append(out.natives, room.NativeID)
		lastTS = max(lastTS, room.LastActivityTS)
		if room.ID == anchor {
			copy := *room
			out.anchor = &copy
		}
		if !fullyVerified {
			continue
		}
		account, loaded := accountCache[room.AccountID]
		if !loaded {
			account, err = c.Store.GetAccount(c.ctx, room.AccountID)
			if err != nil {
				return nil, err
			}
			accountCache[room.AccountID] = account
		}
		peopleKey, seats, count, err := c.groupSuggestionRoster(room, account, hidden)
		if err != nil {
			return nil, err
		}
		if peopleKey == "" || out.roster != "" && out.roster != peopleKey {
			fullyVerified = false
			continue
		}
		out.roster, out.count = peopleKey, count
		out.seats = append(out.seats, seats)
	}
	if out.anchor == nil {
		return nil, nil
	}
	if name, err := c.Store.GroupName(c.ctx, out.anchor.NativeID); err != nil {
		return nil, err
	} else if name != "" {
		out.anchor.Title = name
	}
	if ts, ok := archived[store.ThreadIDOf(out.anchor)]; ok && lastTS <= ts {
		return nil, nil
	}
	out.anchor.LastActivityTS = lastTS
	slices.Sort(out.natives)
	slices.Sort(out.seats)
	if !fullyVerified {
		out.roster, out.count, out.seats = "", 0, nil
	}
	return out, nil
}

func (c *Core) groupSuggestionRoomBlocked(room *store.Conversation, havePortal bool) (bool, error) {
	bridge, key, ok := localmx.ParseRoomID(id.RoomID(room.NativeID))
	login, scoped := strings.CutPrefix(room.AccountID, room.Network+":")
	if ok {
		if bridge != room.Network || !scoped || key.Receiver != "" && string(key.Receiver) != login {
			return true, nil
		}
		if havePortal {
			var blocked, request bool
			err := c.Store.DB.QueryRowContext(c.ctx, `SELECT user_blocked, message_request FROM portal
				WHERE bridge_id = ? AND id = ? AND receiver = ? AND mxid = ?`,
				bridge, key.ID, key.Receiver, room.NativeID).Scan(&blocked, &request)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return false, err
			}
			if blocked || request {
				return true, nil
			}
		}
	}
	states := []struct {
		typeName, stateKey string
		blocked            func(json.RawMessage) bool
	}{
		{event.StateBridge.Type, "", func(raw json.RawMessage) bool {
			var info event.BridgeEventContent
			return json.Unmarshal(raw, &info) != nil || info.Channel.UserBlocked || info.Channel.MessageRequest
		}},
		{event.StateMember.Type, localmx.OwnerMXID.String(), func(raw json.RawMessage) bool {
			var owner event.MemberEventContent
			return json.Unmarshal(raw, &owner) != nil || owner.Membership != event.MembershipJoin
		}},
	}
	for _, state := range states {
		st, err := c.Store.GetState(c.ctx, room.NativeID, state.typeName, state.stateKey)
		if err != nil {
			return false, err
		}
		if st != nil && state.blocked(st.Content) {
			return true, nil
		}
	}
	return false, nil
}

func (c *Core) groupSuggestionRoster(room *store.Conversation, account *store.Account, hidden map[int64]bool) (string, string, int, error) {
	if account == nil {
		return "", "", 0, nil
	}
	roster, err := c.completeJoinedGroupRoster(room, account)
	if err != nil || roster == nil {
		return "", "", 0, err
	}
	peopleIDs, seats := []int64{}, []string{}
	seen := map[int64]bool{}
	for _, member := range roster.Members {
		if member.Self {
			continue
		}
		if member.Person <= 0 || member.selfLinked || member.native == "" || hidden[member.Person] || seen[member.Person] {
			return "", "", 0, nil
		}
		seen[member.Person] = true
		peopleIDs = append(peopleIDs, member.Person)
		seats = append(seats, fmt.Sprintf("%d:%s", member.Person, member.native))
	}
	if len(peopleIDs) < 2 {
		return "", "", 0, nil
	}
	slices.Sort(peopleIDs)
	slices.Sort(seats)
	rosterKey, _ := json.Marshal(peopleIDs)
	seatKey, _ := json.Marshal(append([]string{room.AccountID, room.NativeID}, seats...))
	return string(rosterKey), string(seatKey), len(peopleIDs), nil
}

func groupSuggestionID(profileID string, a, b *suggestedGroup, witness string, exact bool) string {
	prefix := "gp"
	left, right := a.natives, b.natives
	if exact {
		prefix = "ge"
		left, right = a.seats, b.seats
	}
	raw, _ := json.Marshal([]any{canonicalNewChatProfile(profileID), a.anchor.ID, b.anchor.ID, left, right, witness})
	return fmt.Sprintf("%s:%x", prefix, sha256.Sum256(raw))
}

func groupsAreKeptApart(a, b *suggestedGroup, excluded people.GroupPairExclusions) bool {
	for _, ar := range a.rooms {
		an, ak, aok := localmx.ParseRoomID(id.RoomID(ar.NativeID))
		for _, br := range b.rooms {
			if ar.NativeID == br.NativeID || excluded.Contains(ar.NativeID, br.NativeID) {
				return true
			}
			bn, bk, bok := localmx.ParseRoomID(id.RoomID(br.NativeID))
			if aok && bok && an == bn && ak.ID != "" && ak.ID == bk.ID {
				return true
			}
		}
	}
	return false
}

type groupSuggestionReview struct {
	ProfileID       string   `json:"profile_id"`
	ConversationIDs []int64  `json:"conversation_ids"`
	SuggestionIDs   []string `json:"suggestion_ids"`
	DismissIDs      []string `json:"dismiss_suggestion_ids"`
}

var errGroupSuggestionChanged = errors.New("group suggestions changed; review them again")

func (c *Core) reviewGroupSuggestions(p groupSuggestionReview, one string, dismissOnly bool) (int64, error) {
	snap, err := c.groupSuggestionSnapshot(p.ProfileID, c.discoveryHidden(c.ctx))
	if err != nil {
		return 0, err
	}
	byID := map[string]*GroupSuggestionView{}
	for _, view := range snap.views {
		byID[view.ID] = view
	}
	if one != "" {
		view := byID[one]
		if view == nil {
			return 0, errGroupSuggestionChanged
		}
		if dismissOnly {
			p.DismissIDs = []string{one}
		} else {
			p.SuggestionIDs = []string{one}
			p.ConversationIDs = []int64{view.Conversations[0].ID, view.Conversations[1].ID}
		}
	}
	chosen := map[int64]bool{}
	expected := map[int64][]string{}
	for _, gid := range p.ConversationIDs {
		if chosen[gid] || snap.groups[gid] == nil {
			return 0, errGroupSuggestionChanged
		}
		chosen[gid] = true
		expected[gid] = snap.groups[gid].natives
	}
	exact, err := validateGroupSuggestionSelection(byID, chosen, p.SuggestionIDs, dismissOnly)
	if err != nil {
		return 0, err
	}
	var dismiss [][2]string
	for _, id := range p.DismissIDs {
		view := byID[id]
		if view == nil {
			return 0, errGroupSuggestionChanged
		}
		a, b := view.Conversations[0].ID, view.Conversations[1].ID
		if !dismissOnly && (chosen[a] == chosen[b] || view.ExactRoster != exact) {
			return 0, errGroupSuggestionChanged
		}
		expected[a], expected[b] = snap.groups[a].natives, snap.groups[b].natives
		for _, ar := range expected[a] {
			for _, br := range expected[b] {
				dismiss = append(dismiss, [2]string{ar, br})
			}
		}
	}
	anchor, change, err := c.people.ApplyGroupSuggestionReview(c.ctx, expected, p.ConversationIDs, dismiss)
	if err != nil {
		return 0, err
	}
	c.publishPeopleChange(change)
	// Exact dismissals need not change the engine's older possible-match projection.
	if change == nil || !change.Persons && !change.SuggestionsChanged {
		c.publishPeopleSuggestions(c.discoveryHidden(c.ctx))
	}
	return anchor, nil
}

func validateGroupSuggestionSelection(byID map[string]*GroupSuggestionView, chosen map[int64]bool, reviewed []string, dismissOnly bool) (bool, error) {
	if dismissOnly {
		return false, nil
	}
	if len(chosen) < 2 || len(reviewed) == 0 {
		return false, errGroupSuggestionChanged
	}
	graph := map[int64]map[int64]bool{}
	var exact bool
	for i, key := range reviewed {
		view := byID[key]
		if view == nil || i > 0 && exact != view.ExactRoster {
			return false, errGroupSuggestionChanged
		}
		exact = view.ExactRoster
		a, b := view.Conversations[0].ID, view.Conversations[1].ID
		if !chosen[a] || !chosen[b] {
			return false, errGroupSuggestionChanged
		}
		if graph[a] == nil {
			graph[a] = map[int64]bool{}
		}
		if graph[b] == nil {
			graph[b] = map[int64]bool{}
		}
		graph[a][b], graph[b][a] = true, true
	}
	if exact {
		for a := range chosen {
			if len(graph[a]) != len(chosen)-1 {
				return false, errGroupSuggestionChanged
			}
		}
		return true, nil
	}
	var pending []int64
	for first := range graph {
		pending = append(pending, first)
		break
	}
	visited := map[int64]bool{}
	for len(pending) > 0 {
		a := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if visited[a] {
			continue
		}
		visited[a] = true
		for b := range graph[a] {
			pending = append(pending, b)
		}
	}
	if len(visited) != len(chosen) {
		return false, errGroupSuggestionChanged
	}
	return false, nil
}
