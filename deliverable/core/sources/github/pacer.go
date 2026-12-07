package github

import (
	"sync"
	"time"
)

// Pacing (github.md "Pacing"): the people pass uses at most a tenth of GitHub's limits. Each
// resource (REST "core", "graphql") has a token bucket refilled at 10% of the hourly limit GitHub
// reports, holding at most 10 minutes' refill and starting with a quarter of that; and within one
// rate-limit window the pass never uses more than 10% of what GitHub said remained when the pass
// first saw that window.

const (
	// PaceShare is the share of GitHub's limits the people pass may use.
	PaceShare = 0.10
	// defaultLimit is GitHub's usual hourly limit, assumed until a response says otherwise.
	defaultLimit = 5000
	bucketSpan   = 10 * time.Minute
)

// Resources the pacer tracks.
const (
	ResourceREST    = "core"
	ResourceGraphQL = "graphql"
)

type bucket struct {
	limit  int
	tokens float64
	last   time.Time
}

func (b *bucket) rate() float64     { return PaceShare * float64(b.limit) / 3600 } // per second
func (b *bucket) capacity() float64 { return b.rate() * bucketSpan.Seconds() }

func (b *bucket) refill(now time.Time) {
	if b.last.IsZero() {
		b.tokens, b.last = b.capacity()/4, now
		return
	}
	if dt := now.Sub(b.last).Seconds(); dt > 0 {
		b.tokens = min(b.capacity(), b.tokens+dt*b.rate())
		b.last = now
	}
}

// window is the pass's use of one rate-limit window.
type window struct {
	reset     time.Time
	allowance float64 // 10% of the remaining GitHub reported when the window was first seen
	used      float64
}

// Pacer paces one account's people pass.
type Pacer struct {
	Now func() time.Time

	mu      sync.Mutex
	buckets map[string]*bucket
	windows map[string]*window
}

// NewPacer returns a pacer on the given clock.
func NewPacer(now func() time.Time) *Pacer {
	if now == nil {
		now = time.Now
	}
	return &Pacer{Now: now, buckets: map[string]*bucket{}, windows: map[string]*window{}}
}

func (p *Pacer) bucketOf(resource string) *bucket {
	b := p.buckets[resource]
	if b == nil {
		b = &bucket{limit: defaultLimit}
		p.buckets[resource] = b
	}
	return b
}

// Observe records what a response said about a resource's limit (X-RateLimit-Limit, -Remaining,
// -Reset). A reset not seen before starts a new window, whose allowance is a tenth of remaining.
func (p *Pacer) Observe(resource string, limit, remaining int, reset time.Time) {
	if resource == "" {
		resource = ResourceREST
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	b := p.bucketOf(resource)
	if limit > 0 && limit != b.limit {
		if !b.last.IsZero() {
			b.refill(p.Now())
		}
		b.limit = limit
		b.tokens = min(b.tokens, b.capacity())
	}
	b.refill(p.Now()) // a bucket starts when its resource is first seen
	if remaining < 0 || reset.IsZero() {
		return
	}
	w := p.windows[resource]
	if w == nil || !w.reset.Equal(reset) {
		p.windows[resource] = &window{reset: reset, allowance: PaceShare * float64(remaining)}
	}
}

// Take asks for cost tokens of a resource. It returns 0 and takes them when the pass may go
// ahead, or how long to wait before asking again.
func (p *Pacer) Take(resource string, cost float64) time.Duration {
	d, _, _ := p.TakeWhy(resource, cost)
	return d
}

// Wait reasons.
const (
	WaitBucket = "bucket" // the hourly tenth is spent for now
	WaitWindow = "window" // a tenth of what GitHub said remained in this window is spent
)

// TakeWhy is Take, also saying why it waits and how much of the hour's tenth (or of the window's
// allowance) is used, in percent.
func (p *Pacer) TakeWhy(resource string, cost float64) (time.Duration, string, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.Now()
	if w := p.windows[resource]; w != nil && now.Before(w.reset) && w.used+cost > w.allowance {
		used := 100
		if w.allowance > 0 {
			used = int(100 * w.used / w.allowance)
		}
		return w.reset.Sub(now) + time.Second, WaitWindow, used
	}
	b := p.bucketOf(resource)
	b.refill(now)
	if b.tokens < cost {
		need := (cost - b.tokens) / b.rate()
		return time.Duration(need*float64(time.Second)) + time.Millisecond, WaitBucket, int(100 * (1 - b.tokens/b.capacity()))
	}
	b.tokens -= cost
	if w := p.windows[resource]; w != nil && now.Before(w.reset) {
		w.used += cost
	}
	return 0, "", 0
}

// Refund gives tokens back for an answer GitHub does not count (a 304).
func (p *Pacer) Refund(resource string, cost float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	b := p.bucketOf(resource)
	b.tokens = min(b.capacity(), b.tokens+cost)
	if w := p.windows[resource]; w != nil {
		w.used = max(0, w.used-cost)
	}
}

// PaceStatus is the pass's allowance for the settings: per resource, the hourly allowance and
// what the current window has used.
type PaceStatus struct {
	Resource  string  `json:"resource"`
	PerHour   int     `json:"per_hour"`
	Used      int     `json:"used"`
	Allowance int     `json:"allowance"`
	Tokens    float64 `json:"tokens"`
}

// Status reports each resource's pace.
func (p *Pacer) Status() []PaceStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []PaceStatus
	for _, r := range []string{ResourceREST, ResourceGraphQL} {
		b := p.bucketOf(r)
		b.refill(p.Now())
		s := PaceStatus{Resource: r, PerHour: int(PaceShare * float64(b.limit)), Tokens: b.tokens}
		if w := p.windows[r]; w != nil && p.Now().Before(w.reset) {
			s.Used, s.Allowance = int(w.used), int(w.allowance)
		}
		out = append(out, s)
	}
	return out
}
