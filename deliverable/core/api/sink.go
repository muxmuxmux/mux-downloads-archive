package api

import (
	"context"
	"time"

	"maunium.net/go/mautrix/bridgev2/status"

	"most/core/localmx"
	"most/core/store"
)

// sink turns localmx store changes into UI events.
type sink Core

func (s *sink) core() *Core { return (*Core)(s) }

func (s *sink) CalendarInvitesChanged() {
	s.core().publish(map[string]any{"type": "calendar.invites_changed"})
}

func (s *sink) AuthenticatedMailArrived(domain string) {
	s.core().queueSenderFavicon(domain)
}

func (s *sink) ItemAdded(ctx context.Context, it *store.Item, notify bool) {
	c := s.core()
	if it.Kind == "call" || it.FromMe && (it.Kind == "message" || it.Kind == "email") {
		c.markDiscoveryDirty()
	}
	if it.Kind == "email" && !it.FromMe {
		// New email from someone else: read its signature soon (email.md "Signatures").
		c.sigsSoonAfterMail()
	}
	conv, err := c.Store.GetConversation(ctx, it.ConversationID)
	if err != nil {
		// The item is stored; only its live event is lost. The next list refresh shows it.
		c.log.Warn().Err(err).Int64("item", it.ID).Msg("Failed to read the conversation of a new item")
		return
	}
	if conv == nil {
		return
	}
	if conv.Network == "gmessages" && it.Kind == "message" && it.RelationType == "" {
		c.reconcileGoogleMessagesItem(ctx, it.NativeID)
	}
	// Block in mux: a blocked person's messages and calls never notify (people.md "Block in mux").
	if notify && !it.FromMe && it.SenderIdentityID != nil {
		if blocked, err := c.Store.IdentityBlocked(ctx, *it.SenderIdentityID); err == nil && blocked {
			notify = false
			it.MentionsMe = false
		}
	}
	if notify && !it.FromMe && it.Kind == "message" && it.RelationType == "" && it.SenderIdentityID != nil {
		// Their message ends their typing indicator (views.md "Channel view").
		s.Typing(ctx, localmx.Typing{ConversationID: it.ConversationID, IdentityID: *it.SenderIdentityID})
	}
	if notify && !it.FromMe {
		// The mux assistant rules see committed live items only (mux-ai.md "Event path").
		go c.muxAIEvaluate(it, conv, notify)
	}
	var call *CallDetails
	if it.Kind == "call" {
		call = c.callDetails(ctx, it, conv)
	}
	evt := map[string]any{
		"type": "item.added", "conversation_id": it.ConversationID, "item": it,
		// Only the user's mute silences a chat; F's archive (most_archive) unarchives on a new message
		// and a network-side archive was just cleared by localmx (chat-networks.md "Notifications").
		// An email thread out of the Inbox (archived on the server) stays silent.
		// A mention of the user or a reply to them notifies through the chat's own mute, as on the
		// networks; a muted account or profile still silences it (chat-networks.md "Mentions").
		"conversation": conv, "notify": notify && (!conv.Muted || it.MentionsMe) && !(conv.Archived && isEmailNetwork(conv.Network)) &&
			!c.accountMuted(ctx, it.AccountID) && !c.emailSenderMuted(ctx, it),
	}
	if call != nil && call.State == "ringing" {
		// A ringing call follows the incoming-call switches, not the chat's or the account's
		// message mute (chat-networks.md "Incoming calls"); profiles still apply below.
		evt["notify"] = notify && call.Alert
	}
	category, noticeTS := c.itemNoticeCategory(ctx, conv, it)
	if category != "" {
		evt["category"], evt["notice_ts"] = category, noticeTS
	}
	isBlastChat := it.RelationType == "" && (it.Kind == "email" || it.Kind == "message") &&
		c.Store.HasBlastRoute(ctx, conv.ID)
	var blast *store.BlastIncoming
	if isBlastChat && !it.FromMe && evt["notify"] == true && !conv.Request {
		if association, err := c.Store.BlastIncomingItems(ctx, 0, it.ID); err == nil && len(association) == 1 {
			blast = &association[0]
			evt["blast_id"], evt["blast_name"] = blast.GroupID, blast.GroupName
		}
	}
	// A pending message request does not notify as a message; its first message announces the
	// request instead (requests.md "Notifications").
	if conv.Request {
		if evt["notify"] == true && !it.FromMe {
			c.noteMessageRequestItem(conv)
		}
		evt["notify"] = false
	}
	// Profiles decide how a message that notifies is delivered (chat-networks.md "Profiles and
	// notifications"): loud, silent, held for a summary, or not at all.
	if evt["notify"] == true && !it.FromMe {
		decision, membership, deliveryErr := c.deliveryOf(ctx, conv, time.Now(), it.Kind == "call")
		fields, deliver := c.deliveryFieldsOf(decision, membership, deliveryErr)
		for k, v := range fields {
			evt[k] = v
		}
		allowed := c.noticeAllowed(ctx, category, noticeTS)
		evt["notify"] = deliver && allowed
		evt["system_allowed"] = allowed
		// A one-time code in a message that notifies, or is held for a summary, is shown at once
		// (views.md "One-time codes").
		if allowed && blast != nil && fields["delivery"] == "held" {
			_ = c.Store.RecordHeldBlastNotice(ctx, it.ID, blast.GroupID)
		}
		if blast == nil && (deliver || fields["delivery"] == "held") && it.Kind != store.KindReactionActivity {
			if code := c.detectOTP(ctx, it, conv, time.Now()); code != nil {
				evt["otp"] = code
			}
		}
		// The notification's reply suggestions, computed only now (suggested-replies.md).
		if allowed && blast == nil && deliver && it.Kind == "message" {
			c.notificationReplies(ctx, conv, evt)
		}
		if allowed && deliver && it.Kind == store.KindReactionActivity {
			evt["system_replies"] = c.replySettings(ctx).System
			evt["reply_note"] = c.replyNote(conv)
		}
		if allowed && deliver && blast == nil && deliveryErr == nil && membership != nil && decision.ProfileID != "" &&
			membership.In(conv, decision.ProfileID) &&
			it.AccountID == conv.AccountID && (it.Kind == "message" || it.Kind == "email" || it.Kind == "github" || it.Kind == store.KindReactionActivity) {
			c.projectNotificationConversationAvatar(ctx, conv)
		}
	}
	// Each message the user sends updates the reply bank once (suggested-replies.md).
	if it.FromMe && it.Kind == "message" && it.RelationType == "" {
		go c.noteSentItem(it)
	}
	if call != nil {
		evt["call"] = call
		c.noteCall(ctx, it, conv, call)
	}
	// A GitHub thread names why the user is notified (github.md "Sync").
	if reason := c.githubReason(conv); reason != "" {
		evt["github_reason"] = reason
	}
	// The sender's picture, for the notification (apps.md): the person's, which honours a chosen
	// photo (people.md "Person name and picture"), else the identity's.
	if it.SenderIdentityID != nil && !it.FromMe {
		if avatar := c.identityNotificationAvatar(ctx, *it.SenderIdentityID, it.Kind == "email"); avatar != "" {
			evt["sender_avatar"] = avatar
		}
	}
	c.publish(evt)
	if isBlastChat {
		if blast != nil {
			c.blastChanged(blast.GroupID, false)
		} else {
			c.blastChanged(0, false)
		}
	}
	// Tracking reads new emails and 1:1 texts a moment later (tracking.md "What it reads").
	if !it.FromMe && (it.Kind == "email" || it.Kind == "message" && conv.Network == "gmessages") {
		c.kickTracking()
	}
	// A new Takeout export starts downloading by itself with the stored session (google-photos.md
	// "The stored Google session").
	if !it.FromMe && it.Kind == "email" {
		c.gphotosKickAuto()
	}
	// A new sender may join an email thread's mosaic (views.md "Hub rows").
	if it.Kind == "email" {
		c.queueFaviconArrival("", it.ID)
		if !it.FromMe {
			c.kickEmailMosaics()
		}
	}
}

func (c *Core) projectNotificationConversationAvatar(ctx context.Context, conv *store.Conversation) {
	if conv.Kind == "email_thread" && conv.Avatar != "" {
		// A cached email mosaic can contain pictures from the global person projection.
		var cached mosaicState
		_, err := c.reads.SourceStateJSON(ctx, mosaicAccount, emailMosaicKey(conv.ID), &cached)
		if err != nil || cached.Avatar == conv.Avatar {
			conv.Avatar = ""
		}
	}
	if picture, members, err := c.reads.NotificationConversationAvatar(ctx, conv); err == nil {
		conv.Avatar, conv.AvatarMembers = picture, members
	}
}

func (s *sink) ItemChanged(ctx context.Context, conversationID int64, nativeID string) {
	c := s.core()
	var googleMessages bool
	if err := c.Store.DB.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM most_conversation cv JOIN most_account a ON a.id = cv.account_id
		WHERE cv.id = ? AND a.network = 'gmessages' AND EXISTS (SELECT 1 FROM most_account WHERE id = 'androidsms:device')
	)`, conversationID).Scan(&googleMessages); err == nil && googleMessages {
		c.reconcileGoogleMessagesItem(ctx, nativeID)
	}

	c.publish(map[string]any{"type": "item.changed", "conversation_id": conversationID, "native_id": nativeID})
	if found, err := c.Store.IsCurrentPersonMultiSendAttempt(ctx, nativeID); err == nil && found {
		c.publish(map[string]any{"type": "person.multi_send_failures.changed"})
	}
	if c.Store.HasBlastRoute(ctx, conversationID) {
		c.blastChanged(0, false)
	}
}

func (s *sink) ConversationChanged(ctx context.Context, conversationID int64) {
	c := s.core()
	conv, err := c.Store.GetConversation(ctx, conversationID)
	if err != nil || conv == nil {
		return
	}
	c.publish(map[string]any{"type": "conversation.changed", "conversation": conv})
}

func (s *sink) GroupSeenChanged(_ context.Context, conversationID int64) {
	s.core().publish(map[string]any{"type": "group.seen_changed", "conversation_id": conversationID})
}

// Typing passes a contact's typing notification to the UI; it is never stored.
func (s *sink) Typing(ctx context.Context, t localmx.Typing) {
	c := s.core()
	name := ""
	if ident, err := c.Store.GetIdentity(ctx, t.IdentityID); err == nil && ident != nil {
		name = ident.DisplayName
	}
	c.publish(map[string]any{
		"type": "typing", "conversation_id": t.ConversationID, "identity_id": t.IdentityID, "sender_name": name,
		"typing": t.Typing, "recording": t.Recording, "timeout_ms": t.Timeout.Milliseconds(),
	})
}

// BridgeState updates the health badge of the login it is about (login-and-health.md).
func (s *sink) BridgeState(ctx context.Context, bridgeID string, st *status.BridgeState) {
	c := s.core()
	if st.RemoteID == "" {
		c.mu.Lock()
		if h := c.bridges[bridgeID]; h != nil {
			h.state = string(st.StateEvent)
		}
		c.mu.Unlock()
		return
	}
	accountID := localmx.AccountID(bridgeID, st.RemoteID)
	c.keeper.onState(accountID, string(st.StateEvent))
	if st.StateEvent == status.StateTransientDisconnect {
		// What the phone was doing when a connection dropped (apps.md "Background connection").
		evt := c.log.Info().Str("network", bridgeID).Str("error_code", string(st.Error))
		if d := c.lastDeviceState(); d != nil {
			evt = evt.Bool("screen_on", d.ScreenOn).Bool("idle", d.Idle).Str("network_type", d.Network)
		}
		evt.Msg("Connection dropped")
		c.diag.Reconnect(bridgeID, string(st.Error))
	}
	c.noteConnected(accountID, st.StateEvent == status.StateConnected)
	if st.StateEvent == status.StateConnected {
		c.storyBridgeConnected(bridgeID)
	}
	ok, err := c.Store.SetAccountState(ctx, accountID, string(st.StateEvent), string(st.Error), st.Message, accountName(bridgeID, st.RemoteName))
	if err != nil {
		c.log.Err(err).Msg("Failed to save account state")
		return
	}
	if !ok {
		// A login that was just removed from this device can still report its disconnect; it must
		// not come back as an account (login-and-health.md "Account settings").
		c.mu.Lock()
		h := c.bridges[bridgeID]
		c.mu.Unlock()
		if h == nil || h.br == nil || h.br.GetCachedUserLoginByID(st.RemoteID) == nil {
			return
		}
		// A login we have not seen yet (it just completed): create its account first.
		c.upsertLoginAccount(bridgeID, st.RemoteID, st.RemoteName)
		_, _ = c.Store.SetAccountState(ctx, accountID, string(st.StateEvent), string(st.Error), st.Message, accountName(bridgeID, st.RemoteName))
	}
	c.publishAccount(accountID)
	if st.StateEvent == status.StateConnected {
		c.accountConnected(accountID)
	}
}

// ProfileAboutChanged tells the app a locally derived About, such as an email out-of-office
// status, changed (core-api.md person.profile_about).
func (s *sink) ProfileAboutChanged() {
	s.core().publish(map[string]any{"type": "profile.about.changed"})
}
