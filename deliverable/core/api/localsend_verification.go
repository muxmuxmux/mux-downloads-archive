package api

import (
	"context"
	"errors"
	"net"
	"strings"
	"syscall"
	"time"

	"most/core/sources/localsend"
	"most/core/store"
)

const localsendVerificationLimit = 64

type localsendVerificationParams struct {
	ConversationID int64  `json:"conversation_id"`
	ProfileID      string `json:"profile_id"`
}

func (c *Core) localsendVerificationConversation(p localsendVerificationParams) (*store.Conversation, error) {
	conv, err := c.Store.GetConversation(c.ctx, p.ConversationID)
	if err != nil {
		return nil, err
	}
	if !localsendConversation(conv) || conv.Kind != "dm" || p.ProfileID == "" {
		return nil, errors.New("LocalSend conversation unavailable")
	}
	membership, err := c.reads.LoadMembership(c.ctx)
	if err != nil {
		return nil, err
	}
	if !membership.In(conv, p.ProfileID) {
		return nil, errors.New("LocalSend conversation unavailable in this profile")
	}
	return conv, nil
}

type localsendTrustParams struct {
	localsendVerificationParams
	Alias string `json:"alias"`
	Token string `json:"comparison_token"`
}

type localsendTrustResult struct {
	Alias            string `json:"alias,omitempty"`
	Saved            bool   `json:"saved"`
	Token            string `json:"comparison_token,omitempty"`
	LocalFingerprint string `json:"local_fingerprint,omitempty"`
	PeerFingerprint  string `json:"peer_fingerprint,omitempty"`
}

type localSendComparison struct {
	scope            localsendVerificationParams
	alias            string
	localFingerprint string
	peerFingerprint  string
	expires          int64
}

func (l *localsendRuntime) rememberComparison(p localsendTrustParams, alias, local, peer string) (string, error) {
	l.verificationMu.Lock()
	defer l.verificationMu.Unlock()
	now := time.Now().Unix()
	if l.comparisons == nil {
		l.comparisons = make(map[string]localSendComparison)
	}
	for key, comparison := range l.comparisons {
		if comparison.expires <= now || comparison.scope == p.localsendVerificationParams {
			delete(l.comparisons, key)
		}
	}
	if len(l.comparisons) >= localsendVerificationLimit {
		return "", errors.New("Too many pending LocalSend comparisons. Try again shortly")
	}
	token := randomHex(16)
	l.comparisons[token] = localSendComparison{
		scope: p.localsendVerificationParams, alias: alias,
		localFingerprint: local, peerFingerprint: peer, expires: now + 60,
	}
	return token, nil
}

func (l *localsendRuntime) takeComparison(p localsendTrustParams, local, peer string) bool {
	l.verificationMu.Lock()
	defer l.verificationMu.Unlock()
	comparison, ok := l.comparisons[p.Token]
	if !ok || comparison.expires <= time.Now().Unix() ||
		comparison.scope != p.localsendVerificationParams ||
		comparison.alias != p.Alias || comparison.localFingerprint != local || comparison.peerFingerprint != peer {
		return false
	}
	delete(l.comparisons, p.Token)
	return true
}

func (c *Core) localsendTrustAction(p localsendTrustParams, action string) (*localsendTrustResult, error) {
	conv, err := c.localsendVerificationConversation(p.localsendVerificationParams)
	if err != nil {
		return nil, err
	}
	if conv.AccountID == "" {
		return nil, errors.New("LocalSend conversation unavailable")
	}
	l := &c.localsend
	l.mu.Lock()
	id, err := c.localsendIdentityLocked(false)
	running := l.peer
	l.mu.Unlock()
	if err != nil || id == nil {
		return nil, errors.New("LocalSend account unavailable")
	}
	local := id.Fingerprint()
	peerFP, ok := strings.CutPrefix(conv.NativeID, conv.AccountID+"/dev/")
	if !ok || conv.AccountID != localsend.AccountID(local) {
		return nil, errors.New("LocalSend device unavailable")
	}
	accounts, err := c.Store.ListAccountsByNetwork(c.ctx, localsend.Network)
	if err != nil {
		return nil, err
	}
	if len(accounts) != 1 || accounts[0].ID != conv.AccountID || accounts[0].LoginID != local {
		return nil, errors.New("LocalSend account unavailable")
	}
	saved, err := c.Store.LocalSendTrust(c.ctx, local, peerFP)
	if err != nil {
		return nil, err
	}
	if action == "localsend.verification_trust" {
		return &localsendTrustResult{Alias: saved, Saved: saved != ""}, nil
	}
	if action == "localsend.revoke_verification" {
		if err = c.Store.SetLocalSendTrust(c.ctx, local, peerFP, ""); err != nil {
			return nil, err
		}
		c.localsendTrustChanged(conv.ID, false)
		return &localsendTrustResult{}, nil
	}
	if running == nil {
		return nil, errors.New("LocalSend is off")
	}
	device, nearby := running.Device(peerFP)
	if !nearby {
		return nil, errors.New("No current route to this device. Keep LocalSend open on both devices and refresh Nearby")
	}
	if device.Protocol != "https" {
		return nil, errors.New("This device uses HTTP. Turn on encryption on that device and refresh Nearby")
	}
	identity, err := running.VerificationIdentity(c.ctx, device)
	if err != nil {
		return nil, localSendComparisonError(err)
	}
	if !localsend.SameFingerprint(identity.Fingerprint, peerFP) {
		return nil, localSendComparisonError(localsend.ErrFingerprint)
	}
	alias := identity.Alias
	if action == "localsend.compare_device" {
		token, err := l.rememberComparison(p, alias, local, identity.Fingerprint)
		if err != nil {
			return nil, err
		}
		return &localsendTrustResult{
			Alias: alias, Saved: saved != "", Token: token,
			LocalFingerprint: local, PeerFingerprint: identity.Fingerprint,
		}, nil
	}
	if p.Alias != alias {
		return nil, errors.New("The authenticated device alias changed. Compare again")
	}
	if !l.takeComparison(p, local, identity.Fingerprint) {
		return nil, errors.New("Compare the device fingerprints again before marking verified")
	}
	l.mu.Lock()
	if l.peer != running {
		l.mu.Unlock()
		return nil, errors.New("LocalSend changed during verification")
	}
	err = c.Store.SetLocalSendTrust(c.ctx, local, peerFP, alias)
	l.mu.Unlock()
	if err != nil {
		return nil, err
	}
	c.localsendTrustChanged(conv.ID, true)
	return &localsendTrustResult{Alias: alias, Saved: true}, nil
}

func localSendComparisonError(err error) error {
	var networkErr net.Error
	var responseErr *localsend.StatusError
	switch {
	case errors.Is(err, localsend.ErrFingerprint):
		return errors.New("The device presented a different certificate. Refresh Nearby and open the device with its current fingerprint")
	case errors.Is(err, localsend.ErrVerificationCertificateTime):
		return errors.New("The device’s certificate has expired or is not valid yet")
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &networkErr) && networkErr.Timeout():
		return errors.New("The verification probe timed out. Keep LocalSend open on both devices and try again")
	case errors.Is(err, syscall.ECONNREFUSED), errors.Is(err, syscall.EHOSTUNREACH),
		errors.Is(err, syscall.ENETUNREACH), errors.Is(err, syscall.EHOSTDOWN):
		return errors.New("This device is listed nearby, but its LocalSend server is unreachable")
	case errors.Is(err, localsend.ErrVerificationFingerprintFormat):
		return errors.New("The nearby entry does not have a SHA-256 certificate fingerprint")
	case errors.Is(err, localsend.ErrVerificationResponse), errors.As(err, &responseErr):
		return errors.New("The nearby device did not return valid LocalSend information")
	default:
		return errors.New("Could not check the nearby device’s identity. Try again")
	}
}

func (c *Core) localsendTrustChanged(conversationID int64, saved bool) {
	c.markPeopleDirty()
	c.publish(map[string]any{"type": "localsend.verification_changed", "conversation_id": conversationID, "saved": saved})
}
