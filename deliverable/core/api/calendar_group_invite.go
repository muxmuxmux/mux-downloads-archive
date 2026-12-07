package api

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"slices"
	"strings"

	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"most/core/localmx"
	"most/core/people"
	"most/core/store"
)

type calendarGroupInviteParams struct {
	GroupID        int64  `json:"group_id"`
	ConversationID int64  `json:"conversation_id,omitempty"`
	ProfileID      string `json:"profile_id"`
}

type calendarGroupInviteCandidates struct {
	Rooms              []calendarInviteRoute  `json:"rooms"`
	NeedsRoomSelection bool                   `json:"needs_room_selection"`
	ConversationID     int64                  `json:"conversation_id,omitempty"`
	Members            []calendarInviteMember `json:"members"`
	UnresolvedCount    int                    `json:"unresolved_count"`
	Incomplete         bool                   `json:"incomplete"`
	Reason             string                 `json:"reason,omitempty"`
}

type calendarInviteMember struct {
	Key      string                `json:"key"`
	Name     string                `json:"name"`
	Avatar   string                `json:"avatar,omitempty"`
	PersonID int64                 `json:"person_id,omitempty"`
	Emails   []string              `json:"emails"`
	Routes   []calendarInviteRoute `json:"routes"`
	Reason   string                `json:"reason,omitempty"`
}

type calendarInviteRoute struct {
	ConversationID int64  `json:"conversation_id"`
	Network        string `json:"network"`
	AccountID      string `json:"account_id"`
	Label          string `json:"label"`
}

// calendarRoster uses joined state rather than historical conversation participants.
// DM callers use the same seat projection to check the exact peer.
func (c *Core) calendarRoster(conv *store.Conversation) (*groupRoster, error) {
	if conv.Network == "whatsapp" {
		return c.whatsappGroupRoster(conv)
	}
	rows, err := c.Store.DB.QueryContext(c.ctx, `
		SELECT st.state_key, st.content, COALESCE(i.display_name, ''), COALESCE(i.avatar, ''),
			COALESCE(p.id, 0), COALESCE(p.is_self, 0),
			COALESCE(CASE WHEN json_valid(i.extra) THEN json_extract(i.extra, '$.handle') END, '')
		FROM most_mx_state st LEFT JOIN most_identity i ON i.mxid = st.state_key AND i.network = ?
		LEFT JOIN most_person p ON p.id = (
			SELECT MIN(pi.person_id) FROM most_person_identity pi WHERE pi.identity_id = i.id HAVING COUNT(*) = 1)
		WHERE st.room_id = ? AND st.type = ? ORDER BY st.state_key`, conv.Network, conv.NativeID, event.StateMember.Type)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	roster := &groupRoster{}
	login, _ := strings.CutPrefix(conv.AccountID, conv.Network+":")
	for rows.Next() {
		var key, raw string
		var member groupRosterMember
		if err := rows.Scan(&key, &raw, &member.Name, &member.Avatar, &member.Person, &member.selfLinked, &member.handle); err != nil {
			return nil, err
		}
		if key == localmx.OwnerMXID.String() || key == localmx.BotMXID(conv.Network).String() {
			continue
		}
		native, ghost := localmx.ParseGhostMXID(conv.Network, id.UserID(key))
		if ghost && string(native) == login {
			continue
		}
		var content event.MemberEventContent
		if json.Unmarshal([]byte(raw), &content) != nil || content.Membership == "" {
			roster.unknown++
			continue
		}
		roster.peerState = roster.peerState || ghost
		if content.Membership != event.MembershipJoin {
			continue
		}
		if !ghost {
			roster.unknown++
			continue
		}
		member.native = string(native)
		if member.Name == "" {
			member.Name = content.Displayname
		}
		roster.Members = append(roster.Members, member)
	}
	roster.Incomplete = !roster.peerState || roster.unknown > 0
	return roster, rows.Err()
}

func (c *Core) calendarGroupInviteCandidates(p calendarGroupInviteParams) (*calendarGroupInviteCandidates, error) {
	ctx := c.ctx
	if p.GroupID <= 0 || p.ProfileID == "" {
		return nil, errors.New("choose a group and active profile")
	}
	if p.ProfileID != store.EverythingProfile {
		profile, err := c.Store.GetProfile(ctx, p.ProfileID)
		if err != nil {
			return nil, err
		}
		if profile == nil {
			return nil, errors.New("the selected profile is unavailable")
		}
	}
	chats, scopedPeople, err := c.Store.ProfileScope(ctx, p.ProfileID)
	if err != nil {
		return nil, err
	}
	accounts, allAccounts, err := c.Store.ProfileAccounts(ctx, p.ProfileID)
	if err != nil {
		return nil, err
	}
	visible := func(conv *store.Conversation) bool {
		return chats[conv.ID] && (allAccounts || accounts[conv.AccountID])
	}
	anchor, err := c.Store.GetConversation(ctx, p.GroupID)
	if err != nil {
		return nil, err
	}
	if anchor == nil || anchor.Kind != "group" || anchor.ThreadKind != "group" ||
		(anchor.ThreadGroupID != nil && *anchor.ThreadGroupID != p.GroupID) {
		return nil, errors.New("choose a canonical group")
	}
	groups, _, err := c.Store.GroupConversations(ctx, p.GroupID)
	if err != nil {
		return nil, err
	}
	result := &calendarGroupInviteCandidates{Members: []calendarInviteMember{}, Rooms: []calendarInviteRoute{}}
	var selected *store.Conversation
	for _, group := range groups {
		if !visible(group) || group.Request || group.Kind != "group" || group.ThreadKind != "group" {
			continue
		}
		result.Rooms = append(result.Rooms, calendarInviteRoute{group.ID, group.Network, group.AccountID, group.Title})
		if p.ConversationID == 0 || group.ID == p.ConversationID {
			selected = group
		}
	}
	if p.ConversationID == 0 && len(result.Rooms) > 1 {
		result.NeedsRoomSelection = true
		return result, nil
	}
	if selected == nil {
		return nil, errors.New("no eligible selected group chat is visible in this profile")
	}
	result.ConversationID = selected.ID
	roster, err := c.calendarRoster(selected)
	if err != nil {
		return nil, err
	}
	if roster == nil {
		roster = &groupRoster{Incomplete: true}
	}
	result.Incomplete = roster.Incomplete
	result.UnresolvedCount = roster.unknown
	personSeats := map[int64]int{}
	for _, member := range roster.Members {
		personSeats[member.Person]++
	}
	for _, member := range roster.Members {
		if member.Self || member.selfLinked {
			continue
		}
		if member.Person == 0 || !scopedPeople[member.Person] {
			result.UnresolvedCount++
			result.Incomplete = true
			continue
		}
		convs, _, err := c.Store.PersonConversations(ctx, member.Person)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(convs, visible) {
			result.UnresolvedCount++
			result.Incomplete = true
			continue
		}
		key := fmt.Sprintf("%x", sha256.Sum256([]byte(selected.Network+"/"+member.native)))
		row := calendarInviteMember{Key: key, Name: member.Name, Avatar: member.Avatar,
			PersonID: member.Person, Emails: []string{}, Routes: []calendarInviteRoute{}}
		if row.Name == "" {
			row.Name = "Unknown member"
		}
		if personSeats[member.Person] == 1 {
			row.Emails, err = c.calendarDeviceContactEmails(member.Person)
			if err != nil {
				return nil, err
			}
		}
		for _, conv := range convs {
			if !visible(conv) || (conv.Kind != "dm" && conv.Kind != "email_thread") {
				continue
			}
			preview := &broadcastPreviewRecipient{ThreadID: store.PersonThreadID(member.Person),
				ConversationID: conv.ID, PersonID: &row.PersonID}
			lane, err := c.blastLane(ctx, preview, "")
			if err != nil {
				return nil, err
			}
			if lane == nil {
				continue
			}
			if conv.Kind == "email_thread" {
				if personSeats[member.Person] == 1 && lane.EmailAddress != "" && !slices.Contains(row.Emails, lane.EmailAddress) {
					row.Emails = append(row.Emails, lane.EmailAddress)
				}
				continue
			}
			if conv.Network != selected.Network {
				continue
			}
			roster, err := c.calendarRoster(conv)
			if err != nil {
				return nil, err
			}
			if !calendarRosterHasExactPeer(roster, member.native, member.Person) {
				continue
			}
			label := conv.Title
			if label == "" {
				label = row.Name
			}
			row.Routes = append(row.Routes, calendarInviteRoute{conv.ID, conv.Network, conv.AccountID, label})
		}
		slices.Sort(row.Emails)
		if len(row.Emails)+len(row.Routes) == 0 {
			row.Reason = "No verified email or direct chat is visible in this profile"
		}
		if row.Reason != "" {
			result.UnresolvedCount++
		}
		result.Members = append(result.Members, row)
	}
	if result.Incomplete {
		result.Reason = "Some group members could not be listed in this profile"
	}
	slices.SortFunc(result.Members, func(a, b calendarInviteMember) int {
		if cmp := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.Key, b.Key)
	})
	return result, nil
}

// Select only addresses saved in device contacts. Generic person email keys can also
// originate in mail or inferred identity data.
func (c *Core) calendarDeviceContactEmails(personID int64) ([]string, error) {
	rows, err := c.Store.DB.QueryContext(c.ctx, `
		SELECT DISTINCT k.value FROM most_person_identity pi
		JOIN most_identity i ON i.id = pi.identity_id
		JOIN most_identity_key k ON k.identity_id = i.id AND k.type = 'email'
		WHERE pi.person_id = ? AND i.network IN ('androidcontacts', 'maccontacts')
		AND NOT EXISTS (SELECT 1 FROM most_person_identity other
			WHERE other.identity_id = i.id AND other.person_id <> pi.person_id)`, personID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	addresses := []string{}
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		address := people.NormalizeEmail(value)
		parsed, err := mail.ParseAddress(address)
		if err == nil && parsed.Address == address && !people.IsGitHubSystemAddress(address) && !slices.Contains(addresses, address) {
			addresses = append(addresses, address)
		}
	}
	return addresses, rows.Err()
}

func calendarRosterHasExactPeer(roster *groupRoster, native string, personID int64) bool {
	if roster == nil || roster.Incomplete {
		return false
	}
	peers := 0
	match := false
	for _, member := range roster.Members {
		if !member.Self {
			peers++
			match = !member.selfLinked && member.native == native && member.Person == personID
		}
	}
	return peers == 1 && match
}
