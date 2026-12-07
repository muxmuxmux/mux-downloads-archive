package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"most/core/netguard"
	"most/core/store"
)

// The requester's picture on a request (requests.md "Notifications"): the same picture a message
// notification shows for its sender, else the picture the network sent with the request, kept in
// the blob store.

const (
	// requestAvatarStatePrefix keys, in the account's source state, the blob URI a request
	// picture's web address was downloaded to, so a later read does not download it again.
	requestAvatarStatePrefix = "requests/avatar/"
	requestAvatarMaxBytes    = 2 << 20
	requestAvatarTimeout     = 5 * time.Second
)

// requestAvatarHosts are the only hosts a request picture is downloaded from: the networks' own
// avatar hosts, as their sources report them.
var requestAvatarHosts = map[string]bool{
	"cdn.discordapp.com":            true,
	"avatars.githubusercontent.com": true,
	"avatars.steamstatic.com":       true,
}

var requestAvatarHTTP = &http.Client{
	Timeout: requestAvatarTimeout,
	Transport: &http.Transport{DialContext: netguard.DialPublic, TLSHandshakeTimeout: requestAvatarTimeout,
		ResponseHeaderTimeout: requestAvatarTimeout},
	CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("redirect refused") },
}

// fetchRequestAvatarURL downloads one picture; tests replace it.
var fetchRequestAvatarURL = func(ctx context.Context, raw string) ([]byte, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || !requestAvatarHosts[u.Hostname()] {
		return nil, errors.New("request picture host refused")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := requestAvatarHTTP.Do(req)
	if err != nil {
		return nil, errors.New("request picture download failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("request picture HTTP status %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, requestAvatarMaxBytes+1))
}

func isWebAddress(raw string) bool {
	return strings.HasPrefix(raw, "https://") || strings.HasPrefix(raw, "http://")
}

// cachedRequestAvatar maps a request picture to its local blob URI without downloading: a blob URI
// stays, a web address already downloaded becomes its blob, and anything else stays as it is.
func (c *Core) cachedRequestAvatar(ctx context.Context, accountID, raw string) string {
	if !isWebAddress(raw) {
		return raw
	}
	if uri, err := c.Store.SourceState(ctx, accountID, requestAvatarStatePrefix+raw); err == nil && uri != "" {
		return uri
	}
	return raw
}

// localRequestAvatar is cachedRequestAvatar that downloads a web address it has not seen, once,
// within a short time limit. It returns "" when the picture cannot be had.
func (c *Core) localRequestAvatar(ctx context.Context, accountID, raw string) string {
	got := c.cachedRequestAvatar(ctx, accountID, raw)
	if !isWebAddress(got) {
		return got
	}
	ctx, cancel := context.WithTimeout(ctx, requestAvatarTimeout)
	defer cancel()
	data, err := fetchRequestAvatarURL(ctx, raw)
	if err != nil || len(data) == 0 || len(data) > requestAvatarMaxBytes {
		c.log.Debug().Err(err).Str("account", accountID).Msg("Request picture not downloaded")
		return ""
	}
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err != nil || cfg.Width < 1 || cfg.Height < 1 {
		return ""
	}
	hash, err := c.blobs.Put(data)
	if err != nil {
		return ""
	}
	uri := string(c.blobs.URI(hash))
	_ = c.Store.SetSourceState(ctx, accountID, requestAvatarStatePrefix+raw, uri)
	return uri
}

// localRequestAvatars downloads the pictures of a read's requests into the blob store, so the
// stored rows keep local pictures.
func (c *Core) localRequestAvatars(ctx context.Context, accountID string, reqs []*store.StoredRequest) {
	for _, r := range reqs {
		if isWebAddress(r.Avatar) {
			r.Avatar = c.localRequestAvatar(ctx, accountID, r.Avatar)
		}
	}
}

// requesterKey is the native ID of the person who sent a stored request on its network, or "" when
// the request is not from a person (an organization invitation).
func requesterKey(r *store.StoredRequest) string {
	switch r.Kind {
	case store.RequestFriend:
		return r.NativeID
	case store.RequestChat, store.RequestRepoInvite:
		return r.Handle
	}
	return ""
}

// identityNotificationAvatar is the picture a notification shows for an identity (apps.md "Android
// notifications", Avatars): the person's, which honours a chosen or contact photo, else the
// identity's own network picture. An email sender's also falls back to their sender logo.
func (c *Core) identityNotificationAvatar(ctx context.Context, identityID int64, email bool) string {
	got := c.Store.PersonAvatarOfIdentity
	if email {
		got = c.Store.EmailSenderAvatarOfIdentity
	}
	if avatar, err := got(ctx, identityID); err == nil && avatar != "" {
		return avatar
	}
	if ident, err := c.Store.GetIdentity(ctx, identityID); err == nil && ident != nil && ident.Avatar != "" {
		return ident.Avatar
	}
	return ""
}

// storedRequestPicture is a stored request's requester picture for its notification: the known
// person's picture, else the request's own picture, downloaded when it is still a web address.
func (c *Core) storedRequestPicture(ctx context.Context, r *store.StoredRequest) string {
	if key := requesterKey(r); key != "" && r.Network != "" {
		if ids, err := c.Store.IdentityIDsByNative(ctx, r.Network, []string{key}); err == nil {
			if id, ok := ids[key]; ok {
				if avatar := c.identityNotificationAvatar(ctx, id, false); avatar != "" {
					return avatar
				}
			}
		}
	}
	avatar := c.localRequestAvatar(ctx, r.AccountID, r.Avatar)
	if avatar != r.Avatar && avatar != "" && r.ID != 0 {
		// Keep the downloaded picture with the request, for the Requests view.
		_ = c.Store.SetRequestAvatar(ctx, r.ID, avatar)
		r.Avatar = avatar
	}
	return avatar
}

// messageRequestPicture is a message request's requester picture: its first sender's, as a
// message notification would show it, else, in a one-to-one chat, the chat's picture.
func (c *Core) messageRequestPicture(ctx context.Context, conv *store.Conversation) string {
	if sender, err := c.Store.FirstIncomingSender(ctx, conv.ID); err == nil && sender != 0 {
		if avatar := c.identityNotificationAvatar(ctx, sender, false); avatar != "" {
			return avatar
		}
	}
	return c.Store.ChatPicture(ctx, conv)
}
