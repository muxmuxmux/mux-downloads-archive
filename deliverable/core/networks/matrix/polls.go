//go:build goolm

package matrix

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"most/core/localmx"
)

// Polls (matrix.md "Messages"): a poll's start, its edits, its votes and its end go to localmx
// through the usual message path, with their own event type and content as the homeserver sent
// them. localmx's shared poll model reads them; this connector stores nothing about polls. The
// only change is a reference's target: it names the poll's start by its localmx event ID, as
// bridgev2 does for replies and edits.

// Poll event types, stable and unstable (MSC3381).
const (
	pollStart            = "m.poll.start"
	pollStartUnstable    = "org.matrix.msc3381.poll.start"
	pollResponse         = "m.poll.response"
	pollResponseUnstable = "org.matrix.msc3381.poll.response"
	pollEnd              = "m.poll.end"
	pollEndUnstable      = "org.matrix.msc3381.poll.end"
	// pollBlockStable is the stable poll start's content block.
	pollBlockStable = "m.poll"
)

var errNoPollStart = errors.New("edit of a poll without its start")

func mustMarshal(v any) json.RawMessage {
	data, _ := json.Marshal(v)
	return data
}

func isPollStart(t string) bool { return t == pollStart || t == pollStartUnstable }

// isPollRelation reports whether an event type is a vote or a poll's end.
func isPollRelation(t string) bool {
	switch t {
	case pollResponse, pollResponseUnstable, pollEnd, pollEndUnstable:
		return true
	}
	return false
}

// contentMap is an event's content as a map, as the server sent it.
func contentMap(evt *event.Event) map[string]any {
	out := map[string]any{}
	_ = json.Unmarshal(contentJSON(evt), &out)
	return out
}

// relation reads an event's m.relates_to type and target from its raw content.
func relation(raw map[string]any) (relType string, target id.EventID) {
	rel, _ := raw["m.relates_to"].(map[string]any)
	t, _ := rel["rel_type"].(string)
	e, _ := rel["event_id"].(string)
	return t, id.EventID(e)
}

// isPollEdit reports whether an event replaces a poll's start: a poll start, or an m.room.message
// whose m.new_content holds a poll start, with an m.replace relation.
func isPollEdit(evt *event.Event) bool {
	if evt.StateKey != nil || (!isPollStart(evt.Type.Type) && evt.Type.Type != event.EventMessage.Type) {
		return false
	}
	raw := contentMap(evt)
	if t, target := relation(raw); t != string(event.RelReplace) || target == "" {
		return false
	}
	if isPollStart(evt.Type.Type) {
		return true
	}
	nc, _ := raw["m.new_content"].(map[string]any)
	_, unstable := nc[pollStartUnstable]
	_, stable := nc[pollBlockStable]
	return unstable || stable
}

// isPollEvent reports whether a live event goes to routePollEvent.
func isPollEvent(evt *event.Event) bool {
	return evt.StateKey == nil && (isPollStart(evt.Type.Type) || isPollRelation(evt.Type.Type) || isPollEdit(evt))
}

// isShown reports whether an event becomes a message of its own in the chat's history: a visible
// message or a poll's start.
func isShown(evt *event.Event) bool {
	return isMessage(evt) || (evt.StateKey == nil && isPollStart(evt.Type.Type) && !isPollEdit(evt))
}

// localTarget is the localmx event ID of a message of this chat, by its Matrix event ID: the
// stored part's, else the ID localmx gives the message when it is stored (a batch being
// backfilled).
func (c *MatrixClient) localTarget(ctx context.Context, portal *bridgev2.Portal, target id.EventID) id.EventID {
	if msg, err := c.mc.br.DB.Message.GetFirstPartByID(ctx, portal.Receiver, networkid.MessageID(target)); err == nil && msg != nil && !msg.HasFakeMXID() {
		return msg.MXID
	}
	return localmx.DeterministicEventID(portal.MXID, portal.PortalKey, networkid.MessageID(target), "")
}

// pollMessage converts a poll start, vote or end into the message localmx gets: the same event
// type and content, with an m.reference target mapped to the poll start's localmx event ID.
func (c *MatrixClient) pollMessage(ctx context.Context, portal *bridgev2.Portal, evt *event.Event) *bridgev2.ConvertedMessage {
	raw := contentMap(evt)
	if t, target := relation(raw); t == string(event.RelReference) && target != "" && portal != nil && portal.MXID != "" {
		rel := map[string]any{}
		for k, v := range raw["m.relates_to"].(map[string]any) {
			rel[k] = v
		}
		rel["event_id"] = string(c.localTarget(ctx, portal, target))
		raw["m.relates_to"] = rel
	}
	msgType, _ := raw["msgtype"].(string)
	body, _ := raw["body"].(string)
	return &bridgev2.ConvertedMessage{Parts: []*bridgev2.ConvertedMessagePart{{
		Type:    event.Type{Type: evt.Type.Type, Class: event.MessageEventType},
		Content: &event.MessageEventContent{MsgType: event.MessageType(msgType), Body: body},
		Extra:   raw,
	}}}
}

// pollEditPart replaces a stored part with a poll start's content: the edit has the given event
// type, its m.new_content is newContent, and topLevel adds to the edit's own content.
func pollEditPart(part *database.Message, evtType string, newContent, topLevel map[string]any) *bridgev2.ConvertedEditPart {
	msgType, _ := newContent["msgtype"].(string)
	body, _ := newContent["body"].(string)
	delete(newContent, "m.relates_to")
	return &bridgev2.ConvertedEditPart{
		Part: part, Type: event.Type{Type: evtType, Class: event.MessageEventType},
		Content: &event.MessageEventContent{MsgType: event.MessageType(msgType), Body: body},
		Extra:   newContent, TopLevelExtra: topLevel,
	}
}

// convertPollEdit forwards an edit of a poll's start as an edit snapshot: the edit's own event
// type, its other top-level content, and its m.new_content.
func (c *MatrixClient) convertPollEdit(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, existing []*database.Message, evt *event.Event) (*bridgev2.ConvertedEdit, error) {
	raw := contentMap(evt)
	nc, _ := raw["m.new_content"].(map[string]any)
	if len(existing) == 0 || nc == nil {
		return nil, errNoPollStart
	}
	delete(raw, "m.new_content")
	delete(raw, "m.relates_to")
	return &bridgev2.ConvertedEdit{ModifiedParts: []*bridgev2.ConvertedEditPart{pollEditPart(existing[0], evt.Type.Type, nc, raw)}}, nil
}

// routePollEvent hands a live poll start, edit, vote or end to localmx through the chat's queue.
// It is the one place live poll events leave the sync.
func (c *MatrixClient) routePollEvent(key networkid.PortalKey, evt *event.Event) {
	meta := simplevent.EventMeta{PortalKey: key, Sender: c.sender(evt.Sender), Timestamp: time.UnixMilli(evt.Timestamp)}
	if isPollEdit(evt) {
		_, target := relation(contentMap(evt))
		meta.Type = bridgev2.RemoteEventEdit
		c.queue(&simplevent.Message[*event.Event]{
			EventMeta: meta, ID: networkid.MessageID(evt.ID), TargetMessage: networkid.MessageID(target), Data: evt,
			ConvertEditFunc: c.convertPollEdit,
		})
		return
	}
	meta.Type = bridgev2.RemoteEventMessage
	meta.CreatePortal = isPollStart(evt.Type.Type)
	c.queue(&simplevent.Message[*event.Event]{
		EventMeta: meta, ID: networkid.MessageID(evt.ID), Data: evt,
		ConvertMessageFunc: c.convertMessageFunc,
	})
}
