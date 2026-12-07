package api

import (
	"context"
	"encoding/json"
	"strings"

	"most/core/people"
	"most/core/sources/kdeconnect"
	"most/core/store"
)

// The LocalSend connector supplies this read when durable reviewed fingerprints are available.
type localSendReviewedAliases interface {
	LocalSendReviewedAlias(context.Context, int64, string) (string, bool, error)
}

func (c *Core) nearbyContactAlias(ctx context.Context, identityID int64, ref people.Ref, profileID string) (string, bool, error) {
	switch ref.Network {
	case "localsend":
		if proofs, ok := any(c.reads).(localSendReviewedAliases); ok {
			if profileID == "" {
				profileID = store.EverythingProfile
			}
			return proofs.LocalSendReviewedAlias(ctx, identityID, profileID)
		}
	case kdeconnect.Network:
		device, err := c.kdeConnectContact(ctx, identityID, ref.NativeID, profileID)
		if device != nil {
			return device.Name, true, err
		}
		return "", false, err
	}
	return "", false, nil
}

func (c *Core) kdeConnectContact(ctx context.Context, identityID int64, nativeID, profileID string) (*kdeconnect.Device, error) {
	deviceID, identityPin, _ := strings.Cut(nativeID, "/")
	raw, err := c.reads.Meta(ctx, kdeconnectConfigKey)
	if err != nil || raw == "" || !kdeconnect.ValidDeviceID(deviceID) {
		return nil, err
	}
	var cfg kdeconnectConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return nil, err
	}
	var device *kdeconnect.Device
	for _, peer := range cfg.Trusted {
		if peer.ID == deviceID && len(peer.Cert) != 0 {
			device = &kdeconnect.Device{ID: deviceID, Name: peer.Name, Type: peer.Type,
				Paired: true, Fingerprint: kdeconnect.CertFingerprint(peer.Cert)}
			break
		}
	}
	if device == nil || (identityPin != "" && identityPin != device.Fingerprint) {
		return nil, nil
	}
	keys, err := c.reads.IdentityKeys(ctx, identityID)
	if err != nil {
		return nil, err
	}
	matched := false
	for _, key := range keys {
		if key[0] == kdeconnect.Network {
			if key[1] != device.Fingerprint {
				// Earlier conversations used device ID alone. Do not inherit a different pin's
				// identity or manual links if a different certificate now uses that device ID.
				return nil, nil
			}
			matched = true
		}
	}
	if !matched {
		return nil, nil
	}
	k := &c.kdeconnect
	k.mu.Lock()
	localID, err := c.kdeconnectIdentityLocked(false)
	k.mu.Unlock()
	if err != nil || localID == nil {
		return nil, nil
	}
	accountID := kdeconnect.AccountID(localID.DeviceID)
	in := kdeconnect.Inbox{AccountID: accountID}
	id, _, err := c.reads.ConversationIDByNativeID(ctx, in.ConversationID(deviceID))
	if id == 0 || err != nil {
		return nil, err
	}
	conversation, err := c.reads.GetConversation(ctx, id)
	if err != nil || conversation == nil || conversation.AccountID != accountID ||
		conversation.Network != kdeconnect.Network || conversation.Kind != "dm" {
		return nil, err
	}
	if profileID != "" && profileID != store.EverythingProfile {
		membership, err := c.reads.LoadMembership(ctx)
		if err != nil || !membership.In(conversation, profileID) {
			return nil, err
		}
	}
	var attached bool
	err = c.reads.DB.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM most_conversation_identity WHERE conversation_id = ? AND identity_id = ?
	)`, id, identityID).Scan(&attached)
	if !attached || err != nil {
		return nil, err
	}
	return device, nil
}

func nearbyProfile(ctx context.Context, profileID string) context.Context {
	if profileID == "" {
		profileID = store.EverythingProfile
	}
	return people.WithNearbyProfile(ctx, profileID)
}
