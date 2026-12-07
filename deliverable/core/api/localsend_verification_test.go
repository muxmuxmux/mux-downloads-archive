package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"syscall"
	"testing"
	"time"

	"most/core/sources/localsend"
	"most/core/store"
)

func TestLocalSendDirectStockVerification(t *testing.T) {
	core, _ := newBareCore(t)
	bus := localsend.NewMemoryBus()
	core.localsend.mu.Lock()
	core.localsend.options = func(o *localsend.Options) {
		o.ListenAddr = "127.0.0.1:0"
		o.Multicast = bus.Join("127.0.0.1")
	}
	core.localsend.mu.Unlock()
	call(t, core, "localsend.configure", map[string]any{"enabled": true, "mode": "always", "alias": "Alice"})
	peer, inbox := core.localsendPeer()
	id, err := localsend.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	stock := &phoneDevice{}
	stock.Peer, err = localsend.NewPeer(localsend.Options{
		Identity: id, Alias: "Bob's stock peer", ListenAddr: "127.0.0.1:0",
		Multicast: bus.Join("127.0.0.1"), Events: stock,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := stock.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stock.Stop)
	var device localsend.Device
	until(t, "the stock peer to be discovered", func() bool {
		var ok bool
		device, ok = peer.Device(stock.Fingerprint())
		return ok
	})
	chat, identity, err := inbox.Conversation(core.ctx, device)
	if err != nil {
		t.Fatal(err)
	}
	const historicalPayload = `{"msgtype":"io.mux.localsend.verification-request","body":"LocalSend verification request"}`
	historicalID := inbox.ItemID("verification", "synthetic-history")
	if _, err := inbox.Outgoing(core.ctx, chat, historicalID, localsend.Content{
		Payload: json.RawMessage(historicalPayload), Summary: "LocalSend verification request",
	}, time.Now(), "sent"); err != nil {
		t.Fatal(err)
	}
	params := map[string]any{"conversation_id": chat, "profile_id": store.EverythingProfile}
	for _, retired := range []string{"localsend.verification_status", "localsend.request_verification", "localsend.compare_verification"} {
		if message := callErr(core, retired, params); message == "" {
			t.Fatalf("retired verification method %s is still available", retired)
		}
	}
	var reviewed localsendTrustResult
	if err := json.Unmarshal(call(t, core, "localsend.compare_device", params), &reviewed); err != nil ||
		reviewed.LocalFingerprint != peer.Fingerprint() || reviewed.PeerFingerprint != stock.Fingerprint() ||
		reviewed.Alias != "Bob's stock peer" || reviewed.Token == "" {
		t.Fatalf("direct comparison did not provide exact observed proof: %v", err)
	}
	params["alias"] = reviewed.Alias
	if message := callErr(core, "localsend.mark_verified", params); !strings.Contains(message, "Compare the device") {
		t.Fatalf("a mark without its comparison token worked: %q", message)
	}
	params["comparison_token"] = reviewed.Token
	params["profile_id"] = "other-profile"
	if message := callErr(core, "localsend.mark_verified", params); !strings.Contains(message, "profile") {
		t.Fatalf("a mark outside the chat profile worked: %q", message)
	}
	params["profile_id"] = store.EverythingProfile
	stock.SetAlias("Changed alias after comparison")
	if message := callErr(core, "localsend.mark_verified", params); !strings.Contains(message, "alias changed") {
		t.Fatalf("a new alias was marked without comparison: %q", message)
	}
	stock.SetAlias("Bob's stock peer")
	call(t, core, "localsend.mark_verified", params)
	if alias, verified, err := core.Store.LocalSendReviewedAlias(core.ctx, identity, store.EverythingProfile); err != nil || !verified || alias != reviewed.Alias {
		t.Fatalf("direct mark did not use the reviewed alias: verified %v, error %v", verified, err)
	}
	if message := callErr(core, "localsend.mark_verified", params); !strings.Contains(message, "Compare the device") {
		t.Fatalf("a comparison token was reused: %q", message)
	}

	const text = "standard transfer after certificate comparison"
	sent := make(chan error, 1)
	go func() {
		dest := localsend.Device{Fingerprint: peer.Fingerprint(), IP: "127.0.0.1", Port: peer.Port(), Protocol: "https"}
		content := text
		_, err := stock.Send(core.ctx, dest, []localsend.OutFile{{ID: "1", Name: "message.txt", Text: &content}}, "", nil)
		sent <- err
	}()
	var offer *LocalSendOffer
	until(t, "the stock sender's certified offer", func() bool {
		var state localsendChatState
		if err := json.Unmarshal(call(t, core, "localsend.chat_state", params), &state); err != nil {
			t.Fatal(err)
		}
		offer = state.Offer
		return offer != nil
	})
	if offer.ConversationID != chat || !offer.Verified {
		t.Fatal("stock peer's TLS-authenticated offer was not in the verified chat")
	}
	call(t, core, "localsend.respond", map[string]any{
		"conversation_id": chat, "profile_id": store.EverythingProfile, "offer_id": offer.ID, "accept": true,
	})
	if err := <-sent; err != nil {
		t.Fatalf("standard send after verification: %v", err)
	}
	call(t, core, "localsend.revoke_verification", params)
	if alias, verified, err := core.Store.LocalSendReviewedAlias(core.ctx, identity, store.EverythingProfile); err != nil || verified || alias != "" {
		t.Fatalf("standard verification mark was not revoked: verified %v, error %v", verified, err)
	}
	if historical, err := core.Store.ItemByNativeID(core.ctx, historicalID); err != nil || historical == nil ||
		string(historical.Payload) != historicalPayload {
		t.Fatalf("historical request did not survive direct verification: %v", err)
	}
}

func TestLocalSendComparisonErrorCauses(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cause error
		want  string
	}{
		{"server unreachable", syscall.ECONNREFUSED, "listed nearby, but its LocalSend server is unreachable"},
		{"changed certificate", localsend.ErrFingerprint, "presented a different certificate"},
		{"invalid certificate time", localsend.ErrVerificationCertificateTime, "expired or is not valid yet"},
		{"timeout", context.DeadlineExceeded, "probe timed out"},
		{"missing certificate fingerprint", localsend.ErrVerificationFingerprintFormat, "does not have a SHA-256"},
		{"malformed info", localsend.ErrVerificationResponse, "did not return valid LocalSend information"},
		{"HTTP error", &localsend.StatusError{Step: "verification info", Code: 503}, "did not return valid LocalSend information"},
		{"other transient failure", errors.New("connection reset"), "Could not check"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const privateRoute = "https://127.0.0.1:53317"
			got := localSendComparisonError(&url.Error{Op: "Get", URL: privateRoute, Err: tc.cause}).Error()
			if !strings.Contains(got, tc.want) || strings.Contains(got, privateRoute) {
				t.Errorf("comparison error = %q, want %q without the private route", got, tc.want)
			}
		})
	}
}
