package directory

import (
	"bytes"
	"context"
	"errors"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"time"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	searchAvatarPerQuery = 4
	searchAvatarPerDay   = 24
	searchAvatarUsage    = "search_avatar"
)

// withAvatarPreviews enriches an already emitted account result. The current search context owns
// all its callbacks and nothing in this path writes avatars to the identity or media stores.
func (l *Live) withAvatarPreviews(ctx context.Context, res Result, slots chan struct{}) (Result, bool) {
	eligible := func(hit *Hit) bool {
		return hit.Avatar == "" && hit.searchAvatar != nil && hit.UserID != "" &&
			hit.AccountID == res.AccountID && hit.Network == res.Network
	}
	var candidates []int
	for i, hit := range res.Hits {
		if eligible(hit) {
			candidates = append(candidates, i)
			if len(candidates) == searchAvatarPerQuery {
				break
			}
		}
	}
	if len(candidates) == 0 {
		return res, false
	}
	timer := time.NewTimer(350 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return res, false
	case <-timer.C:
	}
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	// The first event can still be in use by its receiver. Copy each updated row.
	updated := append([]*Hit(nil), res.Hits...)
	changed := false
	for _, i := range candidates {
		hit := *updated[i]
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			res.Hits = updated
			return res, changed
		}
		if !l.claimSearchAvatar(ctx, res.AccountID, res.Network) {
			<-slots
			break
		}
		request, stop := context.WithTimeout(ctx, 3*time.Second)
		data, err := hit.searchAvatar(request)
		requestErr := request.Err()
		stop()
		if requestErr == nil && err == nil {
			hit.AvatarPreview = searchAvatarThumbnail(data)
		}
		<-slots
		if err != nil {
			if l.searchAvatarBackoff(ctx, res.AccountID, res.Network, err) {
				break
			}
			continue
		}
		if len(hit.AvatarPreview) > 0 {
			updated[i] = &hit
			changed = true
		}
	}
	res.Hits = updated
	return res, changed
}

func (l *Live) claimSearchAvatar(ctx context.Context, account, network string) bool {
	l.state.Lock()
	defer l.state.Unlock()
	now := l.now()
	st, err := LoadState(ctx, l.Store, account, network)
	if err != nil || st.BackingOff(now) || st.UsedToday(now, searchAvatarUsage) >= searchAvatarPerDay {
		return false
	}
	st.use(now, searchAvatarUsage)
	return st.Save(ctx, l.Store, account) == nil
}

func (l *Live) searchAvatarBackoff(ctx context.Context, account, network string, err error) bool {
	var delay *RateLimitError
	err = Classify(err)
	// Store only the error class and wait. A connector error may contain a signed image URL.
	switch {
	case errors.As(err, &delay):
		err = &RateLimitError{Wait: delay.Wait, Err: ErrRateLimited}
	case errors.Is(err, ErrRateLimited):
		err = ErrRateLimited
	case errors.Is(err, ErrChallenge):
		err = ErrChallenge
	case errors.Is(err, ErrAuth):
		err = ErrAuth
	default:
		return false
	}
	l.state.Lock()
	defer l.state.Unlock()
	if st, loadErr := LoadState(ctx, l.Store, account, network); loadErr == nil && st.Fail(l.now(), err) {
		_ = st.Save(ctx, l.Store, account)
	}
	return true
}

func searchAvatarThumbnail(data []byte) []byte {
	if len(data) == 0 || len(data) > 1024*1024 {
		return nil
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 2048 || cfg.Height > 2048 {
		return nil
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	const side = 108
	width, height := cfg.Width, cfg.Height
	if longest := max(width, height); longest > side {
		width, height = max(1, width*side/longest), max(1, height*side/longest)
	}
	thumb := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.ApproxBiLinear.Scale(thumb, thumb.Bounds(), img, img.Bounds(), draw.Src, nil)
	var output bytes.Buffer
	if jpeg.Encode(&output, thumb, &jpeg.Options{Quality: 82}) != nil {
		return nil
	}
	return output.Bytes()
}
