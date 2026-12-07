// Package github is the GitHub native source (github.md): it polls the notifications inbox with
// conditional requests and turns each issue, pull request or discussion into a conversation of kind
// "thread" whose comments and reviews are items. There is no webhook and no server.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultAPI is GitHub's REST and GraphQL endpoint.
	DefaultAPI = "https://api.github.com"
	userAgent  = "most-inbox"
	// writeGapDefault spaces content-creating requests apart (github.md "Actions").
	writeGapDefault = time.Second
	// lowRemaining is the rate-limit level below which only the inbox is polled.
	lowRemaining = 100
)

// writeGap is writeGapDefault; tests shorten it.
var writeGap = writeGapDefault

// ErrBadCredentials is a token GitHub rejected (401).
var ErrBadCredentials = errors.New("GitHub rejected the token")

// RateLimitError is a primary or secondary rate limit: no request may run before Until.
type RateLimitError struct {
	Until time.Time
}

func (e *RateLimitError) Error() string {
	return "GitHub rate limit until " + e.Until.Local().Format("15:04")
}

// APIError is any other non-success answer.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("GitHub answered %d", e.Status)
	}
	return fmt.Sprintf("GitHub answered %d: %s", e.Status, e.Message)
}

// Client is one account's REST client. Its requests run one at a time.
type Client struct {
	Base  string
	Token string
	HTTP  *http.Client
	// Now is the clock, for tests.
	Now func() time.Time
	// Observe, when set, receives each answer's rate limit per resource (the people pass's pacer).
	Observe func(resource string, limit, remaining int, reset time.Time)

	mu        sync.Mutex
	lastWrite time.Time
	// Remaining and Reset are the last reported primary rate limit; -1 when unknown.
	remaining int
	reset     time.Time
	// blockedUntil is set by a rate-limit answer.
	blockedUntil time.Time
	backoff      time.Duration
	// scopes is the last X-OAuth-Scopes header; scopesSeen whether GitHub sent one.
	scopes     string
	scopesSeen bool
}

// Scopes is the token's scopes as GitHub last listed them (X-OAuth-Scopes), and whether it did.
func (c *Client) Scopes() (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.scopes, c.scopesSeen
}

// NewClient returns a client for base (DefaultAPI when empty).
func NewClient(base, token string) *Client {
	if base == "" {
		base = DefaultAPI
	}
	return &Client{Base: strings.TrimRight(base, "/"), Token: token, HTTP: &http.Client{Timeout: 30 * time.Second},
		Now: time.Now, remaining: -1}
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Response is one answer: its status, body and the headers the source reads.
type Response struct {
	Status       int
	Body         []byte
	Header       http.Header
	NotModified  bool
	ETag         string
	LastModified string
}

// Request describes one call.
type Request struct {
	Method string
	Path   string // "/notifications?all=true", or a full URL on the same host
	Body   any
	// ETag and IfModifiedSince make the request conditional.
	ETag            string
	IfModifiedSince string
	// Query marks a POST that only reads (a GraphQL query), which is not spaced like writes.
	Query bool
}

// BlockedUntil is when requests may run again after a rate limit, or zero.
func (c *Client) BlockedUntil() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.now().After(c.blockedUntil) {
		return time.Time{}
	}
	return c.blockedUntil
}

// Low reports whether the primary limit is nearly used up (only the inbox is polled then).
func (c *Client) Low() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.remaining >= 0 && c.remaining < lowRemaining && c.now().Before(c.reset)
}

// Remaining is the last reported request budget and its reset (-1 when unknown).
func (c *Client) Remaining() (int, time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.remaining, c.reset
}

// Do runs one request. Writes (anything but GET) are spaced writeGap apart.
func (c *Client) Do(ctx context.Context, r Request) (*Response, error) {
	return c.do(ctx, r, false)
}

func (c *Client) do(ctx context.Context, r Request, comment bool) (*Response, error) {
	before := func(err error) error {
		if comment {
			return &commentNotPosted{reason: err.Error()}
		}
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if now.Before(c.blockedUntil) {
		return nil, before(&RateLimitError{Until: c.blockedUntil})
	}
	if r.Method == "" {
		r.Method = http.MethodGet
	}
	if r.Method != http.MethodGet && !r.Query {
		if wait := writeGap - now.Sub(c.lastWrite); wait > 0 {
			t := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				t.Stop()
				return nil, before(ctx.Err())
			case <-t.C:
			}
		}
		c.lastWrite = c.now()
	}
	url := r.Path
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		url = c.Base + r.Path
	} else if !strings.HasPrefix(url, c.Base+"/") {
		// Only GitHub's own API ever gets the token.
		return nil, before(fmt.Errorf("refusing a request outside the GitHub API: %s", url))
	}
	var body io.Reader
	if r.Body != nil {
		raw, err := json.Marshal(r.Body)
		if err != nil {
			return nil, before(err)
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, url, body)
	if err != nil {
		return nil, before(err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", userAgent)
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	if r.Body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if r.ETag != "" {
		req.Header.Set("If-None-Match", r.ETag)
	}
	if r.IfModifiedSince != "" {
		req.Header.Set("If-Modified-Since", r.IfModifiedSince)
	}
	if comment && ctx.Err() != nil {
		return nil, before(ctx.Err())
	}
	client := c.HTTP
	if comment {
		// One explicit comment attempt stays on its resolved endpoint.
		local := *client
		local.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		client = &local
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	c.noteLimits(resp.Header)
	if v, ok := resp.Header["X-Oauth-Scopes"]; ok && resp.StatusCode != http.StatusUnauthorized {
		c.scopes, c.scopesSeen = strings.Join(v, ","), true
	}
	out := &Response{Status: resp.StatusCode, Body: data, Header: resp.Header, ETag: resp.Header.Get("ETag"),
		LastModified: resp.Header.Get("Last-Modified")}
	switch {
	case resp.StatusCode == http.StatusNotModified:
		out.NotModified = true
		c.backoff = 0
		return out, nil
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		c.backoff = 0
		return out, nil
	case resp.StatusCode == http.StatusUnauthorized:
		return nil, before(ErrBadCredentials)
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusForbidden && c.isRateLimit(resp.Header, data):
		until := c.rateLimitUntil(resp.Header)
		c.blockedUntil = until
		return nil, before(&RateLimitError{Until: until})
	case comment && r.Path != "/graphql" &&
		(resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusForbidden ||
			resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusUnprocessableEntity):
		return nil, &commentNotPosted{reason: "GitHub rejected the comment."}
	}
	return nil, &APIError{Status: resp.StatusCode, Message: apiMessage(data)}
}

func apiMessage(data []byte) string {
	var m struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(data, &m) == nil {
		return m.Message
	}
	return ""
}

// noteLimits keeps the primary REST rate limit GitHub reports, and hands every resource's limit to
// the pacer. GraphQL and search have their own budgets, which never mark the inbox's as low.
func (c *Client) noteLimits(h http.Header) {
	resource := h.Get("X-RateLimit-Resource")
	limit, remaining := -1, -1
	var reset time.Time
	if v := h.Get("X-RateLimit-Limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	if v := h.Get("X-RateLimit-Remaining"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			remaining = n
		}
	}
	if v := h.Get("X-RateLimit-Reset"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			reset = time.Unix(n, 0)
		}
	}
	if resource == "" || resource == ResourceREST {
		if remaining >= 0 {
			c.remaining = remaining
		}
		if !reset.IsZero() {
			c.reset = reset
		}
	}
	if c.Observe != nil && (remaining >= 0 || limit > 0) {
		c.Observe(resource, limit, remaining, reset)
	}
}

// isRateLimit tells a rate-limit 403 from a permission 403.
func (c *Client) isRateLimit(h http.Header, body []byte) bool {
	if h.Get("Retry-After") != "" || h.Get("X-RateLimit-Remaining") == "0" {
		return true
	}
	return strings.Contains(strings.ToLower(apiMessage(body)), "rate limit")
}

// rateLimitUntil is when requests may resume (github.md "Rate limits"): Retry-After, else the
// reset when nothing remains, else one minute doubling up to an hour.
func (c *Client) rateLimitUntil(h http.Header) time.Time {
	now := c.now()
	if v := h.Get("Retry-After"); v != "" {
		if s, err := strconv.Atoi(v); err == nil {
			return now.Add(time.Duration(s) * time.Second)
		}
	}
	if h.Get("X-RateLimit-Remaining") == "0" && c.reset.After(now) {
		return c.reset
	}
	if c.backoff == 0 {
		c.backoff = time.Minute
	} else {
		c.backoff = min(c.backoff*2, time.Hour)
	}
	return now.Add(c.backoff)
}

// GetJSON runs a GET and decodes the answer into v unless it was 304.
func (c *Client) GetJSON(ctx context.Context, path, etag string, v any) (*Response, error) {
	resp, err := c.Do(ctx, Request{Path: path, ETag: etag})
	if err != nil {
		return nil, err
	}
	if !resp.NotModified && v != nil {
		if err = json.Unmarshal(resp.Body, v); err != nil {
			return nil, fmt.Errorf("decode %s: %w", path, err)
		}
	}
	return resp, nil
}

// GraphQL runs one GraphQL query.
func (c *Client) GraphQL(ctx context.Context, query string, vars map[string]any, v any) error {
	return c.graphQL(ctx, query, vars, v, false)
}

func (c *Client) graphQL(ctx context.Context, query string, vars map[string]any, v any, comment bool) error {
	resp, err := c.do(ctx, Request{Method: http.MethodPost, Path: "/graphql", Query: !strings.HasPrefix(strings.TrimSpace(query), "mutation"),
		Body: map[string]any{"query": query, "variables": vars}}, comment)
	if err != nil {
		return err
	}
	var out struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
			Type    string `json:"type"`
		} `json:"errors"`
	}
	if err = json.Unmarshal(resp.Body, &out); err != nil {
		return err
	}
	// A discussion mutation can include a confirmed identity and an error in the same response.
	if comment && len(out.Data) != 0 {
		if err = json.Unmarshal(out.Data, v); err != nil {
			return err
		}
	}
	if len(out.Errors) > 0 {
		if out.Errors[0].Type == "RATE_LIMITED" {
			c.mu.Lock()
			until := c.rateLimitUntil(http.Header{})
			c.blockedUntil = until
			c.mu.Unlock()
			return &RateLimitError{Until: until}
		}
		return &APIError{Status: 200, Message: out.Errors[0].Message}
	}
	if v != nil && !comment {
		return json.Unmarshal(out.Data, v)
	}
	return nil
}

// nextLink returns the rel="next" URL of a Link header, or "".
func nextLink(h http.Header) string {
	for _, part := range strings.Split(h.Get("Link"), ",") {
		segs := strings.Split(part, ";")
		if len(segs) < 2 || !strings.Contains(segs[1], `rel="next"`) {
			continue
		}
		return strings.Trim(strings.TrimSpace(segs[0]), "<>")
	}
	return ""
}
