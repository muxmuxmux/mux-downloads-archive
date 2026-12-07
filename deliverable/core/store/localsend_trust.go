package store

import (
	"context"
	"encoding/hex"
	"errors"
	"strings"
)

const (
	LocalSendNetwork   = "localsend"
	localSendActiveKey = "localsend.verified_active_identity"
)

// SetLocalSendActiveIdentity fences contact eligibility to the currently configured certificate.
func (s *Store) SetLocalSendActiveIdentity(ctx context.Context, fingerprint string) error {
	return s.SetMeta(ctx, localSendActiveKey, fingerprint)
}

// ClearLocalSendTrust removes the reviewed devices belonging to a removed local account.
func (s *Store) ClearLocalSendTrust(ctx context.Context, local string) error {
	raw, err := hex.DecodeString(local)
	if err != nil || len(raw) != 32 {
		return errors.New("invalid LocalSend account fingerprint")
	}
	_, err = s.DB.ExecContext(ctx, `DELETE FROM most_meta WHERE key GLOB ?`,
		"localsend.verified."+strings.ToUpper(local)+".*")
	return err
}

func localSendTrustKey(local, peer string) string {
	local, peer = strings.ToUpper(local), strings.ToUpper(peer)
	for _, fingerprint := range []string{local, peer} {
		if raw, err := hex.DecodeString(fingerprint); err != nil || len(raw) != 32 {
			return ""
		}
	}
	if local == peer {
		return ""
	}
	return "localsend.verified." + local + "." + peer
}

// LocalSendTrust returns the reviewed alias for two exact certificate fingerprints.
func (s *Store) LocalSendTrust(ctx context.Context, local, peer string) (string, error) {
	key := localSendTrustKey(local, peer)
	if key == "" {
		return "", nil
	}
	return s.Meta(ctx, key)
}

// SetLocalSendTrust saves an explicitly reviewed alias, or revokes it when alias is empty.
func (s *Store) SetLocalSendTrust(ctx context.Context, local, peer, alias string) error {
	key := localSendTrustKey(local, peer)
	if key == "" {
		return errors.New("invalid LocalSend device fingerprint")
	}
	if alias == "" {
		_, err := s.DB.ExecContext(ctx, `DELETE FROM most_meta WHERE key = ?`, key)
		return err
	}
	return s.SetMeta(ctx, key, alias)
}

// LocalSendReviewedAlias reports the account-scoped reviewed alias for a LocalSend device
// represented by an exact DM visible in the given profile. It remains available offline.
func (s *Store) LocalSendReviewedAlias(ctx context.Context, identityID int64, profileID string) (string, bool, error) {
	if profileID == "" {
		return "", false, errors.New("profile required for LocalSend verification")
	}
	identity, err := s.GetIdentity(ctx, identityID)
	if err != nil || identity == nil || identity.Network != LocalSendNetwork {
		return "", false, err
	}
	accounts, err := s.ListAccountsByNetwork(ctx, LocalSendNetwork)
	if err != nil || len(accounts) != 1 {
		return "", false, err
	}
	account := accounts[0]
	active, err := s.Meta(ctx, localSendActiveKey)
	if err != nil || active == "" || account.LoginID != active {
		return "", false, err
	}
	alias, err := s.LocalSendTrust(ctx, account.LoginID, identity.NativeID)
	if err != nil || alias == "" {
		return "", false, err
	}
	native := account.ID + "/dev/" + strings.ToUpper(identity.NativeID)
	conversationID, accountID, err := s.ConversationIDByNativeID(ctx, native)
	if err != nil || conversationID == 0 || accountID != account.ID {
		return "", false, err
	}
	conversation, err := s.GetConversation(ctx, conversationID)
	if err != nil || conversation == nil || conversation.Kind != "dm" {
		return "", false, err
	}
	var attached bool
	err = s.queryer().QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM most_conversation_identity WHERE conversation_id = ? AND identity_id = ?
	)`, conversationID, identityID).Scan(&attached)
	if err != nil || !attached {
		return "", false, err
	}
	if profileID != EverythingProfile {
		membership, err := s.LoadMembership(ctx)
		if err != nil || !membership.In(conversation, profileID) {
			return "", false, err
		}
	}
	return alias, true, nil
}
