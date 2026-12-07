package localmx

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"most/core/store"
)

// networkTagType is the room state where a chat's last network tag is kept, so that only a change
// on the network acts on the hub (views.md "Network pins and archives").
const networkTagType = "fi.mau.mux.network_tag"

type networkTag struct {
	Tag event.RoomTag `json:"tag"`
}

// networkTagOf returns the last network tag stored for a room, and whether one was stored.
func (c *Connector) networkTagOf(ctx context.Context, roomID string) (event.RoomTag, bool, error) {
	st, err := c.Store.GetState(ctx, roomID, networkTagType, "")
	if err != nil || st == nil {
		return "", false, err
	}
	var v networkTag
	_ = json.Unmarshal(st.Content, &v)
	return v.Tag, true, nil
}

// applyNetworkTag applies a change of a room's network tag (bridgev2's TagRoom: one tag at a time,
// "" for none) to the thread's pin and archive, then records the tag.
func (c *Connector) applyNetworkTag(ctx context.Context, roomID id.RoomID, tag event.RoomTag, isTagged bool) error {
	if c.isStoryRoom(roomID) {
		return nil
	}
	convID, _, err := c.Store.ConversationIDByNativeID(ctx, string(roomID))
	if err != nil || convID == 0 {
		return err
	}
	prev, known, err := c.networkTagOf(ctx, string(roomID))
	if err != nil {
		return err
	}
	next := prev
	switch {
	case tag == "":
		next = ""
	case isTagged:
		next = tag
	case prev == tag:
		next = ""
	}
	if next != event.RoomTagFavourite && next != event.RoomTagLowPriority {
		next = ""
	}
	if known && next == prev {
		return nil
	}
	if err = c.Store.SetConversationPinned(ctx, convID, next == event.RoomTagFavourite); err != nil {
		return err
	}
	conv, err := c.Store.GetConversation(ctx, convID)
	if err != nil || conv == nil {
		return err
	}
	threadID := store.ThreadIDOf(conv)
	wasPinned, isPinned := prev == event.RoomTagFavourite, next == event.RoomTagFavourite
	wasArchived, isArchived := prev == event.RoomTagLowPriority, next == event.RoomTagLowPriority
	if !known {
		// The first state seen applies like a change, unless the user already chose in mux.
		if isPinned {
			if chosen, err := c.Store.ThreadHasPinRow(ctx, threadID); err != nil || chosen {
				isPinned = false
				wasPinned = false
			}
		}
		if isArchived {
			if chosen, err := c.Store.ThreadHasArchiveRow(ctx, threadID); err != nil || chosen {
				isArchived = false
				wasArchived = false
			}
		}
	}
	switch {
	case isPinned && !wasPinned:
		err = c.Store.PinThread(ctx, threadID)
	case wasPinned && !isPinned:
		var other bool
		if other, err = c.otherTagged(ctx, threadID, string(roomID), event.RoomTagFavourite, false); err == nil && !other {
			err = c.Store.UnpinThread(ctx, threadID)
		}
	}
	if err != nil {
		return err
	}
	switch {
	case isArchived && !wasArchived:
		var all bool
		if all, err = c.otherTagged(ctx, threadID, string(roomID), event.RoomTagLowPriority, true); err == nil && all {
			err = c.Store.ArchiveThread(ctx, threadID)
		}
	case wasArchived && !isArchived:
		err = c.Store.UnarchiveThread(ctx, threadID)
	}
	if err != nil {
		return err
	}
	// The tag is recorded only once the change applied, so a failed apply is tried again on the
	// next sync rather than taken as already seen.
	raw, _ := json.Marshal(networkTag{Tag: next})
	if err = c.Store.PutState(ctx, &store.StateEvent{RoomID: string(roomID), Type: networkTagType, Sender: OwnerMXID.String(), Content: raw, TS: time.Now().UnixMilli()}); err != nil {
		return err
	}
	c.Sink.ConversationChanged(ctx, convID)
	return nil
}

// otherTagged checks the thread's other chat conversations (rooms) for a network tag: with all set,
// whether every one has it; otherwise whether any has it.
func (c *Connector) otherTagged(ctx context.Context, threadID, roomID string, tag event.RoomTag, all bool) (bool, error) {
	convs, err := c.Store.ThreadConversations(ctx, threadID)
	if err != nil {
		return false, err
	}
	for _, conv := range convs {
		if conv.NativeID == roomID || !strings.HasPrefix(conv.NativeID, "!") {
			continue
		}
		t, _, err := c.networkTagOf(ctx, conv.NativeID)
		if err != nil {
			return false, err
		}
		if all && t != tag {
			return false, nil
		}
		if !all && t == tag {
			return true, nil
		}
	}
	return all, nil
}

// snapshotsChatState reports whether the network resends a chat's whole mute and marked-unread
// state on every sync rather than its changes: Signal's storage service (chat-networks.md
// "Signal"). For such a network only a change acts, so a mute or read made in mux stays.
func (c *Connector) snapshotsChatState() bool { return c.Network == "signal" }

// networkFlagChanged reports whether a snapshot flag ("mute" or "unread") for a room should be
// applied: a change of the stored value, or a first value that is set. record stores the new value
// and is nil when it is already stored; call it after a successful apply (or right away when there
// is nothing to apply), so a failed apply is tried again on the next snapshot.
func (c *Connector) networkFlagChanged(ctx context.Context, roomID id.RoomID, flag string, value bool) (apply bool, record func(context.Context) error, err error) {
	typ := "fi.mau.mux.network_" + flag
	st, err := c.Store.GetState(ctx, string(roomID), typ, "")
	if err != nil {
		return false, nil, err
	}
	var prev struct {
		On bool `json:"on"`
	}
	known := st != nil && json.Unmarshal(st.Content, &prev) == nil
	if known && prev.On == value {
		return false, nil, nil
	}
	raw, _ := json.Marshal(map[string]bool{"on": value})
	record = func(ctx context.Context) error {
		return c.Store.PutState(ctx, &store.StateEvent{RoomID: string(roomID), Type: typ, Sender: OwnerMXID.String(), Content: raw, TS: time.Now().UnixMilli()})
	}
	return known || value, record, nil
}

// applyNetworkFlag applies a room's snapshot flag through set when it changed (see
// networkFlagChanged), and records it only after set succeeded.
func (c *Connector) applyNetworkFlag(ctx context.Context, roomID id.RoomID, flag string, value bool, set func() error) (bool, error) {
	apply, record, err := c.networkFlagChanged(ctx, roomID, flag, value)
	if err != nil {
		return false, err
	}
	if apply {
		if err = set(); err != nil {
			return false, err
		}
	}
	if record != nil {
		if err = record(ctx); err != nil {
			return apply, err
		}
	}
	return apply, nil
}
