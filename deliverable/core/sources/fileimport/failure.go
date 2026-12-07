package fileimport

import (
	"archive/zip"
	"encoding/csv"
	"errors"
	"io"
	"path"
	"strings"
)

// Failure classes are fixed codes. They never carry field contents or provider file paths.
const (
	ClassNotZip          = "not_zip"
	ClassNoSupported     = "no_supported_file"
	ClassHTMLExport      = "html_export"
	ClassDuplicate       = "duplicate_file"
	ClassTooLarge        = "too_large"
	ClassHeader          = "header"
	ClassFormat          = "format"
	ClassRead            = "read"
	ClassNoReadableRows  = "no_readable_rows"
	StageOpen            = "open"
	StageSection         = "section"
	StageRows            = "rows"
	FileConnections      = "connections.csv"
	FileMessages         = "messages.csv"
	FileInvitations      = "invitations.csv"
	FileFacebookFriends  = "friends.json"
	FileInstagramFollows = "followers_and_following"
)

// Failure is a parser failure with a fixed stage, supported-file label and class for diagnostics.
type Failure struct {
	Stage, File, Class string
	Err                error
}

func (f *Failure) Error() string { return failureMessage(f.Class, f.File) }
func (f *Failure) Unwrap() error { return f.Err }

func fail(stage, file, class string, err error) error {
	return &Failure{Stage: stage, File: file, Class: class, Err: err}
}

// Classify reports a fixed stage, supported-file label and class for any import error.
func Classify(err error) (stage, file, class string) {
	var f *Failure
	if errors.As(err, &f) {
		return f.Stage, f.File, f.Class
	}
	switch {
	case err == nil:
		return "", "", ""
	case errors.Is(err, zip.ErrFormat), errors.Is(err, zip.ErrAlgorithm), errors.Is(err, zip.ErrChecksum):
		return StageOpen, "", ClassNotZip
	}
	return StageOpen, "", ClassRead
}

func failureMessage(class, file string) string {
	switch class {
	case ClassNotZip:
		return "This file isn't a readable ZIP archive"
	case ClassHTMLExport:
		return "This export is in HTML format. Request a JSON export from the provider"
	case ClassNoSupported:
		switch file {
		case FileFacebookFriends:
			return "This archive has no Facebook friends list. Request a JSON export that includes Friends"
		case FileInstagramFollows:
			return "This archive has no Instagram followers or following list. Request a JSON export that includes Followers and following"
		}
		return "This archive has no supported file"
	case ClassDuplicate:
		return "This archive contains a supported file more than once"
	case ClassTooLarge:
		return "A supported file in this archive is too large"
	case ClassHeader:
		return "A supported file in this archive has an unrecognized header"
	case ClassNoReadableRows:
		return "No rows in this archive could be read"
	case ClassFormat:
		return "A supported file in this archive has an unrecognized format"
	}
	return "Couldn't read this archive"
}

// htmlOnlyExport reports a Meta archive requested in HTML: its pages outnumber its JSON files.
func htmlOnlyExport(z *zip.Reader) bool {
	pages, data := 0, 0
	for _, file := range z.File {
		if file.FileInfo().IsDir() {
			continue
		}
		switch strings.ToLower(path.Ext(file.Name)) {
		case ".json":
			data++
		case ".html", ".htm":
			pages++
		}
	}
	return pages > data
}

// headerClass separates a missing or malformed header from a failed read.
func headerClass(err error) string {
	var parse *csv.ParseError
	if errors.Is(err, io.EOF) || errors.As(err, &parse) {
		return ClassHeader
	}
	return ClassRead
}
