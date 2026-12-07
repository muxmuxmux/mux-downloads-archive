// Package fileimport reads the directory exports the user picks.
package fileimport

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/mail"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"most/core/store"
)

const (
	LinkedIn  = "linkedin_csv"
	Facebook  = "facebook_json"
	Instagram = "instagram_zip"

	LinkedInNetwork = "linkedin"
	FacebookNetwork = store.FacebookExportNetwork
)

// Record is one person in an export. Date is a calendar date without a time zone.
type Record struct {
	Key, Name, URL, Company, Position, Date   string
	Emails                                    []string
	Relation, Handle, FollowedOn, FollowingOn string
}

func NetworkOf(kind string) (network, relation string, err error) {
	switch kind {
	case LinkedIn:
		return LinkedInNetwork, "connection", nil
	case Facebook:
		return FacebookNetwork, "friend", nil
	case Instagram:
		return store.InstagramExportNetwork, "", nil
	default:
		return "", "", errors.New("Unknown file import")
	}
}

func ParseLinkedIn(data []byte) ([]Record, error) {
	records, _, err := readLinkedIn(bytes.NewReader(data))
	return records, err
}

// readLinkedIn skips and counts malformed rows so one row cannot discard the connections list.
func readLinkedIn(input io.Reader) ([]Record, int, error) {
	// Find the header after LinkedIn's Notes preamble without altering the CSV records.
	br := bufio.NewReader(input)
	for {
		line, err := br.ReadString('\n')
		line = strings.TrimPrefix(line, "\xef\xbb\xbf")
		if strings.HasPrefix(strings.TrimSpace(line), "First Name,") {
			br = bufio.NewReader(io.MultiReader(strings.NewReader(line), br))
			break
		}
		if err != nil {
			return nil, 0, fail(StageSection, FileConnections, headerClass(err), err)
		}
	}
	r := csv.NewReader(br)
	r.FieldsPerRecord = -1
	header, err := r.Read()
	if err != nil {
		return nil, 0, fail(StageSection, FileConnections, headerClass(err), err)
	}
	col := map[string]int{}
	for i, h := range header {
		col[strings.TrimSpace(h)] = i
	}
	if _, ok := col["Last Name"]; !ok {
		return nil, 0, fail(StageSection, FileConnections, ClassHeader, nil)
	}
	get := func(rec []string, name string) string {
		if i, ok := col[name]; ok && i < len(rec) {
			return strings.TrimSpace(rec[i])
		}
		return ""
	}
	out := []Record{}
	seen := map[string]int{}
	skipped := 0
	for {
		rec, err := r.Read()
		if err == io.EOF {
			return out, skipped, nil
		}
		if rowErr := (*csv.ParseError)(nil); errors.As(err, &rowErr) {
			skipped++
			continue
		}
		if err != nil {
			return nil, 0, fail(StageRows, FileConnections, ClassRead, err)
		}
		name := strings.TrimSpace(get(rec, "First Name") + " " + get(rec, "Last Name"))
		if name == "" {
			continue
		}
		row := Record{Name: name, URL: get(rec, "URL"), Company: get(rec, "Company"), Position: get(rec, "Position")}
		if email := get(rec, "Email Address"); email != "" {
			if addr, err := mail.ParseAddress(email); err == nil && addr.Address == email {
				row.Emails = []string{strings.ToLower(email)}
			}
		}
		if date := get(rec, "Connected On"); date != "" {
			for _, format := range []string{"2 Jan 2006", time.DateOnly} {
				if t, err := time.Parse(format, date); err == nil {
					row.Date = t.Format(time.DateOnly)
					break
				}
			}
		}
		if u, err := url.Parse(row.URL); err == nil && strings.HasPrefix(u.Path, "/in/") {
			row.Key = strings.ToLower(strings.Trim(u.Path[len("/in/"):], "/"))
		}
		if row.Key == "" {
			row.Key = "name/" + name + "/" + row.Date
		}
		row.Key = distinctKey(row.Key, seen)
		out = append(out, row)
	}
}

func ParseFacebook(data []byte) ([]Record, error) {
	return readFacebook(bytes.NewReader(data), map[string]int{})
}

type facebookFriend struct {
	Name      string `json:"name"`
	Timestamp int64  `json:"timestamp"`
}

// readFacebook accepts the wrapped friends list and a bare list of friend objects.
func readFacebook(input io.Reader, seen map[string]int) ([]Record, error) {
	var raw json.RawMessage
	d := json.NewDecoder(input)
	if err := d.Decode(&raw); err != nil {
		return nil, fail(StageSection, FileFacebookFriends, ClassFormat, err)
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return nil, fail(StageSection, FileFacebookFriends, ClassFormat, nil)
	}
	var list []facebookFriend
	if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && trimmed[0] == '[' {
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, fail(StageSection, FileFacebookFriends, ClassFormat, err)
		}
	} else {
		var doc struct {
			FriendsV2 []facebookFriend `json:"friends_v2"`
			Friends   []facebookFriend `json:"friends"`
		}
		if err := json.Unmarshal(trimmed, &doc); err != nil {
			return nil, fail(StageSection, FileFacebookFriends, ClassFormat, err)
		}
		list = doc.FriendsV2
		if list == nil {
			list = doc.Friends
		}
	}
	if list == nil {
		return nil, fail(StageSection, FileFacebookFriends, ClassFormat, nil)
	}
	out := make([]Record, 0, len(list))
	for _, f := range list {
		name := strings.TrimSpace(repairMojibake(f.Name))
		if name == "" {
			continue
		}
		row := Record{Name: name}
		if f.Timestamp > 0 {
			row.Date = time.Unix(f.Timestamp, 0).UTC().Format(time.DateOnly)
		}
		row.Key = distinctKey("name/"+name+"/"+strconv.FormatInt(f.Timestamp, 10), seen)
		out = append(out, row)
	}
	return out, nil
}

func distinctKey(base string, seen map[string]int) string {
	n := seen[base]
	seen[base] = n + 1
	if n == 0 {
		return base
	}
	return base + "/" + strconv.Itoa(n)
}

// repairMojibake turns UTF-8 bytes escaped as Latin-1 code points back into text.
func repairMojibake(s string) string {
	b := make([]byte, 0, len(s))
	for _, r := range s {
		if r > 0xff {
			return s
		}
		b = append(b, byte(r))
	}
	if utf8.Valid(b) {
		return string(b)
	}
	return s
}

// ErrNoSupportedEntries distinguishes a valid ZIP without the requested directory from a malformed one.
var ErrNoSupportedEntries = errors.New("This ZIP does not contain the requested directory file")

// archive uses the ZIP directory to find only the entry the import needs. No entry is extracted
// and all other ZIP data, including media and message history, is skipped.
func archive(r io.ReaderAt, size int64, kind string, stats *Stats) ([]Record, error) {
	z, err := zip.NewReader(r, size)
	if err != nil {
		return nil, fail(StageOpen, "", ClassNotZip, err)
	}
	if kind == Instagram {
		records, err := readInstagramArchive(z, stats)
		switch {
		case errors.Is(err, ErrNoSupportedEntries) && htmlOnlyExport(z):
			return nil, fail(StageOpen, FileInstagramFollows, ClassHTMLExport, nil)
		case errors.Is(err, ErrNoSupportedEntries):
			return nil, fail(StageOpen, FileInstagramFollows, ClassNoSupported, err)
		case err != nil:
			return nil, fail(StageSection, FileInstagramFollows, ClassFormat, err)
		}
		return records, nil
	}
	label := FileConnections
	if kind == Facebook {
		label = FileFacebookFriends
	}
	var matches []*zip.File
	names := map[string]bool{}
	for _, file := range z.File {
		if file.FileInfo().IsDir() {
			continue
		}
		name := strings.ToLower(path.Base(file.Name))
		wanted := (kind == LinkedIn && name == "connections.csv") ||
			(kind == Facebook && facebookFriendsFile.MatchString(name))
		if !wanted {
			continue
		}
		if names[name] || kind == LinkedIn && len(matches) > 0 {
			return nil, fail(StageOpen, label, ClassDuplicate, nil)
		}
		names[name] = true
		matches = append(matches, file)
	}
	if len(matches) == 0 {
		if htmlOnlyExport(z) {
			// Not ErrNoSupportedEntries: an HTML part must not count as a checked empty collection part.
			return nil, fail(StageOpen, label, ClassHTMLExport, nil)
		}
		return nil, fail(StageOpen, label, ClassNoSupported, ErrNoSupportedEntries)
	}
	// Facebook can split its friends list into numbered files; keys stay distinct across them.
	slices.SortFunc(matches, func(a, b *zip.File) int { return strings.Compare(a.Name, b.Name) })
	var out []Record
	seen := map[string]int{}
	for _, match := range matches {
		rc, err := match.Open()
		if err != nil {
			return nil, fail(StageSection, label, ClassRead, err)
		}
		records, skipped, err := readDirectoryWith(rc, kind, seen)
		rc.Close()
		if err != nil {
			return nil, err
		}
		stats.Files++
		stats.Rows += len(records) + skipped
		stats.Skipped += skipped
		out = append(out, records...)
	}
	return out, nil
}

// Facebook has named the list friends.json, your_friends.json and numbered your_friends_N.json.
var facebookFriendsFile = regexp.MustCompile(`^(?:your_)?friends(?:_[1-9][0-9]*)?\.json$`)

const maxDirectoryBytes = 32 << 20

func readDirectory(src io.Reader, kind string) ([]Record, error) {
	out, _, err := readDirectoryWith(src, kind, map[string]int{})
	return out, err
}

// readDirectoryWith returns the records and the number of malformed rows it skipped.
func readDirectoryWith(src io.Reader, kind string, seen map[string]int) ([]Record, int, error) {
	r := &io.LimitedReader{R: src, N: maxDirectoryBytes + 1}
	var out []Record
	var skipped int
	var err error
	label := FileConnections
	if kind == Facebook {
		label = FileFacebookFriends
		out, err = readFacebook(r, seen)
	} else {
		out, skipped, err = readLinkedIn(r)
	}
	if r.N == 0 {
		return nil, 0, fail(StageSection, label, ClassTooLarge, nil)
	}
	return out, skipped, err
}

// Stats counts what a parse read: supported files, rows in them and rows skipped as unreadable.
type Stats struct{ Files, Rows, Skipped int }

// Read accepts an extracted directory file or the provider's ZIP.
func Read(file io.ReadSeeker, kind string) ([]Record, error) {
	records, _, err := ReadStats(file, kind)
	return records, err
}

// ReadStats is Read that also reports parse counts for diagnostics.
func ReadStats(file io.ReadSeeker, kind string) ([]Record, Stats, error) {
	var stats Stats
	records, err := read(file, kind, &stats)
	return records, stats, err
}

func read(file io.ReadSeeker, kind string, stats *Stats) ([]Record, error) {
	if _, _, err := NetworkOf(kind); err != nil {
		return nil, err
	}
	r := bufio.NewReader(file)
	head, _ := r.Peek(4)
	if bytes.HasPrefix(head, []byte("PK\x03\x04")) || bytes.HasPrefix(head, []byte("PK\x05\x06")) {
		size, err := file.Seek(0, io.SeekEnd)
		if err != nil {
			return nil, fail(StageOpen, "", ClassRead, err)
		}
		if ra, ok := file.(io.ReaderAt); ok {
			return archive(ra, size, kind, stats)
		}
		return nil, fail(StageOpen, "", ClassRead, nil)
	}
	if kind == Instagram {
		return nil, fail(StageOpen, FileInstagramFollows, ClassNotZip, nil)
	}
	if kind == Facebook {
		if start, _ := r.Peek(512); bytes.HasPrefix(bytes.TrimSpace(bytes.TrimPrefix(start, []byte("\xef\xbb\xbf"))), []byte("<")) {
			return nil, fail(StageOpen, FileFacebookFriends, ClassHTMLExport, nil)
		}
	}
	records, skipped, err := readDirectoryWith(r, kind, map[string]int{})
	if err == nil {
		stats.Files, stats.Rows, stats.Skipped = 1, len(records)+skipped, skipped
	}
	return records, err
}

// Import applies a complete parsed file to one owner's directory.
func Import(ctx context.Context, st *store.Store, kind, owner string, records []Record) (store.FileImportStatus, error) {
	entries, err := DirectoryEntries(kind, owner, records)
	if err != nil {
		return store.FileImportStatus{}, err
	}
	return st.ReplaceFileImport(ctx, owner, entries)
}

func DirectoryEntries(kind, owner string, records []Record) ([]store.DirectoryEntry, error) {
	network, relation, err := NetworkOf(kind)
	if err != nil || records == nil {
		return nil, err
	}
	entries := make([]store.DirectoryEntry, 0, len(records))
	for _, row := range records {
		var keys [][2]string
		for _, email := range row.Emails {
			keys = append(keys, [2]string{"email", email})
		}
		extra := map[string]string{"export_date": row.Date, "export_company": row.Company, "export_position": row.Position, "export_url": row.URL}
		rowRelation := relation
		if kind == LinkedIn {
			extra["handle"] = store.LinkedInProfileSlug(row.URL)
		}
		if kind == Instagram {
			rowRelation = row.Relation
			extra["handle"] = row.Handle
			extra["export_followed_on"] = row.FollowedOn
			extra["export_following_on"] = row.FollowingOn
		}
		entries = append(entries, store.DirectoryEntry{
			Network: network, NativeID: fmt.Sprintf("owner/%d:%s/%s", len(owner), owner, row.Key), Name: row.Name,
			Keys: keys, Relation: rowRelation, Extra: extra,
		})
	}
	return entries, nil
}
