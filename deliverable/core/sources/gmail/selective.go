package gmail

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/textproto"
	"strconv"
	"strings"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
	"github.com/emersion/go-message"
	messagetext "github.com/emersion/go-message/textproto"
)

const (
	// The limits are wire bytes. A preview shares one budget across all selected body parts.
	maxOriginalWire = 256 << 10
	maxPreviewWire  = 512 << 10
	maxMIMEParts    = 256
	maxMIMEDepth    = 24
)

type compactMessage struct {
	raw         []byte
	attachments []Attachment
	truncated   bool
}

type previewPart struct {
	header textproto.MIMEHeader
	body   []byte
}

type structurePart struct {
	path        []int
	contentType string
	contentID   string
	name        string
	disposition string
	bs          *imap.BodyStructure
}

func structureLeaves(root *imap.BodyStructure) ([]structurePart, bool) {
	var out []structurePart
	var count int
	complete := true
	var walk func(*imap.BodyStructure, []int)
	walk = func(bs *imap.BodyStructure, path []int) {
		if bs == nil || count >= maxMIMEParts || len(path) > maxMIMEDepth {
			complete = false
			return
		}
		count++
		typ, sub := strings.ToLower(bs.MIMEType), strings.ToLower(bs.MIMESubType)
		name, _ := bs.Filename()
		disposition := strings.ToLower(bs.Disposition)
		// A container can itself be an attachment. Its children are not the message body.
		if typ == "multipart" && (len(path) == 0 || disposition != "attachment" && name == "") {
			if len(bs.Parts) == 0 {
				complete = false
				return
			}
			for i, child := range bs.Parts {
				walk(child, append(append([]int(nil), path...), i+1))
				if count >= maxMIMEParts && i+1 < len(bs.Parts) {
					complete = false
					break
				}
			}
			return
		}
		if len(path) == 0 {
			path = []int{1}
		}
		ct := typ + "/" + sub
		if typ == "" || sub == "" || mime.FormatMediaType(ct, nil) == "" {
			ct = "application/octet-stream"
		}
		out = append(out, structurePart{path: path, contentType: ct, name: name,
			contentID: strings.Trim(strings.TrimSpace(bs.Id), "<>"), disposition: disposition, bs: bs})
	}
	walk(root, nil)
	return out, complete
}

func (p structurePart) calendar() bool {
	return p.contentType == "text/calendar" || p.contentType == "application/ics" || strings.HasSuffix(strings.ToLower(p.name), ".ics")
}

func (p structurePart) inlineImage() bool {
	return p.contentID != "" && strings.HasPrefix(p.contentType, "image/")
}

func (p structurePart) mimeHeader() textproto.MIMEHeader {
	h := textproto.MIMEHeader{}
	contentType := mime.FormatMediaType(p.contentType, p.bs.Params)
	if contentType == "" {
		contentType = p.contentType
	}
	h.Set("Content-Type", contentType)
	if p.disposition == "attachment" || p.disposition == "inline" {
		if v := mime.FormatMediaType(p.disposition, p.bs.DispositionParams); v != "" {
			h.Set("Content-Disposition", v)
		}
	}
	if p.contentID != "" && !strings.ContainsAny(p.contentID, "\r\n\x00") {
		h.Set("Content-ID", "<"+p.contentID+">")
	}
	switch encoding := strings.ToLower(p.bs.Encoding); encoding {
	case "base64", "quoted-printable", "7bit", "8bit", "binary":
		h.Set("Content-Transfer-Encoding", encoding)
	}
	return h
}

func fetchOneUID(c *client.Client, uid uint32, items []imap.FetchItem) (*imap.Message, error) {
	set := new(imap.SeqSet)
	set.AddNum(uid)
	ch := make(chan *imap.Message, 1)
	errc := make(chan error, 1)
	go func() { errc <- c.UidFetch(set, append([]imap.FetchItem{imap.FetchUid}, items...), ch) }()
	var result *imap.Message
	for msg := range ch {
		if msg.Uid == uid && result == nil {
			result = msg
		}
	}
	return result, <-errc
}

func bodyPrefix(section imap.BodyPartName, limit int) *imap.BodySectionName {
	return &imap.BodySectionName{BodyPartName: section, Peek: true, Partial: []int{0, limit}}
}

func fetchCompactMessage(c *client.Client, uid uint32) (*compactMessage, error) {
	head := bodyPrefix(imap.BodyPartName{Specifier: imap.HeaderSpecifier}, maxHeaderBytes+1)
	msg, err := fetchOneUID(c, uid, []imap.FetchItem{imap.FetchBodyStructure, head.FetchItem()})
	if err != nil || msg == nil {
		return nil, err
	}
	header := msg.GetBody(head)
	if header == nil {
		return nil, nil // fetched again on a later pass
	}
	if header.Len() > maxHeaderBytes {
		return nil, unreadable(failOversized, errors.New("email header exceeds the preview limit"))
	}
	original, err := io.ReadAll(io.LimitReader(header, maxHeaderBytes))
	if err != nil {
		return nil, err
	}

	leaves, complete := structureLeaves(msg.BodyStructure)
	out := &compactMessage{truncated: !complete}
	budget := maxPreviewWire
	var selected []previewPart
	bodyTypes := map[string]bool{}
	for _, p := range leaves {
		calendar := p.calendar()
		showText := p.disposition != "attachment" && p.name == "" &&
			(p.contentType == "text/plain" || p.contentType == "text/html") && !bodyTypes[p.contentType]
		if !showText && !calendar {
			continue
		}
		if showText {
			bodyTypes[p.contentType] = true
		}
		limit := min(maxOriginalWire, budget)
		if limit == 0 || calendar && uint64(p.bs.Size) > uint64(limit) {
			out.truncated = true
			continue
		}
		pf, shortened, err := fetchPreviewPart(c, uid, p, limit)
		if err != nil {
			return nil, err
		}
		out.truncated = out.truncated || shortened
		if pf != nil {
			budget -= len(pf.body)
			if !calendar || !shortened {
				selected = append(selected, *pf)
			}
		}
	}

	raw, err := composePreview(original, selected)
	if err != nil {
		return nil, unreadable(failParse, err)
	}
	parsed, err := parseMIME(raw)
	if err != nil {
		return nil, unreadable(failParse, err)
	}
	initialParts := len(selected)
	referenced := map[string]bool{}
	for _, match := range cidRef.FindAllStringSubmatch(parsed.HTML, -1) {
		referenced[match[1]] = true
	}
	if len(referenced) > 0 {
		for _, p := range leaves {
			if !p.inlineImage() || !referenced[p.contentID] {
				continue
			}
			limit := min(maxOriginalWire, budget)
			if limit == 0 || uint64(p.bs.Size) > uint64(limit) {
				continue
			}
			pf, shortened, err := fetchPreviewPart(c, uid, p, limit)
			if err != nil {
				return nil, err
			}
			if pf != nil {
				budget -= len(pf.body)
				if !shortened {
					selected = append(selected, *pf)
				}
			}
		}
	}
	for _, p := range leaves {
		if p.disposition != "attachment" {
			if p.inlineImage() || p.name == "" && strings.HasPrefix(p.contentType, "text/") {
				continue
			}
		}
		path := make([]string, len(p.path))
		for i, n := range p.path {
			path[i] = strconv.Itoa(n)
		}
		out.attachments = append(out.attachments, Attachment{
			Part: strings.Join(path, "."), Name: p.name, Type: p.contentType, ContentID: p.contentID,
			WireSize: int64(p.bs.Size), Deferred: true,
		})
	}
	out.raw = raw
	if len(selected) != initialParts {
		if out.raw, err = composePreview(original, selected); err != nil {
			return nil, unreadable(failParse, err)
		}
	}
	return out, nil
}

func fetchPreviewPart(c *client.Client, uid uint32, part structurePart, limit int) (*previewPart, bool, error) {
	section := bodyPrefix(imap.BodyPartName{Path: part.path}, limit+1)
	msg, err := fetchOneUID(c, uid, []imap.FetchItem{section.FetchItem()})
	if err != nil {
		return nil, false, err
	}
	if msg == nil || msg.GetBody(section) == nil {
		return nil, true, nil
	}
	raw, err := io.ReadAll(io.LimitReader(msg.GetBody(section), int64(limit)+1))
	if err != nil {
		return nil, false, err
	}
	shortened := len(raw) > limit || uint64(part.bs.Size) > uint64(len(raw))
	return &previewPart{header: part.mimeHeader(), body: raw[:min(len(raw), limit)]}, shortened, nil
}

func composePreview(original []byte, parts []previewPart) ([]byte, error) {
	h, err := messagetext.ReadHeader(bufio.NewReader(bytes.NewReader(original)))
	if err != nil {
		return nil, fmt.Errorf("parse preview header: %w", err)
	}
	var body bytes.Buffer
	mp := multipart.NewWriter(&body)
	for _, p := range parts {
		w, err := mp.CreatePart(p.header)
		if err != nil {
			return nil, err
		}
		if _, err = w.Write(p.body); err != nil {
			return nil, err
		}
	}
	if err = mp.Close(); err != nil {
		return nil, err
	}
	top := message.Header{Header: h}
	top.Del("Content-Transfer-Encoding")
	top.Del("Content-Disposition")
	top.Del("Content-Length")
	top.SetContentType("multipart/mixed", map[string]string{"boundary": mp.Boundary()})
	var raw bytes.Buffer
	if err = messagetext.WriteHeader(&raw, top.Header); err != nil {
		return nil, err
	}
	raw.Write(body.Bytes())
	return raw.Bytes(), nil
}
