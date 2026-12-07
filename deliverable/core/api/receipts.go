package api

import (
	"encoding/json"
	"errors"
	"fmt"

	"maunium.net/go/mautrix/id"

	"most/core/localmx"
	"most/core/presence"
	"most/core/store"
)

type ReceiptMode string

const (
	ModeNormal ReceiptMode = "normal"
	ModeNever  ReceiptMode = "never"
)

type ReceiptPolicy struct {
	Incognito    bool
	SuppressRead bool
	SuppressType bool
	ShowBanner   bool
	LinkPreviews bool
}

func defaultOn(v *bool) bool { return v == nil || *v }

func (p ReceiptPolicy) mode(conv *store.Conversation) ReceiptMode {
	if conv.Request || !presence.MayBroadcast(presence.Receipt, p.state(false)) {
		return ModeNever
	}
	return ModeNormal
}

// state is the presence gate's input for this policy (safety.md "Incognito and presence").
func (p ReceiptPolicy) state(explicit bool) presence.State {
	return presence.State{Incognito: p.Incognito, SuppressRead: p.SuppressRead, SuppressType: p.SuppressType, Explicit: explicit}
}

// errIncognitoWithheld is returned when the presence gate refuses a send.
var errIncognitoWithheld = errors.New("Incognito withholds this")

// errReceiptUndelivered wraps a read receipt that did not reach its provider, such as while the
// account reconnects. Such a receipt stays owed (chat-networks.md "Incognito").
var errReceiptUndelivered = errors.New("the read receipt did not reach the network")

// These refusals are final for a receipt: retrying it later cannot succeed.
var (
	errReceiptsOff         = errors.New("read receipts are turned off in the core's config")
	errReceiptRouteChanged = errors.New("this conversation has no matching receipt route")
	errReceiptTargetGone   = errors.New("the covered receipt target is unavailable")
)

func (c *Core) receiptPolicy() ReceiptPolicy {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.receiptPolicyLocked()
}

func (c *Core) receiptPolicyLocked() ReceiptPolicy {
	return ReceiptPolicy{Incognito: c.settings.Incognito,
		SuppressRead: defaultOn(c.settings.SuppressReadReceipts), SuppressType: defaultOn(c.settings.SuppressTypingIndicators),
		ShowBanner: !c.settings.HideReceiptBanner, LinkPreviews: c.settings.FetchLinkPreviews}
}

// chatPrivacy combines the global switch and the saved choice for this exact chat.
func (c *Core) chatPrivacy(conv *store.Conversation) (ReceiptPolicy, bool) {
	policy := c.receiptPolicy()
	if !store.IncognitoEligible(conv) {
		return policy, false
	}
	saved, err := c.Store.ShowInIncognito(c.ctx, conv)
	policy.Incognito = policy.Incognito || saved || err != nil
	return policy, saved
}

func (c *Core) chatMode(conv *store.Conversation) ReceiptMode {
	policy, _ := c.chatPrivacy(conv)
	return policy.mode(conv)
}

func (c *Core) setChatIncognito(convID int64, profileID string, show bool) error {
	conv, err := c.Store.GetConversation(c.ctx, convID)
	if err != nil {
		return err
	}
	if !store.IncognitoEligible(conv) {
		return errors.New("this conversation is unavailable for Incognito")
	}
	if profileID != "" && profileID != store.EverythingProfile {
		membership, err := c.Store.LoadMembership(c.ctx)
		if err != nil {
			return err
		}
		if !membership.In(conv, profileID) {
			return errors.New("this conversation is outside the profile")
		}
	}
	if err := c.Store.SetShowInIncognito(c.ctx, conv, show); err != nil {
		return err
	}
	c.publish(map[string]any{"type": "chat.incognito_changed", "conversation_id": convID, "show": show})
	return nil
}

func (c *Core) receiptsDisabled() bool {
	return c.cfg.SendReadReceipts != nil && !*c.cfg.SendReadReceipts
}

func (c *Core) sendReceiptNow(convID int64, profileID string) error {
	conv, err := c.Store.GetConversation(c.ctx, convID)
	if err != nil {
		return err
	}
	if !store.IncognitoEligible(conv) {
		return errors.New("no receipt is available for this conversation")
	}
	if profileID != "" && profileID != store.EverythingProfile {
		membership, err := c.Store.LoadMembership(c.ctx)
		if err != nil {
			return err
		}
		if !membership.In(conv, profileID) {
			return errors.New("this conversation is outside the profile")
		}
	}
	p, err := c.Store.WithheldReceipt(c.ctx, conv)
	if err != nil {
		return err
	}
	if p.ID == 0 {
		return errors.New("there are no withheld read receipts")
	}
	return c.dispatchReadReceipt(conv, p, true)
}

// dispatchReadReceipt serializes exact cumulative targets while the connector confirms the receipt.
// It is the one path to a native read receipt, so it asks the presence gate: explicit is a user
// action that asked for this receipt (Send receipts now, a confirmed post).
func (c *Core) dispatchReadReceipt(conv *store.Conversation, p store.ReceiptPosition, explicit bool) error {
	if p.ID == 0 {
		return nil
	}
	policy, _ := c.chatPrivacy(conv)
	if !presence.MayBroadcast(presence.Receipt, policy.state(explicit)) {
		return errIncognitoWithheld
	}
	if c.receiptsDisabled() {
		return errReceiptsOff
	}
	mu := &c.receiptLocks[uint64(conv.ID)%uint64(len(c.receiptLocks))]
	mu.Lock()
	defer mu.Unlock()
	if err := c.ctx.Err(); err != nil {
		return err
	}
	current, err := c.Store.GetConversation(c.ctx, conv.ID)
	if err != nil {
		return err
	}
	if !store.IncognitoEligible(current) || current.AccountID != conv.AccountID || current.NativeID != conv.NativeID || current.Network != conv.Network {
		return errReceiptRouteChanged
	}
	sent, err := c.Store.SentReceipt(c.ctx, conv)
	if err != nil || !p.After(sent) {
		return err
	}
	present, err := c.Store.ReceiptTargetExists(c.ctx, conv, p)
	if err != nil {
		return err
	}
	if !present {
		return errReceiptTargetGone
	}
	if c.receiptHook != nil {
		c.receiptHook(conv.ID)
	}
	if c.explicitReceipt != nil {
		err = c.explicitReceipt(conv, p.NativeID)
	} else if bitchatConversation(conv) {
		err = c.bitchatMarkRead(conv, p)
	} else {
		r, e := c.chatRoomFor(conv)
		if e != nil || r.login == nil || localmx.AccountID(conv.Network, r.login.ID) != conv.AccountID {
			return fmt.Errorf("%w: the receipt account is not connected", errReceiptUndelivered)
		}
		err = localmx.SendAccountReadReceipt(c.ctx, r.portal, r.login, id.EventID(p.NativeID))
	}
	if err != nil {
		return fmt.Errorf("%w: %w", errReceiptUndelivered, err)
	}
	if err := c.Store.RecordSentReceipt(c.ctx, conv, p); err != nil {
		return err
	}
	(*sink)(c).ConversationChanged(c.ctx, conv.ID)
	return nil
}

// postConfirmed is called only after a previously queued local post advances to a confirmed
// send. It cannot call back into the bridge's event handler synchronously.
func (c *Core) postConfirmed(convID int64, nativeID string) {
	c.receiptWorkMu.Lock()
	if c.ctx.Err() != nil {
		c.receiptWorkMu.Unlock()
		return
	}
	c.receiptWork.Add(1)
	c.receiptWorkMu.Unlock()
	go func() {
		defer c.receiptWork.Done()
		if err := c.receiptAfterPost(convID, nativeID); err != nil && c.ctx.Err() == nil {
			c.log.Debug().Err(err).Int64("conversation_id", convID).Msg("Could not send the earlier read receipt after a post")
		}
	}()
}

func (c *Core) receiptAfterPost(convID int64, nativeID string) error {
	if c.receiptsDisabled() {
		return nil
	}
	conv, err := c.Store.GetConversation(c.ctx, convID)
	if err != nil || !store.IncognitoEligible(conv) {
		return err
	}
	outgoing, err := c.Store.ItemByNativeID(c.ctx, nativeID)
	if err != nil || outgoing == nil || outgoing.ConversationID != conv.ID || outgoing.AccountID != conv.AccountID ||
		outgoing.Kind != "message" || !outgoing.FromMe || outgoing.RelationType != "" ||
		(outgoing.SendStatus != "sent" && outgoing.SendStatus != "delivered" && outgoing.SendStatus != "read") {
		return err
	}
	p, err := c.Store.ReceiptBeforePost(c.ctx, conv, outgoing)
	if err != nil {
		return err
	}
	return c.dispatchReadReceipt(conv, p, true)
}

func (c *Core) privacyView() map[string]any {
	keepDeleted, _ := c.Store.KeepDeletedMessages(c.ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.receiptPolicyLocked()
	return map[string]any{
		"incognito": p.Incognito, "suppress_read_receipts": p.SuppressRead,
		"story_incognito":            c.settings.StoryIncognito,
		"suppress_typing_indicators": p.SuppressType, "receipt_banner": p.ShowBanner,
		"link_previews": p.LinkPreviews,
		"otp_codes":     !c.settings.OTPOff, "otp_auto_copy": c.settings.OTPAutoCopy,
		"keep_deleted_messages": keepDeleted,
	}
}

func (c *Core) setPrivacy(p privacyParams) error {
	c.mu.Lock()
	previous := c.settings
	if p.Incognito != nil {
		c.settings.Incognito = *p.Incognito
	}
	if p.SuppressReadReceipts != nil {
		c.settings.SuppressReadReceipts = p.SuppressReadReceipts
	}
	if p.StoryIncognito != nil {
		c.settings.StoryIncognito = *p.StoryIncognito
	}
	if p.SuppressTypingIndicators != nil {
		c.settings.SuppressTypingIndicators = p.SuppressTypingIndicators
	}
	if p.ReceiptBanner != nil {
		c.settings.HideReceiptBanner = !*p.ReceiptBanner
	}
	if p.LinkPreviews != nil {
		c.settings.FetchLinkPreviews = *p.LinkPreviews
	}
	if p.OTPCodes != nil {
		c.settings.OTPOff = !*p.OTPCodes
	}
	if p.OTPAutoCopy != nil {
		c.settings.OTPAutoCopy = *p.OTPAutoCopy
	}
	err := c.saveSettings()
	if err != nil {
		c.settings = previous
	} else if p.StoryIncognito != nil || p.Incognito != nil {
		c.storyPrivacyUnknown = false
	}
	c.mu.Unlock()
	if err != nil {
		return err
	}
	if p.KeepDeletedMessages != nil {
		if err = c.Store.SetKeepDeletedMessages(c.ctx, *p.KeepDeletedMessages); err != nil {
			return err
		}
	}
	if p.Incognito != nil {
		c.ownPresenceChanged("")
	}
	c.publish(map[string]any{"type": "settings.changed", "settings": c.settingsView()})
	return nil
}

type privacyParams struct {
	Incognito                *bool `json:"incognito"`
	StoryIncognito           *bool `json:"story_incognito"`
	SuppressReadReceipts     *bool `json:"suppress_read_receipts"`
	SuppressTypingIndicators *bool `json:"suppress_typing_indicators"`
	ReceiptBanner            *bool `json:"receipt_banner"`
	LinkPreviews             *bool `json:"link_previews"`
	OTPCodes                 *bool `json:"otp_codes"`
	OTPAutoCopy              *bool `json:"otp_auto_copy"`
	KeepDeletedMessages      *bool `json:"keep_deleted_messages"`
}

func (c *Core) handleReceipts(method string, params json.RawMessage) (result any, ok bool, err error) {
	switch method {
	case "settings.set_privacy":
		p, err := parse[privacyParams](params)
		if err != nil {
			return nil, true, err
		}
		if err = c.setPrivacy(p); err != nil {
			return nil, true, err
		}
		return c.settingsView(), true, nil
	case "chat.set_incognito", "channel.send_receipt":
		p, err := parse[struct {
			ConversationID int64  `json:"conversation_id"`
			ProfileID      string `json:"profile_id"`
			Show           *bool  `json:"show"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		if method == "channel.send_receipt" {
			return nil, true, c.sendReceiptNow(p.ConversationID, p.ProfileID)
		}
		if p.Show == nil {
			return nil, true, errors.New("show is required")
		}
		return nil, true, c.setChatIncognito(p.ConversationID, p.ProfileID, *p.Show)
	}
	return nil, false, nil
}

// readReceiptFailed keeps a passive read's receipt owed when it did not reach the provider.
func (c *Core) readReceiptFailed(conv *store.Conversation, p store.ReceiptPosition, err error) {
	c.log.Debug().Err(err).Int64("conversation_id", conv.ID).Msg("Could not send a read receipt")
	if !errors.Is(err, errReceiptUndelivered) {
		return
	}
	if err := c.Store.RecordOwedReceipt(c.ctx, conv, p); err != nil {
		c.log.Warn().Err(err).Int64("conversation_id", conv.ID).Msg("Could not keep an owed read receipt")
	}
}

// sendOwedReceipt sends a conversation's owed read receipt through the same gate as any passive
// read, so Incognito is checked again now. A receipt the gate or the route now refuses is dropped.
// One that still cannot reach the provider stays owed.
func (c *Core) sendOwedReceipt(conv *store.Conversation) error {
	p, err := c.Store.OwedReceipt(c.ctx, conv)
	if err != nil || p.ID == 0 {
		return err
	}
	err = c.dispatchReadReceipt(conv, p, false)
	if err != nil && !errors.Is(err, errIncognitoWithheld) && !errors.Is(err, errReceiptsOff) &&
		!errors.Is(err, errReceiptRouteChanged) && !errors.Is(err, errReceiptTargetGone) {
		// Not delivered, or not checked because of a local error: it stays owed.
		return err
	}
	if clearErr := c.Store.ClearOwedReceipt(c.ctx, conv, p); clearErr != nil {
		return clearErr
	}
	return err
}

// accountConnected re-sends the account's owed read receipts once it is connected again. It runs
// apart from the connector's state callback, which cannot call back into the bridge synchronously.
func (c *Core) accountConnected(accountID string) {
	c.receiptWorkMu.Lock()
	if c.ctx.Err() != nil {
		c.receiptWorkMu.Unlock()
		return
	}
	c.receiptWork.Add(1)
	c.receiptWorkMu.Unlock()
	go func() {
		defer c.receiptWork.Done()
		c.sendOwedReceipts(accountID)
	}()
}

func (c *Core) sendOwedReceipts(accountID string) {
	owed, err := c.Store.OwedReceipts(c.ctx, accountID)
	if err != nil {
		c.log.Warn().Err(err).Str("account_id", accountID).Msg("Could not read owed read receipts")
		return
	}
	for _, o := range owed {
		if c.ctx.Err() != nil {
			return
		}
		current, err := c.Store.GetConversation(c.ctx, o.ConversationID)
		if err != nil {
			c.log.Debug().Err(err).Int64("conversation_id", o.ConversationID).Msg("Could not load a chat with an owed read receipt")
			continue
		}
		// The owed receipt belongs to the exact account and native chat it was recorded for.
		if current == nil || current.AccountID != o.AccountID || current.NativeID != o.NativeID {
			gone := &store.Conversation{ID: o.ConversationID, AccountID: o.AccountID, NativeID: o.NativeID}
			if err := c.Store.ClearOwedReceipt(c.ctx, gone, o.Position); err != nil {
				c.log.Debug().Err(err).Int64("conversation_id", o.ConversationID).Msg("Could not drop an owed read receipt")
			}
			continue
		}
		if err := c.sendOwedReceipt(current); err != nil {
			c.log.Debug().Err(err).Int64("conversation_id", o.ConversationID).Msg("Could not send an owed read receipt")
		}
	}
}
