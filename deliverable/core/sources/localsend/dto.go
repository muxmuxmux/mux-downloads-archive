package localsend

import (
	"strings"
	"unicode/utf8"
)

// The wire format of protocol v2 (localsend.md "Protocol").

const (
	// DefaultPort is LocalSend's TCP and UDP port.
	DefaultPort = 53317
	// MulticastGroup is LocalSend's default multicast address.
	MulticastGroup = "224.0.0.167"
	// ProtocolVersion is the version most announces.
	ProtocolVersion = "2.1"

	apiPrefix = "/api/localsend/v2/"
)

// Info is a device's description: the announcement, the register body and answer, and the info
// of an upload offer.
type Info struct {
	Alias       string  `json:"alias"`
	Version     string  `json:"version"`
	DeviceModel *string `json:"deviceModel"`
	DeviceType  *string `json:"deviceType"`
	Fingerprint string  `json:"fingerprint"`
	Port        int     `json:"port,omitempty"`
	Protocol    string  `json:"protocol,omitempty"`
	Download    bool    `json:"download"`
	// Announce is set on a multicast announcement that wants answers. Version 1 called it
	// "announcement"; both are read.
	Announce     *bool `json:"announce,omitempty"`
	Announcement *bool `json:"announcement,omitempty"`
}

func (in *Info) wantsAnswer() bool {
	return (in.Announce != nil && *in.Announce) || (in.Announcement != nil && *in.Announcement)
}

func (in *Info) model() string {
	if in.DeviceModel == nil {
		return ""
	}
	return *in.DeviceModel
}

// deviceType is the device's type, "desktop" for an unknown one, as the protocol says.
func (in *Info) deviceType() string {
	if in.DeviceType == nil {
		return "desktop"
	}
	switch t := *in.DeviceType; t {
	case "mobile", "desktop", "web", "headless", "server":
		return t
	}
	return "desktop"
}

// FileMeta is one file of an upload offer.
type FileMeta struct {
	ID       string        `json:"id"`
	FileName string        `json:"fileName"`
	Size     int64         `json:"size"`
	FileType string        `json:"fileType"`
	SHA256   *string       `json:"sha256,omitempty"`
	Preview  *string       `json:"preview,omitempty"`
	Metadata *FileMetadata `json:"metadata,omitempty"`
}

// FileMetadata holds a file's optional times.
type FileMetadata struct {
	Modified *string `json:"modified,omitempty"`
	Accessed *string `json:"accessed,omitempty"`
}

// IsText reports whether the file is a text message: text/plain with its text in the preview.
func (f *FileMeta) IsText() bool {
	return f.Preview != nil && strings.HasPrefix(strings.ToLower(f.FileType), "text/plain")
}

type prepareUploadRequest struct {
	Info  Info                `json:"info"`
	Files map[string]FileMeta `json:"files"`
}

type prepareUploadResponse struct {
	SessionID string            `json:"sessionId"`
	Files     map[string]string `json:"files"`
}

// cleanName keeps a sender's file name safe to show and store: the last path element, without
// control characters, at most 200 bytes.
func cleanName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		name = "file"
	}
	for len(name) > 200 {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	return name
}

// cleanAlias keeps a device's alias showable: one line, at most 64 characters.
func cleanAlias(alias string) string {
	alias = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, alias)
	alias = strings.TrimSpace(alias)
	if utf8.RuneCountInString(alias) > 64 {
		alias = string([]rune(alias)[:64])
	}
	return alias
}

func strp(s string) *string { return &s }
