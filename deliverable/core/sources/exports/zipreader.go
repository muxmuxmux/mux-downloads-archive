package exports

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"strings"
)

const zipReadBlock = 256 << 10
const zipReadBudget = 256 << 20
const zipMaxObject = 1 << 40

var ErrArchiveTransport = errors.New("The provider could not deliver the export")
var ErrArchiveUnavailable = errors.New("The provider archive is no longer available")

// ZipRangeReader is an io.ReaderAt and io.ReadSeeker over a single provider ZIP.
// It caches one small range; verified delivery may use a bounded, unlinked private spool.
type ZipRangeReader struct {
	ctx            context.Context
	client         *http.Client
	location       string
	headers        http.Header
	start, size    int64
	position       int64
	bytes          int64
	etag           string
	modified       string
	buffer         []byte
	wholeDir       string
	whole          *os.File
	wholeUnknown   bool
	signInRequired bool
}

func OpenZipRanges(ctx context.Context, client *http.Client, location string, headers http.Header) (*ZipRangeReader, error) {
	return openZipRanges(ctx, client, location, headers, "")
}

// OpenZipDelivery permits an initial whole response within the existing ZIP byte budget.
// Callers must first verify the exact Instagram file delivery and private temporary directory.
func OpenZipDelivery(ctx context.Context, client *http.Client, location string, headers http.Header, dir string) (*ZipRangeReader, error) {
	return openZipRanges(ctx, client, location, headers, dir)
}

func openZipRanges(ctx context.Context, client *http.Client, location string, headers http.Header, dir string) (*ZipRangeReader, error) {
	reader := &ZipRangeReader{ctx: ctx, client: client, location: location, headers: headers, wholeDir: dir}
	if err := reader.load(0); err != nil {
		return nil, err
	}
	return reader, nil
}

func (r *ZipRangeReader) load(offset int64) (failure error) {
	defer func() {
		if errors.Is(failure, ErrSignIn) {
			r.signInRequired = true
		}
	}()
	end := offset + zipReadBlock - 1
	if r.size > 0 {
		end = min(end, r.size-1)
	}
	req, err := http.NewRequestWithContext(r.ctx, http.MethodGet, r.location, nil)
	if err != nil {
		return ErrArchiveTransport
	}
	req.Header = r.headers.Clone()
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", offset, end))
	req.Header.Set("Accept-Encoding", "identity")
	if r.etag != "" {
		req.Header.Set("If-Range", r.etag)
	} else if r.modified != "" {
		req.Header.Set("If-Range", r.modified)
	}
	response, err := r.client.Do(req)
	if err != nil {
		for _, issue := range []error{ErrUntrustedURL, ErrSignIn} {
			if errors.Is(err, issue) {
				return issue
			}
		}
		return ErrArchiveTransport
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK:
		return r.loadWhole(response, offset)
	case http.StatusUnauthorized:
		return rangeFailure("http_auth", ErrSignIn)
	case http.StatusNotFound, http.StatusGone:
		return rangeFailure("http_unavailable", ErrArchiveUnavailable)
	case http.StatusPartialContent:
	default:
		return rangeFailure("http_status", ErrArchiveTransport)
	}
	first, last, total, ok := ContentRange(response.Header.Get("Content-Range"))
	encoded := response.Header.Get("Content-Encoding")
	etag, modified := response.Header.Get("ETag"), response.Header.Get("Last-Modified")
	if !ok {
		return rangeFailure("content_range", ErrNoRanges)
	}
	if total < 22 || total > zipMaxObject {
		return rangeFailure("total", ErrNoRanges)
	}
	if first != offset || last < first || last != min(end, total-1) {
		return rangeFailure("interval", ErrNoRanges)
	}
	if encoded != "" && encoded != "identity" {
		return rangeFailure("encoding", ErrNoRanges)
	}
	if r.size > 0 && (total != r.size || etag != r.etag || modified != r.modified) {
		return rangeFailure("changed", ErrNoRanges)
	}

	length := last - first + 1
	if length > zipReadBudget-r.bytes {
		return rangeFailure("budget", ErrArchiveTransport)
	}
	buf, err := io.ReadAll(io.LimitReader(response.Body, length+1))
	if err != nil || int64(len(buf)) != length {
		return rangeFailure("body", ErrArchiveTransport)
	}
	r.bytes += length
	r.buffer, r.size, r.start, r.etag, r.modified = buf, total, offset, etag, modified
	reportProgress(r.ctx)
	return nil
}

func (r *ZipRangeReader) ReadAt(p []byte, position int64) (n int, err error) {
	if r.whole != nil {
		return r.whole.ReadAt(p, position)
	}
	if position < 0 {
		return 0, ErrNoRanges
	}
	for len(p) != 0 {
		if position >= r.size {
			return n, io.EOF
		}
		if position < r.start || position >= r.start+int64(len(r.buffer)) {
			if err = r.load(position / zipReadBlock * zipReadBlock); err != nil {
				return n, err
			}
		}
		copied := copy(p, r.buffer[position-r.start:])
		n += copied
		position += int64(copied)
		p = p[copied:]
	}
	return n, nil
}

func (r *ZipRangeReader) Read(p []byte) (int, error) {
	n, err := r.ReadAt(p, r.position)
	r.position += int64(n)
	return n, err
}

func (r *ZipRangeReader) Seek(offset int64, whence int) (int64, error) {
	var base int64
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		base = r.position
	case io.SeekEnd:
		base = r.size
	default:
		return 0, ErrNoRanges
	}
	if offset < -base || offset > r.size-base {
		return 0, ErrNoRanges
	}
	r.position = base + offset
	return r.position, nil
}

// RangeFailureReason returns only a fixed implementation-owned diagnostic, never provider data.
func RangeFailureReason(err error) string {
	var e *zipRangeFailure
	if errors.As(err, &e) {
		return e.reason
	}
	return "other"
}

type zipRangeFailure struct {
	reason                          string
	cause                           error
	zipStage, prefix, stream, media string
	html                            HTMLDeliveryClasses
}

func (e *zipRangeFailure) Error() string { return e.cause.Error() }
func (e *zipRangeFailure) Unwrap() error { return e.cause }
func rangeFailure(reason string, cause error) error {
	return &zipRangeFailure{reason: reason, cause: cause}
}

func (r *ZipRangeReader) loadWhole(response *http.Response, offset int64) (failure error) {
	stage, prefix := "not_checked", "not_checked"
	var htmlClasses HTMLDeliveryClasses
	defer func() {
		var detail *zipRangeFailure
		if errors.As(failure, &detail) {
			detail.zipStage = stage
			detail.prefix = prefix
			detail.stream = zipStreamClass(response)
			detail.media = zipMediaClass(response.Header.Get("Content-Type"))
			detail.html = htmlClasses
		}
	}()

	if r.wholeDir == "" || offset != 0 || r.size != 0 {
		if r.wholeDir != "" && zipMediaClass(response.Header.Get("Content-Type")) == "html" {
			sample, _ := io.ReadAll(io.LimitReader(response.Body, 512))
			if zipPrefixClass(sample) == "html_like" {
				stage, prefix = "signature", "html_like"
				htmlClasses = classifyHTMLDelivery(response, sample)
				if htmlClasses.RequiresSignIn() {
					return rangeFailure("zip", ErrSignIn)
				}
			}
		}
		return rangeFailure("full_response", ErrNoRanges)
	}
	length := response.ContentLength
	unknown := length < 0
	for _, encoding := range response.TransferEncoding {
		if encoding != "chunked" || !unknown {
			return rangeFailure("encoding", ErrNoRanges)
		}
	}
	if length > zipReadBudget {
		return rangeFailure("full_oversize", ErrNoRanges)
	}
	if response.Header.Get("Content-Range") != "" {
		return rangeFailure("content_range", ErrNoRanges)
	}
	if encoding := response.Header.Get("Content-Encoding"); encoding != "" && encoding != "identity" {
		return rangeFailure("encoding", ErrNoRanges)
	}
	f, err := os.CreateTemp(r.wholeDir, "provider-zip-*")
	if err != nil {
		return rangeFailure("storage", ErrArchiveTransport)
	}
	// Android and macOS retain the open private descriptor after unlink; even process death
	// cannot leave a named archive behind. Never publish a temporary provider archive.
	if err = os.Remove(f.Name()); err != nil {
		f.Close()
		os.Remove(f.Name())
		return rangeFailure("storage", ErrArchiveTransport)
	}
	accepted := false
	defer func() {
		if !accepted {
			f.Close()
		}
	}()
	stage = "signature"
	var signature [4]byte
	if _, err = io.ReadFull(response.Body, signature[:]); err != nil {
		prefix = "short"
		return rangeFailure("body", ErrArchiveTransport)
	}
	if magic := binary.LittleEndian.Uint32(signature[:]); magic != sigLocal && magic != sigEnd {
		// Only this bounded prefix exists transiently in memory; never return or persist it.
		rest, _ := io.ReadAll(io.LimitReader(response.Body, 508))
		sample := append(signature[:], rest...)
		prefix = zipPrefixClass(sample)
		if prefix == "html_like" {
			htmlClasses = classifyHTMLDelivery(response, sample)
		}
		return rangeFailure("zip", ErrNoRanges)
	}
	prefix = "zip_signature"
	if !unknown && length < 22 {
		return rangeFailure("full_too_short", ErrNoRanges)
	}
	if _, err = f.Write(signature[:]); err != nil {
		return rangeFailure("storage", ErrArchiveTransport)
	}
	limit := length
	if unknown {
		limit = zipReadBudget
	}
	n, err := io.Copy(f, io.LimitReader(progressReader{r.ctx, response.Body}, limit-4+1))
	if r.ctx.Err() != nil {
		return rangeFailure("cancelled", ErrArchiveTransport)
	}
	if err != nil {
		if unknown {
			if errors.Is(err, io.ErrUnexpectedEOF) {
				return rangeFailure("full_truncated", ErrArchiveTransport)
			}
			return rangeFailure("full_stream_error", ErrArchiveTransport)
		}
		return rangeFailure("body", ErrArchiveTransport)
	}
	if unknown {
		if n+4 > zipReadBudget {
			return rangeFailure("full_overflow", ErrNoRanges)
		}
		length = n + 4
	} else if n+4 != length {
		return rangeFailure("body", ErrArchiveTransport)
	}
	if err = r.ctx.Err(); err != nil {
		return rangeFailure("cancelled", ErrArchiveTransport)
	}
	stage = "structure"
	if _, err = zip.NewReader(f, length); err != nil {
		return rangeFailure("zip", ErrNoRanges)
	}
	r.whole = f
	r.wholeUnknown = unknown
	r.size = length
	r.bytes = length
	accepted = true
	return nil
}

// SignInRequired reports whether a later range hit a sign-in gate, even when ZIP parsing wraps the error.
func (r *ZipRangeReader) SignInRequired() bool { return r.signInRequired }

// Close releases a private whole-response spool, if one was required.
func (r *ZipRangeReader) Close() error {
	if r.whole != nil {
		return r.whole.Close()
	}
	return nil
}

// TransferMode reports a fixed transport category without provider metadata.
func (r *ZipRangeReader) TransferMode() string {
	if r.whole == nil {
		return "ranges"
	}
	if r.wholeUnknown {
		return "whole_stream"
	}
	return "whole_known"
}

// ZipFailureClasses exposes fixed categories only. Unrecognized errors never expose text.
func ZipFailureClasses(err error) (stage, prefix, stream, media string) {
	var e *zipRangeFailure
	if errors.As(err, &e) && e.zipStage != "" {
		return e.zipStage, e.prefix, e.stream, e.media
	}
	return "not_checked", "not_checked", "not_checked", "not_checked"
}
func zipPrefixClass(data []byte) string {
	text := strings.ToLower(string(bytes.TrimSpace(data)))
	text = strings.TrimPrefix(text, "\ufeff")
	if strings.HasPrefix(text, "for (;;);") {
		text = strings.TrimSpace(strings.TrimPrefix(text, "for (;;);"))
	}
	if strings.HasPrefix(text, "{") || strings.HasPrefix(text, "[") {
		return "json_like"
	}
	if hasHTMLPrefix(text) {
		return "html_like"
	}
	return "other"
}
func zipStreamClass(r *http.Response) string {
	if r.ContentLength >= 0 {
		return "known_length"
	}
	if r.ProtoMajor == 2 {
		return "http2_unknown"
	}
	if len(r.TransferEncoding) == 1 && r.TransferEncoding[0] == "chunked" {
		return "http1_chunked"
	}
	return "unknown_length"
}
func zipMediaClass(value string) string {
	if value == "" {
		return "absent"
	}
	kind, _, err := mime.ParseMediaType(value)
	if err != nil {
		return "other"
	}
	switch strings.ToLower(kind) {
	case "application/zip", "application/x-zip-compressed":
		return "zip"
	case "text/html", "application/xhtml+xml":
		return "html"
	case "application/json", "text/json":
		return "json"
	default:
		return "other"
	}
}
