package kdeconnect

import (
	"context"
	"encoding/json"
	"time"

	"most/core/store"
)

const PairRequestEvent = "mux.kdeconnect.pair_request"

type PairMessage struct {
	RequestID string `json:"request_id"`
	DeviceID  string `json:"device_id"`
	Name      string `json:"name"`
	Key       string `json:"key"`
	ExpiresAt int64  `json:"expires_at"`
	State     string `json:"state"`
}

func (in *Inbox) pairItemID(requestID string) string { return in.AccountID + "/pair/" + requestID }

func (in *Inbox) PairRequest(ctx context.Context, d Device, now time.Time) error {
	if d.RequestID == "" || d.VerificationKey == "" || d.RequestExpires <= now.UnixMilli() {
		return nil
	}
	conv, _, err := in.Store.EnsureConversation(ctx, in.ConversationID(d.ID), in.AccountID, "dm")
	if err != nil {
		return err
	}
	// The peer supplies an unverified name and certificate. Only successful pairing may
	// associate its identity, certificate key and trusted name with the conversation.
	if _, err = in.Store.DB.ExecContext(ctx, `UPDATE most_conversation SET title=? WHERE id=? AND title=''`, d.Name, conv); err != nil {
		return err
	}
	request := PairMessage{d.RequestID, d.ID, d.Name, d.VerificationKey, d.RequestExpires, "pending"}
	raw, err := json.Marshal(request)
	if err != nil {
		return err
	}
	item := &store.Item{AccountID: in.AccountID, ConversationID: conv, Kind: "message", NativeID: in.pairItemID(d.RequestID),
		EventType: PairRequestEvent, TS: now.UnixMilli(), Summary: "KDE Connect pairing request", Payload: raw}
	inserted, err := in.Store.InsertItem(ctx, item, true)
	if err == nil && inserted && in.Sink != nil {
		in.Sink.ItemAdded(ctx, item, true)
		in.Sink.ConversationChanged(ctx, conv)
	}
	return err
}

// RequestForItem requires a local request from the exact conversation and receiving account.
func (in *Inbox) RequestForItem(item *store.Item, conversation *store.Conversation, requestID string) (PairMessage, bool) {
	var request PairMessage
	if item == nil || conversation == nil || requestID == "" || item.Redacted ||
		conversation.AccountID != in.AccountID || conversation.Network != Network ||
		item.AccountID != in.AccountID || item.ConversationID != conversation.ID ||
		item.EventType != PairRequestEvent || item.NativeID != in.pairItemID(requestID) ||
		json.Unmarshal(item.Payload, &request) != nil {
		return PairMessage{}, false
	}
	device, ok := in.DeviceOfConversation(conversation.NativeID)
	return request, ok && request.RequestID == requestID && request.DeviceID == device && request.State == "pending"
}

func (in *Inbox) FinishPairRequest(ctx context.Context, requestID, state string) error {
	if requestID == "" {
		return nil
	}
	native := in.pairItemID(requestID)
	item, err := in.Store.ItemByNativeID(ctx, native)
	if err != nil || item == nil {
		return err
	}
	result, err := in.Store.DB.ExecContext(ctx, `UPDATE most_item SET payload=json_set(payload, '$.state', ?)
		WHERE id=? AND account_id=? AND event_type=? AND json_extract(payload, '$.state')='pending'`,
		state, item.ID, in.AccountID, PairRequestEvent)
	if err == nil && in.Sink != nil {
		if count, _ := result.RowsAffected(); count == 1 {
			in.Sink.ItemChanged(ctx, item.ConversationID, native)
		}
	}
	return err
}

// A fresh connector has no original TLS link on which it could answer older requests.
func (in *Inbox) ExpirePendingPairRequests(ctx context.Context) error {
	_, err := in.Store.DB.ExecContext(ctx, `UPDATE most_item SET payload=json_set(payload, '$.state', 'expired')
		WHERE account_id=? AND event_type=? AND json_extract(payload, '$.state')='pending'`, in.AccountID, PairRequestEvent)
	return err
}
