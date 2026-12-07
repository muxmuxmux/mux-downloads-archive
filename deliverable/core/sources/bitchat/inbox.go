package bitchat

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"most/core/people"
	"most/core/sources"
	"most/core/store"
)

// Network is the network ID of Bitchat accounts, identities and conversations.
const Network = "bitchat"

// MeshTitle is the title of the public mesh chat.
const MeshTitle = "Bitchat nearby"

// Inbox writes what the mesh hears into the store (bitchat.md "What the user sees"): the public
// mesh chat is one group conversation, each peer's private messages one DM.
type Inbox struct {
	AccountID     string
	Store         *store.Store
	Sink          sources.Sink
	PostConfirmed func(conversationID int64, nativeID string)
}

// AccountID is the account of a Bitchat identity.
func AccountID(me PeerID) string { return Network + ":" + me.String() }

// MeshConversationID is the native ID of the public mesh chat.
func (in *Inbox) MeshConversationID() string { return in.AccountID + "/mesh" }

// DMConversationID is the native ID of the DM with a peer.
func (in *Inbox) DMConversationID(p PeerID) string { return in.AccountID + "/dm/" + p.String() }

// PeerOfConversation returns the peer of a DM's native ID.
func (in *Inbox) PeerOfConversation(nativeID string) (PeerID, bool) {
	rest, ok := strings.CutPrefix(nativeID, in.AccountID+"/dm/")
	if !ok {
		return PeerID{}, false
	}
	p, err := ParsePeerID(rest)
	return p, err == nil
}

// ItemID is the native ID of a message item.
func (in *Inbox) ItemID(messageID string) string { return in.AccountID + "/" + messageID }

// MessageIDOf returns the Bitchat message ID of an item's native ID.
func (in *Inbox) MessageIDOf(nativeID string) (string, bool) {
	return strings.CutPrefix(nativeID, in.AccountID+"/")
}

// Identity returns the identity of a peer, keyed by its peer ID, with its nickname and fingerprint.
func (in *Inbox) Identity(ctx context.Context, p PeerInfo) (int64, error) {
	st := in.Store
	id, created, err := st.EnsureIdentity(ctx, Network, p.ID.String(), "")
	if err != nil {
		return 0, err
	}
	ident, err := st.GetIdentity(ctx, id)
	if err != nil {
		return 0, err
	}
	if ident != nil && ident.DisplayName != p.Nickname && p.Nickname != "" {
		if err = st.SetIdentityName(ctx, id, p.Nickname); err != nil {
			return 0, err
		}
		_ = people.RefreshName(ctx, st, id, p.Nickname)
	}
	if p.Fingerprint != "" && !in.hasKey(ctx, id, p.Fingerprint) {
		if err = st.AddIdentityKey(ctx, id, Network, p.Fingerprint); err != nil {
			return 0, err
		}
	}
	if created {
		if _, err = people.Resolve(ctx, st, id); err != nil {
			return 0, err
		}
	}
	return id, nil
}

func (in *Inbox) hasKey(ctx context.Context, identityID int64, fingerprint string) bool {
	keys, err := in.Store.IdentityKeys(ctx, identityID)
	if err != nil {
		return false
	}
	for _, k := range keys {
		if k[0] == Network && k[1] == fingerprint {
			return true
		}
	}
	return false
}

// MeshConversation returns the public mesh chat.
func (in *Inbox) MeshConversation(ctx context.Context) (int64, error) {
	id, created, err := in.Store.EnsureConversation(ctx, in.MeshConversationID(), in.AccountID, "group")
	if err == nil && created {
		err = in.Store.SetConversationTitle(ctx, id, MeshTitle)
	}
	return id, err
}

// DMConversation returns the DM with a peer, linked to the peer's person and titled with its nickname.
func (in *Inbox) DMConversation(ctx context.Context, p PeerInfo) (int64, error) {
	st := in.Store
	convID, _, err := st.EnsureConversation(ctx, in.DMConversationID(p.ID), in.AccountID, "dm")
	if err != nil {
		return 0, err
	}
	identID, err := in.Identity(ctx, p)
	if err != nil {
		return 0, err
	}
	if err = st.AddConversationIdentity(ctx, convID, identID); err != nil {
		return 0, err
	}
	personID, err := people.Resolve(ctx, st, identID)
	if err != nil {
		return 0, err
	}
	if err = st.SetConversationThreadPerson(ctx, convID, personID); err != nil {
		return 0, err
	}
	if conv, err := st.GetConversation(ctx, convID); err == nil && conv != nil && conv.Title != p.Nickname && p.Nickname != "" {
		_ = st.SetConversationTitle(ctx, convID, p.Nickname)
	}
	return convID, nil
}

type textContent struct {
	MsgType string `json:"msgtype"`
	Body    string `json:"body"`
}

// Incoming stores a message from a peer and reports it; it is false when the message was stored
// already.
func (in *Inbox) Incoming(ctx context.Context, convID int64, from PeerInfo, messageID, text string, ts time.Time, notify bool) (bool, error) {
	st := in.Store
	sender, err := in.Identity(ctx, from)
	if err != nil {
		return false, err
	}
	_ = st.AddConversationIdentity(ctx, convID, sender)
	raw, _ := json.Marshal(textContent{MsgType: "m.text", Body: text})
	// A peer's clock may be far off; a message is never placed in the future.
	if now := time.Now(); ts.After(now) || ts.Before(now.Add(-24*time.Hour)) {
		ts = now
	}
	it := &store.Item{AccountID: in.AccountID, ConversationID: convID, Kind: "message", NativeID: in.ItemID(messageID),
		EventType: "m.room.message", SenderIdentityID: &sender, TS: ts.UnixMilli(), Summary: text, Payload: raw}
	inserted, err := st.InsertItem(ctx, it, true)
	if err != nil || !inserted {
		return false, err
	}
	_ = st.AddItemIdentity(ctx, it.ID, sender, "from")
	if in.Sink != nil {
		in.Sink.ItemAdded(ctx, it, notify)
		in.Sink.ConversationChanged(ctx, convID)
	}
	return true, nil
}

// Outgoing stores the user's own message with its first send status.
func (in *Inbox) Outgoing(ctx context.Context, convID int64, messageID, text string, ts time.Time, status string) (*store.Item, error) {
	raw, _ := json.Marshal(textContent{MsgType: "m.text", Body: text})
	it := &store.Item{AccountID: in.AccountID, ConversationID: convID, Kind: "message", NativeID: in.ItemID(messageID),
		EventType: "m.room.message", FromMe: true, TS: ts.UnixMilli(), Summary: text, Payload: raw, SendStatus: status}
	if _, err := in.Store.InsertItem(ctx, it, false); err != nil {
		return nil, err
	}
	if in.Sink != nil {
		in.Sink.ItemAdded(ctx, it, false)
	}
	return it, nil
}

// SetStatus records a send status reported by the mesh.
func (in *Inbox) SetStatus(ctx context.Context, messageID, status, errMsg string) error {
	convID, post, err := in.Store.SetItemSendStatusWithPost(ctx, in.ItemID(messageID), status, errMsg)
	if err != nil || convID == 0 {
		return err
	}
	if in.Sink != nil {
		in.Sink.ItemChanged(ctx, convID, in.ItemID(messageID))
	}
	if post && in.PostConfirmed != nil {
		in.PostConfirmed(convID, in.ItemID(messageID))
	}
	return nil
}

// AccountState sets the account's health badge.
func (in *Inbox) AccountState(ctx context.Context, state, msg string) {
	if in.Sink != nil {
		in.Sink.AccountState(ctx, in.AccountID, state, msg)
	}
}
