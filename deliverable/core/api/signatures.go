package api

import (
	"context"
	"encoding/json"
	"os"
	"runtime"
	"sync"
	"time"

	"most/core/graph"
	"most/core/mailtext"
	"most/core/signatures"
	"most/core/store"
)

// Email signatures (email.md "Signatures", people.md "Email signatures"): the global setting, the
// reading pass and the person's suggestions.

const (
	// sigsEvery is how often the pass looks for new email; new email also brings it forward.
	sigsEvery = 30 * time.Minute
	sigsFirst = 3 * time.Minute
	// sigsSoon is the next pass after new email or after a full batch.
	sigsSoon = 30 * time.Second
	// sigsBatch bounds one pass.
	sigsBatch = 200
)

type sigsRuntime struct {
	once    sync.Once
	engine  *signatures.Engine
	mu      sync.Mutex
	running bool
	next    time.Time
}

func (c *Core) sigs() *signatures.Engine {
	r := &c.signatures
	r.once.Do(func() {
		r.engine = &signatures.Engine{St: c.Store, Raw: func(ref string) ([]byte, error) {
			if c.blobs == nil {
				return nil, os.ErrNotExist
			}
			path, err := c.blobs.PathFor(c.blobs.URI(ref))
			if err != nil {
				return nil, err
			}
			return os.ReadFile(path)
		}}
	})
	return r.engine
}

// nextSigsDue is when the signature pass runs next (battery.md "Polls").
func (c *Core) nextSigsDue() int64 {
	r := &c.signatures
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.next.IsZero() {
		r.next = c.now().Add(sigsFirst)
	}
	return r.next.UnixMilli()
}

// sigsSoonAfterMail brings the pass forward after new email from someone else.
func (c *Core) sigsSoonAfterMail() {
	r := &c.signatures
	r.mu.Lock()
	if soon := c.now().Add(sigsSoon); r.next.IsZero() || r.next.After(soon) {
		r.next = soon
	}
	r.mu.Unlock()
}

// sigsBackfillAllowed says whether older email may be read now: on the charger, or while the
// phone is not in use and not saving battery (email.md "Signatures", Processing). The Mac has no
// such limits.
func (c *Core) sigsBackfillAllowed() bool {
	if runtime.GOOS != "android" {
		return true
	}
	st := c.lastDeviceState()
	return st != nil && (st.Charging || (!st.ScreenOn && !st.PowerSave && !st.Idle))
}

// runSignatures runs the pass when it is due, off the caller's goroutine.
func (c *Core) runSignatures() {
	r := &c.signatures
	r.mu.Lock()
	if r.running || (!r.next.IsZero() && c.now().Before(r.next)) {
		r.mu.Unlock()
		return
	}
	r.running = true
	r.next = c.now().Add(sigsEvery)
	r.mu.Unlock()
	c.sourcesWG.Add(1)
	go func() {
		defer c.sourcesWG.Done()
		more := c.signaturePass(c.ctx)
		r.mu.Lock()
		r.running = false
		if more {
			r.next = c.now().Add(sigsSoon)
		}
		r.mu.Unlock()
		c.publishNextTimer()
	}()
}

// signaturePass reads one batch and applies what changed: the people grouping for identities and
// Graph for places. It reports whether more is waiting that may run now.
func (c *Core) signaturePass(ctx context.Context) bool {
	e := c.sigs()
	if !e.On(ctx) {
		return false
	}
	backfill := c.sigsBackfillAllowed()
	res, err := e.Pass(ctx, backfill, sigsBatch)
	if err != nil {
		c.log.Warn().Err(err).Msg("Failed to read email signatures")
		return false
	}
	if res.Read > 0 {
		// Counts only (safety.md): never addresses or fields.
		c.log.Info().Int("read", res.Read).Bool("backfill", backfill).Bool("identities", res.Identities).Msg("Email signatures read")
	}
	if res.Identities {
		c.markPeopleDirty()
	}
	if res.Read > 0 {
		c.recordSignaturePlaces(ctx)
		c.publish(map[string]any{"type": "signatures.changed"})
	}
	return res.More && (backfill || res.Read == sigsBatch)
}

// recordSignaturePlaces hands the senders' places to Graph's location framework.
func (c *Core) recordSignaturePlaces(ctx context.Context) {
	if c.graph == nil {
		return
	}
	places, err := c.sigs().Places(ctx)
	if err != nil {
		return
	}
	in := make([]graph.SignaturePlace, 0, len(places))
	for _, p := range places {
		in = append(in, graph.SignaturePlace{Address: p.Address, Text: p.Text, Street: p.Precision == mailtext.PrecisionAddress,
			Emails: p.Emails, LastTS: p.LastTS})
	}
	if changed, err := c.graph.RecordSignaturePlaces(ctx, in); err != nil {
		c.log.Warn().Err(err).Msg("Graph failed to record signature places")
	} else if changed {
		c.graphChanged()
	}
}

// personAddresses are the email addresses of a person's identities.
func (c *Core) personAddresses(ctx context.Context, personID int64) ([]string, error) {
	rows, err := c.Store.DB.QueryContext(ctx, `SELECT DISTINCT i.native_id FROM most_person_identity pi
		JOIN most_identity i ON i.id = pi.identity_id
		WHERE pi.person_id = ? AND i.network IN ('gmail', 'outlook', 'email', 'imap', 'pop3', ?)`, personID, signatures.Network)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var a string
		if err = rows.Scan(&a); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (c *Core) handleSignatures(method string, params json.RawMessage) (any, bool, error) {
	ctx := c.ctx
	ok := true
	switch method {
	case "signatures.status":
		st, err := c.sigs().Status(ctx)
		return st, ok, err

	case "signatures.set":
		p, err := parse[struct {
			On bool `json:"on"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		changed, err := c.sigs().SetOn(ctx, p.On)
		if err != nil {
			return nil, ok, err
		}
		if changed {
			c.markPeopleDirty()
		}
		if p.On {
			c.sigsSoonAfterMail()
			c.publishNextTimer()
		} else {
			c.recordSignaturePlaces(ctx)
		}
		c.publish(map[string]any{"type": "signatures.changed"})
		st, err := c.sigs().Status(ctx)
		return st, ok, err

	case "signatures.person":
		p, err := parse[struct {
			PersonID  int64  `json:"person_id"`
			ProfileID string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		visible, err := c.profileAllowsAggregateSource(ctx, p.ProfileID, func(a *store.Account) bool { return a.Kind == "email" })
		if err != nil || !visible {
			return []*signatures.Suggestion{}, ok, err
		}
		addrs, err := c.personAddresses(ctx, p.PersonID)
		if err != nil {
			return nil, ok, err
		}
		list, err := c.sigs().ForAddresses(ctx, addrs)
		if list == nil {
			list = []*signatures.Suggestion{}
		}
		return list, ok, err

	case "signatures.decide":
		p, err := parse[struct {
			Address string `json:"address"`
			Type    string `json:"type"`
			Value   string `json:"value"`
			// Decision is "accepted" (Link, Correct), "rejected" (Not right) or "" to undo.
			Decision string `json:"decision"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		changed, err := c.sigs().Decide(ctx, p.Address, p.Type, p.Value, p.Decision)
		if err != nil {
			return nil, ok, err
		}
		if changed {
			c.markPeopleDirty()
		}
		c.recordSignaturePlaces(ctx)
		c.publish(map[string]any{"type": "signatures.changed"})
		return map[string]bool{"ok": true}, ok, nil
	}
	return nil, false, nil
}
