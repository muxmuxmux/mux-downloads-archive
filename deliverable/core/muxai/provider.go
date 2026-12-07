package muxai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"most/core/chatgptauth"
)

// ToolSpec is one tool offered to the model, under its wire name.
type ToolSpec struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

// Request is one model call: host instructions, the payload items, the tools and an output budget.
type Request struct {
	Instructions string
	Items        []Item
	Tools        []ToolSpec
	Model        string
	MaxOutput    int
}

// EventType is the type of a streamed provider event.
type EventType string

const (
	EventTextDelta EventType = "text_delta"
	EventToolCall  EventType = "tool_call"
	EventDone      EventType = "done"
)

// Event is one streamed provider event. Tool calls arrive once complete.
type Event struct {
	Type   EventType
	Text   string
	CallID string
	Tool   string
	Args   json.RawMessage
	// Done: the serving model as the provider reports it ("" when withheld) and usage.
	Model string
	Usage Usage
}

// Provider streams one model call. Emit is called in order from the calling goroutine; the
// stream ends with exactly one EventDone unless an error is returned.
type Provider interface {
	Name() string
	Stream(ctx context.Context, req Request, emit func(Event)) error
}

// ErrorClass groups provider failures by what the loop does next.
type ErrorClass string

const (
	ErrContextLength ErrorClass = "context_length" // compact and retry
	ErrAuth          ErrorClass = "auth"           // refresh once, then Sign in again
	ErrUsageLimit    ErrorClass = "usage_limit"    // a card with the reset time
	ErrUnavailable   ErrorClass = "unavailable"    // transient: back off
	ErrNotEligible   ErrorClass = "not_eligible"   // the plan cannot use this provider
	ErrBadRequest    ErrorClass = "bad_request"
)

// ProviderError is a classified provider failure. Message is the provider's own message.
type ProviderError struct {
	Class    ErrorClass
	Status   int
	Code     string
	Param    string
	Message  string
	ResetsAt string
}

func (e *ProviderError) Error() string {
	return fmt.Sprintf("provider %s (%d %s): %s", e.Class, e.Status, e.Code, e.Message)
}

// IsClass reports whether err is a ProviderError of class c.
func IsClass(err error, c ErrorClass) bool {
	var pe *ProviderError
	return errors.As(err, &pe) && pe.Class == c
}

// classify maps an HTTP status and an OpenAI-style error body to a ProviderError.
func classify(status int, body []byte) *ProviderError {
	var env struct {
		Error    json.RawMessage `json:"error"`
		Detail   any             `json:"detail"`
		Message  string          `json:"message"`
		ResetsAt any             `json:"resets_at"`
	}
	var inner struct {
		Message string `json:"message"`
		Code    any    `json:"code"`
		Type    string `json:"type"`
		Param   any    `json:"param"`
	}
	jsonBody := json.Unmarshal(body, &env) == nil
	var str string
	if json.Unmarshal(env.Error, &inner) != nil {
		_ = json.Unmarshal(env.Error, &str) // {"error": "text"}
	}
	code := ""
	if s, ok := inner.Code.(string); ok {
		code = s
	}
	if code == "" {
		code = inner.Type
	}
	pe := &ProviderError{Status: status, Code: code, Message: inner.Message}
	if p, ok := inner.Param.(string); ok {
		pe.Param = p
	}
	if env.ResetsAt != nil {
		pe.ResetsAt = fmt.Sprint(env.ResetsAt)
	}
	switch {
	case pe.Message != "":
	case str != "":
		pe.Message = str
	case env.Detail != nil:
		pe.Message = detailText(env.Detail)
	case env.Message != "":
		pe.Message = env.Message
	case !jsonBody && len(strings.TrimSpace(string(body))) > 0:
		pe.Message = oneLine(string(body), 300)
	}
	if pe.Message == "" {
		pe.Message = http.StatusText(status)
	}
	lc := strings.ToLower(code + " " + pe.Message)
	switch {
	case code == "context_length_exceeded" || strings.Contains(lc, "context length") ||
		strings.Contains(lc, "context_length") || strings.Contains(lc, "maximum context"):
		pe.Class = ErrContextLength
	case code == "subscription_sharing_user_not_eligible":
		pe.Class = ErrNotEligible
	case code == "subscription_sharing_usage_limit_exceeded" || code == "usage_limit_reached" ||
		code == "insufficient_quota":
		pe.Class = ErrUsageLimit
	case code == "subscription_sharing_usage_unavailable":
		pe.Class = ErrUnavailable
	case status == http.StatusUnauthorized:
		pe.Class = ErrAuth
	case status == http.StatusTooManyRequests:
		pe.Class = ErrUsageLimit
	case status >= 500:
		pe.Class = ErrUnavailable
	default:
		pe.Class = ErrBadRequest
	}
	return pe
}

// Endpoint is how an adapter reaches its provider. Token returns the current bearer credential;
// the ChatGPT account refreshes behind it.
type Endpoint struct {
	BaseURL string // e.g. https://api.openai.com/v1
	Token   func(ctx context.Context) (string, error)
	Client  *http.Client
	// OmitSystemRole: the provider rejects system-role items (ChatGPT sign-in), so instructions
	// go only in the request's instruction field.
	OmitSystemRole bool
	// SubscriptionPreview: the ChatGPT sign-in preview rejects max_output_tokens, temperature,
	// top_p, truncation, metadata, user and previous_response_id, so none is sent.
	SubscriptionPreview bool
	// Extra headers, never credentials.
	Headers map[string]string
}

func (e Endpoint) client() *http.Client {
	if e.Client != nil {
		return e.Client
	}
	return http.DefaultClient
}

func (e Endpoint) post(ctx context.Context, path string, body any) (*http.Response, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(e.BaseURL, "/")+path, strings.NewReader(string(data)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	for k, v := range e.Headers {
		req.Header.Set(k, v)
	}
	if e.Token != nil {
		tok, err := e.Token(ctx)
		if err != nil {
			return nil, tokenError(err)
		}
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
	}
	resp, err := e.client().Do(req)
	if err != nil {
		return nil, &ProviderError{Class: ErrUnavailable, Message: "the provider could not be reached"}
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		buf := make([]byte, 64<<10)
		n, _ := readFull(resp.Body, buf)
		return nil, classify(resp.StatusCode, buf[:n])
	}
	return resp, nil
}

// tokenError classifies a credential failure: a permanent ChatGPT refresh failure is Sign in
// again, a transient one is unavailable.
func tokenError(err error) error {
	switch {
	case errors.Is(err, chatgptauth.ErrSignInAgain), errors.Is(err, chatgptauth.ErrNotSignedIn):
		return &ProviderError{Class: ErrAuth, Code: "sign_in_again", Message: "Sign in again"}
	case errors.Is(err, chatgptauth.ErrUnavailable):
		return &ProviderError{Class: ErrUnavailable, Message: "the sign-in service is unavailable"}
	}
	return err
}

// detailText reads a FastAPI-style detail: a string, or a list of {msg, loc}.
func detailText(d any) string {
	switch v := d.(type) {
	case string:
		return v
	case []any:
		var parts []string
		for _, e := range v {
			if m, ok := e.(map[string]any); ok {
				if msg, ok := m["msg"].(string); ok {
					parts = append(parts, msg)
				}
			}
		}
		return strings.Join(parts, "; ")
	case map[string]any:
		if msg, ok := v["message"].(string); ok {
			return msg
		}
	}
	b, _ := json.Marshal(d)
	return oneLine(string(b), 300)
}

func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > max {
		s = s[:max] + "…"
	}
	return s
}
