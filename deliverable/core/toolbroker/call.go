package toolbroker

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"
)

const (
	// DefaultPageSize and MaxPageSize bound "page" arguments.
	DefaultPageSize = 20
	MaxPageSize     = 50
	cursorTTL       = 15 * time.Minute
)

// Call is what a handler sees: the live grant at this epoch, the validated profile and the raw
// arguments. It never carries credentials.
type Call struct {
	Tool      string
	Source    Source
	SessionID string
	Grant     Grant // a copy of the live grant
	Profile   string
	Args      json.RawMessage
	// Approved is set when a valid single-use approval ref for exactly this call was consumed, or
	// the call's group is allowed by the user's settings (then AutoApproved is set too).
	Approved bool
	// AutoApproved is set when the user's settings allowed the action, so no card was shown: a
	// device tool skips its own consent card then (phone-tools.md).
	AutoApproved bool
	// RequestID is the client's stable request ID for proposal idempotency, when given.
	RequestID string
	// OperationID correlates an approved execution with its proposal.
	OperationID string

	b     *Broker
	epoch uint64
	key   string
	now   time.Time
	// gate is why the safety gate sent an allowed action to a card, for the card to show.
	gate string
}

// Decode unmarshals the arguments into v, rejecting unknown fields.
func (c *Call) Decode(v any) error {
	if len(c.Args) == 0 {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(c.Args))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return Errorf(ErrInvalidArgument, "invalid arguments: %s", strings.TrimPrefix(err.Error(), "json: "))
	}
	return nil
}

// AccountAllowed reports whether the grant covers account on network.
func (c *Call) AccountAllowed(network, account string) bool {
	return c.Grant.AccountAllowed(network, account)
}

// Page is the common pagination input.
type Page struct {
	Limit  int    `json:"limit,omitempty"`
	Cursor string `json:"cursor,omitempty"`
}

// Size returns the bounded page size.
func (p Page) Size() int {
	switch {
	case p.Limit <= 0:
		return DefaultPageSize
	case p.Limit > MaxPageSize:
		return MaxPageSize
	}
	return p.Limit
}

type cursorEnvelope struct {
	Session string          `json:"s"`
	Epoch   uint64          `json:"e"`
	Profile string          `json:"p"`
	Tool    string          `json:"t"`
	Filters string          `json:"f"`
	Expires int64           `json:"x"`
	State   json.RawMessage `json:"v"`
}

// filtersDigest digests the arguments except the pagination fields, so a cursor can only continue
// the exact same query.
func filtersDigest(args json.RawMessage) string {
	var m map[string]any
	_ = json.Unmarshal(args, &m)
	delete(m, "cursor")
	delete(m, "limit")
	b, _ := json.Marshal(m)
	s := sha256.Sum256(b)
	return base64.RawURLEncoding.EncodeToString(s[:12])
}

// SealCursor returns an opaque authenticated continuation bound to this session, grant epoch,
// profile, tool and filters, with a short expiry.
func (c *Call) SealCursor(state any) (string, error) {
	raw, err := json.Marshal(state)
	if err != nil {
		return "", err
	}
	env, _ := json.Marshal(cursorEnvelope{Session: c.key, Epoch: c.epoch, Profile: c.Profile,
		Tool: c.Tool, Filters: filtersDigest(c.Args), Expires: c.now.Add(cursorTTL).Unix(), State: raw})
	mac := hmac.New(sha256.New, c.b.cursorKey)
	mac.Write(env)
	return base64.RawURLEncoding.EncodeToString(env) + "." +
		base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

// OpenCursor verifies a cursor from SealCursor and decodes its state into v. Any mismatch is an
// invalid_argument that asks the client to restart.
func (c *Call) OpenCursor(cursor string, v any) error {
	bad := Errorf(ErrInvalidArgument, "cursor is invalid or expired; restart without a cursor")
	envB64, macB64, ok := strings.Cut(cursor, ".")
	if !ok {
		return bad
	}
	env, err1 := base64.RawURLEncoding.DecodeString(envB64)
	sum, err2 := base64.RawURLEncoding.DecodeString(macB64)
	if err1 != nil || err2 != nil {
		return bad
	}
	mac := hmac.New(sha256.New, c.b.cursorKey)
	mac.Write(env)
	if !hmac.Equal(sum, mac.Sum(nil)) {
		return bad
	}
	var e cursorEnvelope
	if json.Unmarshal(env, &e) != nil || e.Session != c.key || e.Epoch != c.epoch ||
		e.Profile != c.Profile || e.Tool != c.Tool || e.Filters != filtersDigest(c.Args) ||
		c.now.Unix() > e.Expires {
		return bad
	}
	if json.Unmarshal(e.State, v) != nil {
		return bad
	}
	return nil
}

// canonicalDigest digests JSON args with sorted keys, without request_id.
func canonicalDigest(args json.RawMessage, extra ...[]byte) string {
	var v any
	if len(args) > 0 {
		_ = json.Unmarshal(args, &v)
	}
	if m, ok := v.(map[string]any); ok {
		delete(m, "request_id")
	}
	b, _ := json.Marshal(v)
	h := sha256.New()
	h.Write(b)
	for _, e := range extra {
		h.Write([]byte{0})
		h.Write(e)
	}
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}
