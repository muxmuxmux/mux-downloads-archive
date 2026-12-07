package api

import (
	"errors"
	"slices"
	"strings"

	"most/core/people"
	"most/core/store"
)

type blastCandidateParams struct {
	ThreadIDs []string          `json:"thread_ids"`
	Channels  map[string]int64  `json:"channels"`
	RouteIDs  map[string]string `json:"route_ids"`
	ProfileID string            `json:"profile_id"`
}

// blastCandidates resolves selectable lanes without saving any membership or send review.
func (c *Core) blastCandidates(p blastCandidateParams) (map[string]any, error) {
	rows := []*broadcastPreviewRecipient{}
	seen := map[string]blastChoice{}
	scope, err := c.newChatSelectionScope(p.ProfileID)
	if err != nil {
		return nil, err
	}
	for _, input := range p.ThreadIDs {
		kind, threadID, err := store.ParseThreadID(input)
		if err != nil || threadID <= 0 {
			return nil, errors.New("choose an existing person or group")
		}
		tid, chosen := input, blastChoice{conversation: p.Channels[input], route: p.RouteIDs[input]}
		if chosen.conversation != 0 && chosen.route != "" {
			return nil, errors.New("choose one route for each Blast destination")
		}
		if kind == 'c' && scope.conversation(threadID) {
			conv, err := c.Store.GetConversation(c.ctx, threadID)
			if err != nil {
				return nil, err
			}
			if conv != nil && conv.Kind == "group" && conv.ThreadGroupID != nil {
				tid = store.ConversationThreadID(*conv.ThreadGroupID)
				if chosen == (blastChoice{}) {
					chosen = blastChoice{conversation: p.Channels[tid], route: p.RouteIDs[tid]}
				}
			}
		}
		if old, duplicate := seen[tid]; duplicate {
			if old != chosen && chosen != (blastChoice{}) {
				return nil, errors.New("choose one route for each Blast destination")
			}
			continue
		}
		seen[tid] = chosen
		row, _, err := c.blastRouteOptions(tid, chosen, p.ProfileID, "", scope)
		if err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	return map[string]any{"recipients": rows}, nil
}

type blastChoice struct {
	conversation int64
	route        string
	missing      bool
}

func (c *Core) blastRouteOptions(tid string, chosen blastChoice, profileID, threadKey string, scope newChatScope) (*broadcastPreviewRecipient, *store.BroadcastRecipient, error) {
	kind, id, _ := store.ParseThreadID(tid)
	visiblePerson := false
	if kind == 'p' {
		var err error
		visiblePerson, err = c.pickerPersonVisible(c.ctx, profileID, scope, id)
		if err != nil {
			return nil, nil, err
		}
	}
	if (kind == 'p' && !visiblePerson) || (kind == 'c' && !scope.conversation(id)) {
		// A merged group can have a canonical anchor outside this profile. Its scoped sibling
		// rooms still provide options, checked individually below.
		visible := false
		if kind == 'c' {
			groups, _, err := c.Store.GroupConversations(c.ctx, id)
			if err != nil {
				return nil, nil, err
			}
			for _, conv := range groups {
				visible = visible || scope.conversation(conv.ID)
			}
		}
		if !visible {
			return &broadcastPreviewRecipient{ThreadID: tid, Name: "Unavailable recipient", Reason: "This recipient is unavailable in this profile", Channels: []broadcastChannel{}}, nil, nil
		}
	}
	row, err := c.blastRecipient(c.ctx, tid)
	if err != nil {
		return nil, nil, err
	}
	unverified := row.Channels
	row.Channels = []broadcastChannel{}
	var selected broadcastChannel
	var selectedLane *store.BroadcastRecipient
	name, avatar := row.Name, row.Avatar
	seenUnavailable := map[unavailableBroadcastChannel]bool{}
	add := func(ch broadcastChannel, candidate *broadcastPreviewRecipient, lane *store.BroadcastRecipient) {
		row.Channels = append(row.Channels, ch)
		lane.ProfileID = profileID
		exact := chosen.conversation != 0 && ch.ConversationID == chosen.conversation || chosen.route != "" && ch.RouteID == chosen.route
		preferred := selectedLane == nil || ch.ConversationID != 0 && selected.ConversationID == 0 ||
			ch.ConversationID != 0 && selected.ConversationID != 0 &&
				(ch.LastSentTS > selected.LastSentTS || ch.LastSentTS == selected.LastSentTS && ch.LastActivityTS > selected.LastActivityTS)
		if exact || chosen == (blastChoice{}) && preferred {
			selected, selectedLane = ch, lane
			name, avatar = candidate.Name, candidate.Avatar
		}
	}
	for _, ch := range unverified {
		if !scope.conversation(ch.ConversationID) || !scope.account(ch.AccountID) {
			continue
		}
		candidate := *row
		candidate.ConversationID, candidate.Network, candidate.AccountID = ch.ConversationID, ch.Network, ch.AccountID
		lane, err := c.blastLane(c.ctx, &candidate, threadKey)
		if err != nil {
			return nil, nil, err
		}
		if lane == nil {
			if rejected := (unavailableBroadcastChannel{Network: ch.Network, Reason: candidate.Reason}); rejected.Reason != "" && !seenUnavailable[rejected] {
				seenUnavailable[rejected] = true
				row.UnavailableChannels = append(row.UnavailableChannels, rejected)
			}
			if ch.ConversationID == chosen.conversation || ch.ConversationID == row.ConversationID || row.Reason == "" {
				row.Reason = candidate.Reason
			}
			continue
		}
		if account, err := c.Store.GetAccount(c.ctx, ch.AccountID); err != nil {
			return nil, nil, err
		} else if account != nil && ch.Network == account.Network {
			ch.AccountLabel = personMultiSendAccountLabel(account)
		}
		ch.Address = lane.EmailAddress
		add(ch, &candidate, lane)
	}
	if row.PersonID != nil && len(unverified) == 0 && row.Reason == "This is you" {
		return row, nil, nil
	}
	if row.PersonID != nil {
		routes, err := c.directAddressRoutes(profileID, *row.PersonID, "", "")
		if err != nil {
			return nil, nil, err
		}
		for _, route := range routes {
			if reason, refused := broadcastRefusal(route.Network); refused && !isEmailNetwork(route.Network) {
				rejected := unavailableBroadcastChannel{Network: route.Network, Reason: reason}
				if !seenUnavailable[rejected] {
					seenUnavailable[rejected] = true
					row.UnavailableChannels = append(row.UnavailableChannels, rejected)
				}
				continue
			}
			if !blastAddressAllowed(route) || !scope.account(route.AccountID) {
				continue
			}
			if route.Kind == directEmail {
				account := c.gmailByID(route.AccountID)
				if account == nil || people.MatchEmail(account.Address()) == people.MatchEmail(route.Address) {
					continue
				}
			}
			key := blastAddressID(route)
			// When an existing email thread already verifies this exact address, keep one default
			// lane. An explicitly saved address route always stays visible.
			if chosen.route != key && slices.ContainsFunc(row.Channels, func(ch broadcastChannel) bool {
				return ch.AccountID == route.AccountID && ch.Address == route.Address
			}) {
				continue
			}
			channel := broadcastChannel{RouteID: key, Network: route.Network, AccountID: route.AccountID, Kind: route.Kind, Title: route.Address, Address: route.Address}
			if account, err := c.Store.GetAccount(c.ctx, route.AccountID); err != nil {
				return nil, nil, err
			} else if account != nil && route.Network == account.Network {
				channel.AccountLabel = personMultiSendAccountLabel(account)
			}
			lane := &store.BroadcastRecipient{ThreadKey: threadKey, PersonID: row.PersonID, Network: route.Network, Name: row.Name, FrozenAccountID: route.AccountID, AddressRoute: key}
			add(channel, row, lane)
		}
	}
	row.ConversationID, row.Network, row.AccountID = selected.ConversationID, selected.Network, selected.AccountID
	row.RouteID, row.Address = selected.RouteID, selected.Address
	row.Eligible = selectedLane != nil
	if row.Eligible {
		row.Reason, row.Name, row.Avatar = "", name, avatar
	} else if row.Reason == "" || row.Reason == "No existing chat; a broadcast never starts a new one" {
		row.Reason = "No verified chat or sending account for this recipient"
	}
	if !row.Eligible && (chosen.missing || chosen.route != "") {
		row.Reason = "The selected route is unavailable. Choose another route."
	}
	return row, selectedLane, nil
}

type blastTemplateExample struct {
	AvailableTokens []string              `json:"available_tokens"`
	Example         *blastRenderedExample `json:"example,omitempty"`
	Reason          string                `json:"reason,omitempty"`
}

type blastRenderedExample struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

func (c *Core) exampleBlast(p blastPreviewParams) (*blastTemplateExample, error) {
	group, err := c.readBlastGroup(p.ID)
	if err != nil {
		return nil, err
	}
	rows, lanes, err := c.blastMemberRows(group, p.Channels, p.RouteIDs)
	if err != nil {
		return nil, err
	}
	out := &blastTemplateExample{AvailableTokens: []string{}}
	if len(rows) == 0 {
		out.Reason = "This Blast has no destinations"
		return out, nil
	}
	keys := map[string]int{}
	var sample map[string]string
	// Resolve legacy fields only when a template actually refers to one. The current composer
	// offers Greeting, Recipient and Network.
	legacy := false
	for _, token := range blastToken.FindAllStringSubmatch(p.Body, -1) {
		legacy = legacy || !inlineBlastField(token[1])
	}
	for i, lane := range lanes {
		if lane == nil {
			out.Reason = rows[i].Reason
			return out, nil
		}
		fields := blastDisplayFields(lane)
		if legacy {
			fields, err = c.blastFields(lane)
			if err != nil {
				return nil, err
			}
		}
		if i == 0 {
			sample = fields
		}
		for field := range fields {
			keys[field]++
		}
	}
	for _, field := range blastTokenOrder {
		if inlineBlastField(field) && keys[field] == len(lanes) {
			out.AvailableTokens = append(out.AvailableTokens, field)
		}
	}
	for _, token := range blastToken.FindAllStringSubmatch(p.Body, -1) {
		if keys[token[1]] != len(lanes) {
			out.Reason = token[0] + " is not available for every destination"
			return out, nil
		}
	}
	if strings.TrimSpace(p.Body) != "" {
		text := blastToken.ReplaceAllStringFunc(p.Body, func(raw string) string { return sample[raw[1:len(raw)-1]] })
		out.Example = &blastRenderedExample{Name: rows[0].Name, Text: text}
	}
	return out, nil
}

func inlineBlastField(field string) bool {
	return field == "greeting_name" || field == "recipient_name" || field == "network_name"
}
