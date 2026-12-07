package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"most/core/networks"
	"most/core/store"
)

// Network-side person actions (people.md "On the network", safety.md "Person actions on a
// network"): one explicit tap on one person's 1:1 conversation, paced, and logged in the person's
// action history.

// Kinds of network-side person actions in the history.
const (
	ActionNetworkBlock        = "network_block"
	ActionNetworkUnblock      = "network_unblock"
	ActionNetworkReport       = "network_block_report"
	ActionNetworkDeleteChat   = "network_delete_chat"
	ActionNetworkRemoveConn   = "network_remove_connection"
	pacedPerHour, pacedPerDay = 5, 20
)

// pacedNetworks are the networks with an hourly and daily cap on person actions per account.
var pacedNetworks = map[string]bool{"whatsapp": true, "messenger": true, "instagram": true, "linkedin": true, "x": true}

// personActionPace refuses an action on a paced network past its hourly or daily cap.
func (c *Core) personActionPace(network, accountID string) error {
	if !pacedNetworks[network] {
		return nil
	}
	now := c.now()
	hour, err := c.Store.NetworkPersonActionsSince(c.ctx, accountID, now.Add(-time.Hour).UnixMilli())
	if err != nil {
		return err
	}
	day, err := c.Store.NetworkPersonActionsSince(c.ctx, accountID, now.Add(-24*time.Hour).UnixMilli())
	if err != nil {
		return err
	}
	if hour >= pacedPerHour {
		return fmt.Errorf("to keep this %s account safe, mux allows %d such actions an hour; try again later", networkName(network), pacedPerHour)
	}
	if day >= pacedPerDay {
		return fmt.Errorf("to keep this %s account safe, mux allows %d such actions a day; try again tomorrow", networkName(network), pacedPerDay)
	}
	return nil
}

func networkName(network string) string {
	if n, err := networks.Get(network); err == nil && n.DisplayName != "" {
		return n.DisplayName
	}
	return network
}

// logPersonNetworkAction records a network-side action on a person conversation's person.
func (c *Core) logPersonNetworkAction(conv *store.Conversation, kind string, result error) {
	if conv == nil || conv.ThreadPersonID == nil {
		return
	}
	keys, err := c.Store.PersonAnchorKeys(c.ctx, *conv.ThreadPersonID)
	if err != nil {
		return
	}
	detail := "ok"
	if result != nil {
		detail = "failed: " + firstLine(result.Error())
	}
	if err = c.Store.LogPersonAction(c.ctx, kind, conv.Network, conv.AccountID, keys, detail); err != nil {
		c.log.Warn().Err(err).Msg("Failed to record a person action")
	}
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

var errRemoveUnavailable = errors.New("removing this connection is unavailable for this chat and account")

// removeConnection removes the other person of a 1:1 chat from the account's contacts or friends.
func (c *Core) removeConnection(conversationID int64, profileID string) error {
	if !c.chatBlockingMu.TryLock() {
		return errors.New("another action on a person is in progress")
	}
	defer c.chatBlockingMu.Unlock()
	r, err := c.chatRoom(conversationID)
	if err != nil || !c.canRemoveConnection(r) {
		return errRemoveUnavailable
	}
	if err = c.inProfile(r, profileID); err != nil {
		return errRemoveUnavailable
	}
	if err = c.personActionPace(r.conv.Network, r.conv.AccountID); err != nil {
		return err
	}
	err = networks.RemoveConnection(c.ctx, r.conv.Network, r.login, r.portal.OtherUserID)
	c.logPersonNetworkAction(r.conv, ActionNetworkRemoveConn, err)
	if err != nil {
		return fmt.Errorf("%s did not confirm the removal: %w", networkName(r.conv.Network), err)
	}
	return nil
}

// canRemoveConnection: a signed-in 1:1 chat whose network and connector can remove the other person.
func (c *Core) canRemoveConnection(r *chatRoom) bool {
	return r != nil && r.conv.Kind == "dm" && r.portal != nil && r.portal.OtherUserID != "" && r.login != nil &&
		r.login.Client != nil && r.login.Client.IsLoggedIn() && !r.login.Client.IsThisUser(c.ctx, r.portal.OtherUserID) &&
		networks.CanRemoveConnection(r.conv.Network, r.login)
}

// inProfile checks that the chat is in the active profile.
func (c *Core) inProfile(r *chatRoom, profileID string) error {
	if profileID == "" {
		return errors.New("no profile")
	}
	allowed, all, err := c.reads.ProfileAccounts(c.ctx, profileID)
	if err != nil || (!all && !allowed[r.conv.AccountID]) {
		return errors.New("not in this profile")
	}
	if !all {
		membership, err := c.reads.LoadMembership(c.ctx)
		if err != nil || !membership.In(r.conv, profileID) {
			return errors.New("not in this profile")
		}
	}
	return nil
}

// removeConnectionLabel is the menu's words for a network's remove action.
func removeConnectionLabel(network string) string {
	switch network {
	case "telegram":
		return "Remove from Telegram contacts"
	case "discord", "steam":
		return "Remove friend"
	default:
		return "Remove from contacts"
	}
}

// canCloseDM: a signed-in 1:1 chat on a network whose DM mux closes through the connector's session.
func (c *Core) canCloseDM(r *chatRoom) bool {
	return r != nil && r.conv.Kind == "dm" && r.portal != nil && r.login != nil && r.login.Client != nil &&
		r.login.Client.IsLoggedIn() && networks.CanCloseDM(r.conv.Network)
}

// steamPersonAction records an ignore, unignore or remove friend that the Android Steam transport
// made, in the person's history.
func (c *Core) steamPersonAction(raw json.RawMessage) error {
	p, err := parse[struct {
		ConversationID int64  `json:"conversation_id"`
		Kind           string `json:"kind"`
		Error          string `json:"error"`
	}](raw)
	if err != nil {
		return err
	}
	switch p.Kind {
	case ActionNetworkBlock, ActionNetworkUnblock, ActionNetworkRemoveConn:
	default:
		return errors.New("unknown Steam person action")
	}
	conv, err := c.Store.GetConversation(c.ctx, p.ConversationID)
	if err != nil || conv == nil || conv.Network != steamNetwork {
		return errors.New("not a Steam conversation")
	}
	var result error
	if p.Error != "" {
		result = errors.New(p.Error)
	}
	c.logPersonNetworkAction(conv, p.Kind, result)
	return nil
}

// steamIgnored reports whether the user's last confirmed Steam ignore or unignore on this account
// for the conversation's person was an ignore.
func (c *Core) steamIgnored(conv *store.Conversation) bool {
	if conv.ThreadPersonID == nil {
		return false
	}
	actions, err := c.Store.PersonActions(c.ctx, *conv.ThreadPersonID)
	if err != nil {
		return false
	}
	for _, a := range actions {
		if a.Network != steamNetwork || a.AccountID != conv.AccountID || a.Detail != "ok" {
			continue
		}
		switch a.Kind {
		case ActionNetworkBlock:
			return true
		case ActionNetworkUnblock:
			return false
		}
	}
	return false
}
