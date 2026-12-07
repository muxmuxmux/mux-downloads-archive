package graph

import (
	"context"
	"math"
	"sort"
	"time"
)

// Conversation rhythm (graph.md "Reconnect"): sessions, rhythm, strength and fading, from the
// times and directions of a person's messages, calls and emails. Message text is never read.

const (
	sessionGap   = 6 * time.Hour
	historyYears = 3
	halfLife     = 90 * 24 * time.Hour
	minSessions  = 4
	fadeFactor   = 2.5
	minSilence   = 60 * 24 * time.Hour
	maxSilence   = historyYears * 365 * 24 * time.Hour
	rhythmTTL    = time.Hour
	topFraction  = 0.2
	maxPicks     = 3
	bothSides    = 1.5
)

// Rhythm is one person's conversation rhythm.
type Rhythm struct {
	PersonID int64
	Sessions int
	// Median gap between conversations.
	Rhythm time.Duration
	Peak   float64
	// LastTS is the start of the last conversation's last item.
	LastTS int64
	// LastFromThem is true when the last item was theirs: it is unanswered.
	LastFromThem bool
	Fading       bool
}

type rhythmCache struct {
	at      time.Time
	persons map[int64]*Rhythm
}

func (g *Graph) dropRhythm() {
	g.dropMoments()
	g.rhythmMu.Lock()
	g.rhythm = nil
	g.rhythmMu.Unlock()
}

// rhythms computes (or returns the recent) rhythm of everyone with a person thread.
func (g *Graph) rhythms(ctx context.Context) (map[int64]*Rhythm, error) {
	g.rhythmMu.Lock()
	defer g.rhythmMu.Unlock()
	now := g.now()
	if g.rhythm != nil && now.Sub(g.rhythm.at) < rhythmTTL && !now.Before(g.rhythm.at) {
		return g.rhythm.persons, nil
	}
	since := now.Add(-historyYears * 365 * 24 * time.Hour).UnixMilli()
	rows, err := g.main.QueryContext(ctx, `SELECT c.thread_person_id, it.ts, it.from_me
		FROM most_conversation c JOIN most_item it ON it.conversation_id = c.id
		WHERE c.thread_kind = 'person' AND c.thread_person_id IS NOT NULL
			AND it.relation_type = '' AND it.kind IN ('message', 'email', 'call') AND it.ts >= ? AND it.ts <= ?
		ORDER BY c.thread_person_id, it.ts`, since, now.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]*Rhythm{}
	var cur *Rhythm
	var acc sessionAcc
	flush := func() {
		if cur != nil {
			acc.finish(cur, now)
			out[cur.PersonID] = cur
		}
	}
	for rows.Next() {
		var pid, ts int64
		var fromMe bool
		if err = rows.Scan(&pid, &ts, &fromMe); err != nil {
			return nil, err
		}
		if cur == nil || cur.PersonID != pid {
			flush()
			cur = &Rhythm{PersonID: pid}
			acc = sessionAcc{}
		}
		acc.add(ts, fromMe)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	flush()
	markFading(out, now)
	g.rhythm = &rhythmCache{at: now, persons: out}
	return out, nil
}

// sessionAcc folds one person's items, oldest first, into conversations.
type sessionAcc struct {
	starts   []int64
	open     bool
	start    int64
	last     int64
	mine     bool
	theirs   bool
	strength float64
	peak     float64
	lastMine bool
}

func (a *sessionAcc) add(ts int64, fromMe bool) {
	if a.open && time.Duration(ts-a.last)*time.Millisecond > sessionGap {
		a.close()
	}
	if !a.open {
		a.open, a.start, a.mine, a.theirs = true, ts, false, false
	}
	a.last = ts
	a.lastMine = fromMe
	if fromMe {
		a.mine = true
	} else {
		a.theirs = true
	}
}

// close ends the open conversation: it counts 1, or 1.5 when both sides wrote, onto a strength that
// halves every 90 days.
func (a *sessionAcc) close() {
	if !a.open {
		return
	}
	w := 1.0
	if a.mine && a.theirs {
		w = bothSides
	}
	if n := len(a.starts); n > 0 {
		a.strength *= decay(a.start - a.starts[n-1])
	}
	a.strength += w
	if a.strength > a.peak {
		a.peak = a.strength
	}
	a.starts = append(a.starts, a.start)
	a.open = false
}

func decay(ms int64) float64 {
	return math.Pow(0.5, float64(ms)/float64(halfLife.Milliseconds()))
}

func (a *sessionAcc) finish(r *Rhythm, now time.Time) {
	a.close()
	r.Sessions = len(a.starts)
	r.Peak = a.peak
	r.LastTS = a.last
	r.LastFromThem = !a.lastMine
	if len(a.starts) >= 2 {
		gaps := make([]int64, 0, len(a.starts)-1)
		for i := 1; i < len(a.starts); i++ {
			gaps = append(gaps, a.starts[i]-a.starts[i-1])
		}
		sort.Slice(gaps, func(i, j int) bool { return gaps[i] < gaps[j] })
		mid := len(gaps) / 2
		med := gaps[mid]
		if len(gaps)%2 == 0 {
			med = (gaps[mid-1] + gaps[mid]) / 2
		}
		r.Rhythm = time.Duration(med) * time.Millisecond
	}
}

// markFading marks the people who are fading: at least 4 conversations, a peak in the top fifth of
// everyone's, and a silence of at least 2.5 times their rhythm and 60 days, and at most 3 years.
func markFading(all map[int64]*Rhythm, now time.Time) {
	var peaks []float64
	for _, r := range all {
		if r.Sessions >= minSessions {
			peaks = append(peaks, r.Peak)
		}
	}
	if len(peaks) == 0 {
		return
	}
	sort.Float64s(peaks)
	threshold := peaks[int(float64(len(peaks)-1)*(1-topFraction))]
	for _, r := range all {
		if r.Sessions < minSessions || r.Peak < threshold {
			continue
		}
		silence := now.Sub(time.UnixMilli(r.LastTS))
		need := time.Duration(float64(r.Rhythm) * fadeFactor)
		if need < minSilence {
			need = minSilence
		}
		r.Fading = silence >= need && silence <= maxSilence
	}
}
