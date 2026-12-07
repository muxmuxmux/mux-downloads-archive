package api

import (
	"encoding/json"
	"errors"
	"fmt"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/id"

	"most/core/localmx"
	"most/core/networks"
)

var errChatBlockingUnavailable = errors.New("blocking is unavailable for this chat and account")

func (c *Core) canBlockChat(r *chatRoom) bool {
	// The network's block capability decides (people.md "On the network").
	if block, _, _, _ := networks.PersonCaps(r.conv.Network); !block.Supported {
		return false
	}
	bridgeID, key, valid := localmx.ParseRoomID(id.RoomID(r.conv.NativeID))
	loginID := localmx.LoginOfAccount(bridgeID, r.conv.AccountID)
	// These direct chats are split by login. The portal queue selects this exact receiver.
	if !valid || bridgeID != r.conv.Network || loginID == "" || key.ID == "" || key.Receiver != loginID ||
		r.conv.Kind != "dm" || r.portal == nil || r.portal.PortalKey != key || r.portal.MXID != r.roomID ||
		r.portal.RoomType != database.RoomTypeDM || r.portal.OtherUserID == "" ||
		r.login == nil || r.login.ID != loginID || r.login.UserMXID != localmx.OwnerMXID || r.login.Client == nil ||
		!r.login.Client.IsLoggedIn() || r.login.Client.IsThisUser(c.ctx, r.portal.OtherUserID) {
		return false
	}
	if _, supported := r.login.Client.(bridgev2.UserBlockingNetworkAPI); !supported {
		return false
	}
	account, err := c.Store.GetAccount(c.ctx, r.conv.AccountID)
	return err == nil && account != nil && account.Network == r.conv.Network && account.BridgeID == bridgeID &&
		account.LoginID == string(loginID) && account.State == "CONNECTED"
}

func (c *Core) changeChatBlocking(conversationID int64, profileID, action string) error {
	if profileID == "" {
		return errChatBlockingUnavailable
	}
	if action != "block" && action != "unblock" && action != "block_report_spam" {
		return errors.New("unsupported chat blocking action")
	}
	if !c.chatBlockingMu.TryLock() {
		return errors.New("another action on a person is in progress")
	}
	defer c.chatBlockingMu.Unlock()

	r, err := c.chatRoom(conversationID)
	if err != nil || !c.canBlockChat(r) {
		return errChatBlockingUnavailable
	}
	allowed, all, err := c.reads.ProfileAccounts(c.ctx, profileID)
	if err != nil || (!all && !allowed[r.conv.AccountID]) {
		return errChatBlockingUnavailable
	}
	if !all {
		membership, err := c.reads.LoadMembership(c.ctx)
		if err != nil || !membership.In(r.conv, profileID) {
			return errChatBlockingUnavailable
		}
	}
	block, report := action != "unblock", action == "block_report_spam"
	if _, canReport, _, _ := networks.PersonCaps(r.conv.Network); report && !canReport.Supported {
		return errors.New("open this chat in its network’s app to report spam")
	}
	if r.portal.UserBlocked == block {
		if report {
			return fmt.Errorf("this chat is already blocked; open %s to report it", networkName(r.conv.Network))
		}
		return nil
	}
	if err = c.personActionPace(r.conv.Network, r.conv.AccountID); err != nil {
		return err
	}
	kind := ActionNetworkBlock
	if report {
		kind = ActionNetworkReport
	} else if !block {
		kind = ActionNetworkUnblock
	}
	res := r.h.br.QueueMatrixEvent(c.ctx, localmx.BlockUserEvent(r.roomID, block, report))
	if res.Queued || !res.Success || res.Error != nil {
		failure := res.Error
		if failure == nil {
			failure = errors.New("not confirmed")
		}
		c.logPersonNetworkAction(r.conv, kind, failure)
		return errors.New("the network did not confirm the blocking action")
	}
	c.logPersonNetworkAction(r.conv, kind, nil)
	(*sink)(c).ConversationChanged(c.ctx, r.conv.ID)
	return nil
}

func (c *Core) handleChatBlocking(params json.RawMessage) (any, bool, error) {
	p, err := parse[struct {
		ConversationID int64  `json:"conversation_id"`
		ProfileID      string `json:"profile_id"`
		Action         string `json:"action"`
	}](params)
	if err != nil {
		return nil, true, err
	}
	return nil, true, c.changeChatBlocking(p.ConversationID, p.ProfileID, p.Action)
}
