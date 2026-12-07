package api

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"go.mau.fi/whatsmeow/types"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"most/core/localmx"
	"most/core/store"
)

type existingGroupMatch struct {
	ConversationID int64                  `json:"conversation_id"`
	Network        string                 `json:"network"`
	DisplayName    string                 `json:"display_name"`
	AccountID      string                 `json:"account_id"`
	AccountLabel   string                 `json:"account_label,omitempty"`
	Title          string                 `json:"title"`
	Avatar         string                 `json:"avatar,omitempty"`
	MatchKey       string                 `json:"match_key"`
	Recipients     []groupJoinedRecipient `json:"recipients,omitempty"`
}

type openGroupMatchRequest struct {
	groupSelection
	ConversationID int64  `json:"conversation_id"`
	MatchKey       string `json:"match_key"`
}

var errGroupMatchChanged = errors.New("this group's recipients changed or the chat is unavailable; check the selection again")

func (c *Core) groupMatchPeople(p groupSelection, opts *groupCreationOptions, scope newChatScope) (map[int64]bool, error) {
	if opts.Reason != "" || len(opts.Members) == 0 {
		return nil, nil
	}
	want := make(map[int64]bool, len(opts.Members))
	for _, person := range opts.Members {
		visible, err := c.pickerPersonVisible(c.ctx, p.ProfileID, scope, person.ID)
		if err != nil || !visible {
			return nil, err
		}
		want[person.ID] = true
	}
	return want, nil
}

func (c *Core) existingGroupMatches(p groupSelection, opts *groupCreationOptions, scope newChatScope) ([]existingGroupMatch, error) {
	out := []existingGroupMatch{}
	want, err := c.groupMatchPeople(p, opts, scope)
	if err != nil || len(want) == 0 {
		return out, err
	}
	if ok, err := c.hasGroupPortalState(); err != nil || !ok {
		return out, err
	}
	// Conversations are only candidate rooms when at least one selected person has a joined
	// provider seat. The roster itself is checked one exact room at a time below.
	rows, err := c.Store.DB.QueryContext(c.ctx, `
		SELECT c.id FROM most_conversation c JOIN most_account a ON a.id = c.account_id
		WHERE c.kind = 'group' AND c.thread_kind = 'group' AND c.archived = 0
		AND a.network IN ('whatsapp', 'matrix')
		AND EXISTS (SELECT 1 FROM most_mx_state st
			JOIN most_identity i ON i.mxid = st.state_key AND i.network = a.network
			JOIN most_person_identity pi ON pi.identity_id = i.id
			WHERE st.room_id = c.native_id AND st.type = ?
			AND json_extract(CASE WHEN json_valid(st.content) THEN st.content ELSE '{}' END, '$.membership') = 'join'
			AND pi.person_id = ?)
		ORDER BY c.last_activity_ts DESC, c.id`, event.StateMember.Type, opts.Members[0].ID)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var convID int64
		if err = rows.Scan(&convID); err != nil {
			rows.Close()
			return nil, err
		}
		if scope.conversation(convID) {
			ids = append(ids, convID)
		}
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	for _, convID := range ids {
		match, err := c.exactGroupMatch(p.ProfileID, scope, convID, want)
		if err != nil {
			return nil, err
		}
		if match != nil {
			out = append(out, *match)
		}
	}
	return out, nil
}

func (c *Core) hasGroupPortalState() (bool, error) {
	var found bool
	err := c.Store.DB.QueryRowContext(c.ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'portal')`).Scan(&found)
	return found, err
}

func (c *Core) exactGroupMatch(profileID string, scope newChatScope, convID int64, want map[int64]bool) (*existingGroupMatch, error) {
	if !scope.conversation(convID) {
		return nil, nil
	}
	conv, err := c.Store.GetConversation(c.ctx, convID)
	if err != nil || conv == nil {
		return nil, err
	}
	if conv.Kind != "group" || conv.ThreadKind != "group" || conv.Request || conv.Archived || !scope.account(conv.AccountID) {
		return nil, nil
	}
	account, err := c.Store.GetAccount(c.ctx, conv.AccountID)
	if err != nil || account == nil {
		return nil, err
	}
	roster, err := c.completeJoinedGroupRoster(conv, account)
	if err != nil || roster == nil {
		return nil, err
	}
	seen := make(map[int64]bool, len(want))
	seats := make([]string, 0, len(want))
	var recipients []groupJoinedRecipient
	for _, member := range roster.Members {
		if member.Self {
			continue
		}
		if member.selfLinked || member.native == "" || !want[member.Person] || seen[member.Person] {
			return nil, nil
		}
		seen[member.Person] = true
		seats = append(seats, fmt.Sprintf("%d:%s", member.Person, member.native))
		if conv.Network == "whatsapp" {
			address, label := whatsappSeatLabel(member.native)
			if label != "" {
				recipients = append(recipients, groupJoinedRecipient{PersonID: member.Person, Name: member.Name, Address: address, Label: label})
			}
		}
	}
	if len(seen) != len(want) {
		return nil, nil
	}
	slices.Sort(seats)
	fingerprint, err := json.Marshal(append([]string{canonicalNewChatProfile(profileID), conv.AccountID, conv.NativeID}, seats...))
	if err != nil {
		return nil, err
	}
	return &existingGroupMatch{
		ConversationID: convID, Network: conv.Network, DisplayName: networkDisplayName(conv.Network),
		AccountID: conv.AccountID, AccountLabel: personMultiSendAccountLabel(account),
		Title: conv.Title, Avatar: conv.Avatar, MatchKey: fmt.Sprintf("%x", sha256.Sum256(fingerprint)), Recipients: recipients,
	}, nil
}

// completeJoinedGroupRoster requires proof from the exact account's provider state and a
// matching, currently joined local projection. A saved membership list alone can be partial.
func (c *Core) completeJoinedGroupRoster(conv *store.Conversation, account *store.Account) (*groupRoster, error) {
	verified, err := c.verifiableGroupRoom(conv, account)
	if err != nil || !verified {
		return nil, err
	}
	roster, err := c.calendarRoster(conv)
	if err != nil || roster == nil || roster.Incomplete {
		return nil, err
	}
	peers := make([]string, 0, len(roster.Members))
	for _, member := range roster.Members {
		if !member.Self {
			peers = append(peers, member.native)
		}
	}
	verified, err = localmx.VerifiedGroupRoster(c.ctx, c.Store, conv.NativeID, conv.AccountID, peers)
	if err != nil || !verified {
		return nil, err
	}
	return roster, nil
}

func (c *Core) verifiableGroupRoom(conv *store.Conversation, account *store.Account) (bool, error) {
	bridge, key, ok := localmx.ParseRoomID(id.RoomID(conv.NativeID))
	login, scoped := strings.CutPrefix(account.ID, conv.Network+":")
	if !ok || key.ID == "" || !scoped || login == "" || bridge != conv.Network || account.Network != conv.Network ||
		string(key.Receiver) != login || bridge != "whatsapp" && bridge != "matrix" {
		return false, nil
	}
	var parent, roomType string
	var blocked, request bool
	var metadata string
	err := c.Store.DB.QueryRowContext(c.ctx, `SELECT COALESCE(parent_id,''), COALESCE(room_type,''), user_blocked, message_request, COALESCE(metadata,'{}')
		FROM portal WHERE bridge_id = ? AND id = ? AND receiver = ? AND mxid = ?`,
		bridge, key.ID, key.Receiver, conv.NativeID).Scan(&parent, &roomType, &blocked, &request, &metadata)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil || blocked || request || parent != "" || roomType != "" && roomType != "group_dm" {
		return false, err
	}
	owner, err := c.Store.GetState(c.ctx, conv.NativeID, event.StateMember.Type, localmx.OwnerMXID.String())
	if err != nil || owner == nil {
		return false, err
	}
	var current event.MemberEventContent
	if json.Unmarshal(owner.Content, &current) != nil || current.Membership != event.MembershipJoin {
		return false, nil
	}
	if bridge == "matrix" {
		return strings.HasPrefix(string(key.ID), "!"), nil
	}
	jid, err := types.ParseJID(string(key.ID))
	var meta struct {
		Announcement bool `json:"is_cag"`
	}
	return err == nil && jid.Server == types.GroupServer && json.Unmarshal([]byte(metadata), &meta) == nil &&
		!meta.Announcement, nil
}

func (c *Core) openExistingGroupMatch(p openGroupMatchRequest) (*directChatTarget, error) {
	if p.ConversationID <= 0 || len(p.MatchKey) != sha256.Size*2 {
		return nil, errGroupMatchChanged
	}
	opts, err := c.groupSelectionMembers(p.groupSelection)
	if err != nil {
		return nil, err
	}
	scope, err := c.newChatSelectionScope(p.ProfileID)
	if err != nil {
		return nil, err
	}
	want, err := c.groupMatchPeople(p.groupSelection, opts, scope)
	if err != nil {
		return nil, err
	} else if len(want) == 0 {
		return nil, errGroupMatchChanged
	}
	if ok, err := c.hasGroupPortalState(); err != nil {
		return nil, err
	} else if !ok {
		return nil, errGroupMatchChanged
	}
	match, err := c.exactGroupMatch(p.ProfileID, scope, p.ConversationID, want)
	if err != nil {
		return nil, err
	}
	if match == nil || match.MatchKey != p.MatchKey {
		return nil, errGroupMatchChanged
	}
	return &directChatTarget{ConversationID: p.ConversationID, Title: match.Title}, nil
}
