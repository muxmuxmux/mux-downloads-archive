package localmx

import (
	"encoding/json"
	"time"

	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

// Builders for the events the user's actions hand to Bridge.QueueMatrixEvent (chat-networks.md
// "Message features"). Every event names the owner as its sender: bridgev2 resolves the acting user
// from it, and an event without one reaches portal code that dereferences a nil user.

func ownerEvent(roomID id.RoomID, evtType event.Type, parsed any) *event.Event {
	return &event.Event{
		ID: RandomEventID(), RoomID: roomID, Sender: OwnerMXID, Type: evtType,
		Timestamp: time.Now().UnixMilli(), Content: event.Content{Parsed: parsed},
	}
}

// ephemeral marks an event the way bridgev2 routes receipts and typing. It keeps the owner as
// sender, so even a path that ignores the flag has a user to act for.
func ephemeral(evt *event.Event) *event.Event {
	evt.ID = ""
	evt.Type.Class = event.EphemeralEventType
	evt.Mautrix.EventSource = event.SourceEphemeral
	return evt
}

// TextEvent is a text message, optionally a reply to replyTo.
func TextEvent(roomID id.RoomID, text string, replyTo id.EventID) *event.Event {
	content := &event.MessageEventContent{MsgType: event.MsgText, Body: text}
	if replyTo != "" {
		content.RelatesTo = (&event.RelatesTo{}).SetReplyTo(replyTo)
	}
	return ownerEvent(roomID, event.EventMessage, content)
}

// ReactionEvent reacts to target with key (an emoji).
func ReactionEvent(roomID id.RoomID, target id.EventID, key string) *event.Event {
	content := &event.ReactionEventContent{RelatesTo: event.RelatesTo{Type: event.RelAnnotation, EventID: target, Key: key}}
	return ownerEvent(roomID, event.EventReaction, content)
}

// EditEvent replaces the text of the user's message target.
func EditEvent(roomID id.RoomID, target id.EventID, text string) *event.Event {
	newContent := &event.MessageEventContent{MsgType: event.MsgText, Body: text}
	content := &event.MessageEventContent{MsgType: event.MsgText, Body: "* " + text, NewContent: newContent}
	content.RelatesTo = (&event.RelatesTo{}).SetReplace(target)
	return ownerEvent(roomID, event.EventMessage, content)
}

// RedactionEvent deletes target for everyone: a message, or the user's own reaction.
func RedactionEvent(roomID id.RoomID, target id.EventID) *event.Event {
	evt := ownerEvent(roomID, event.EventRedaction, &event.RedactionEventContent{Redacts: target})
	evt.Redacts = target
	return evt
}

// ReadReceiptEvent says the owner read the room up to eventID.
func ReadReceiptEvent(roomID id.RoomID, eventID id.EventID) *event.Event {
	receipt := event.ReceiptEventContent{}
	receipt.Set(eventID, event.ReceiptTypeRead, OwnerMXID, event.ReadReceipt{Timestamp: time.Now()})
	return ephemeral(ownerEvent(roomID, event.EphemeralEventReceipt, &receipt))
}

// TypingEvent says the owner started or stopped typing in the room.
func TypingEvent(roomID id.RoomID, typing bool) *event.Event {
	content := &event.TypingEventContent{UserIDs: []id.UserID{}}
	if typing {
		content.UserIDs = []id.UserID{OwnerMXID}
	}
	return ephemeral(ownerEvent(roomID, event.EphemeralEventTyping, content))
}

// accountData marks an event as room account data, which bridgev2 routes to the mute, unread and
// tag handlers.
func accountData(evt *event.Event) *event.Event {
	evt.Mautrix.EventSource = event.SourceAccountData | event.SourceJoin
	return evt
}

// MuteEvent mutes the room forever, or unmutes it.
func MuteEvent(roomID id.RoomID, muted bool) *event.Event {
	content := &event.BeeperMuteEventContent{}
	if muted {
		content.MutedUntil = -1
	}
	return accountData(ownerEvent(roomID, event.AccountDataBeeperMute, content))
}

// MarkedUnreadEvent marks the room unread, or clears the mark.
func MarkedUnreadEvent(roomID id.RoomID, unread bool) *event.Event {
	return accountData(ownerEvent(roomID, event.AccountDataMarkedUnread, &event.MarkedUnreadEventContent{Unread: unread}))
}

// DeleteChatEvent deletes the chat for the user on the network.
func DeleteChatEvent(roomID id.RoomID) *event.Event {
	return ownerEvent(roomID, event.BeeperDeleteChat, &event.BeeperChatDeleteEventContent{})
}

// BlockUserEvent changes the provider’s block status for the exact direct chat.
func BlockUserEvent(roomID id.RoomID, block, reportSpam bool) *event.Event {
	return ownerEvent(roomID, event.BeeperBlockUser, &event.BeeperBlockUserEventContent{Block: block, ReportSpam: reportSpam})
}

// AcceptMessageRequestEvent accepts the room's pending message request on the network
// (requests.md), through the connector's own accept call.
func AcceptMessageRequestEvent(roomID id.RoomID) *event.Event {
	return ownerEvent(roomID, event.BeeperAcceptMessageRequest, &event.BeeperAcceptMessageRequestEventContent{})
}

// AnswerInviteEvent accepts (joins) or declines (leaves) a room the user is only invited to, such
// as a Google Chat space invitation (requests.md). bridgev2 reads it as AcceptInvite or
// RejectInvite from the previous invite membership and hands it to the connector.
func AnswerInviteEvent(roomID id.RoomID, accept bool) *event.Event {
	membership := event.MembershipLeave
	if accept {
		membership = event.MembershipJoin
	}
	key := OwnerMXID.String()
	evt := ownerEvent(roomID, event.StateMember, &event.MemberEventContent{Membership: membership})
	evt.StateKey = &key
	evt.Type.Class = event.StateEventType
	evt.Unsigned.PrevContent = &event.Content{Parsed: &event.MemberEventContent{Membership: event.MembershipInvite}}
	return evt
}

// DeleteRequestChatEvent deletes a pending message request's chat on the network, as the
// network's own Delete on a request (Signal sends its message-request DELETE response).
func DeleteRequestChatEvent(roomID id.RoomID) *event.Event {
	return ownerEvent(roomID, event.BeeperDeleteChat, &event.BeeperChatDeleteEventContent{FromMessageRequest: true})
}

// ForwardContent copies a stored message's content for sending elsewhere, without its relations or
// mentions. It returns nil when the item cannot be forwarded.
func ForwardContent(payload []byte) *event.MessageEventContent {
	var content event.MessageEventContent
	if len(payload) == 0 || json.Unmarshal(payload, &content) != nil || content.MsgType == "" || content.File != nil {
		return nil
	}
	content.RelatesTo = nil
	content.NewContent = nil
	content.Mentions = nil
	return &content
}

// MessageEvent sends content into roomID, as a sticker when sticker is set.
func MessageEvent(roomID id.RoomID, content *event.MessageEventContent, sticker bool) *event.Event {
	evtType := event.EventMessage
	if sticker {
		evtType = event.EventSticker
	}
	return ownerEvent(roomID, evtType, content)
}
