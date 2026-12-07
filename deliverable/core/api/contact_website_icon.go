package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"most/core/logos"
	"most/core/netguard"
	"most/core/store"
)

// publicWebsiteTransport validates every hop, including icon links and redirects.
type publicWebsiteTransport struct{ base *http.Transport }

func (t publicWebsiteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "https" || req.URL.User != nil || req.URL.Hostname() == "" ||
		(req.URL.Port() != "" && req.URL.Port() != "443") {
		return nil, errors.New("the website uses an unsupported link")
	}
	copy := req.Clone(req.Context())
	copy.Header.Del("Referer")
	return t.base.RoundTrip(copy)
}

func publicWebsiteClient() *http.Client {
	transport := &http.Transport{DialContext: netguard.DialPublic, TLSHandshakeTimeout: 5 * time.Second,
		MaxResponseHeaderBytes: 64 << 10, DisableKeepAlives: true}
	return &http.Client{Transport: publicWebsiteTransport{base: transport}}
}

func (c *Core) setContactWebsiteIcon(ctx context.Context, p contactDetailParams) error {
	u := contactWebsiteURL(p.Value)
	if u == nil || (u.Port() != "" && u.Port() != "443") || !strings.Contains(u.Hostname(), ".") {
		return errors.New("this website does not have a usable HTTPS host")
	}
	activeWebsite := func() error {
		ids, err := c.contactDetailIdentities(ctx, p.PersonID, p.ProfileID)
		if err != nil {
			return err
		}
		details, err := c.contactDetails(ctx, p.PersonID, p.ProfileID, ids)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(details.Rows, func(d contactDetailRow) bool { return d.Kind == "website" && d.Value == p.Value }) {
			return errors.New("this website is no longer saved on the contact")
		}
		return nil
	}
	if err := activeWebsite(); err != nil {
		return err
	}
	host := strings.TrimSuffix(u.Hostname(), ".")
	if strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return errors.New("this website does not have a usable HTTPS host")
	}
	fetcher := &logos.Fetcher{HTTP: publicWebsiteClient()}
	fetchContext, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	icon := fetcher.Favicon(fetchContext, host)
	if icon.Status != store.LogoOK || len(icon.PNG) == 0 {
		return errors.New("no usable website icon was found")
	}
	if err := activeWebsite(); err != nil {
		return err
	}
	hash, err := c.blobs.Put(icon.PNG)
	if err != nil {
		return err
	}
	if err = c.Store.SetPersonPhoto(ctx, p.PersonID, &store.PhotoChoice{Blob: string(c.blobs.URI(hash))}); err != nil {
		return err
	}
	change, err := c.people.Recompute(ctx)
	if err == nil {
		c.publishPeopleChange(change)
	}
	return err
}
