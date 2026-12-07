package api

import (
	"errors"
	"strings"

	"most/core/sources/localsend"
)

type localsendChatParams struct {
	localsendVerificationParams
	OfferID       string `json:"offer_id"`
	TransferID    string `json:"transfer_id"`
	Accept        *bool  `json:"accept"`
	PIN           string `json:"pin"`
	PINGeneration int    `json:"pin_generation"`
}

type localsendChatState struct {
	Offer     *LocalSendOffer     `json:"offer,omitempty"`
	Transfers []LocalSendTransfer `json:"transfers"`
}

func (t LocalSendTransfer) active() bool {
	switch t.State {
	case "queued", "waiting", "receiver_busy", "pin_required", "sending":
		return true
	default:
		return false
	}
}

func (c *Core) localsendChat(p localsendChatParams, action string) (any, error) {
	conv, err := c.localsendVerificationConversation(p.localsendVerificationParams)
	if err != nil {
		return nil, err
	}
	state := localsendChatState{Transfers: []LocalSendTransfer{}}
	l := &c.localsend
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.inbox == nil || l.inbox.AccountID != conv.AccountID {
		if action == "localsend.chat_state" {
			return state, nil
		}
		return nil, errors.New("LocalSend conversation unavailable")
	}
	fp, ok := l.inbox.DeviceOf(conv.NativeID)
	if !ok {
		return nil, errors.New("LocalSend conversation unavailable")
	}
	if action == "localsend.chat_state" || action == "localsend.respond" {
		if l.peer != nil {
			if offer, waiting := l.peer.Pending(); waiting && localsend.SameFingerprint(fp, offer.Device.Fingerprint) {
				if action == "localsend.respond" {
					if p.Accept != nil && p.OfferID == offer.ID {
						return map[string]bool{"ok": true}, l.peer.Respond(p.OfferID, *p.Accept)
					}
				} else {
					state.Offer = toOffer(offer, conv.ID)
				}
			}
		}
		if action == "localsend.respond" {
			return nil, errors.New("This offer is no longer waiting in this chat")
		}
	}
	belongs := func(s *localsendSend) bool {
		return s != nil && s.info.ConversationID == conv.ID && localsend.SameFingerprint(s.info.Fingerprint, fp) && s.info.active()
	}
	if action == "localsend.chat_state" {
		for _, s := range l.sends {
			if belongs(s) {
				state.Transfers = append(state.Transfers, s.info)
			}
		}
		return state, nil
	}
	s := l.sends[p.TransferID]
	if !belongs(s) {
		return nil, errors.New("This transfer is no longer active in this chat")
	}
	if action == "localsend.cancel" {
		if s.cancelRequested {
			return nil, errors.New("This transfer is already being cancelled")
		}
		s.cancelRequested = true
		s.cancel()
		return map[string]bool{"ok": true}, nil
	}
	pin := strings.TrimSpace(p.PIN)
	if action != "localsend.pin" || s.info.State != "pin_required" || s.cancelRequested ||
		p.PINGeneration != s.info.PINGeneration || pin == "" || len(pin) > 32 {
		return nil, errors.New("This transfer is not waiting for a valid PIN")
	}
	select {
	case s.pin <- pin:
		// Hide the consumed PIN request immediately. The worker owns the next event
		// and may publish a new PIN request if the receiver rejects this submission.
		s.info.State = "waiting"
		s.info.WrongPIN = false
		return map[string]bool{"ok": true}, nil
	default:
		return nil, errors.New("This PIN request was already answered")
	}
}
