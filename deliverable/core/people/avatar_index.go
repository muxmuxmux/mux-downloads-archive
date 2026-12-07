package people

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
)

// AvatarIndex holds fingerprints of verified local avatar blobs. A lookup never opens a file.
type AvatarIndex struct {
	load   func(context.Context, string, int64) ([]byte, error)
	wake   chan struct{}
	workMu sync.Mutex
	mu     sync.Mutex

	generation uint64
	revision   uint64
	owners     []avatarOwner
	cache      map[string]avatarResult
	pending    []string
	match      *avatarMatch
	pairs      [][2]int64
	ready      bool
}

type avatarOwner struct {
	hash   string
	person int64
}

type avatarResult struct {
	fingerprint avatarFingerprint
	valid       bool
	unavailable bool
}

func NewAvatarIndex(load func(context.Context, string, int64) ([]byte, error)) *AvatarIndex {
	return &AvatarIndex{load: load, wake: make(chan struct{}, 1), cache: map[string]avatarResult{}}
}

func (i *AvatarIndex) Wake() <-chan struct{} { return i.wake }

// Revision changes whenever photo evidence is added or removed.
func (i *AvatarIndex) Revision() uint64 {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.revision
}

// RetryUnavailable lets an explicit refresh revisit blobs missing in an earlier pass.
func (i *AvatarIndex) RetryUnavailable() {
	i.mu.Lock()
	defer i.mu.Unlock()
	var retried bool
	for hash, result := range i.cache {
		if result.unavailable {
			delete(i.cache, hash)
			i.pending = append(i.pending, hash)
			retried = true
		}
	}
	if retried {
		i.generation++
		i.clearPairs()
		i.ready = false
		slices.Sort(i.pending)
		i.wakeWorker()
	}
}

func (i *AvatarIndex) clearPairs() {
	if len(i.pairs) != 0 {
		i.revision++
	}
	i.pairs = nil
	i.match = nil
}

func (i *AvatarIndex) wakeWorker() {
	select {
	case i.wake <- struct{}{}:
	default:
	}
}

func avatarBlobHash(uri string) string {
	hash, ok := strings.CutPrefix(uri, "mxc://most.local/")
	if !ok || len(hash) != sha256.Size*2 {
		return ""
	}
	for _, ch := range hash {
		if !(ch >= '0' && ch <= '9' || ch >= 'a' && ch <= 'f') {
			return ""
		}
	}
	return hash
}

// observe replaces the current eligible roster. Results only apply to the roster that the
// background worker has completely checked, so a newly observed third owner cannot be missed.
func (i *AvatarIndex) observe(owners []avatarOwner) [][2]int64 {
	i.mu.Lock()
	defer i.mu.Unlock()
	if slices.Equal(owners, i.owners) {
		return i.pairs
	}
	i.generation++
	i.clearPairs()
	i.owners, i.ready = owners, len(owners) == 0
	i.pending = nil
	// Retain cached evidence for still-observed hashes and bound discarded cache state.
	keep := make(map[string]avatarResult, len(owners))
	last := ""
	for _, owner := range owners {
		if owner.hash == last {
			continue
		}
		hash := owner.hash
		last = hash
		if result, cached := i.cache[hash]; cached {
			keep[hash] = result
		} else {
			i.pending = append(i.pending, hash)
		}
	}
	i.cache = keep
	if !i.ready {
		i.wakeWorker()
	}
	return nil
}

// Work reads a bounded batch off the foreground path. It reports a complete new pair set
// and whether there is still work. The deadline is checked between bounded file operations.
func (i *AvatarIndex) Work(ctx context.Context, maxFiles int, budget time.Duration) (changed, pending bool) {
	i.workMu.Lock()
	defer i.workMu.Unlock()
	deadline := time.Now().Add(budget)
	for {
		if ctx.Err() != nil || time.Now().After(deadline) {
			return false, ctx.Err() == nil
		}
		i.mu.Lock()
		if i.ready || len(i.owners) == 0 {
			i.mu.Unlock()
			return false, false
		}
		generation := i.generation
		if len(i.pending) == 0 {
			if i.match == nil {
				i.match = newAvatarMatch(i.owners, maps.Clone(i.cache))
			}
			match := i.match
			i.mu.Unlock()
			complete := match.advance(ctx, deadline, avatarMatchBatch)
			i.mu.Lock()
			defer i.mu.Unlock()
			if ctx.Err() != nil {
				return false, false
			}
			if generation != i.generation || !complete {
				return false, true
			}
			pairs := match.pairs
			slices.SortFunc(pairs, compareAvatarPairs)
			i.pairs, i.ready, i.match = slices.Compact(pairs), true, nil
			if len(i.pairs) > 0 {
				i.revision++
			}
			return len(i.pairs) > 0, false
		}
		if maxFiles == 0 {
			i.mu.Unlock()
			return false, true
		}
		hash := i.pending[0]
		i.mu.Unlock()
		result := avatarResult{unavailable: true}
		raw, err := i.load(ctx, hash, MaxSuggestionAvatarBytes)
		if err == nil && len(raw) <= MaxSuggestionAvatarBytes {
			digest := sha256.Sum256(raw)
			if hex.EncodeToString(digest[:]) == hash {
				result.unavailable = false
				result.fingerprint, result.valid = fingerprintAvatar(raw)
			}
		}
		if ctx.Err() != nil {
			return false, false
		}
		i.mu.Lock()
		if at, needed := slices.BinarySearch(i.pending, hash); needed {
			i.cache[hash] = result
			if at == 0 {
				i.pending = i.pending[1:]
			} else {
				i.pending = slices.Delete(i.pending, at, at+1)
			}
		}
		i.mu.Unlock()
		maxFiles--
	}
}

// avatarSources remembers up to two distinct owners. More makes the entire family shared.
type avatarSources struct {
	owners [2]int64
	shared bool
}

func (s *avatarSources) add(person int64) {
	if person == 0 {
		return
	}
	for j, owner := range s.owners {
		if owner == 0 || owner == person {
			s.owners[j] = person
			return
		}
	}
	s.shared = true
}

func (s *avatarSources) merge(t avatarSources) {
	s.shared = s.shared || t.shared
	for _, person := range t.owners {
		s.add(person)
	}
}

// avatarMatch is the resumable search for one immutable roster. Equal fingerprints are
// contracted up front. The connected components of close fingerprints are the photo families.
type avatarMatch struct {
	owners            []avatarOwner
	cache             map[string]avatarResult
	ownerIndex        int
	lastHash          string
	lastFP            int
	exact             map[avatarFingerprint]int
	fingerprints      []avatarFingerprint
	sources           []avatarSources
	parent            []int
	size              []int
	current, previous int
	finish            int
	pairs             [][2]int64
}

func newAvatarMatch(owners []avatarOwner, cache map[string]avatarResult) *avatarMatch {
	return &avatarMatch{owners: owners, cache: cache, exact: make(map[avatarFingerprint]int)}
}

func (m *avatarMatch) addOwner(owner avatarOwner) {
	if owner.hash != m.lastHash {
		m.lastHash, m.lastFP = owner.hash, -1
		if result := m.cache[owner.hash]; result.valid {
			fp := result.fingerprint
			j, found := m.exact[fp]
			if !found {
				j = len(m.fingerprints)
				m.exact[fp] = j
				m.fingerprints = append(m.fingerprints, fp)
				m.sources = append(m.sources, avatarSources{})
				m.parent = append(m.parent, j)
				m.size = append(m.size, 1)
			}
			m.lastFP = j
		}
	}
	if m.lastFP >= 0 {
		m.sources[m.lastFP].add(owner.person)
	}
}

func (m *avatarMatch) root(j int) int {
	for m.parent[j] != j {
		m.parent[j] = m.parent[m.parent[j]]
		j = m.parent[j]
	}
	return j
}

func (m *avatarMatch) consider(j, k int) {
	// Identical parents already guarantee a shared family. Most other pairs
	// are rejected by the hash distances before either root walk.
	if m.parent[j] == m.parent[k] || !closeAvatar(m.fingerprints[j], m.fingerprints[k]) {
		return
	}
	a, b := m.root(j), m.root(k)
	if a == b {
		return
	}
	if m.size[a] < m.size[b] {
		a, b = b, a
	}
	m.parent[b] = a
	m.size[a] += m.size[b]
	m.sources[a].merge(m.sources[b])
}

// The wall-clock budget remains the primary limit. This cap also makes large
// background scans yield even on fast devices.
const avatarMatchBatch = 8 << 20

// advance resumes within rows of the triangular pair scan. It visits each pair
// once without storing buckets or a pair matrix.
func (m *avatarMatch) advance(ctx context.Context, deadline time.Time, steps int) bool {
	ticks := 0
	paused := func() bool {
		ticks++
		return ticks > steps || ticks&255 == 1 && (ctx.Err() != nil || !time.Now().Before(deadline))
	}
	for m.ownerIndex < len(m.owners) {
		if paused() {
			return false
		}
		m.addOwner(m.owners[m.ownerIndex])
		m.ownerIndex++
	}
	m.owners, m.cache, m.exact = nil, nil, nil
	for m.current < len(m.fingerprints) {
		for m.previous < m.current {
			if paused() {
				return false
			}
			m.consider(m.current, m.previous)
			m.previous++
		}
		m.current++
		m.previous = 0
	}
	for m.finish < len(m.fingerprints) {
		if paused() {
			return false
		}
		j := m.finish
		m.finish++
		if m.parent[j] == j && !m.sources[j].shared {
			a, b := m.sources[j].owners[0], m.sources[j].owners[1]
			if b != 0 {
				m.pairs = append(m.pairs, [2]int64{min(a, b), max(a, b)})
			}
		}
	}
	return true
}

func compareAvatarPairs(a, b [2]int64) int {
	if a[0] != b[0] {
		if a[0] < b[0] {
			return -1
		}
		return 1
	}
	if a[1] < b[1] {
		return -1
	}
	if a[1] > b[1] {
		return 1
	}
	return 0
}

func sortedAvatarOwners(in []avatarOwner) []avatarOwner {
	slices.SortFunc(in, func(a, b avatarOwner) int {
		if c := cmp.Compare(a.hash, b.hash); c != 0 {
			return c
		}
		return cmp.Compare(a.person, b.person)
	})
	return slices.Compact(in)
}
