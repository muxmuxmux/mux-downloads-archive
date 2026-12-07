package exports

import (
	"bytes"
	"compress/flate"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"strconv"
	"strings"
)

const (
	rangeGap        = 64 << 10
	rangeGroupMax   = 4 << 20
	maxCentral      = 128 << 20
	localSlack      = 256
	sigLocal        = 0x04034b50
	sigCentral      = 0x02014b50
	sigEnd          = 0x06054b50
	sigZip64End     = 0x06064b50
	sigZip64Locator = 0x07064b50
)

var ErrNoRanges = errors.New("ranges unsupported")

// FetchRange retrieves the exact interval and the total object size from a checked range response.
type FetchRange func(ctx context.Context, offset, length int64) (data []byte, total int64, err error)

// ZipEntry is one validated central-directory member.
type ZipEntry struct {
	Name       string
	Flags      uint16
	Method     uint16
	CRC        uint32
	Compressed int64
	Size       int64
	Offset     int64
}

func (e ZipEntry) Directory() bool { return strings.HasSuffix(e.Name, "/") }

// ContentRange parses "bytes first-last/total".
func ContentRange(h string) (first, last, total int64, ok bool) {
	rest, found := strings.CutPrefix(h, "bytes ")
	if !found {
		return 0, 0, 0, false
	}
	span, size, found := strings.Cut(rest, "/")
	if !found {
		return 0, 0, 0, false
	}
	a, b, found := strings.Cut(span, "-")
	if !found {
		return 0, 0, 0, false
	}
	var err1, err2, err3 error
	first, err1 = strconv.ParseInt(a, 10, 64)
	last, err2 = strconv.ParseInt(b, 10, 64)
	total, err3 = strconv.ParseInt(size, 10, 64)
	return first, last, total, err1 == nil && err2 == nil && err3 == nil
}

// ReadZipDirectory reads a zip's central directory by ranges: the end record at the tail, the ZIP64
// end record when the part needs one (parts over 4 GB do), then the directory itself.
func ReadZipDirectory(ctx context.Context, fetch FetchRange, size int64) ([]ZipEntry, error) {
	tailLen := min(size, 22+65535+20)
	tail, _, err := fetch(ctx, size-tailLen, tailLen)
	if err != nil {
		return nil, err
	}
	end := -1
	for i := len(tail) - 22; i >= 0; i-- {
		if binary.LittleEndian.Uint32(tail[i:]) == sigEnd && i+22+int(binary.LittleEndian.Uint16(tail[i+20:])) == len(tail) {
			end = i
			break
		}
	}
	if end < 0 {
		return nil, fmt.Errorf("%w: no end record", ErrNoRanges)
	}
	rec := tail[end:]
	if binary.LittleEndian.Uint16(rec[4:]) != 0 || binary.LittleEndian.Uint16(rec[6:]) != 0 {
		return nil, fmt.Errorf("%w: a multi-disk zip", ErrNoRanges)
	}
	count := int64(binary.LittleEndian.Uint16(rec[10:]))
	cdSize := int64(binary.LittleEndian.Uint32(rec[12:]))
	cdOff := int64(binary.LittleEndian.Uint32(rec[16:]))
	if loc := end - 20; loc >= 0 && binary.LittleEndian.Uint32(tail[loc:]) == sigZip64Locator {
		at := int64(binary.LittleEndian.Uint64(tail[loc+8:]))
		if at < 0 || at > size-56 {
			return nil, fmt.Errorf("%w: a bad ZIP64 locator", ErrNoRanges)
		}
		var r64 []byte
		if base := size - tailLen; at >= base && at+56 <= size {
			r64 = tail[at-base : at-base+56]
		} else if r64, _, err = fetch(ctx, at, 56); err != nil {
			return nil, err
		}
		if binary.LittleEndian.Uint32(r64) != sigZip64End {
			return nil, fmt.Errorf("%w: a bad ZIP64 end record", ErrNoRanges)
		}
		count = int64(binary.LittleEndian.Uint64(r64[32:]))
		cdSize = int64(binary.LittleEndian.Uint64(r64[40:]))
		cdOff = int64(binary.LittleEndian.Uint64(r64[48:]))
	}
	if cdOff < 0 || cdSize <= 0 || cdOff > size-cdSize || cdSize > maxCentral || count <= 0 || count > cdSize/46 {
		return nil, fmt.Errorf("%w: an unexpected central directory", ErrNoRanges)
	}
	cd, _, err := fetch(ctx, cdOff, cdSize)
	if err != nil {
		return nil, err
	}
	entries, err := ParseZipDirectory(cd, count)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.Offset < 0 || e.Offset > cdOff-30 || e.Compressed < 0 || e.Compressed > cdOff-e.Offset-30 || e.Size < 0 {
			return nil, fmt.Errorf("%w: an entry outside the part", ErrNoRanges)
		}
	}
	return entries, nil
}

// ParseZipDirectory reads count central directory records, with their ZIP64 sizes and offsets.
func ParseZipDirectory(cd []byte, count int64) ([]ZipEntry, error) {
	out := make([]ZipEntry, 0, count)
	for i := int64(0); i < count; i++ {
		if len(cd) < 46 || binary.LittleEndian.Uint32(cd) != sigCentral {
			return nil, fmt.Errorf("%w: a bad central record", ErrNoRanges)
		}
		nameLen := int(binary.LittleEndian.Uint16(cd[28:]))
		extraLen := int(binary.LittleEndian.Uint16(cd[30:]))
		commentLen := int(binary.LittleEndian.Uint16(cd[32:]))
		if len(cd) < 46+nameLen+extraLen+commentLen {
			return nil, fmt.Errorf("%w: a short central record", ErrNoRanges)
		}
		e := ZipEntry{
			Name:       string(cd[46 : 46+nameLen]),
			Flags:      binary.LittleEndian.Uint16(cd[8:]),
			Method:     binary.LittleEndian.Uint16(cd[10:]),
			CRC:        binary.LittleEndian.Uint32(cd[16:]),
			Compressed: int64(binary.LittleEndian.Uint32(cd[20:])),
			Size:       int64(binary.LittleEndian.Uint32(cd[24:])),
			Offset:     int64(binary.LittleEndian.Uint32(cd[42:])),
		}
		if e.Compressed == 0xffffffff || e.Size == 0xffffffff || e.Offset == 0xffffffff {
			if !zip64Central(cd[46+nameLen:46+nameLen+extraLen], &e) {
				return nil, fmt.Errorf("%w: a missing ZIP64 field", ErrNoRanges)
			}
		}
		out = append(out, e)
		cd = cd[46+nameLen+extraLen+commentLen:]
	}
	return out, nil
}

// zip64Central fills a record's 0xffffffff fields from its ZIP64 extra field, in the order the
// format gives them: uncompressed size, compressed size, offset.
func zip64Central(extra []byte, e *ZipEntry) bool {
	for len(extra) >= 4 {
		id := binary.LittleEndian.Uint16(extra)
		n := int(binary.LittleEndian.Uint16(extra[2:]))
		extra = extra[4:]
		if n > len(extra) {
			return false
		}
		if id != 0x0001 {
			extra = extra[n:]
			continue
		}
		f := extra[:n]
		for _, v := range []*int64{&e.Size, &e.Compressed, &e.Offset} {
			if *v != 0xffffffff {
				continue
			}
			if len(f) < 8 {
				return false
			}
			*v, f = int64(binary.LittleEndian.Uint64(f)), f[8:]
		}
		return true
	}
	return false
}

// Span is one request covering one or more nearby sidecars.
type Span struct{ Start, End int64 }

// PlanZipRanges merges the sidecars' spans into requests: two sidecars less than rangeGap apart share
// one, up to rangeGroupMax. entries are in offset order; each span ends at the next entry's start
// or covers the header, a slack for its extra field and the data.
func PlanZipRanges(entries []ZipEntry, from, size int64, wants func(ZipEntry) bool) (groups []Span, groupOf map[int]int) {
	groupOf = map[int]int{}
	for i, e := range entries {
		if !wants(e) || e.Offset < from {
			continue
		}
		end := e.Offset + 30 + int64(len(e.Name)) + localSlack + e.Compressed
		if i+1 < len(entries) && entries[i+1].Offset > e.Offset {
			end = min(end, entries[i+1].Offset)
		}
		end = min(end, size)
		if n := len(groups); n > 0 && e.Offset-groups[n-1].End < rangeGap && end-groups[n-1].Start <= rangeGroupMax {
			groups[n-1].End = max(groups[n-1].End, end)
		} else {
			groups = append(groups, Span{e.Offset, end})
		}
		groupOf[i] = len(groups) - 1
	}
	return groups, groupOf
}

// ReadZipEntry reads one entry's bytes out of its group's, fetching the rest when its local extra
// field was longer than planned, and inflates and checks them.
func ReadZipEntry(ctx context.Context, fetch FetchRange, e ZipEntry, g Span, buf []byte, limit int64) ([]byte, error) {
	if e.Size < 0 || e.Size > limit || e.Compressed < 0 || e.Compressed > limit+(64<<10) || e.Flags&1 != 0 {
		return nil, fmt.Errorf("%w: unsupported entry", ErrNoRanges)
	}
	at := e.Offset - g.Start
	if at < 0 || at+30 > int64(len(buf)) || binary.LittleEndian.Uint32(buf[at:]) != sigLocal {
		return nil, fmt.Errorf("%w: a bad local header", ErrNoRanges)
	}
	head := 30 + int64(binary.LittleEndian.Uint16(buf[at+26:])) + int64(binary.LittleEndian.Uint16(buf[at+28:]))
	var raw []byte
	if at+head+e.Compressed <= int64(len(buf)) {
		raw = buf[at+head : at+head+e.Compressed]
	} else {
		var err error
		if raw, _, err = fetch(ctx, e.Offset+head, e.Compressed); err != nil {
			return nil, err
		}
	}
	var data []byte
	switch e.Method {
	case 0:
		data = raw
	case 8:
		fr := flate.NewReader(bytes.NewReader(raw))
		var err error
		data, err = io.ReadAll(io.LimitReader(fr, limit+1))
		fr.Close()
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrNoRanges, err)
		}
	default:
		return nil, fmt.Errorf("%w: method %d", ErrNoRanges, e.Method)
	}
	if int64(len(data)) != e.Size || crc32.ChecksumIEEE(data) != e.CRC {
		return nil, fmt.Errorf("%w: a sidecar's checksum differs", ErrNoRanges)
	}
	return data, nil
}
