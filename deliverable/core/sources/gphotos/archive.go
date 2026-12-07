package gphotos

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/flate"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"strings"
)

// Visitor gets an archive's entries (google-photos.md "Streaming"): the bytes of each JSON entry,
// and only the path and size of everything else.
type Visitor struct {
	JSON  func(path string, data []byte) error
	Media func(path string, size int64)
	// Boundary, when set, gets the stream offset of each zip entry's local header as it starts, the
	// points a zip download can resume from (google-photos.md "Surviving a restart"). A tgz has none.
	Boundary func(offset int64)
}

// ErrNotStreamable is a zip entry that cannot be read without the central directory.
var ErrNotStreamable = errors.New("This zip can't be read as a stream; download it in a browser and use the watched folder, or switch the export to .tgz")

// ErrNotArchive is a stream that is neither gzip nor zip, such as a sign-in page.
var ErrNotArchive = errors.New("This file isn't a Takeout zip or tgz")

// ErrUnreadable is a file that could not be read; the error says why.
var ErrUnreadable = errors.New("The file couldn't be read")

// Format names.
const (
	FormatTgz = "tgz"
	FormatZip = "zip"
)

// Sniff reports the format of a stream by its first bytes.
func Sniff(head []byte) string {
	switch {
	case len(head) >= 2 && head[0] == 0x1f && head[1] == 0x8b:
		return FormatTgz
	case len(head) >= 4 && bytes.Equal(head[:4], []byte("PK\x03\x04")):
		return FormatZip
	}
	return ""
}

// ReadStream reads a .tgz or .zip archive front to back, whichever it is.
func ReadStream(r io.Reader, v Visitor) error {
	cr := &countingReader{r: r}
	br := bufio.NewReaderSize(cr, 64<<10)
	head, _ := br.Peek(4)
	switch Sniff(head) {
	case FormatTgz:
		return ReadTgz(br, v)
	case FormatZip:
		return readZipStream(br, v, func() int64 { return cr.n.Load() - int64(br.Buffered()) })
	}
	return ErrNotArchive
}

// ReadTgz reads a gzip-compressed tar stream. Media entries pass through the reader and are
// dropped; only JSON entries of at most maxSidecar bytes are read whole.
func ReadTgz(r io.Reader, v Visitor) error {
	zr, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	defer zr.Close()
	tr := tar.NewReader(zr)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeRegA {
			continue
		}
		if err = visit(v, h.Name, h.Size, tr); err != nil {
			return err
		}
	}
}

// visit hands one entry to the visitor: a JSON entry's bytes, or a media entry's path and size.
func visit(v Visitor, name string, size int64, body io.Reader) error {
	if IsJSON(name) && size <= maxSidecar {
		data, err := io.ReadAll(io.LimitReader(body, maxSidecar+1))
		if err != nil {
			return err
		}
		if len(data) > maxSidecar || v.JSON == nil {
			return nil
		}
		return v.JSON(name, data)
	}
	if v.Media != nil && !strings.HasSuffix(name, "/") {
		v.Media(name, size)
	}
	return nil
}

// ReadZipAt reads a zip file through its central directory: only the JSON entries are opened, so
// media bytes are never read. progress, when set, gets the entries done and the total.
func ReadZipAt(ra io.ReaderAt, size int64, v Visitor, progress func(done, total int)) error {
	zr, err := zip.NewReader(ra, size)
	if err != nil {
		return err
	}
	for i, f := range zr.File {
		if progress != nil && i%200 == 0 {
			progress(i, len(zr.File))
		}
		if f.FileInfo().IsDir() {
			continue
		}
		if !IsJSON(f.Name) || f.UncompressedSize64 > maxSidecar {
			if v.Media != nil {
				v.Media(f.Name, int64(f.UncompressedSize64))
			}
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		err = visit(v, f.Name, int64(f.UncompressedSize64), rc)
		rc.Close()
		if err != nil {
			return err
		}
	}
	if progress != nil {
		progress(len(zr.File), len(zr.File))
	}
	return nil
}

const (
	sigLocal      = 0x04034b50
	sigCentral    = 0x02014b50
	sigEnd        = 0x06054b50
	sigDescriptor = 0x08074b50
	sigZip64End   = 0x06064b50
	flagDesc      = 0x8
)

// readZipStream reads a zip by its local file headers, for a download that cannot seek. An entry
// with its sizes in the header is skipped by its size; one with a data descriptor is read through
// (inflated, or scanned for its descriptor when stored).
func readZipStream(br *bufio.Reader, v Visitor, pos func() int64) error {
	var hdr [26]byte
	for {
		if v.Boundary != nil && pos != nil {
			v.Boundary(pos())
		}
		var sig uint32
		if err := binary.Read(br, binary.LittleEndian, &sig); err != nil {
			if err == io.EOF {
				return io.ErrUnexpectedEOF
			}
			return err
		}
		switch sig {
		case sigCentral, sigEnd, sigZip64End:
			// The central directory follows the last entry; everything after it is skipped.
			return nil
		case sigLocal:
		default:
			return fmt.Errorf("zip: unexpected record %08x", sig)
		}
		if _, err := io.ReadFull(br, hdr[:]); err != nil {
			return err
		}
		flags := binary.LittleEndian.Uint16(hdr[2:])
		method := binary.LittleEndian.Uint16(hdr[4:])
		csize := uint64(binary.LittleEndian.Uint32(hdr[14:]))
		usize := uint64(binary.LittleEndian.Uint32(hdr[18:]))
		nameLen := int(binary.LittleEndian.Uint16(hdr[22:]))
		extraLen := int(binary.LittleEndian.Uint16(hdr[24:]))
		buf := make([]byte, nameLen+extraLen)
		if _, err := io.ReadFull(br, buf); err != nil {
			return err
		}
		name := string(buf[:nameLen])
		zip64 := false
		if extra := buf[nameLen:]; csize == 0xffffffff || usize == 0xffffffff {
			if u, c, ok := zip64Sizes(extra, usize == 0xffffffff, csize == 0xffffffff); ok {
				usize, csize, zip64 = u, c, true
			}
		}
		if method != zip.Store && method != zip.Deflate {
			return fmt.Errorf("zip: unsupported method %d", method)
		}
		desc := flags&flagDesc != 0
		want := IsJSON(name) && !strings.HasSuffix(name, "/")
		if !desc {
			body := io.LimitReader(br, int64(csize))
			if want && usize <= maxSidecar {
				var r io.Reader = body
				var fr io.ReadCloser
				if method == zip.Deflate {
					fr = flate.NewReader(body)
					r = fr
				}
				err := visit(v, name, int64(usize), r)
				if fr != nil {
					fr.Close()
				}
				if err != nil {
					return err
				}
			} else if !strings.HasSuffix(name, "/") && v.Media != nil {
				v.Media(name, int64(usize))
			}
			if _, err := io.Copy(io.Discard, body); err != nil {
				return err
			}
			continue
		}
		// A data descriptor: the sizes come after the data.
		var size int64
		var data []byte
		if method == zip.Deflate {
			// flate reads exactly to the end of the deflate stream from a ByteReader.
			fr := flate.NewReader(br)
			cw := &capWriter{max: maxSidecar, keep: want}
			n, err := io.Copy(cw, fr)
			fr.Close()
			if err != nil {
				return err
			}
			size, data = n, cw.buf
			if err = skipDescriptor(br, zip64); err != nil {
				return err
			}
		} else {
			n, kept, err := scanStored(br, want)
			if err != nil {
				return err
			}
			size, data = n, kept
		}
		if want && size <= maxSidecar {
			if v.JSON != nil {
				if err := v.JSON(name, data); err != nil {
					return err
				}
			}
		} else if v.Media != nil && !strings.HasSuffix(name, "/") {
			v.Media(name, size)
		}
	}
}

// zip64Sizes reads the ZIP64 extra field of a local header.
func zip64Sizes(extra []byte, needU, needC bool) (usize, csize uint64, ok bool) {
	for len(extra) >= 4 {
		id := binary.LittleEndian.Uint16(extra)
		n := int(binary.LittleEndian.Uint16(extra[2:]))
		extra = extra[4:]
		if n > len(extra) {
			return 0, 0, false
		}
		if id == 0x0001 {
			f := extra[:n]
			if needU && len(f) >= 8 {
				usize, f = binary.LittleEndian.Uint64(f), f[8:]
			}
			if needC && len(f) >= 8 {
				csize = binary.LittleEndian.Uint64(f)
			}
			return usize, csize, true
		}
		extra = extra[n:]
	}
	return 0, 0, false
}

// skipDescriptor reads a data descriptor: an optional signature, the CRC and the two sizes.
func skipDescriptor(br *bufio.Reader, zip64 bool) error {
	head, err := br.Peek(4)
	if err != nil {
		return err
	}
	if binary.LittleEndian.Uint32(head) == sigDescriptor {
		_, _ = br.Discard(4)
	}
	n := 12
	if zip64 {
		n = 20
	}
	_, err = br.Discard(n)
	return err
}

// scanStored reads a stored entry of unknown length up to its data descriptor: a descriptor
// signature followed by the CRC and the lengths of exactly the bytes read so far.
func scanStored(br *bufio.Reader, keep bool) (int64, []byte, error) {
	h := crc32.NewIEEE()
	var n int64
	var kept []byte
	var one [1]byte
	for {
		head, err := br.Peek(16)
		if err != nil && len(head) < 16 {
			return 0, nil, ErrNotStreamable
		}
		if binary.LittleEndian.Uint32(head) == sigDescriptor &&
			binary.LittleEndian.Uint32(head[4:]) == h.Sum32() &&
			int64(binary.LittleEndian.Uint32(head[8:])) == n&0xffffffff {
			_, _ = br.Discard(16)
			return n, kept, nil
		}
		b, _ := br.ReadByte()
		one[0] = b
		h.Write(one[:])
		n++
		if keep && n <= maxSidecar {
			kept = append(kept, b)
		}
	}
}

// capWriter keeps at most max bytes of what is written, and only when keep is set.
type capWriter struct {
	max  int
	keep bool
	buf  []byte
}

func (w *capWriter) Write(p []byte) (int, error) {
	if w.keep && len(w.buf) < w.max {
		room := w.max - len(w.buf)
		w.buf = append(w.buf, p[:min(room, len(p))]...)
	}
	return len(p), nil
}
