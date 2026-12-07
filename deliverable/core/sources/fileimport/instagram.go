package fileimport

import (
	"archive/zip"
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"
)

var (
	instagramFollowersFile = regexp.MustCompile(`^followers(?:_[1-9][0-9]*)?\.json$`)
	instagramHandle        = regexp.MustCompile(`^[a-z0-9._]{1,30}$`)
)

type instagramRelationship struct {
	Title string `json:"title"`
	Data  []struct {
		Href      string `json:"href"`
		Value     string `json:"value"`
		Timestamp int64  `json:"timestamp"`
	} `json:"string_list_data"`
}

type instagramEntry struct {
	record              Record
	follower, following bool
}

func readInstagramArchive(z *zip.Reader, stats *Stats) ([]Record, error) {
	entries := map[string]*instagramEntry{}
	var handles []string
	seen := map[string]bool{}
	folder := ""
	budget := int64(maxDirectoryBytes)
	for _, file := range z.File {
		dir, name := path.Split(file.Name)
		following := name == "following.json"
		if !following && !instagramFollowersFile.MatchString(name) {
			continue
		}
		if dir != "" && path.Base(strings.TrimSuffix(dir, "/")) != "followers_and_following" {
			continue
		}
		if seen[name] || (len(seen) > 0 && folder != dir) {
			return nil, errors.New("This ZIP contains more than one Instagram relationship directory")
		}
		folder, seen[name] = dir, true
		if file.UncompressedSize64 > uint64(budget) {
			return nil, errors.New("The Instagram relationship files are too large")
		}
		rows, consumed, err := readInstagramList(file, budget, following)
		if err != nil {
			return nil, err
		}
		budget -= consumed
		stats.Files++
		stats.Rows += len(rows)
		valid := 0
		for _, row := range rows {
			handle, date := instagramProfile(row)
			if handle == "" {
				stats.Skipped++
				continue
			}
			valid++
			entry := entries[handle]
			if entry == nil {
				entry = &instagramEntry{record: Record{
					Key: handle, Name: handle, Handle: handle, URL: "https://www.instagram.com/" + handle + "/",
				}}
				entries[handle] = entry
				handles = append(handles, handle)
			}
			if following {
				entry.following = true
				entry.record.FollowingOn = earlierDate(entry.record.FollowingOn, date)
			} else {
				entry.follower = true
				entry.record.FollowedOn = earlierDate(entry.record.FollowedOn, date)
			}
		}
		if len(rows) > 0 && valid == 0 {
			return nil, errors.New("The Instagram relationship file has no profile names")
		}
	}
	if len(seen) == 0 {
		return nil, ErrNoSupportedEntries
	}
	result := make([]Record, 0, len(handles))
	for _, handle := range handles {
		entry := entries[handle]
		switch {
		case entry.follower && entry.following:
			entry.record.Relation = "mutual_follow"
		case entry.following:
			entry.record.Relation = "following"
		default:
			entry.record.Relation = "follower"
		}
		result = append(result, entry.record)
	}
	return result, nil
}

func readInstagramList(file *zip.File, budget int64, following bool) ([]instagramRelationship, int64, error) {
	src, err := file.Open()
	if err != nil {
		return nil, 0, err
	}
	defer src.Close()
	limited := &io.LimitedReader{R: src, N: budget + 1}
	input := bufio.NewReader(limited)
	for {
		b, err := input.ReadByte()
		if err != nil {
			return nil, 0, err
		}
		if !strings.ContainsRune(" \t\r\n", rune(b)) {
			if err := input.UnreadByte(); err != nil {
				return nil, 0, err
			}
			break
		}
	}
	head, _ := input.Peek(1)
	decoder := json.NewDecoder(input)
	var rows []instagramRelationship
	if string(head) == "{" {
		var doc struct {
			instagramRelationship
			Followers []instagramRelationship `json:"relationships_followers"`
			Following []instagramRelationship `json:"relationships_following"`
		}
		if err := decoder.Decode(&doc); err != nil {
			return nil, 0, err
		}
		rows = doc.Followers
		if following {
			rows = doc.Following
		}
		if rows == nil && doc.Data != nil {
			rows = []instagramRelationship{doc.instagramRelationship}
		}
	} else if err := decoder.Decode(&rows); err != nil {
		return nil, 0, err
	}
	if rows == nil {
		return nil, 0, errors.New("Missing Instagram relationship list")
	}
	if err := decoder.Decode(new(any)); err != io.EOF || limited.N == 0 {
		return nil, 0, errors.New("The Instagram relationship file is incomplete or too large")
	}
	return rows, budget + 1 - limited.N, nil
}

func instagramProfile(row instagramRelationship) (handle, date string) {
	handle = cleanInstagramHandle(row.Title)
	for _, data := range row.Data {
		if value := cleanInstagramHandle(data.Value); value != "" {
			handle = value
		}
		if handle == "" {
			handle = instagramHandleFromURL(data.Href)
		}
		if handle != "" {
			if data.Timestamp > 0 {
				date = time.Unix(data.Timestamp, 0).UTC().Format(time.DateOnly)
			}
			break
		}
	}
	return handle, date
}

func cleanInstagramHandle(raw string) string {
	handle := strings.ToLower(strings.TrimSpace(raw))
	if instagramHandle.MatchString(handle) && strings.Trim(handle, ".") != "" {
		return handle
	}
	return ""
}

func instagramHandleFromURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil ||
		(u.Host != "www.instagram.com" && u.Host != "instagram.com") {
		return ""
	}
	return cleanInstagramHandle(strings.TrimPrefix(strings.Trim(u.Path, "/"), "_u/"))
}

func earlierDate(prior, next string) string {
	if next != "" && (prior == "" || next < prior) {
		return next
	}
	return prior
}
