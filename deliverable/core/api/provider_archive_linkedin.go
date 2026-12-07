//go:build !no_linkedin

package api

import (
	"context"
	"crypto/subtle"
	"net/http"
	"time"

	linkedin "go.mau.fi/mautrix-linkedin/pkg/connector"
	"go.mau.fi/mautrix-linkedin/pkg/linkedingo"
)

func (c *Core) verifyLinkedInExportProfile(owner, cookie, agent string) bool {
	if cookie == "" || len(cookie) > 16384 || len(agent) > 1024 {
		return false
	}
	account, err := c.Store.GetAccount(c.ctx, owner)
	if err != nil || account == nil || account.Network != "linkedin" || account.LoginID == "" {
		return false
	}
	jar, err := linkedingo.NewJarFromCookieHeader(cookie)
	if err != nil || jar.GetCookie("li_at") == "" {
		return false
	}
	if login, err := c.bridgeLogin(account); err == nil {
		if meta, ok := login.Metadata.(*linkedin.UserLoginMetadata); ok && meta != nil && meta.Cookies != nil {
			if subtle.ConstantTimeCompare([]byte(meta.Cookies.GetCookie("li_at")), []byte(jar.GetCookie("li_at"))) == 1 {
				return true
			}
		}
	}
	ctx, cancel := context.WithTimeout(c.ctx, 12*time.Second)
	defer cancel()
	client := linkedingo.NewClient(ctx, linkedingo.NewURN(""), jar, "", "", "", linkedingo.Handlers{})
	if agent != "" {
		client.SetBrowserHeaders(http.Header{"User-Agent": {agent}})
	}
	profile, err := client.GetCurrentUserProfile(ctx)
	return err == nil && profile != nil && profile.MiniProfile.EntityURN.ID() == account.LoginID
}
