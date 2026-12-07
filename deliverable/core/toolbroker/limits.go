package toolbroker

import (
	"sync"
	"time"
)

// Limits bound one session. Zero fields take the source's defaults.
type Limits struct {
	ReadsPerMinute     float64
	ReadBurst          float64
	ProposalsPerMinute float64
	MaxPending         int
	Concurrent         int
}

func defaultLimits(s Source) Limits {
	if s == SourceMCPClient {
		// mcp-server.md "Transport": 30 reads/min burst 10, 3 proposals/min with 2 pending,
		// 2 concurrent calls per client.
		return Limits{ReadsPerMinute: 30, ReadBurst: 10, ProposalsPerMinute: 3, MaxPending: 2, Concurrent: 2}
	}
	return Limits{ReadsPerMinute: 120, ReadBurst: 30, ProposalsPerMinute: 6, MaxPending: 3, Concurrent: 4}
}

func (l Limits) withDefaults(s Source) Limits {
	d := defaultLimits(s)
	if l.ReadsPerMinute <= 0 {
		l.ReadsPerMinute = d.ReadsPerMinute
	}
	if l.ReadBurst <= 0 {
		l.ReadBurst = d.ReadBurst
	}
	if l.ProposalsPerMinute <= 0 {
		l.ProposalsPerMinute = d.ProposalsPerMinute
	}
	if l.MaxPending <= 0 {
		l.MaxPending = d.MaxPending
	}
	if l.Concurrent <= 0 {
		l.Concurrent = d.Concurrent
	}
	return l
}

// bucket is a token bucket.
type bucket struct {
	mu       sync.Mutex
	tokens   float64
	capacity float64
	perSec   float64
	last     time.Time
}

func newBucket(perMinute, burst float64) *bucket {
	return &bucket{tokens: burst, capacity: burst, perSec: perMinute / 60}
}

func (b *bucket) take(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.last.IsZero() {
		b.tokens += now.Sub(b.last).Seconds() * b.perSec
		if b.tokens > b.capacity {
			b.tokens = b.capacity
		}
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// GlobalMCPConcurrency bounds concurrent calls across all MCP clients.
const GlobalMCPConcurrency = 8
