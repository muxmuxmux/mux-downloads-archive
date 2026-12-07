package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"golang.org/x/net/html"

	"most/core/links"
	"most/core/logos"
	"most/core/secrets"
	"most/core/sources/gmail"
	"most/core/store"
)

// safeBrowsingKeyName names the user's Safe Browsing API key in the secret store (links.md).
const safeBrowsingKeyName = "safebrowsing/api_key"

// safeBrowsingWait is the longest a tap waits for Safe Browsing before opening as usual.
const safeBrowsingWait = 2 * time.Second

// linkSettingsView is the Links section of Settings → Privacy as the UI reads it.
func (c *Core) linkSettingsView() map[string]any {
	c.mu.Lock()
	s := c.settings
	c.mu.Unlock()
	openIn := "custom_tab"
	if s.LinkOpenBrowser {
		openIn = "browser"
	}
	return map[string]any{
		"warn": !s.LinkWarnOff, "open_in": openIn, "unwrap": !s.LinkUnwrapOff,
		"safe_browsing": s.SafeBrowsing, "has_key": c.safeBrowsingKey() != "",
	}
}

func (c *Core) safeBrowsingKey() string {
	if c.secrets == nil {
		return ""
	}
	key, err := c.secrets.Get(safeBrowsingKeyName)
	if err != nil {
		return ""
	}
	return key
}

type linkSettingsParams struct {
	Warn            *bool   `json:"warn"`
	OpenIn          *string `json:"open_in"`
	Unwrap          *bool   `json:"unwrap"`
	SafeBrowsing    *bool   `json:"safe_browsing"`
	SafeBrowsingKey *string `json:"safe_browsing_key"`
}

func (c *Core) setLinkSettings(p linkSettingsParams) error {
	if p.OpenIn != nil && *p.OpenIn != "custom_tab" && *p.OpenIn != "browser" {
		return errors.New("open_in is custom_tab or browser")
	}
	if p.SafeBrowsingKey != nil {
		if c.secrets == nil {
			return errors.New("no secret store")
		}
		key := strings.TrimSpace(*p.SafeBrowsingKey)
		var err error
		if key == "" {
			if err = c.secrets.Delete(safeBrowsingKeyName); errors.Is(err, secrets.ErrNotFound) {
				err = nil
			}
		} else {
			err = c.secrets.Put(safeBrowsingKeyName, key)
		}
		if err != nil {
			return err
		}
	}
	c.mu.Lock()
	if p.Warn != nil {
		c.settings.LinkWarnOff = !*p.Warn
	}
	if p.OpenIn != nil {
		c.settings.LinkOpenBrowser = *p.OpenIn == "browser"
	}
	if p.Unwrap != nil {
		c.settings.LinkUnwrapOff = !*p.Unwrap
	}
	if p.SafeBrowsing != nil {
		c.settings.SafeBrowsing = *p.SafeBrowsing
	}
	err := c.saveSettings()
	c.mu.Unlock()
	if err != nil {
		return err
	}
	c.publish(map[string]any{"type": "settings.changed", "settings": c.settingsView()})
	return nil
}

type linkCheckParams struct {
	URL        string `json:"url"`
	Text       string `json:"text"`
	ItemID     int64  `json:"item_id"`
	Reputation bool   `json:"reputation"`
}

// linkCheckResult is a link's verdict with the settings that decide what a tap does.
type linkCheckResult struct {
	links.Verdict
	Settings map[string]any `json:"settings"`
	// SafeBrowsing is "off", "checked" or "unavailable" (no key, a timeout or an error).
	SafeBrowsing string `json:"safe_browsing"`
}

// checkLink runs the on-device checks, with the email's sender verdict and link text, and the
// Safe Browsing check when asked and turned on (links.md).
func (c *Core) checkLink(ctx context.Context, p linkCheckParams) (*linkCheckResult, error) {
	if strings.TrimSpace(p.URL) == "" {
		return nil, errors.New("url is required")
	}
	var opt links.Options
	text := p.Text
	if p.ItemID > 0 {
		it, err := c.Store.GetItem(ctx, p.ItemID)
		if err != nil {
			return nil, err
		}
		if it != nil && it.Kind == "email" {
			if raw := c.emailRaw(it); raw != nil {
				from := gmail.SenderOf(raw)
				network, _, _ := strings.Cut(it.AccountID, ":")
				if conv, err := c.Store.GetConversation(ctx, it.ConversationID); err == nil && conv != nil && conv.Network != "" {
					network = conv.Network
				}
				if gmail.TopAuthResult(raw).Outcome(network, from) == "fail" {
					opt.SenderFailed = true
					opt.SenderDomain = logos.DomainOf(from)
				}
				if text == "" {
					text = emailLinkText(raw, p.URL)
				}
			}
		}
	}
	res := &linkCheckResult{Verdict: links.Check(p.URL, text, opt), Settings: c.linkSettingsView(), SafeBrowsing: "off"}
	c.mu.Lock()
	sbOn := c.settings.SafeBrowsing
	c.mu.Unlock()
	if p.Reputation && sbOn && res.Kind == links.KindWeb {
		res.SafeBrowsing = "unavailable"
		if key := c.safeBrowsingKey(); key != "" {
			c.mu.Lock()
			if c.linkSB.Client == nil {
				c.linkSB.Client = &http.Client{Timeout: safeBrowsingWait}
			}
			c.mu.Unlock()
			sctx, cancel := context.WithTimeout(ctx, safeBrowsingWait)
			defer cancel()
			targets := []string{res.URL}
			if res.Final != "" {
				targets = append(targets, res.Final)
			}
			ok := true
			for _, t := range targets {
				threats, err := c.linkSB.Lookup(sctx, key, t)
				if err != nil {
					// Never the address: only that the check failed.
					c.log.Warn().Err(errors.New(redactURLs(err.Error()))).Msg("Safe Browsing check failed")
					ok = false
					break
				}
				for _, th := range threats {
					res.Reasons = append([]links.Reason{{Code: "safe_browsing", Text: links.ThreatText(th), Danger: true}}, res.Reasons...)
				}
			}
			if ok {
				res.SafeBrowsing = "checked"
			}
		}
	}
	return res, nil
}

// redactURLs drops anything after "?" in an error, where a request's key and prefixes would be.
func redactURLs(s string) string {
	if i := strings.IndexByte(s, '?'); i >= 0 {
		return s[:i] + "?…"
	}
	return s
}

// emailRaw is an email's cached raw MIME, or nil.
func (c *Core) emailRaw(it *store.Item) []byte {
	if it.BlobRef == "" {
		return nil
	}
	path, err := c.blobs.PathFor(c.blobs.URI(it.BlobRef))
	if err != nil {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return raw
}

// emailLinkText is the visible text of the email's link to href; when several links go there
// with different texts, the first that claims an address wins, so a mismatch is never hidden.
func emailLinkText(raw []byte, href string) string {
	r, err := gmail.Render(raw, false)
	if err != nil || r == nil || r.Plain {
		return ""
	}
	return anchorText(r.HTML+r.Quoted, href)
}

// anchorText finds the text of the <a> elements of a fragment whose href is href.
func anchorText(fragment, href string) string {
	want := normalizeHref(href)
	doc, err := html.Parse(strings.NewReader(fragment))
	if err != nil {
		return ""
	}
	var texts []string
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "a" {
			for _, a := range n.Attr {
				if a.Key == "href" && normalizeHref(a.Val) == want {
					texts = append(texts, strings.Join(strings.Fields(nodeText(n)), " "))
				}
			}
			return
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(doc)
	for _, t := range texts {
		if links.Check(href, t, links.Options{}).TextDomain != "" {
			return t
		}
	}
	if len(texts) > 0 {
		return texts[0]
	}
	return ""
}

func nodeText(n *html.Node) string {
	if n.Type == html.TextNode {
		return n.Data
	}
	var b strings.Builder
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		b.WriteString(nodeText(ch))
		b.WriteByte(' ')
	}
	return b.String()
}

// normalizeHref compares addresses the way the web view reports them: parsed and written again,
// with the host lowercased, so escaping differences do not matter.
func normalizeHref(s string) string {
	s = strings.TrimSpace(s)
	u, err := url.Parse(s)
	if err != nil {
		return s
	}
	u.Host = strings.ToLower(u.Host)
	u.Scheme = strings.ToLower(u.Scheme)
	if u.Path == "" && u.Host != "" {
		u.Path = "/"
	}
	if d, err := url.QueryUnescape(u.RawQuery); err == nil {
		u.RawQuery = d
	}
	return u.String()
}

// handleLinks routes the link methods; ok is false for any other method.
func (c *Core) handleLinks(method string, params json.RawMessage) (result any, ok bool, err error) {
	switch method {
	case "link.check":
		p, err := parse[linkCheckParams](params)
		if err != nil {
			return nil, true, err
		}
		res, err := c.checkLink(c.ctx, p)
		return res, true, err
	case "settings.set_links":
		p, err := parse[linkSettingsParams](params)
		if err != nil {
			return nil, true, err
		}
		if err = c.setLinkSettings(p); err != nil {
			return nil, true, err
		}
		return c.settingsView(), true, nil
	}
	return nil, false, nil
}
