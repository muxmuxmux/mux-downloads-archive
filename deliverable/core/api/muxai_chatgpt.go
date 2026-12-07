package api

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"sync"

	"most/core/chatgptauth"
)

// testChatGPT points ChatGPT sign-in at a fake issuer in tests; nil means production.
var testChatGPT *chatgptauth.Config

var chatgptAccountID = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)

// chatgptAccountReady adds or re-readies the mux assistant provider once its ChatGPT sign-in succeeds,
// with the label shown on the Accounts page. Tests replace it.
var chatgptAccountReady = (*Core).muxAIProviderReady

// chatgptForInference is the mux assistant engine's view of the registry: the signed-in account for a
// provider ID, or nil when it has none or needs Sign in again.
func (c *Core) chatgptForInference(id string) muxAIChatGPT {
	a, err := c.chatgptAccount(id)
	if err != nil {
		return nil
	}
	if s, err := a.Status(); err != nil || !s.SignedIn {
		return nil
	}
	return a
}

// chatgptSignOut revokes and deletes a provider's ChatGPT sign-in when the mux assistant removes it. A
// revocation OpenAI did not confirm does not block the removal.
func (c *Core) chatgptSignOut(ctx context.Context, id string) error {
	a, err := c.chatgptAccount(id)
	if err != nil {
		return err
	}
	r := &c.chatgpt
	r.mu.Lock()
	pend := r.pending[id]
	r.mu.Unlock()
	if pend != nil {
		pend.Cancel()
	}
	if err := a.SignOut(ctx); err != nil && !errors.Is(err, chatgptauth.ErrRevokeUnconfirmed) {
		return err
	}
	c.publish(map[string]any{"type": "muxai.chatgpt.changed", "account_id": id})
	return nil
}

// chatgptRegistry holds one chatgptauth.Account per mux assistant account, so sign-in and inference
// share its refresh lock (mux-ai.md "Refresh").
type chatgptRegistry struct {
	mu       sync.Mutex
	accounts map[string]*chatgptauth.Account
	pending  map[string]*chatgptauth.Pending
}

// chatgptAccount returns the ChatGPT sign-in for a mux assistant account. The mux assistant engine uses its
// Token and HTTPClient for inference. It fails when the secret store is unavailable.
func (c *Core) chatgptAccount(accountID string) (*chatgptauth.Account, error) {
	if !chatgptAccountID.MatchString(accountID) {
		return nil, errors.New("invalid account_id")
	}
	if c.secrets == nil {
		return nil, errors.New("the secret store is unavailable, so ChatGPT sign-in cannot start")
	}
	r := &c.chatgpt
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.accounts == nil {
		r.accounts = map[string]*chatgptauth.Account{}
		r.pending = map[string]*chatgptauth.Pending{}
	}
	if a := r.accounts[accountID]; a != nil {
		return a, nil
	}
	cfg := chatgptauth.Config{}
	if testChatGPT != nil {
		cfg = *testChatGPT
	}
	a := chatgptauth.New(c.secrets, accountID, cfg)
	r.accounts[accountID] = a
	return a, nil
}

type chatgptOutcome struct {
	Outcome string `json:"outcome"`
	Email   string `json:"email,omitempty"`
	Plan    string `json:"plan,omitempty"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

func chatgptResult(s chatgptauth.Status, err error) chatgptOutcome {
	var pe *chatgptauth.ProviderError
	switch {
	case err == nil:
		return chatgptOutcome{Outcome: "signed_in", Email: s.Email, Plan: s.Plan}
	case errors.Is(err, chatgptauth.ErrCancelled):
		return chatgptOutcome{Outcome: "cancelled"}
	case errors.Is(err, chatgptauth.ErrTimeout):
		return chatgptOutcome{Outcome: "timeout", Message: "Sign-in timed out. Try again."}
	case errors.As(err, &pe) && (pe.Code == "access_denied" || pe.Code == "subscription_sharing_user_not_eligible"):
		return chatgptOutcome{Outcome: "denied", Code: pe.Code, Message: pe.Message}
	case errors.As(err, &pe):
		return chatgptOutcome{Outcome: "failed", Code: pe.Code, Message: pe.Error()}
	default:
		return chatgptOutcome{Outcome: "failed", Message: err.Error()}
	}
}

func (c *Core) handleChatGPT(method string, raw json.RawMessage) (any, bool, error) {
	switch method {
	case "muxai.chatgpt.begin", "muxai.chatgpt.wait", "muxai.chatgpt.cancel",
		"muxai.chatgpt.status", "muxai.chatgpt.sign_out":
	default:
		return nil, false, nil
	}
	p, err := parse[struct {
		AccountID string `json:"account_id"`
	}](raw)
	if err != nil {
		return nil, true, err
	}
	a, err := c.chatgptAccount(p.AccountID)
	if err != nil {
		return nil, true, err
	}
	r := &c.chatgpt
	changed := func() {
		c.publish(map[string]any{"type": "muxai.chatgpt.changed", "account_id": p.AccountID})
	}
	switch method {
	case "muxai.chatgpt.begin":
		pend, err := a.Begin(c.ctx)
		if errors.Is(err, chatgptauth.ErrPortInUse) {
			return nil, true, errors.New("Another app is using the sign-in port. Close it and try again.")
		} else if err != nil {
			return nil, true, err
		}
		r.mu.Lock()
		r.pending[p.AccountID] = pend
		r.mu.Unlock()
		go func() {
			<-pend.Done()
			r.mu.Lock()
			if r.pending[p.AccountID] == pend {
				delete(r.pending, p.AccountID)
			}
			r.mu.Unlock()
			changed()
		}()
		c.log.Info().Str("account", p.AccountID).Msg("ChatGPT sign-in started")
		return map[string]string{"authorize_url": pend.URL, "redirect_uri": pend.RedirectURI}, true, nil

	case "muxai.chatgpt.wait":
		r.mu.Lock()
		pend := r.pending[p.AccountID]
		r.mu.Unlock()
		if pend == nil {
			return nil, true, errors.New("no ChatGPT sign-in is running for this account")
		}
		st, werr := pend.Wait(context.WithoutCancel(c.ctx))
		out := chatgptResult(st, werr)
		if werr == nil {
			label := st.Email
			if st.Plan != "" {
				label = strings.TrimSpace(label + " (" + strings.ToUpper(st.Plan[:1]) + st.Plan[1:] + ")")
			}
			if err := chatgptAccountReady(c, c.ctx, p.AccountID, label); err != nil {
				out = chatgptOutcome{Outcome: "failed", Message: "Signed in, but the account could not be saved: " + err.Error()}
			}
		}
		// Only the outcome and the provider's error code reach the log.
		c.log.Info().Str("account", p.AccountID).Str("outcome", out.Outcome).Str("code", out.Code).Msg("ChatGPT sign-in ended")
		return out, true, nil

	case "muxai.chatgpt.cancel":
		r.mu.Lock()
		pend := r.pending[p.AccountID]
		r.mu.Unlock()
		if pend != nil {
			pend.Cancel()
		}
		return map[string]bool{"cancelled": pend != nil}, true, nil

	case "muxai.chatgpt.status":
		s, err := a.Status()
		if err != nil {
			return nil, true, err
		}
		r.mu.Lock()
		pending := r.pending[p.AccountID] != nil
		r.mu.Unlock()
		return map[string]any{"signed_in": s.SignedIn, "needs_sign_in": s.NeedsSignIn,
			"email": s.Email, "plan": s.Plan, "pending": pending}, true, nil

	case "muxai.chatgpt.sign_out":
		err := a.SignOut(c.ctx)
		if err != nil && !errors.Is(err, chatgptauth.ErrRevokeUnconfirmed) {
			return nil, true, err
		}
		c.log.Info().Str("account", p.AccountID).Bool("revoked", err == nil).Msg("ChatGPT signed out")
		changed()
		return map[string]bool{"revoked": err == nil}, true, nil
	}
	return nil, false, nil
}
