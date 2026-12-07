package api

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"github.com/skip2/go-qrcode"
	"go.mau.fi/util/random"
	"maunium.net/go/mautrix/bridgev2"

	"most/core/localmx"
	"most/core/networks"
)

// loginTimeout drops a login nobody finished.
const loginTimeout = 30 * time.Minute

// loginSession is one bridgev2 LoginProcess in progress. Its steps run on its own context, so a UI
// call that is abandoned does not break the login halfway.
type loginSession struct {
	id      string
	network string
	proc    bridgev2.LoginProcess
	ctx     context.Context
	cancel  context.CancelFunc
	endOnce sync.Once
	// native is set for a native source's login (Gmail), which saves its own account.
	native bool
	// adjust adds the network's own hints to each step (login-and-health.md); nil for none.
	adjust func(*bridgev2.LoginStep)
	// reconnect binds a Messenger browser sign-in to an existing local account.
	reconnect *messengerBrowserReconnect

	mu   sync.Mutex // one step at a time
	step *bridgev2.LoginStep
	// done is the final response once the login succeeded. A submit that was waiting for mu, such
	// as a tap on Continue racing the cookie step's own submit, gets it instead of running again on
	// the ended login (login-and-health.md).
	done *LoginStepResponse

	// waitCancel stops a running display_and_wait Wait, so the user can go back. It is guarded by
	// waitMu, not mu, which the wait holds.
	waitMu     sync.Mutex
	waitCancel context.CancelCauseFunc
}

// LoginStepResponse is what the UI renders: the bridgev2 step (login-step.schema.json) plus, for QR
// steps, a ready-made PNG of the code.
type LoginStepResponse struct {
	LoginID   string              `json:"login_id"`
	AccountID string              `json:"account_id,omitempty"`
	Network   string              `json:"network"`
	Step      *bridgev2.LoginStep `json:"step"`
	QRPNG     string              `json:"qr_png,omitempty"`
	Done      bool                `json:"done"`
	// Repeated is set when a submit came back with the same step, which means it did not work;
	// Error is what the network said about it, when it said anything (login-and-health.md
	// "Login errors").
	Repeated bool   `json:"repeated,omitempty"`
	Error    string `json:"error,omitempty"`
	// Desktop names the pages of a cookie step the web view loads as a desktop site
	// (login-and-health.md), such as Google Chat's chat page; nil for none.
	Desktop *networks.DesktopPages `json:"desktop,omitempty"`
	// AccountPicker is how the cookie step finds and picks the signed-in account
	// (login-and-health.md "Confirming the account"); nil for none.
	AccountPicker *networks.AccountPicker `json:"account_picker,omitempty"`
	// Fallback is the network's other way to sign in that a failed cookie step offers
	// (login-and-health.md "Login errors"); nil for none.
	Fallback *LoginFallback `json:"fallback,omitempty"`
	// MessengerReconnect identifies the existing account the browser must reconnect.
	MessengerReconnect *messengerBrowserReconnect `json:"messenger_reconnect,omitempty"`
}

type messengerBrowserReconnect struct {
	AccountID   string `json:"-"`
	UserLoginID string `json:"user_login_id"`
	Name        string `json:"name,omitempty"`
}

// LoginFallback names a login flow by its ID and the name the sign-in sheet shows.
type LoginFallback struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// CookieNamesField is the webview's own field of a cookie step's submit: the names, never the
// values, of the cookies it holds per domain. The core logs it and removes it before the network
// sees the values (login-and-health.md "Login errors").
const CookieNamesField = "io.most.cookie_names"

// stepProblem is the text a network added to a step it showed again: the new instructions without
// the old ones, or all of them when they changed otherwise.
func stepProblem(old, cur string) string {
	old, cur = strings.TrimSpace(old), strings.TrimSpace(cur)
	switch {
	case cur == old, cur != "" && strings.Contains(old, cur):
		// The same text, or the old step's text without its earlier problem: nothing new was said.
		return ""
	case old != "" && strings.HasSuffix(cur, old):
		return strings.TrimSpace(strings.TrimSuffix(cur, old))
	case old != "" && strings.HasPrefix(cur, old):
		return strings.TrimSpace(strings.TrimPrefix(cur, old))
	default:
		return cur
	}
}

var errLoginGone = errors.New("this login has ended; start it again")

// settled answers a call that waited for s.mu while the login ended: with the successful result,
// or errLoginGone, so nothing runs again on the ended login's context. Callers hold s.mu.
func (s *loginSession) settled() (*LoginStepResponse, error, bool) {
	if s.done != nil {
		return s.done, nil, true
	}
	if s.ctx.Err() != nil {
		return nil, errLoginGone, true
	}
	return nil, nil, false
}

func (c *Core) loginStart(networkID, flowID string) (*LoginStepResponse, error) {
	return c.loginStartForAccount(networkID, flowID, "")
}

func (c *Core) loginStartForAccount(networkID, flowID, accountID string) (*LoginStepResponse, error) {
	var reconnect *messengerBrowserReconnect
	if accountID != "" {
		if networkID != "messenger" || (flowID != "facebook" && flowID != "messenger") {
			return nil, errors.New("choose a Messenger browser sign-in to reconnect this account")
		}
		var err error
		reconnect, err = c.messengerReconnectTarget(accountID)
		if err != nil {
			return nil, err
		}
	}
	if c.cfg.MacHost {
		var err error
		flowID, err = macLoginFlow(networkID, flowID)
		if err != nil {
			return nil, err
		}
	}
	if proc, ok, err := c.nativeLogin(networkID, flowID); ok {
		if err != nil {
			return nil, err
		}
		return c.startLoginSession(networkID, proc, c.ctx, true, nil)
	}
	h, err := c.bridge(networkID)
	if err != nil {
		return nil, err
	}
	user, err := h.br.GetUserByMXID(c.ctx, localmx.OwnerMXID)
	if err != nil {
		return nil, err
	}
	if flowID == "" {
		flows := h.net.Flows(h.br.Network)
		if len(flows) == 0 {
			return nil, fmt.Errorf("%s has no login flows", networkID)
		}
		flowID = flows[0].ID
	} else if !h.net.OffersFlow(flowID) {
		return nil, fmt.Errorf("%s does not offer the login flow %q", networkID, flowID)
	}
	proc, err := h.br.Network.CreateLogin(c.ctx, user, flowID)
	if err != nil {
		return nil, err
	}
	return c.startBoundLoginSession(networkID, proc, h.br.BackgroundCtx, false, h.net.AdjustLoginStep, reconnect)
}

func (c *Core) messengerReconnectTarget(accountID string) (*messengerBrowserReconnect, error) {
	acc, err := c.Store.GetAccount(c.ctx, accountID)
	if err != nil {
		return nil, err
	}
	if acc == nil || acc.Network != "messenger" || acc.BridgeID != "messenger" {
		return nil, errors.New("the linked Messenger account is no longer available")
	}
	id, err := strconv.ParseInt(acc.LoginID, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != acc.LoginID {
		return nil, errors.New("the linked Messenger account could not be verified")
	}
	return &messengerBrowserReconnect{AccountID: acc.ID, UserLoginID: acc.LoginID, Name: acc.RemoteName}, nil
}

func (c *Core) startLoginSession(networkID string, proc bridgev2.LoginProcess, parent context.Context, native bool, adjust func(*bridgev2.LoginStep)) (*LoginStepResponse, error) {
	return c.startBoundLoginSession(networkID, proc, parent, native, adjust, nil)
}

func (c *Core) startBoundLoginSession(networkID string, proc bridgev2.LoginProcess, parent context.Context, native bool, adjust func(*bridgev2.LoginStep), reconnect *messengerBrowserReconnect) (*LoginStepResponse, error) {
	var err error
	sctx, cancel := context.WithTimeout(parent, loginTimeout)
	s := &loginSession{id: random.String(16), network: networkID, proc: proc, cancel: cancel,
		native: native, adjust: adjust, reconnect: reconnect}
	s.ctx = c.log.With().Str("login_session", s.id).Str("network", networkID).Logger().WithContext(sctx)
	c.mu.Lock()
	c.logins[s.id] = s
	c.mu.Unlock()
	go func() {
		<-sctx.Done()
		if errors.Is(sctx.Err(), context.DeadlineExceeded) {
			c.endLogin(s, true)
		}
	}()

	s.mu.Lock()
	defer s.mu.Unlock()
	// Logging in again never replaces or logs out an existing login (safety.md): no override is passed.
	var step *bridgev2.LoginStep
	if withParams, ok := proc.(bridgev2.LoginProcessWithParams); ok {
		step, err = withParams.StartWithParams(s.ctx, bridgev2.LoginStartParams{})
	} else {
		step, err = proc.Start(s.ctx)
	}
	return c.afterStep(s, step, err)
}

func (c *Core) loginSession(id string) *loginSession {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.logins[id]
}

// loginSubmit answers a user_input or cookies step.
func (c *Core) loginSubmit(loginID, stepID string, input map[string]string) (*LoginStepResponse, error) {
	s := c.loginSession(loginID)
	if s == nil {
		return nil, errLoginGone
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if resp, err, ok := s.settled(); ok {
		return resp, err
	}
	if s.step == nil || (stepID != "" && s.step.StepID != stepID) {
		return nil, errors.New("this login step is not current anymore")
	}
	prev := s.step
	resp, err := c.submitStep(s, input)
	if err == nil && resp != nil && !resp.Done && resp.Step != nil && prev != nil && resp.Step.StepID == prev.StepID {
		// The same step again: the submit did not work. Say so, with whatever the network added.
		resp.Repeated = true
		resp.Error = stepProblem(prev.Instructions, resp.Step.Instructions)
		zerolog.Ctx(s.ctx).Warn().Str("step_id", prev.StepID).Bool("with_reason", resp.Error != "").
			Msg("Login step came back after submit")
	}
	return resp, err
}

// submitStep hands one step's input to the login process. Callers hold s.mu.
func (c *Core) submitStep(s *loginSession, input map[string]string) (*LoginStepResponse, error) {
	var next *bridgev2.LoginStep
	var err error
	switch s.step.Type {
	case bridgev2.LoginStepTypeUserInput:
		submitter, ok := s.proc.(bridgev2.LoginProcessUserInput)
		if !ok {
			return nil, errors.New("this network does not take input here")
		}
		values, verr := validateLoginInput(s.step.UserInputParams, input)
		if verr != nil {
			return nil, verr // fixable by the user; the login goes on
		}
		next, err = submitter.SubmitUserInput(s.ctx, values)
	case bridgev2.LoginStepTypeCookies:
		submitter, ok := s.proc.(bridgev2.LoginProcessCookies)
		if !ok {
			return nil, errors.New("this network does not take cookies here")
		}
		if s.reconnect != nil {
			current, err := c.messengerReconnectTarget(s.reconnect.AccountID)
			if err != nil {
				return nil, err
			}
			// The pinned Meta connector checks that its authenticated identity matches c_user.
			// Compare it to the intended login before the connector can save an account.
			if current.UserLoginID != s.reconnect.UserLoginID || input["c_user"] != s.reconnect.UserLoginID {
				return nil, errors.New("use the linked Messenger account on the provider page")
			}
		}
		if names, ok := input[CookieNamesField]; ok {
			input = maps.Clone(input)
			delete(input, CookieNamesField)
			zerolog.Ctx(s.ctx).Info().Str("step_id", s.step.StepID).Str("cookie_names", names).Msg("Cookie step submitted")
		}
		if s.step.CookiesParams != nil {
			for _, f := range s.step.CookiesParams.Fields {
				if f.Required && input[f.ID] == "" {
					return nil, fmt.Errorf("%s is missing; log in in the web view again", f.ID)
				}
			}
		}
		next, err = submitter.SubmitCookies(s.ctx, input)
	default:
		return nil, fmt.Errorf("step %s is not submitted with input", s.step.Type)
	}
	return c.afterStep(s, next, err)
}

// loginWait blocks until a display_and_wait step (QR, pairing code, emoji) moves on.
func (c *Core) loginWait(loginID, stepID string) (*LoginStepResponse, error) {
	s := c.loginSession(loginID)
	if s == nil {
		return nil, errLoginGone
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if resp, err, ok := s.settled(); ok {
		return resp, err
	}
	if s.step == nil || (stepID != "" && s.step.StepID != stepID) || s.step.Type != bridgev2.LoginStepTypeDisplayAndWait {
		return nil, errors.New("this login step is not current anymore")
	}
	waiter, ok := s.proc.(bridgev2.LoginProcessDisplayAndWait)
	if !ok {
		return nil, errors.New("this network does not wait here")
	}
	wctx, wcancel := context.WithCancelCause(s.ctx)
	s.waitMu.Lock()
	s.waitCancel = wcancel
	s.waitMu.Unlock()
	next, err := waiter.Wait(wctx)
	s.waitMu.Lock()
	s.waitCancel = nil
	s.waitMu.Unlock()
	wcancel(nil)
	if errors.Is(context.Cause(wctx), bridgev2.ErrLoginStepCancelled) && s.ctx.Err() == nil {
		// The user went back (loginCancelStep); the login goes on with the step it returns.
		return nil, errLoginStepBack
	}
	return c.afterStep(s, next, err)
}

var errLoginStepBack = errors.New("went back from this login step")

// loginCancelStep is the Back button of a display_and_wait step marked can_cancel: it stops the
// wait and returns the step the connector goes back to, without ending the login
// (login-and-health.md).
func (c *Core) loginCancelStep(loginID, stepID string) (*LoginStepResponse, error) {
	s := c.loginSession(loginID)
	if s == nil {
		return nil, errLoginGone
	}
	s.waitMu.Lock()
	if s.waitCancel != nil {
		s.waitCancel(bridgev2.ErrLoginStepCancelled)
	}
	s.waitMu.Unlock()
	s.mu.Lock() // the wait, if any, has returned once this is held
	defer s.mu.Unlock()
	if resp, err, ok := s.settled(); ok {
		return resp, err
	}
	if s.step == nil || (stepID != "" && s.step.StepID != stepID) {
		return nil, errors.New("this login step is not current anymore")
	}
	if p := s.step.DisplayAndWaitParams; s.step.Type != bridgev2.LoginStepTypeDisplayAndWait || p == nil || !p.CanCancel {
		return nil, errors.New("this login step has no way back")
	}
	canceller, ok := s.proc.(bridgev2.LoginProcessStepCancel)
	if !ok {
		return nil, errors.New("this network cannot go back here")
	}
	next, err := canceller.CancelStep(s.ctx)
	return c.afterStep(s, next, err)
}

func (c *Core) loginCancel(loginID string) error {
	s := c.loginSession(loginID)
	if s == nil {
		return nil
	}
	c.endLogin(s, true)
	return nil
}

func (c *Core) afterStep(s *loginSession, step *bridgev2.LoginStep, err error) (*LoginStepResponse, error) {
	if err == nil && step == nil {
		err = errors.New("the network did not say what comes next")
	}
	if err == nil {
		switch step.Type {
		case bridgev2.LoginStepTypeUserInput, bridgev2.LoginStepTypeCookies, bridgev2.LoginStepTypeDisplayAndWait, bridgev2.LoginStepTypeComplete:
		default:
			err = fmt.Errorf("login step type %s is not supported by this app", step.Type)
		}
	}
	if err == nil && c.cfg.MacHost {
		err = macLoginStepError(s.network, step)
	}
	if err != nil {
		zerolog.Ctx(s.ctx).Warn().Err(err).Msg("Login failed")
		c.endLogin(s, true)
		return nil, err
	}
	if s.adjust != nil {
		s.adjust(step)
	}
	// Step ids and field descriptions (such as where a code was sent) carry no secrets and explain
	// stuck logins. Submitted values, such as passwords, are never logged.
	logEvt := zerolog.Ctx(s.ctx).Info().Str("step_type", string(step.Type)).Str("step_id", step.StepID)
	if p := step.UserInputParams; p != nil && len(p.Fields) > 0 {
		logEvt = logEvt.Str("field", p.Fields[0].ID).Str("field_description", p.Fields[0].Description)
	}
	logEvt.Msg("Login step")
	resp := &LoginStepResponse{LoginID: s.id, Network: s.network, Step: step}
	if step.Type == bridgev2.LoginStepTypeCookies && !s.native {
		resp.MessengerReconnect = s.reconnect
		if n, err := networks.Get(s.network); err == nil {
			resp.Desktop = n.CookieDesktop
			resp.AccountPicker = n.CookieAccounts
			if n.CookieFallback != "" && n.OffersFlow(n.CookieFallback) {
				name := n.CookieFallback
				if fn := n.FlowNames[n.CookieFallback]; fn != "" {
					name = fn
				} else if l, ok := n.FlowLabels[n.CookieFallback]; ok && l.Name != "" {
					name = l.Name
				}
				resp.Fallback = &LoginFallback{ID: n.CookieFallback, Name: name}
			}
		}
	}
	if step.Type == bridgev2.LoginStepTypeComplete {
		resp.Done = true
		if step.CompleteParams != nil && !s.native {
			name := ""
			if step.CompleteParams.UserLogin != nil {
				name = step.CompleteParams.UserLogin.RemoteName
			}
			c.upsertLoginAccount(s.network, step.CompleteParams.UserLoginID, name)
			resp.AccountID = localmx.AccountID(s.network, step.CompleteParams.UserLoginID)
			zerolog.Ctx(s.ctx).Info().Str("user_login_id", string(step.CompleteParams.UserLoginID)).Msg("Logged in")
		}
		s.done = resp
		c.endLogin(s, false)
		return resp, nil
	}
	s.step = step
	if p := step.DisplayAndWaitParams; p != nil && p.Type == bridgev2.LoginDisplayTypeQR && p.Data != "" {
		if png, err := qrcode.Encode(p.Data, qrcode.Medium, 512); err == nil {
			resp.QRPNG = base64.StdEncoding.EncodeToString(png)
		}
	}
	return resp, nil
}

func (c *Core) endLogin(s *loginSession, cancelProc bool) {
	s.endOnce.Do(func() {
		c.mu.Lock()
		delete(c.logins, s.id)
		c.mu.Unlock()
		if cancelProc {
			s.proc.Cancel()
		}
		s.cancel()
	})
}

// validateLoginInput checks values the way the network asks and returns them cleaned up.
func validateLoginInput(params *bridgev2.LoginUserInputParams, input map[string]string) (map[string]string, error) {
	if params == nil {
		return nil, errors.New("no input expected")
	}
	values := make(map[string]string, len(params.Fields))
	for _, field := range params.Fields {
		field.FillDefaultValidate()
		value := input[field.ID]
		if value == "" {
			value = field.DefaultValue
		}
		if value == "" && !field.Optional {
			return nil, fmt.Errorf("%s is required", field.Name)
		}
		cleaned, err := field.Validate(value)
		if err != nil {
			return nil, fmt.Errorf("%s: %v", field.Name, err)
		}
		values[field.ID] = cleaned
	}
	return values, nil
}
