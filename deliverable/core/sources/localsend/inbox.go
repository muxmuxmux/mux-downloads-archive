package localsend

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"most/core/people"
	"most/core/sources"
	"most/core/store"
)

// Network is the network ID of the LocalSend account, its devices and their threads.
const Network = "localsend"

// Inbox writes transfers into the store (localsend.md "What the user sees"): each device is an
// identity keyed by its fingerprint, with one DM conversation titled with its alias.
type Inbox struct {
	AccountID string
	Store     *store.Store
	Sink      sources.Sink
}

// AccountID is the account of a LocalSend identity.
func AccountID(fingerprint string) string {
	fp := normFP(fingerprint)
	if len(fp) > 16 {
		fp = fp[:16]
	}
	return Network + ":" + fp
}

// ConversationID is the native ID of a device's thread.
func (in *Inbox) ConversationID(fingerprint string) string {
	return in.AccountID + "/dev/" + normFP(fingerprint)
}

// DeviceOf returns the fingerprint of a thread's native ID.
func (in *Inbox) DeviceOf(nativeID string) (string, bool) {
	fp, ok := strings.CutPrefix(nativeID, in.AccountID+"/dev/")
	return fp, ok && fp != ""
}

// ItemID is the native ID of a transfer's item.
func (in *Inbox) ItemID(transferID, fileID string) string {
	return in.AccountID + "/" + transferID + "/" + fileID
}

// Identity returns a device's identity, named with its alias.
func (in *Inbox) Identity(ctx context.Context, d Device) (int64, error) {
	d = in.deviceWithSafeAlias(ctx, d)
	return in.identity(ctx, d)
}

func (in *Inbox) identity(ctx context.Context, d Device) (int64, error) {
	st := in.Store
	id, created, err := st.EnsureIdentity(ctx, Network, normFP(d.Fingerprint), "")
	if err != nil {
		return 0, err
	}
	if d.Alias != "" {
		if ident, err := st.GetIdentity(ctx, id); err == nil && ident != nil && ident.DisplayName != d.Alias {
			if err = st.SetIdentityName(ctx, id, d.Alias); err != nil {
				return 0, err
			}
			_ = people.RefreshName(ctx, st, id, d.Alias)
		}
	}
	if d.Authenticated || d.Alias != "" {
		if err := st.SetIdentityDeviceType(ctx, id, d.Type); err != nil {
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

// deviceWithSafeAlias keeps an unauthenticated claim from renaming a verified device.
func (in *Inbox) deviceWithSafeAlias(ctx context.Context, d Device) Device {
	if !d.Authenticated {
		account, err := in.Store.GetAccount(ctx, in.AccountID)
		if err != nil || account == nil {
			d.Alias = ""
			return d
		}
		reviewed, err := in.Store.LocalSendTrust(ctx, account.LoginID, d.Fingerprint)
		if reviewed != "" || err != nil {
			d.Alias = ""
		}
	}
	return d
}

// Conversation returns a device's thread, linked to its person and titled with its alias.
func (in *Inbox) Conversation(ctx context.Context, d Device) (int64, int64, error) {
	st := in.Store
	d = in.deviceWithSafeAlias(ctx, d)
	convID, _, err := st.EnsureConversation(ctx, in.ConversationID(d.Fingerprint), in.AccountID, "dm")
	if err != nil {
		return 0, 0, err
	}
	identID, err := in.identity(ctx, d)
	if err != nil {
		return 0, 0, err
	}
	if err = st.AddConversationIdentity(ctx, convID, identID); err != nil {
		return 0, 0, err
	}
	personID, err := people.Resolve(ctx, st, identID)
	if err != nil {
		return 0, 0, err
	}
	if err = st.SetConversationThreadPerson(ctx, convID, personID); err != nil {
		return 0, 0, err
	}
	if conv, err := st.GetConversation(ctx, convID); err == nil && conv != nil && d.Alias != "" && conv.Title != d.Alias {
		_ = st.SetConversationTitle(ctx, convID, d.Alias)
	}
	return convID, identID, nil
}

// Content is an item's Matrix-style message content, summary and blob.
type Content struct {
	Payload json.RawMessage
	Summary string
	BlobRef string
}

// Incoming stores what a device sent and reports it.
func (in *Inbox) Incoming(ctx context.Context, d Device, nativeID string, c Content, ts time.Time) (*store.Item, error) {
	st := in.Store
	convID, sender, err := in.Conversation(ctx, d)
	if err != nil {
		return nil, err
	}
	it := &store.Item{AccountID: in.AccountID, ConversationID: convID, Kind: "message", NativeID: nativeID,
		EventType: "m.room.message", SenderIdentityID: &sender, TS: ts.UnixMilli(), Summary: c.Summary, Payload: c.Payload,
		BlobRef: c.BlobRef}
	inserted, err := st.InsertItem(ctx, it, true)
	if err != nil || !inserted {
		return nil, err
	}
	_ = st.AddItemIdentity(ctx, it.ID, sender, "from")
	if in.Sink != nil {
		in.Sink.ItemAdded(ctx, it, true)
		in.Sink.ConversationChanged(ctx, convID)
	}
	return it, nil
}

// Outgoing stores the user's own file or text with its first send status.
func (in *Inbox) Outgoing(ctx context.Context, convID int64, nativeID string, c Content, ts time.Time, status string) (*store.Item, error) {
	it := &store.Item{AccountID: in.AccountID, ConversationID: convID, Kind: "message", NativeID: nativeID,
		EventType: "m.room.message", FromMe: true, TS: ts.UnixMilli(), Summary: c.Summary, Payload: c.Payload,
		BlobRef: c.BlobRef, SendStatus: status}
	if _, err := in.Store.InsertItem(ctx, it, false); err != nil {
		return nil, err
	}
	if in.Sink != nil {
		in.Sink.ItemAdded(ctx, it, false)
		in.Sink.ConversationChanged(ctx, convID)
	}
	return it, nil
}

// SetStatus records a send's outcome on its item.
func (in *Inbox) SetStatus(ctx context.Context, nativeID, status, errMsg string) error {
	convID, err := in.Store.SetItemSendStatus(ctx, nativeID, status, errMsg)
	if err != nil || convID == 0 {
		return err
	}
	if in.Sink != nil {
		in.Sink.ItemChanged(ctx, convID, nativeID)
	}
	return nil
}
