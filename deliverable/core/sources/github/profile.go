package github

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif" // avatars may be GIFs
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"most/core/people"
)

// Profiles and pictures (github.md "Profiles and pictures"): a login's public profile fills its
// identity's name, public email, profile fields and picture. A default identicon is no picture.

// ProfileExtra is the identity extra field that holds a GitHub profile.
const ProfileExtra = "github"

// avatarHost is where GitHub serves avatars; the only host pictures are fetched from.
const avatarHost = "avatars.githubusercontent.com"

// avatarSize is 2× the profile picture size, GitHub's s= parameter.
const avatarSize = 192

// Social is one social account from a GitHub profile.
type Social struct {
	Provider string `json:"provider"`
	URL      string `json:"url"`
}

// Profile is what a GitHub profile says about a login, kept on its identity.
type Profile struct {
	Login     string   `json:"login"`
	Name      string   `json:"name,omitempty"`
	Company   string   `json:"company,omitempty"`
	Location  string   `json:"location,omitempty"`
	Blog      string   `json:"blog,omitempty"`
	Bio       string   `json:"bio,omitempty"`
	Twitter   string   `json:"twitter,omitempty"`
	Social    []Social `json:"social,omitempty"`
	CreatedAt string   `json:"created_at,omitempty"`
	// AvatarURL is the avatar as GitHub names it; Avatar is the picture fetched from it ("" for
	// an identicon or before the fetch).
	AvatarURL string `json:"avatar_url,omitempty"`
	Identicon bool   `json:"identicon,omitempty"`
	// Email is not kept here: a usable public email is the identity's email key.
	Email string `json:"-"`
}

func (u *ghUser) profile() *Profile {
	return &Profile{Login: lower(u.Login), Name: u.Name, Company: u.Company, Location: u.Location, Blog: u.Blog, Bio: u.Bio,
		Twitter: u.Twitter, CreatedAt: u.CreatedAt, AvatarURL: u.AvatarURL, Email: u.Email}
}

// usableEmail is an email that may be a key (github.md "Matching"): never a no-reply address, nor
// one on a host that does not route.
func usableEmail(raw string) string {
	e := people.NormalizeEmail(raw)
	if e == "" || people.IsGitHubNoreply(e) {
		return ""
	}
	host := e[strings.LastIndexByte(e, '@')+1:]
	if host == "localhost" || !strings.Contains(host, ".") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".localdomain") ||
		strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".lan") || strings.HasSuffix(host, ".invalid") ||
		net.ParseIP(strings.Trim(host, "[]")) != nil {
		return ""
	}
	return e
}

// applyProfile writes a profile onto the login's identity: the name, the public email as a key,
// the profile fields and the picture. Bots are never identities.
func (a *Account) applyProfile(ctx context.Context, p *Profile) error {
	login := lower(p.Login)
	if login == "" || people.IsGitHubBot(login, "") {
		return nil
	}
	st := a.opts.Store
	id, created, err := st.EnsureIdentity(ctx, Network, login, "")
	if err != nil {
		return err
	}
	if created {
		if err = st.AddIdentityKey(ctx, id, "github", login); err != nil {
			return err
		}
	}
	if p.Name != "" {
		if err = st.SetIdentityName(ctx, id, p.Name); err != nil {
			return err
		}
	} else if created {
		if err = st.SetIdentityName(ctx, id, login); err != nil {
			return err
		}
	}
	if email := usableEmail(p.Email); email != "" {
		linked, err := a.addEmailKey(ctx, id, login, email)
		if err != nil {
			return err
		}
		if linked {
			a.counted("public emails", 1)
		} else {
			a.skipped(SkipShared, 1)
		}
	} else if p.Email != "" {
		a.skipped(SkipNoreply, 1)
	}
	var old Profile
	if err = st.IdentityExtraField(ctx, id, ProfileExtra, &old); err != nil {
		return err
	}
	p.Login = login
	if p.AvatarURL != old.AvatarURL || p.AvatarURL == "" {
		if err = a.applyAvatar(ctx, id, p); err != nil {
			a.log.Debug().Err(err).Msg("GitHub avatar not fetched")
			p.AvatarURL = old.AvatarURL // try again next time
			p.Identicon = old.Identicon
		}
	} else {
		p.Identicon = old.Identicon
	}
	if len(p.Social) == 0 && len(old.Social) > 0 && p.CreatedAt == "" {
		p.Social = old.Social // a REST profile carries no social accounts
	}
	return st.SetIdentityExtraField(ctx, id, ProfileExtra, p)
}

// applyAvatar fetches the avatar into the blob store, or clears the picture for an identicon or
// a profile without one.
func (a *Account) applyAvatar(ctx context.Context, id int64, p *Profile) error {
	st := a.opts.Store
	if p.AvatarURL == "" || a.opts.Avatar == nil {
		return nil
	}
	data, identicon, err := a.fetchAvatar(ctx, p.AvatarURL)
	if err != nil {
		a.skipped("avatar failed", 1)
		return err
	}
	p.Identicon = identicon
	if identicon {
		a.skipped(SkipIdenticon, 1)
		return st.SetIdentityAvatar(ctx, id, "")
	}
	a.counted("avatars", 1)
	uri, err := a.opts.Avatar(ctx, data)
	if err != nil {
		return err
	}
	return st.SetIdentityAvatar(ctx, id, uri)
}

var avatarClient = &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
	return errors.New("redirect refused")
}}

// fetchAvatar downloads an avatar at 2× the profile size and reports whether it is a default
// identicon. Only avatars.githubusercontent.com (or the fake API's host in tests) is contacted,
// and never with the token.
func (a *Account) fetchAvatar(ctx context.Context, raw string) ([]byte, bool, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, false, err
	}
	api, _ := url.Parse(a.client.Base)
	if u.Hostname() != avatarHost && (api == nil || u.Host != api.Host) {
		return nil, false, fmt.Errorf("avatar host %s refused", u.Hostname())
	}
	if u.Hostname() == avatarHost && u.Scheme != "https" {
		return nil, false, errors.New("avatar not on https")
	}
	q := u.Query()
	q.Set("s", fmt.Sprint(avatarSize))
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := avatarClient.Do(req)
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("avatar answered %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, false, err
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, false, fmt.Errorf("avatar is not an image: %w", err)
	}
	return data, IsIdenticon(img), nil
}

// IsIdenticon reports whether an image is GitHub's default identicon: a light grey background with
// a padding of 1/12 of its width, and a 5 × 5 grid of blocks in one other colour, mirrored left to
// right (github.md "Profiles and pictures").
func IsIdenticon(img image.Image) bool {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 20 || h < 20 || w*10 < h*9 || h*10 < w*9 {
		return false
	}
	isBG := func(x, y int) bool {
		r, g, bl, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
		r, g, bl = r>>8, g>>8, bl>>8
		mx, mn := max(r, g, bl), min(r, g, bl)
		return mn >= 220 && mx-mn <= 16
	}
	// Every pixel is the background or close to one foreground colour.
	var fr, fg, fb, n float64
	step := max(1, w/96)
	for y := 0; y < h; y += step {
		for x := 0; x < w; x += step {
			if isBG(x, y) {
				continue
			}
			r, g, bl, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			fr, fg, fb, n = fr+float64(r>>8), fg+float64(g>>8), fb+float64(bl>>8), n+1
		}
	}
	if n == 0 {
		return false
	}
	fr, fg, fb = fr/n, fg/n, fb/n
	off := 0.0
	for y := 0; y < h; y += step {
		for x := 0; x < w; x += step {
			if isBG(x, y) {
				continue
			}
			r, g, bl, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			dr, dg, db := float64(r>>8)-fr, float64(g>>8)-fg, float64(bl>>8)-fb
			if dr*dr+dg*dg+db*db > 45*45 {
				off++
			}
		}
	}
	if off/n > 0.04 {
		return false
	}
	// The border is background, and the cells are solid and mirrored.
	pad := float64(w) / 12
	cell := (float64(w) - 2*pad) / 5
	for i := 0; i < w; i += step {
		if !isBG(i, 1) || !isBG(i, h-2) || !isBG(1, min(i, h-1)) || !isBG(w-2, min(i, h-1)) {
			return false
		}
	}
	var grid [5][5]bool
	filled := false
	for row := 0; row < 5; row++ {
		for col := 0; col < 5; col++ {
			cx := int(pad + cell*(float64(col)+0.5))
			cy := int(pad + cell*(float64(row)+0.5))
			grid[row][col] = !isBG(cx, cy)
			filled = filled || grid[row][col]
		}
	}
	if !filled {
		return false
	}
	for row := 0; row < 5; row++ {
		if grid[row][0] != grid[row][4] || grid[row][1] != grid[row][3] {
			return false
		}
	}
	return true
}
