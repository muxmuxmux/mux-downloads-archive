package api

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"maunium.net/go/mautrix/id"

	"most/core/localmx"
	"most/core/networks"
	"most/core/outbound"
	"most/core/people"
	"most/core/sources/gmail"
	"most/core/store"
)

func (c *Core) blastRecipient(ctx context.Context, threadID string) (*broadcastPreviewRecipient, error) {
	row, err := c.broadcastRecipient(ctx, threadID, nil, "", 0)
	if err != nil {
		return nil, err
	}
	pid := row.PersonID
	if pid != nil {
		if err = c.Store.DB.QueryRowContext(ctx, `SELECT avatar FROM most_person WHERE id = ?`, *pid).Scan(&row.Avatar); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	return row, nil
}

func (c *Core) blastLane(ctx context.Context, row *broadcastPreviewRecipient, key string) (*store.BroadcastRecipient, error) {
	conv, err := c.Store.GetConversation(ctx, row.ConversationID)
	if err != nil {
		return nil, err
	}
	if conv == nil {
		row.Eligible, row.Reason = false, "This chat no longer exists"
		return nil, nil
	}
	if row.Kind == "group" {
		row.Name, row.Avatar = conv.Title, conv.Avatar
	}
	if row.Name == "" {
		row.Name = "Unnamed " + row.Kind
	}
	lane := &store.BroadcastRecipient{ThreadKey: key, PersonID: row.PersonID, ConversationID: conv.ID,
		Network: conv.Network, Name: row.Name, FrozenAccountID: conv.AccountID, FrozenConversationNativeID: conv.NativeID}
	if isEmailNetwork(conv.Network) {
		lane.EmailAnchorID, lane.EmailAddress, err = c.blastEmailLane(ctx, conv, row.PersonID)
		if err != nil {
			return nil, err
		}
	}
	if reason, err := c.blastLaneBlock(ctx, lane, conv, row.ThreadID); err != nil {
		return nil, err
	} else if reason != "" {
		row.Eligible, row.Reason = false, reason
		return nil, nil
	}
	return lane, nil
}

func (c *Core) blastLaneBlock(ctx context.Context, lane *store.BroadcastRecipient, conv *store.Conversation, threadID string) (string, error) {
	if conv == nil || conv.ID != lane.ConversationID || conv.AccountID != lane.FrozenAccountID ||
		conv.NativeID != lane.FrozenConversationNativeID || conv.Network != lane.Network {
		return "The exact reviewed chat is unavailable", nil
	}
	if reason, refused := broadcastRefusal(conv.Network); refused {
		return reason, nil
	}
	if conv.Request {
		return "This chat is still a message request", nil
	}
	kind, memberID, err := store.ParseThreadID(threadID)
	if err != nil {
		return "This member is unavailable", nil
	}
	if kind == 'p' {
		if conv.ThreadKind != "person" || conv.ThreadPersonID == nil || *conv.ThreadPersonID != memberID ||
			(conv.Kind != "dm" && conv.Kind != "email_thread") {
			return "This route no longer belongs to just this person", nil
		}
		var self bool
		if err = c.Store.DB.QueryRowContext(ctx, `SELECT is_self FROM most_person WHERE id = ?`, memberID).Scan(&self); err != nil {
			return "", err
		}
		if self {
			return "This is you", nil
		}
	} else if conv.Kind != "group" || conv.ThreadKind != "group" ||
		(conv.ID != memberID && (conv.ThreadGroupID == nil || *conv.ThreadGroupID != memberID)) {
		return "This is no longer one of the selected group's chats", nil
	}
	if isEmailNetwork(conv.Network) {
		if lane.EmailAnchorID == 0 || lane.EmailAddress == "" {
			return "No unambiguous single email recipient in this thread", nil
		}
		if ok, err := c.blastEmailAnchorValid(ctx, lane); err != nil {
			return "", err
		} else if !ok {
			return "The reviewed single email recipient is no longer available in that thread", nil
		}
		var linked bool
		if err = c.Store.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM most_person_identity pi
			JOIN most_identity_key k ON k.identity_id = pi.identity_id
			WHERE pi.person_id = ? AND k.type = 'email' AND k.value = ?)`, memberID, lane.EmailAddress).Scan(&linked); err != nil {
			return "", err
		}
		if !linked {
			return "The reviewed email address is no longer linked to this person", nil
		}
	} else {
		if _, err = networks.Get(conv.Network); err != nil {
			return "This network has no saved Blast route", nil
		}
		bridgeID, room, ok := localmx.ParseRoomID(id.RoomID(conv.NativeID))
		if !ok || bridgeID != conv.Network || room.Receiver == "" ||
			localmx.AccountID(bridgeID, room.Receiver) != lane.FrozenAccountID {
			return "The sending account for this chat cannot be verified", nil
		}
		if kind == 'p' {
			haveHistory, err := c.Store.BlastHasMessages(ctx, conv.ID)
			if err != nil {
				return "", err
			}
			if !haveHistory {
				var count, matches int
				if err = c.Store.DB.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(
					i.network = ? AND EXISTS(SELECT 1 FROM most_person_identity p WHERE p.identity_id = i.id AND p.person_id = ?)
					AND (SELECT COUNT(*) FROM most_person_identity p WHERE p.identity_id = i.id) = 1), 0)
					FROM most_conversation_identity ci JOIN most_identity i ON i.id = ci.identity_id
					WHERE ci.conversation_id = ? AND NOT (i.network = ? AND i.native_id = ?)`,
					conv.Network, memberID, conv.ID, conv.Network, room.Receiver).Scan(&count, &matches); err != nil {
					return "", err
				}
				if count != 1 || matches != 1 {
					return "The direct recipient for this chat cannot be verified", nil
				}
			}
		}
	}
	return "", nil
}

func (c *Core) validateBlastLane(ctx context.Context, lane *store.BroadcastRecipient) error {
	if lane.PersonMultiSend {
		return c.validateQueuedPersonMultiSend(ctx, lane)
	}
	if lane.CalendarNotice {
		return c.validateQueuedCalendarNotice(lane)
	}
	thread, err := c.Store.BlastMemberThread(ctx, lane.ThreadKey)
	if err != nil {
		return err
	}
	if lane.AddressRoute != "" {
		_, err = c.validateBlastAddress(ctx, lane, thread)
		return err
	}
	scope, err := c.newChatSelectionScope(lane.ProfileID)
	if err != nil {
		return err
	}
	if !scope.conversation(lane.ConversationID) || !scope.account(lane.FrozenAccountID) {
		return outbound.RouteUnavailable("the reviewed chat is no longer in this profile")
	}
	conv, err := c.Store.GetConversation(ctx, lane.ConversationID)
	if err != nil {
		return err
	}
	reason, err := c.blastLaneBlock(ctx, lane, conv, thread)
	if err == nil && reason != "" {
		return outbound.RouteUnavailable(reason)
	}
	return err
}

func (s *broadcastSender) ReadyReviewed(ctx context.Context, conv *store.Conversation, lane *store.BroadcastRecipient) error {
	c := (*Core)(s)
	if err := c.validateBlastLane(ctx, lane); err != nil {
		return err
	}
	if lane.AddressRoute != "" {
		return s.readyBlastAddress(ctx, lane)
	}
	if lane.PersonMultiSend && (kdeconnectConversation(conv) || localsendConversation(conv)) {
		_, err := c.readyPersonMultiDevice(ctx, conv, lane)
		return err
	}
	if isEmailNetwork(conv.Network) {
		account, err := c.Store.GetAccount(ctx, conv.AccountID)
		if err != nil {
			return err
		}
		if account == nil || (account.State != "CONNECTED" && account.State != "BACKFILLING") {
			return outbound.ErrOffline
		}
	}
	return s.Ready(ctx, conv)
}

func (s *broadcastSender) SendReviewed(ctx context.Context, conv *store.Conversation, lane *store.BroadcastRecipient) error {
	c := (*Core)(s)
	if lane.PersonMultiSend {
		// The selected account can disconnect after the runner has claimed this route. Check
		// it again while the send still has no native attempt.
		if err := s.ReadyReviewed(ctx, conv, lane); err != nil {
			return err
		}
		return s.sendPersonMultiContent(store.WithBlastRecipient(ctx, lane.ID), conv, lane)
	}
	if err := c.validateBlastLane(ctx, lane); err != nil {
		return err
	}
	ctx = store.WithBlastRecipient(ctx, lane.ID)
	if lane.AddressRoute != "" {
		return s.sendBlastAddress(ctx, lane)
	}
	if isEmailNetwork(conv.Network) {
		account := c.gmailAccount(conv)
		if account == nil {
			return outbound.ErrOffline
		}
		_, err := account.SendBlastReply(ctx, lane.EmailAnchorID, lane.EmailAddress, lane.Text)
		return err
	}
	return s.sendBlastChat(ctx, conv, lane.Text)
}

func (s *broadcastSender) sendBlastChat(ctx context.Context, conv *store.Conversation, text string) error {
	_, err := (*Core)(s).sendChatEventContext(ctx, conv, localmx.TextEvent(id.RoomID(conv.NativeID), text, ""))
	return err
}

func (c *Core) blastEmailLane(ctx context.Context, conv *store.Conversation, personID *int64) (int64, string, error) {
	if personID == nil {
		return 0, "", nil
	}
	var id int64
	err := c.Store.DB.QueryRowContext(ctx, `SELECT id FROM most_item
		WHERE conversation_id = ? AND account_id = ? AND kind = 'email' AND relation_type = ''
			AND send_status NOT IN ('pending', 'failed', 'retrying', 'uncertain')
		ORDER BY ts DESC, id DESC LIMIT 1`, conv.ID, conv.AccountID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", nil
	}
	if err != nil {
		return 0, "", err
	}
	address, err := c.blastEmailAddress(ctx, conv.ID, conv.AccountID, id)
	return id, address, err
}

func (c *Core) blastEmailAnchorValid(ctx context.Context, lane *store.BroadcastRecipient) (bool, error) {
	address, err := c.blastEmailAddress(ctx, lane.ConversationID, lane.FrozenAccountID, lane.EmailAnchorID)
	return address != "" && address == lane.EmailAddress, err
}

func (c *Core) blastEmailAddress(ctx context.Context, conversationID int64, accountID string, itemID int64) (string, error) {
	item, err := c.Store.GetItem(ctx, itemID)
	if err != nil || item == nil {
		return "", err
	}
	if item.ConversationID != conversationID || item.AccountID != accountID || item.Kind != "email" || item.Redacted {
		return "", nil
	}
	account, err := c.Store.GetAccount(ctx, accountID)
	if err != nil || account == nil {
		return "", err
	}
	own := people.NormalizeEmail(account.LoginID)
	if own == "" {
		own = people.NormalizeEmail(account.RemoteName)
	}
	if own == "" {
		return "", nil
	}
	payload, err := gmail.DecodePayload(item.Payload)
	if err != nil {
		return "", nil
	}
	return gmail.BlastReplyAddress(payload, item.FromMe, own), nil
}

func (c *Core) warnBlastOverlap(lanes []*store.BroadcastRecipient, warnings *[]string) error {
	people := map[int64]bool{}
	for _, lane := range lanes {
		if lane.PersonID != nil {
			people[*lane.PersonID] = true
		}
	}
	if len(people) == 0 {
		return nil
	}
	for _, lane := range lanes {
		if lane.PersonID != nil {
			continue
		}
		keys, err := c.Store.DB.QueryContext(c.ctx, `SELECT DISTINCT pi.person_id FROM most_conversation_identity ci
			JOIN most_person_identity pi ON pi.identity_id = ci.identity_id WHERE ci.conversation_id = ?`, lane.ConversationID)
		if err != nil {
			return err
		}
		var overlap bool
		for keys.Next() {
			var person int64
			if err = keys.Scan(&person); err != nil {
				keys.Close()
				return err
			}
			overlap = overlap || people[person]
		}
		keys.Close()
		if err = keys.Err(); err != nil {
			return err
		}
		if overlap {
			*warnings = append(*warnings, "At least one person also belongs to a selected group and may see both messages.")
			break
		}
	}
	return nil
}

func blastNetworkName(network string) string {
	if spec, err := networks.Get(network); err == nil {
		return spec.DisplayName
	}
	switch network {
	case "gmail":
		return "Gmail"
	case "outlook":
		return "Outlook"
	default:
		return strings.TrimSpace(network)
	}
}
