package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"go.mau.fi/mautrix-slack/pkg/slackid"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"most/core/localmx"
	"most/core/people"
	"most/core/store"
)

type groupSelection struct {
	PersonIDs []int64 `json:"person_ids"`
	GroupIDs  []int64 `json:"group_ids"`
	ProfileID string  `json:"profile_id"`
}

type groupCreationCandidate struct {
	Network                 string                  `json:"network"`
	DisplayName             string                  `json:"display_name"`
	AccountID               string                  `json:"account_id,omitempty"`
	AccountLabel            string                  `json:"account_label,omitempty"`
	GroupType               string                  `json:"group_type,omitempty"`
	Participants            []string                `json:"participants,omitempty"`
	IdentityIDs             []int64                 `json:"identity_ids"`
	Available               bool                    `json:"available"`
	Reason                  string                  `json:"reason,omitempty"`
	GroupNameAllowed        bool                    `json:"group_name_allowed"`
	GroupNameRequired       bool                    `json:"group_name_required"`
	GroupNameMaxLen         int                     `json:"group_name_max_len"`
	SuggestedGroupName      string                  `json:"suggested_group_name,omitempty"`
	RecipientOptions        []groupRecipientChoices `json:"recipient_options,omitempty"`
	RequiresRecipientChoice bool                    `json:"requires_recipient_choice,omitempty"`
}

type groupCreationOptions struct {
	Members            []*people.PersonSummary  `json:"members"`
	UnresolvedMembers  int                      `json:"unresolved_members"`
	Reason             string                   `json:"reason,omitempty"`
	Candidates         []groupCreationCandidate `json:"candidates"`
	ExistingGroups     []existingGroupMatch     `json:"existing_groups"`
	SuggestedGroupName string                   `json:"suggested_group_name,omitempty"`
}

// groupSelectionMembers uses the current membership state. The conversation identity index also
// holds message senders, so it cannot establish that a past sender still belongs to a group.
func (c *Core) groupSelectionMembers(p groupSelection) (*groupCreationOptions, error) {
	opts := &groupCreationOptions{Members: []*people.PersonSummary{}, Candidates: []groupCreationCandidate{}}
	scope, err := c.newChatSelectionScope(p.ProfileID)
	if err != nil {
		return nil, err
	}
	personIDs, rooms := map[int64]bool{}, map[int64]bool{}
	for _, person := range p.PersonIDs {
		visible, err := c.pickerPersonVisible(c.ctx, p.ProfileID, scope, person)
		if err != nil {
			return nil, err
		}
		if !visible {
			opts.UnresolvedMembers++
			continue
		}
		personIDs[person] = true
	}
	rosterMissing := false
	for _, group := range p.GroupIDs {
		convs, _, err := c.Store.GroupConversations(c.ctx, group)
		if err != nil {
			return nil, err
		}
		found := false
		for _, conv := range convs {
			if !scope.conversation(conv.ID) {
				continue
			}
			found = true
			if rooms[conv.ID] {
				continue
			}
			rooms[conv.ID] = true
			known, unresolved, err := c.copyGroupMembers(conv, personIDs)
			if err != nil {
				return nil, err
			}
			rosterMissing = rosterMissing || !known
			opts.UnresolvedMembers += unresolved
		}
		rosterMissing = rosterMissing || !found
	}
	ids := make([]int64, 0, len(personIDs))
	for pid := range personIDs {
		ids = append(ids, pid)
	}
	slices.Sort(ids)
	members, err := c.people.Summaries(c.ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if member := members[id]; member == nil {
			opts.UnresolvedMembers++
		} else if !member.IsSelf {
			opts.Members = append(opts.Members, member)
		}
	}
	switch {
	case rosterMissing:
		opts.Reason = "A selected group has no current member list on this device"
	case opts.UnresolvedMembers != 0:
		opts.Reason = "Some selected members cannot be identified as distinct recipients"
	case len(opts.Members) == 0:
		opts.Reason = "Choose at least one group member"
	case len(p.GroupIDs) == 0 && len(opts.Members) < 2:
		opts.Reason = "Choose at least two people to start a group"
	}
	return opts, nil
}

func (c *Core) copyGroupMembers(conv *store.Conversation, people map[int64]bool) (known bool, unresolved int, err error) {
	if conv.Kind != "group" || conv.ThreadKind != "group" || conv.Request {
		return false, 0, nil
	}
	if conv.Network == "whatsapp" {
		roster, err := c.whatsappGroupRoster(conv)
		if err != nil || roster == nil {
			return false, 0, err
		}
		inRoom := map[int64]bool{}
		unresolved := roster.unknown
		for _, member := range roster.Members {
			if member.Self {
				continue
			}
			if member.Person <= 0 || member.selfLinked || inRoom[member.Person] {
				// A canonical contact alone cannot select between two distinct joined recipients.
				unresolved++
				continue
			}
			inRoom[member.Person], people[member.Person] = true, true
		}
		return roster.peerState, unresolved, nil
	}
	rows, err := c.Store.DB.QueryContext(c.ctx, `
		SELECT st.state_key, st.content, COALESCE((
			SELECT MIN(pi.person_id) FROM most_person_identity pi
			WHERE pi.identity_id = i.id HAVING COUNT(*) = 1
		), 0)
		FROM most_mx_state st LEFT JOIN most_identity i ON i.mxid = st.state_key AND i.network = ?
		WHERE st.room_id = ? AND st.type = ?`, conv.Network, conv.NativeID, event.StateMember.Type)
	if err != nil {
		return false, 0, err
	}
	defer rows.Close()
	login, _ := strings.CutPrefix(conv.AccountID, conv.Network+":")
	for rows.Next() {
		var key, content string
		var person int64
		if err = rows.Scan(&key, &content, &person); err != nil {
			return false, 0, err
		}
		if key == localmx.OwnerMXID.String() || key == localmx.BotMXID(conv.Network).String() {
			continue
		}
		ghost, isGhost := localmx.ParseGhostMXID(conv.Network, id.UserID(key))
		if isGhost && string(ghost) == login {
			continue
		}
		known = true
		var m event.MemberEventContent
		if err := json.Unmarshal([]byte(content), &m); err != nil || m.Membership == "" {
			unresolved++
			continue
		}
		if m.Membership != event.MembershipJoin {
			continue
		}
		if !isGhost || person <= 0 {
			unresolved++
		} else {
			people[person] = true
		}
	}
	return known, unresolved, rows.Err()
}

func (c *Core) groupOptions(p groupSelection) (*groupCreationOptions, error) {
	opts, err := c.groupSelectionMembers(p)
	if err != nil {
		return nil, err
	}
	scope, err := c.newChatSelectionScope(p.ProfileID)
	if err != nil {
		return nil, err
	}
	opts.ExistingGroups, err = c.existingGroupMatches(p, opts, scope)
	if err != nil {
		return nil, err
	}
	self, err := c.groupSelfName(scope)
	if err != nil {
		return nil, err
	}
	opts.SuggestedGroupName = suggestedNewGroupName(self, opts.Members, 0)
	for _, caps := range c.allChatCaps() {
		if !caps.CreateGroup {
			opts.Candidates = append(opts.Candidates, groupCandidate(opts, caps, "", false, nil))
			continue
		}
		h, logins, err := c.chatLogins(caps.Network)
		if err != nil {
			opts.Candidates = append(opts.Candidates, groupCandidate(opts, caps, "", false, nil))
			continue
		}
		for _, login := range logins {
			_, canCreate := login.Client.(bridgev2.GroupCreatingNetworkAPI)
			account := localmx.AccountID(caps.Network, login.ID)
			if !scope.account(account) {
				continue
			}
			valid := groupIdentityValidator(c.ctx, h, login)
			var row groupCreationCandidate
			if caps.Network == "whatsapp" {
				row, err = c.whatsappGroupCandidate(p, scope, opts, caps, account, canCreate, valid)
				if err != nil {
					return nil, err
				}
			} else {
				row = groupCandidate(opts, caps, account, canCreate, valid)
			}
			if row.Available && row.GroupNameAllowed {
				row.SuggestedGroupName = suggestedNewGroupName(self, opts.Members, row.GroupNameMaxLen)
			}
			if row.Available && caps.Network == "gmessages" {
				phones, missing, err := c.groupPhoneParticipants(opts.Members, p.ProfileID)
				if err != nil {
					return nil, err
				}
				if missing != 0 {
					row.Available = false
					row.Reason = fmt.Sprintf("Choose a distinct phone number for %d selected members", missing)
				} else {
					row.Participants = phones
				}
			}
			if acc, err := c.Store.GetAccount(c.ctx, account); err != nil {
				return nil, err
			} else if acc != nil && acc.Network == row.Network {
				row.AccountLabel = personMultiSendAccountLabel(acc)
			}
			opts.Candidates = append(opts.Candidates, row)
		}
	}
	return opts, nil
}

func groupIdentityValidator(ctx context.Context, h *bridgeHandle, login *bridgev2.UserLogin) func(*people.IdentityInfo) bool {
	return func(ii *people.IdentityInfo) bool {
		native := networkid.UserID(ii.NativeID)
		if login.Client.IsThisUser(ctx, native) {
			return false
		}
		if ii.Network == "slack" {
			workspace, _ := slackid.ParseUserID(networkid.UserID(login.ID))
			targetWorkspace, _ := slackid.ParseUserID(native)
			if workspace == "" || targetWorkspace != workspace {
				return false
			}
		}
		validator, ok := h.br.Network.(bridgev2.IdentifierValidatingNetwork)
		return !ok || validator.ValidateUserID(native)
	}
}

func groupCandidateBase(s *groupCreationOptions, caps *NetworkChatCaps, account string, canCreate bool) groupCreationCandidate {
	out := groupCreationCandidate{Network: caps.Network, DisplayName: caps.DisplayName, AccountID: account, IdentityIDs: []int64{},
		GroupType: caps.GroupType, GroupNameAllowed: caps.GroupNameAllowed, GroupNameRequired: caps.GroupNameRequired, GroupNameMaxLen: caps.GroupNameMaxLen}
	switch {
	case !canCreate:
		out.Reason = caps.GroupReason
		if out.Reason == "" {
			out.Reason = "The selected account cannot create groups"
		}
	case s.Reason != "":
		out.Reason = s.Reason
	case len(s.Members) < caps.GroupMinMembers:
		out.Reason = fmt.Sprintf("At least %d other members required", caps.GroupMinMembers)
	case caps.GroupMaxMembers > 0 && len(s.Members) > caps.GroupMaxMembers:
		out.Reason = fmt.Sprintf("At most %d other members allowed", caps.GroupMaxMembers)
	}
	return out
}

func groupCandidate(s *groupCreationOptions, caps *NetworkChatCaps, account string, canCreate bool, valid func(*people.IdentityInfo) bool) groupCreationCandidate {
	out := groupCandidateBase(s, caps, account, canCreate)
	if out.Reason != "" {
		return out
	}
	if caps.Network == "gmessages" {
		out.Available = true
		return out
	}
	ids := make([]int64, 0, len(s.Members))
	missing := 0
	for _, member := range s.Members {
		if id := chooseGroupIdentity(member, caps.Network, account, valid); id == 0 {
			missing++
		} else {
			ids = append(ids, id)
		}
	}
	if missing != 0 {
		out.Reason = fmt.Sprintf("No verified identity on this account for %d selected members", missing)
	} else {
		out.IdentityIDs, out.Available = ids, true
	}
	return out
}

func (c *Core) groupPhoneParticipants(members []*people.PersonSummary, profileID string) ([]string, int, error) {
	phones := make([]string, 0, len(members))
	seen := make(map[string]bool, len(members))
	accounts, all, err := c.Store.ProfileAccounts(c.ctx, profileID)
	if err != nil {
		return nil, 0, err
	}
	for _, member := range members {
		addresses, err := c.directPersonAddresses(c.ctx, &people.PersonDetail{PersonSummary: member}, profileID, accounts, all)
		if err != nil {
			return nil, 0, err
		}
		var number string
		ambiguous := false
		for _, address := range addresses {
			if address.kind == directPhone {
				ambiguous = ambiguous || number != "" && number != address.value
				number = address.value
			}
		}
		if !ambiguous && number != "" && !seen[number] {
			seen[number] = true
			phones = append(phones, number)
		}
	}
	return phones, len(members) - len(phones), nil
}

func chooseGroupIdentity(member *people.PersonSummary, network, account string, valid func(*people.IdentityInfo) bool) int64 {
	best, bestRank := int64(0), 10
	for _, ii := range member.Identities {
		if ii.Network != network || ii.NativeID == "" || !valid(ii) {
			continue
		}
		rank := identityRank(ii)
		if !slices.ContainsFunc(ii.Sources, func(source *store.IdentitySource) bool { return source.AccountID == account }) {
			rank += 4
		}
		if rank < bestRank {
			best, bestRank = ii.ID, rank
		} else if rank == bestRank {
			// A tie offers no evidence for choosing which recipient account to invite.
			best = 0
		}
	}
	return best
}

func (c *Core) reviewGroupCreation(selection groupSelection, network, account, name string, reviewed []int64, phones []string, choices map[int64]string) (string, []int64, error) {
	opts, err := c.groupOptions(selection)
	if err != nil {
		return "", nil, err
	}
	if opts.Reason != "" {
		return "", nil, errors.New(opts.Reason)
	}
	for _, v := range opts.Candidates {
		if v.Network != network || v.AccountID != account || account == "" {
			continue
		}
		if !v.Available {
			return "", nil, errors.New(v.Reason)
		}
		if !slices.Equal(v.Participants, phones) {
			return "", nil, errors.New("Group members or routes changed. Review the group again.")
		}
		switch {
		case v.RequiresRecipientChoice || len(choices) != 0:
			if len(reviewed) != 0 {
				return "", nil, errors.New("Choose one verified address for each group recipient")
			}
			reviewed, err = reviewGroupRecipientChoices(v, choices)
			if err != nil {
				return "", nil, err
			}
		case !slices.Equal(v.IdentityIDs, reviewed):
			return "", nil, errors.New("Group members or routes changed. Review the group again.")
		}
		if !v.GroupNameAllowed {
			return "", reviewed, nil
		}
		name = strings.TrimSpace(name)
		if name == "" {
			name = v.SuggestedGroupName
		}
		if v.GroupNameRequired && name == "" {
			return "", nil, errors.New("A group name is required on this network")
		}
		if v.GroupNameMaxLen > 0 && len(name) > v.GroupNameMaxLen {
			return "", nil, fmt.Errorf("Group name is longer than %d bytes", v.GroupNameMaxLen)
		}
		return name, reviewed, nil
	}
	return "", nil, errors.New("The selected group account is no longer available")
}
