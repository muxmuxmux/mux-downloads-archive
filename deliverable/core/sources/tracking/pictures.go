package tracking

import (
	"context"
	"fmt"
	"strings"

	trk "most/core/tracking"
)

// Chat pictures (shopping.md "Chat pictures"): an order's, a parcel's or a listing's chat shows its
// emails' product pictures, one or a mosaic, else the store's logo, else initials. Embedded
// pictures are read at once; a remote picture waits for FetchPictures, which runs at the sender-logo
// poll and only where the user allows remote pictures. The user's own chosen photo wins as for any
// group chat.

// picture is one product picture of a tracking chat.
type picture struct {
	trk.ImageRef
	// Blob is the stored picture's URI, once read.
	Blob string `json:"blob,omitempty"`
	// Source is the email it came from, Sender its address, for the remote-pictures permission.
	Source string `json:"source"`
	Sender string `json:"sender,omitempty"`
	// Failed is set when a fetch failed or the picture could not be read; FailedAt is the fetch
	// version it failed under. A failure under an older version is tried once more.
	Failed   bool `json:"failed,omitempty"`
	FailedAt int  `json:"failed_at,omitempty"`
}

// fetchVersion is the picture fetch's version: a picture that failed under an older one is tried
// once more (version 2 logs why a fetch fails and keeps the size and format parameters of known
// image hosts).
const fetchVersion = 2

// due reports whether a remote picture is to be fetched.
func (x *picture) due() bool {
	return x.URL != "" && x.Blob == "" && (!x.Failed || x.FailedAt < fetchVersion)
}

type pictures struct {
	Pics []picture `json:"pics"`
	// Domain is the store's authenticated sender domain, for the logo fallback.
	Domain string `json:"domain,omitempty"`
	// Avatar is the chat picture last set, to set it again only when it changes.
	Avatar string `json:"avatar,omitempty"`
}

func picturesKey(id int64) string { return fmt.Sprintf("pics/%d", id) }

func (e *Engine) picturesOf(ctx context.Context, id int64) pictures {
	var p pictures
	_, _ = e.st().SourceStateJSON(ctx, AccountID, picturesKey(id), &p)
	return p
}

// pictureKind reports whether a kind's chat shows product pictures.
func pictureKind(kind string) bool {
	return kind == trk.KindOrder || kind == trk.KindDelivery || kind == trk.KindListing
}

// notePictures keeps an authenticated email's product pictures for a tracking chat: embedded ones
// stored at once, remote ones for FetchPictures. Then the chat picture is made again.
func (e *Engine) notePictures(ctx context.Context, id int64, s *source) {
	if !s.authed || s.domain == "" && len(s.pics) == 0 {
		return
	}
	p := e.picturesOf(ctx, id)
	if p.Domain == "" {
		p.Domain = s.domain
	}
	have := map[string]bool{}
	for _, x := range p.Pics {
		have[x.CID+"|"+x.URL+"|"+x.Source] = true
		have[x.URL] = x.URL != ""
	}
	for _, ref := range s.pics {
		if ref.URL != "" && !have[ref.URL] {
			// The same picture kept before with fewer parameters: its address now, read afresh.
			if i := samePicture(p.Pics, ref.URL); i >= 0 && p.Pics[i].Blob == "" {
				p.Pics[i].URL, p.Pics[i].Failed, p.Pics[i].FailedAt = ref.URL, false, 0
				have[ref.URL] = true
				continue
			}
		}
		if len(p.Pics) >= 2*trk.MaxPictures || have[ref.CID+"|"+ref.URL+"|"+s.native] || ref.URL != "" && have[ref.URL] {
			continue
		}
		x := picture{ImageRef: ref, Source: s.native, Sender: s.fromAddr}
		if ref.CID != "" {
			if data := s.inline[ref.CID]; len(data) > 0 && e.o.PutBlob != nil {
				if uri, err := e.o.PutBlob(data); err == nil {
					x.Blob = uri
				}
			}
			if x.Blob == "" {
				x.Failed = true
			}
		}
		p.Pics = append(p.Pics, x)
	}
	_ = e.st().SetSourceStateJSON(ctx, AccountID, picturesKey(id), p)
	e.refreshPictures(ctx, id)
}

// samePicture is the index of a kept picture at the same address but for its query, -1 for none.
func samePicture(pics []picture, u string) int {
	base, _, _ := strings.Cut(u, "?")
	for i, x := range pics {
		if b, _, _ := strings.Cut(x.URL, "?"); x.URL != "" && b == base {
			return i
		}
	}
	return -1
}

// FetchPictures reads the remote product pictures the user allows (allow: the email's native ID
// and sender), with get, at most budget of them. It reports how many chat pictures changed.
func (e *Engine) FetchPictures(ctx context.Context, allow func(native, sender string) bool,
	get func(ctx context.Context, url string) ([]byte, error), budget int) int {
	if e.o.PutBlob == nil || get == nil {
		return 0
	}
	states, _ := e.st().SourceStatesWithPrefix(ctx, AccountID, "pics/")
	changed := 0
	for k := range states {
		if budget <= 0 || ctx.Err() != nil {
			break
		}
		var id int64
		if _, err := fmt.Sscan(strings.TrimPrefix(k, "pics/"), &id); err != nil {
			continue
		}
		p := e.picturesOf(ctx, id)
		dirty := false
		for i := range p.Pics {
			x := &p.Pics[i]
			if !x.due() || budget <= 0 || !allow(x.Source, x.Sender) {
				continue
			}
			budget--
			dirty = true
			data, err := get(ctx, x.URL)
			if err == nil {
				// Kept only once it reads as a picture, here or (AVIF, HEIC) on the phone.
				if _, perr := trk.Picture([][]byte{data}); perr == nil || trk.PlatformOnly(data) {
					x.Blob, err = e.o.PutBlob(data)
				} else {
					err = perr
				}
			}
			if err != nil {
				x.Failed, x.FailedAt = true, fetchVersion
			} else {
				x.Failed, x.FailedAt = false, 0
			}
		}
		if dirty {
			_ = e.st().SetSourceStateJSON(ctx, AccountID, picturesKey(id), p)
			if e.refreshPictures(ctx, id) {
				changed++
			}
		}
	}
	return changed
}

// PendingPictures counts the remote pictures not yet read, for the poll.
func (e *Engine) PendingPictures(ctx context.Context) int {
	states, _ := e.st().SourceStatesWithPrefix(ctx, AccountID, "pics/")
	n := 0
	for k := range states {
		var id int64
		if _, err := fmt.Sscan(strings.TrimPrefix(k, "pics/"), &id); err != nil {
			continue
		}
		for _, x := range e.picturesOf(ctx, id).Pics {
			if x.due() {
				n++
			}
		}
	}
	return n
}

// StoreDomains are the tracking chats' store domains, whose logos the sender-logo poll looks up for
// the fallback picture.
func (e *Engine) StoreDomains(ctx context.Context) []string {
	states, _ := e.st().SourceStatesWithPrefix(ctx, AccountID, "pics/")
	seen := map[string]bool{}
	var out []string
	for k := range states {
		var id int64
		if _, err := fmt.Sscan(strings.TrimPrefix(k, "pics/"), &id); err != nil {
			continue
		}
		if d := e.picturesOf(ctx, id).Domain; d != "" && !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	return out
}

// RefreshAllPictures makes every chat picture again (after a logo lookup changed the fallbacks).
func (e *Engine) RefreshAllPictures(ctx context.Context) int {
	states, _ := e.st().SourceStatesWithPrefix(ctx, AccountID, "pics/")
	n := 0
	for k := range states {
		var id int64
		if _, err := fmt.Sscan(strings.TrimPrefix(k, "pics/"), &id); err == nil && e.setPicture(ctx, id) {
			n++
		}
	}
	return n
}

// refreshPictures makes the chat picture of a tracking row and of the rows sharing its pictures: an
// order and its parcels. It reports whether any changed.
func (e *Engine) refreshPictures(ctx context.Context, id int64) bool {
	changed := e.setPicture(ctx, id)
	for _, rel := range e.relatedRows(ctx, id) {
		if e.setPicture(ctx, rel) {
			changed = true
		}
	}
	return changed
}

// relatedRows are an order's parcels, or a parcel's order.
func (e *Engine) relatedRows(ctx context.Context, id int64) []int64 {
	r, err := e.loadRow(ctx, id)
	if err != nil || r == nil {
		return nil
	}
	var out []int64
	switch r.kind {
	case trk.KindOrder:
		for _, l := range e.orderParcels(ctx, id) {
			if rid := e.RowOfConversation(ctx, l.ConversationID); rid != 0 {
				out = append(out, rid)
			}
		}
	case trk.KindDelivery:
		if conv := e.orderOfDelivery(ctx, id); conv != 0 {
			if rid := e.RowOfConversation(ctx, conv); rid != 0 {
				out = append(out, rid)
			}
		}
	}
	return out
}

// blobsOf are a row's read product pictures, in order.
func (e *Engine) blobsOf(ctx context.Context, id int64) []string {
	var out []string
	for _, x := range e.picturesOf(ctx, id).Pics {
		if x.Blob != "" && len(out) < trk.MaxPictures {
			out = append(out, x.Blob)
		}
	}
	return out
}

// setPicture sets a tracking chat's picture: its own product pictures, else its order's or its
// parcels', else the store's logo; none leaves initials. It reports whether the picture changed.
func (e *Engine) setPicture(ctx context.Context, id int64) bool {
	r, err := e.loadRow(ctx, id)
	if err != nil || r == nil || !pictureKind(r.kind) {
		return false
	}
	p := e.picturesOf(ctx, id)
	blobs := e.blobsOf(ctx, id)
	domain := p.Domain
	if len(blobs) == 0 {
		for _, rel := range e.relatedRows(ctx, id) {
			if b := e.blobsOf(ctx, rel); len(b) > 0 {
				blobs = b
				break
			}
			if domain == "" {
				domain = e.picturesOf(ctx, rel).Domain
			}
		}
	}
	avatar := ""
	if len(blobs) > 0 && e.o.ReadBlob != nil && e.o.PutBlob != nil {
		var datas [][]byte
		platform := ""
		for _, b := range blobs {
			if d, err := e.o.ReadBlob(b); err == nil {
				datas = append(datas, d)
				if platform == "" && trk.PlatformOnly(d) {
					platform = b
				}
			}
		}
		if pic, err := trk.Picture(datas); err == nil {
			avatar, _ = e.o.PutBlob(pic)
		} else if platform != "" {
			// Only pictures the phone decodes itself: the first, as it is.
			avatar = platform
		}
	}
	if avatar == "" && domain != "" && e.o.Logo != nil {
		avatar = e.o.Logo(ctx, domain)
	}
	if avatar == p.Avatar {
		return false
	}
	p.Avatar = avatar
	_ = e.st().SetSourceStateJSON(ctx, AccountID, picturesKey(id), p)
	_ = e.st().SetConversationAvatar(ctx, r.convID, avatar)
	return true
}
