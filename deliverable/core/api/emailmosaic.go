package api

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"

	"most/core/store"
	trk "most/core/tracking"
)

// Email thread mosaics (views.md "Hub rows"): an email thread that is not a person's and has several
// other senders gets a picture made of up to four senders' pictures, newest sender first, in the
// layout of the tracking chats' product mosaics. A sender without a readable picture is a letter
// tile. The mosaic is the conversation's picture, so the hub row and the chat header show it; it is
// made again only when its senders or their pictures change.

const (
	// mosaicAccount and mosaicKeyPrefix keep each thread's mosaic state in the source state table.
	mosaicAccount   = "core"
	mosaicKeyPrefix = "email_mosaic/"
	// mosaicDelay batches the changes of a sync before the mosaics are looked at.
	mosaicDelay = 2 * time.Second
	// letterTilePixels is a letter tile's side, above the mosaic composer's smallest picture.
	letterTilePixels = 128
)

type mosaicRuntime struct {
	timer   atomic.Pointer[time.Timer]
	running atomic.Bool
	again   atomic.Bool
}

// mosaicState is a thread's mosaic as last made: the senders and pictures it was made of, and the
// picture.
type mosaicState struct {
	Signature string `json:"signature"`
	Avatar    string `json:"avatar"`
}

func emailMosaicKey(conversationID int64) string {
	return fmt.Sprintf("%s%d", mosaicKeyPrefix, conversationID)
}

// kickEmailMosaics looks at the email thread mosaics soon, once for a burst of changes.
func (c *Core) kickEmailMosaics() {
	t := time.AfterFunc(mosaicDelay, c.runEmailMosaics)
	if old := c.mosaic.timer.Swap(t); old != nil {
		old.Stop()
	}
}

func (c *Core) runEmailMosaics() {
	if c.ctx.Err() != nil {
		return
	}
	if !c.mosaic.running.CompareAndSwap(false, true) {
		c.mosaic.again.Store(true)
		return
	}
	c.sourcesWG.Add(1)
	go func() {
		defer c.sourcesWG.Done()
		for {
			c.mosaic.again.Store(false)
			if n := c.refreshEmailMosaics(c.ctx); n > 0 {
				c.publishHubChanged()
			}
			if c.ctx.Err() != nil {
				c.mosaic.running.Store(false)
				return
			}
			if c.mosaic.again.Load() {
				continue
			}
			c.mosaic.running.Store(false)
			// A kick between the check and the release found the pass still running and only set
			// again: take the pass back for it, unless another run already has.
			if !c.mosaic.again.Load() || !c.mosaic.running.CompareAndSwap(false, true) {
				return
			}
		}
	}()
}

// refreshEmailMosaics makes the mosaic of every email thread whose senders or their pictures
// changed, and removes the mosaic of a thread that no longer has several senders. It returns how
// many threads' pictures changed.
func (c *Core) refreshEmailMosaics(ctx context.Context) int {
	senders, err := c.Store.EmailThreadSenders(ctx)
	if err != nil {
		c.log.Warn().Err(err).Msg("Failed to read email thread senders")
		return 0
	}
	states, err := c.Store.SourceStatesWithPrefix(ctx, mosaicAccount, mosaicKeyPrefix)
	if err != nil {
		return 0
	}
	n := 0
	seen := map[int64]bool{}
	for conv, ss := range senders {
		if len(ss) < 2 || ctx.Err() != nil {
			continue
		}
		seen[conv] = true
		key := emailMosaicKey(conv)
		var prev mosaicState
		if _, err := c.Store.SourceStateJSON(ctx, mosaicAccount, key, &prev); err != nil {
			continue
		}
		sig := mosaicSignature(ss)
		if sig == prev.Signature {
			continue
		}
		cv, err := c.Store.GetConversation(ctx, conv)
		if err != nil || cv == nil || (cv.Avatar != "" && cv.Avatar != prev.Avatar) {
			continue // a picture of its own, from elsewhere, wins
		}
		avatar, err := c.composeMosaic(ss)
		if err != nil {
			c.log.Warn().Err(err).Msg("Failed to make an email thread picture")
			continue
		}
		if err = c.Store.SetSourceStateJSON(ctx, mosaicAccount, key, mosaicState{Signature: sig, Avatar: avatar}); err != nil {
			continue
		}
		if avatar != cv.Avatar {
			_ = c.Store.SetConversationAvatar(ctx, conv, avatar)
			n++
		}
	}
	// Threads that no longer have several senders (now a person's, or merged into a group) lose
	// the mosaic, unless something else set the picture since.
	for k := range states {
		var conv int64
		if _, err := fmt.Sscan(strings.TrimPrefix(k, mosaicKeyPrefix), &conv); err != nil || seen[conv] {
			continue
		}
		var prev mosaicState
		if ok, _ := c.Store.SourceStateJSON(ctx, mosaicAccount, k, &prev); ok {
			if cv, err := c.Store.GetConversation(ctx, conv); err == nil && cv != nil && cv.Avatar == prev.Avatar && cv.Avatar != "" {
				_ = c.Store.SetConversationAvatar(ctx, conv, "")
				n++
			}
		}
		_ = c.Store.SetSourceState(ctx, mosaicAccount, k, "")
	}
	return n
}

// mosaicSignature names what a mosaic is made of: each sender and their picture, in order.
func mosaicSignature(ss []store.MosaicSender) string {
	var b strings.Builder
	for _, s := range ss {
		fmt.Fprintf(&b, "%d|%s|%s\n", s.Key, s.Avatar, initialOf(s.Name))
	}
	return b.String()
}

// composeMosaic makes the mosaic picture of up to four senders and stores it as a blob.
func (c *Core) composeMosaic(ss []store.MosaicSender) (string, error) {
	var datas [][]byte
	for _, s := range ss {
		var d []byte
		if s.Avatar != "" {
			if pic, err := c.readPicture(s.Avatar); err == nil && mosaicReadable(pic) {
				d = pic
			}
		}
		if d == nil {
			tile, err := letterTile(s.Name, s.Key)
			if err != nil {
				return "", err
			}
			d = tile
		}
		datas = append(datas, d)
	}
	pic, err := trk.Picture(datas)
	if err != nil {
		return "", err
	}
	return c.putPicture(pic)
}

// mosaicReadable reports whether the mosaic composer can use a picture: a decodable image of at least
// 32 px on each side.
func mosaicReadable(d []byte) bool {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(d))
	return err == nil && cfg.Width >= 32 && cfg.Height >= 32 && cfg.Width*cfg.Height <= 4096*4096
}

// isPhoneTitle reports whether a name is a phone number: only digits, spaces, '+', '-', '(', ')' and
// '.', with at least 7 digits. A short code such as "69877" is not one.
func isPhoneTitle(name string) bool {
	digits := 0
	for _, r := range name {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case unicode.IsSpace(r) || strings.ContainsRune("+-().‐‑‒–", r):
		default:
			return false
		}
	}
	return digits >= 7
}

// initialOf is the text a letter tile shows: a phone number's last 3 digits, else the name's first
// letter or digit, upper-cased.
func initialOf(name string) string {
	if isPhoneTitle(name) {
		var ds []rune
		for _, r := range name {
			if r >= '0' && r <= '9' {
				ds = append(ds, r)
			}
		}
		return string(ds[len(ds)-3:])
	}
	for _, r := range name {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return strings.ToUpper(string(r))
		}
	}
	return "?"
}

// tilePalette are the letter tiles' backgrounds; a sender keeps one colour.
var tilePalette = []color.RGBA{
	{0xd0, 0xe4, 0xff, 0xff}, {0xd8, 0xf0, 0xd8, 0xff}, {0xff, 0xe0, 0xc8, 0xff},
	{0xec, 0xdc, 0xf8, 0xff}, {0xff, 0xd8, 0xe0, 0xff}, {0xd8, 0xec, 0xec, 0xff},
}

var (
	tileFontOnce sync.Once
	tileFont     *opentype.Font
	tileFontErr  error
)

// letterTile draws a sender's initial (a phone number's last 3 digits, smaller), bold and centred,
// on a pale square.
func letterTile(name string, key int64) ([]byte, error) {
	tileFontOnce.Do(func() { tileFont, tileFontErr = opentype.Parse(gobold.TTF) })
	if tileFontErr != nil {
		return nil, tileFontErr
	}
	letter := initialOf(name)
	em := 0.5
	if len(letter) > 1 {
		em = 0.3
	}
	face, err := opentype.NewFace(tileFont, &opentype.FaceOptions{Size: letterTilePixels * em, DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		return nil, err
	}
	defer face.Close()
	const s = letterTilePixels
	if key < 0 {
		key = -key
	}
	img := image.NewRGBA(image.Rect(0, 0, s, s))
	draw.Draw(img, img.Bounds(), image.NewUniform(tilePalette[key%int64(len(tilePalette))]), image.Point{}, draw.Src)
	d := &font.Drawer{Dst: img, Src: image.NewUniform(color.RGBA{0x33, 0x3a, 0x4a, 0xff}), Face: face}
	bounds, _ := d.BoundString(letter)
	w, h := (bounds.Max.X - bounds.Min.X).Ceil(), (bounds.Max.Y - bounds.Min.Y).Ceil()
	d.Dot = fixed.P((s-w)/2-bounds.Min.X.Floor(), (s-h)/2-bounds.Min.Y.Floor())
	d.DrawString(letter)
	var buf bytes.Buffer
	if err = png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
