package fileimport

import (
	"archive/zip"
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"io"
	"path"
	"strings"
	"time"

	"most/core/store"
)

type LinkedInArchive struct {
	Connections []Record
	History     map[string][]store.LinkedInArchiveEntry
	ContentHash string
	// SkippedRows counts malformed rows left out of otherwise readable sections.
	SkippedRows int
	// SkippedSections lists supported sections that could not be read, as fixed lowercase file names.
	SkippedSections []string
}

// ReadLinkedInArchive reads the supported sections before the account is updated.
func ReadLinkedInArchive(file io.ReadSeeker) (LinkedInArchive, error) {
	r := bufio.NewReader(file)
	magic, _ := r.Peek(4)
	if !bytes.Equal(magic, []byte("PK\x03\x04")) && !bytes.Equal(magic, []byte("PK\x05\x06")) {
		hash := sha256.New()
		connections, skipped, err := readDirectoryWith(io.TeeReader(r, hash), LinkedIn, nil)
		if err != nil {
			return LinkedInArchive{}, err
		}
		if len(connections) == 0 && skipped > 0 {
			return LinkedInArchive{}, fail(StageRows, FileConnections, ClassNoReadableRows, nil)
		}
		return LinkedInArchive{Connections: connections, SkippedRows: skipped, ContentHash: linkedInContentHash(map[string][]byte{
			FileConnections: hash.Sum(nil),
		})}, nil
	}
	ra, ok := file.(io.ReaderAt)
	if !ok {
		return LinkedInArchive{}, fail(StageOpen, "", ClassRead, nil)
	}
	size, err := file.Seek(0, io.SeekEnd)
	if err != nil {
		return LinkedInArchive{}, fail(StageOpen, "", ClassRead, err)
	}
	z, err := zip.NewReader(ra, size)
	if err != nil {
		return LinkedInArchive{}, fail(StageOpen, "", ClassNotZip, err)
	}
	sections := map[string]*zip.File{}
	for _, entry := range z.File {
		name := strings.ToLower(path.Base(entry.Name))
		if entry.FileInfo().IsDir() || (name != FileConnections && name != FileMessages && name != FileInvitations) {
			continue
		}
		if sections[name] != nil {
			return LinkedInArchive{}, fail(StageOpen, name, ClassDuplicate, nil)
		}
		sections[name] = entry
	}
	if len(sections) == 0 {
		return LinkedInArchive{}, fail(StageOpen, FileConnections, ClassNoSupported, nil)
	}
	// Each section is read independently. An unreadable section is skipped and keeps its earlier import.
	result := LinkedInArchive{History: make(map[string][]store.LinkedInArchiveEntry)}
	hashes := make(map[string][]byte)
	var first error
	for _, name := range []string{FileConnections, FileMessages, FileInvitations} {
		entry := sections[name]
		if entry == nil {
			continue
		}
		hash := sha256.New()
		if err := result.readSection(entry, name, hash); err != nil {
			// A transfer failure is not a content problem: fail so the same archive can be retried.
			if _, _, class := Classify(err); class == ClassRead {
				return LinkedInArchive{}, err
			}
			if first == nil {
				first = err
			}
			result.SkippedSections = append(result.SkippedSections, name)
			continue
		}
		hashes[name] = hash.Sum(nil)
	}
	if len(hashes) == 0 {
		return LinkedInArchive{}, first
	}
	result.ContentHash = linkedInContentHash(hashes)
	return result, nil
}

func linkedInContentHash(hashes map[string][]byte) string {
	hash := sha256.New()
	for _, name := range []string{FileConnections, FileMessages, FileInvitations} {
		if section, ok := hashes[name]; ok {
			io.WriteString(hash, name)
			hash.Write(section)
		}
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func (a *LinkedInArchive) readSection(file *zip.File, name string, hash io.Writer) error {
	r, err := file.Open()
	if err != nil {
		return fail(StageSection, name, ClassRead, err)
	}
	defer r.Close()
	content := io.TeeReader(r, hash)
	if name == FileConnections {
		connections, skipped, err := readDirectoryWith(content, LinkedIn, nil)
		if err != nil {
			return err
		}
		if len(connections) == 0 && skipped > 0 {
			return fail(StageRows, name, ClassNoReadableRows, nil)
		}
		a.Connections = connections
		a.SkippedRows += skipped
		return nil
	}
	const maxHistoryBytes = 128 << 20
	if file.UncompressedSize64 > maxHistoryBytes {
		return fail(StageSection, name, ClassTooLarge, nil)
	}
	input := &io.LimitedReader{R: content, N: maxHistoryBytes + 1}
	kind := store.LinkedInArchiveMessage
	if name == FileInvitations {
		kind = store.LinkedInArchiveInvitation
	}
	rows, skipped, err := readLinkedInHistory(input, kind, name)
	if input.N == 0 {
		return fail(StageSection, name, ClassTooLarge, nil)
	}
	if err != nil {
		return err
	}
	if len(rows) == 0 && skipped > 0 {
		return fail(StageRows, name, ClassNoReadableRows, nil)
	}
	a.History[kind] = rows
	a.SkippedRows += skipped
	return nil
}

// readLinkedInHistory skips and counts rows with a malformed record or unrecognized date.
func readLinkedInHistory(input io.Reader, kind, name string) ([]store.LinkedInArchiveEntry, int, error) {
	r := csv.NewReader(input)
	r.FieldsPerRecord = -1
	header, err := r.Read()
	if err != nil {
		return nil, 0, fail(StageSection, name, headerClass(err), err)
	}
	column := make(map[string]int, len(header))
	for i, name := range header {
		column[strings.ToLower(strings.TrimSpace(strings.TrimPrefix(name, "\ufeff")))] = i
	}
	required := []string{"conversation id", "date", "from", "to", "content"}
	if kind == store.LinkedInArchiveInvitation {
		required = []string{"sent at", "from", "to", "direction"}
	}
	for _, field := range required {
		if _, ok := column[field]; !ok {
			return nil, 0, fail(StageSection, name, ClassHeader, nil)
		}
	}
	out := []store.LinkedInArchiveEntry{}
	skipped := 0
	for {
		record, err := r.Read()
		if err == io.EOF {
			return out, skipped, nil
		}
		if rowErr := (*csv.ParseError)(nil); errors.As(err, &rowErr) {
			skipped++
			continue
		}
		if err != nil {
			return nil, 0, fail(StageRows, name, ClassRead, err)
		}
		get := func(name string) string {
			i, ok := column[name]
			if !ok || i >= len(record) {
				return ""
			}
			return strings.TrimSpace(record[i])
		}
		var row store.LinkedInArchiveEntry
		if kind == store.LinkedInArchiveMessage {
			switch strings.ToLower(get("is message draft")) {
			case "yes", "true", "1":
				continue
			}
			row = store.LinkedInArchiveEntry{
				Conversation: get("conversation id"), Title: get("conversation title"), Timestamp: linkedInTimestamp(get("date")),
				From: get("from"), To: get("to"), FromURL: get("sender profile url"), ToURL: get("recipient profile urls"),
				Subject: get("subject"), Text: get("content"),
			}
		} else {
			row = store.LinkedInArchiveEntry{
				Timestamp: linkedInTimestamp(get("sent at")), From: get("from"), To: get("to"), Direction: get("direction"),
				FromURL: get("inviterprofileurl"), ToURL: get("inviteeprofileurl"), Text: get("message"),
			}
		}
		if row.Timestamp == 0 {
			skipped++
			continue
		}
		out = append(out, row)
	}
}

func linkedInTimestamp(value string) int64 {
	for _, layout := range []string{
		"2006-01-02 15:04:05 MST", time.RFC3339, "2006-01-02 15:04:05 -0700",
		"2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02", "1/2/06, 3:04 PM", "1/2/2006, 3:04 PM",
		"1/2/06, 15:04", "1/2/2006, 15:04", "1/2/2006 3:04 PM", "1/2/2006",
		"Jan 2, 2006, 3:04 PM", "Jan 2, 2006", "2 Jan 2006"} {
		if t, err := time.Parse(layout, value); err == nil {
			return t.UnixMilli()
		}
	}
	return 0
}
