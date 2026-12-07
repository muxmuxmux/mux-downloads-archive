package bitchat

import (
	"container/list"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"io"
)

// DefaultFragmentSize is the chunk of a frame each fragment carries.
const DefaultFragmentSize = 469

// Fragmenter limits (bitchat.md "Protocol").
const (
	maxAssemblies   = 128
	assemblyTimeout = 30_000 // ms
	maxAssemblyData = 1 << 20
)

// SplitFrame cuts an encoded frame into fragment packets that keep the original's sender, recipient,
// timestamp, TTL and route. chunk ≤ 0 means DefaultFragmentSize.
func SplitFrame(orig *Packet, frame []byte, chunk int, rnd io.Reader) ([]*Packet, error) {
	if chunk <= 0 {
		chunk = DefaultFragmentSize
	}
	chunk = max(chunk, 64)
	var f Fragment
	if _, err := io.ReadFull(rnd, f.ID[:]); err != nil {
		return nil, err
	}
	total := (len(frame) + chunk - 1) / chunk
	if total > 0xFFFF {
		return nil, errMalformed
	}
	version := uint8(1)
	if len(orig.Route) > 0 {
		version = 2
	}
	out := make([]*Packet, 0, total)
	for i := 0; i < total; i++ {
		end := min((i+1)*chunk, len(frame))
		f.Index, f.Total, f.OriginalType, f.Data = uint16(i), uint16(total), orig.Type, frame[i*chunk:end]
		out = append(out, &Packet{Version: version, Type: TypeFragment, TTL: orig.TTL, Timestamp: orig.Timestamp,
			Sender: orig.Sender, Recipient: orig.Recipient, Route: orig.Route, IsRSR: orig.IsRSR, Payload: f.Encode()})
	}
	return out, nil
}

type assembly struct {
	parts    map[uint16][]byte
	total    uint16
	origType uint8
	size     int
	started  int64
}

// reassembler collects fragments per sender and fragment ID.
type reassembler struct {
	m map[string]*assembly
}

func newReassembler() *reassembler { return &reassembler{m: map[string]*assembly{}} }

// add stores a fragment and returns the whole frame once every piece arrived.
func (r *reassembler) add(sender PeerID, f *Fragment, now int64) []byte {
	r.expire(now)
	key := sender.String() + hex.EncodeToString(f.ID[:])
	a := r.m[key]
	if a == nil {
		if len(r.m) >= maxAssemblies {
			r.dropOldest()
		}
		a = &assembly{parts: map[uint16][]byte{}, total: f.Total, origType: f.OriginalType, started: now}
		r.m[key] = a
	}
	if a.total != f.Total || a.origType != f.OriginalType {
		delete(r.m, key)
		return nil
	}
	if _, dup := a.parts[f.Index]; dup {
		return nil
	}
	a.size += len(f.Data)
	if a.size > min(maxAssemblyData, MaxFrameBytes(f.OriginalType)) {
		delete(r.m, key)
		return nil
	}
	a.parts[f.Index] = f.Data
	if len(a.parts) < int(a.total) {
		return nil
	}
	delete(r.m, key)
	frame := make([]byte, 0, a.size)
	for i := uint16(0); i < a.total; i++ {
		frame = append(frame, a.parts[i]...)
	}
	return frame
}

func (r *reassembler) expire(now int64) {
	for k, a := range r.m {
		if now-a.started > assemblyTimeout {
			delete(r.m, k)
		}
	}
}

func (r *reassembler) dropOldest() {
	var oldest string
	var ts int64
	for k, a := range r.m {
		if oldest == "" || a.started < ts {
			oldest, ts = k, a.started
		}
	}
	delete(r.m, oldest)
}

// ---- deduplication ----

const (
	dedupCapacity = 1000
	dedupMaxAge   = 5 * 60_000 // ms
)

// packetKey identifies a packet across relays: sender, timestamp, type and a payload digest.
func packetKey(p *Packet) string {
	sum := sha256.Sum256(p.Payload)
	var b [IDSize + 8 + 1 + 16]byte
	copy(b[:], p.Sender[:])
	binary.BigEndian.PutUint64(b[IDSize:], p.Timestamp)
	b[IDSize+8] = p.Type
	copy(b[IDSize+9:], sum[:16])
	return string(b[:])
}

// seenSet is an LRU of packet keys with an age limit.
type seenSet struct {
	ll *list.List
	m  map[string]*list.Element
}

type seenEntry struct {
	key string
	at  int64
}

func newSeenSet() *seenSet { return &seenSet{ll: list.New(), m: map[string]*list.Element{}} }

// check reports whether key was seen within the age limit, and records it.
func (s *seenSet) check(key string, now int64) bool {
	for e := s.ll.Back(); e != nil; {
		ent := e.Value.(*seenEntry)
		if now-ent.at <= dedupMaxAge {
			break
		}
		prev := e.Prev()
		s.ll.Remove(e)
		delete(s.m, ent.key)
		e = prev
	}
	// Entries stay in arrival order, so the back is always the oldest.
	if _, ok := s.m[key]; ok {
		return true
	}
	s.m[key] = s.ll.PushFront(&seenEntry{key: key, at: now})
	if s.ll.Len() > dedupCapacity {
		e := s.ll.Back()
		s.ll.Remove(e)
		delete(s.m, e.Value.(*seenEntry).key)
	}
	return false
}
