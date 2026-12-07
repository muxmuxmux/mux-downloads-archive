package api

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"image/jpeg"
	"io"
	"net/http"
	"strings"
	"time"

	"most/core/directory"
)

const (
	steamAvatarCDN      = "https://avatars.steamstatic.com/"
	steamDefaultAvatar  = "fef49e7fa7e1997310d705b2a6158ff8dc1cdfeb"
	steamEmptyAvatar    = "0000000000000000000000000000000000000000"
	steamAvatarMaxBytes = 512 << 10
)

var steamAvatarHTTP = &http.Client{
	Timeout:       5 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func validSteamAvatarHash(hash string) bool {
	if len(hash) != 40 || hash != strings.ToLower(hash) {
		return false
	}
	_, err := hex.DecodeString(hash)
	return err == nil
}

// steamRequestAvatarURL is the picture of a Steam friend request's sender, "" for Steam's default
// picture or an invalid hash.
func steamRequestAvatarURL(hash string) string {
	if !validSteamAvatarHash(hash) || hash == steamDefaultAvatar || hash == steamEmptyAvatar {
		return ""
	}
	return steamAvatarCDN + hash + "_full.jpg"
}

func fetchSteamAvatar(ctx context.Context, hash string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, steamAvatarCDN+hash+"_full.jpg", nil)
	if err != nil {
		return nil, err
	}
	resp, err := steamAvatarHTTP.Do(req)
	if err != nil {
		return nil, errors.New("Steam avatar download failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Steam avatar HTTP status %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, steamAvatarMaxBytes+1))
}

func (c *Core) refreshSteamAvatar(account, peer, hash string, fetch func(context.Context, string) ([]byte, error)) error {
	if !steamID(peer) || !validSteamAvatarHash(hash) {
		return errors.New("Invalid Steam avatar reference")
	}
	state, err := directory.LoadState(c.ctx, c.Store, account, steamNetwork)
	if err != nil || state.Mode == directory.ModeOff {
		return err
	}
	id, previous, err := c.Store.SteamAvatarTarget(c.ctx, account, peer, hash)
	if err != nil || id == 0 {
		return err
	}
	uri := ""
	if hash != steamDefaultAvatar && hash != steamEmptyAvatar {
		data, err := fetch(c.ctx, hash)
		if err != nil {
			return err
		}
		config, err := jpeg.DecodeConfig(bytes.NewReader(data))
		if err != nil || len(data) > steamAvatarMaxBytes || config.Width < 1 || config.Height < 1 || config.Width > 512 || config.Height > 512 {
			return errors.New("Invalid Steam avatar image")
		}
		if _, err = jpeg.Decode(bytes.NewReader(data)); err != nil {
			return errors.New("Invalid Steam avatar image")
		}
		blob, err := c.blobs.Put(data)
		if err != nil {
			return err
		}
		uri = string(c.blobs.URI(blob))
	}
	state, err = directory.LoadState(c.ctx, c.Store, account, steamNetwork)
	if err != nil || state.Mode == directory.ModeOff {
		return err
	}
	changed, err := c.Store.SetSteamAvatar(c.ctx, id, account, hash, previous, uri)
	if changed {
		c.steamRosterDirty.Store(true)
		c.markPeopleDirty()
	}
	return err
}
