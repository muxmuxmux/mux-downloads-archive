//go:build !no_messenger

package api

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"most/core/graph"
	"most/core/networks"
	"most/core/people"
	"most/core/store"
)

func (c *Core) messengerStoriesEnabled(ctx context.Context) bool {
	return c.graph != nil && c.graph.State() == graph.StateOn && c.graph.SourceOn(ctx, graph.SourceMessengerStories)
}

func (c *Core) pollGraphMessenger(allowed bool) {
	if !allowed || !c.messengerStoriesEnabled(c.ctx) || !c.graphMessenger.TryLock() {
		return
	}
	c.sourcesWG.Add(1)
	go func() {
		defer c.sourcesWG.Done()
		defer c.graphMessenger.Unlock()
		if err := c.refreshMessengerStories(c.ctx, false); err != nil {
			c.log.Debug().Msg("Messenger Stories storage unavailable")
		}
	}()
}

// requestMessengerStoryRefresh is the user's pull: a spaced tray read in the background.
func (c *Core) requestMessengerStoryRefresh() {
	if !c.messengerStoriesEnabled(c.ctx) {
		return
	}
	if !c.graphMessenger.TryLock() {
		// Another read holds the tray; run this request once the bridge next connects.
		c.storyRefreshWait.hold("messenger")
		return
	}
	c.sourcesWG.Add(1)
	go func() {
		defer c.sourcesWG.Done()
		defer c.graphMessenger.Unlock()
		if err := c.refreshMessengerStories(c.ctx, true); err != nil {
			c.log.Debug().Msg("Messenger Stories storage unavailable")
		}
	}()
}

func (c *Core) refreshMessengerStories(ctx context.Context, manual bool) error {
	accounts, err := c.Store.ListAccountsByNetwork(ctx, "messenger")
	if err != nil {
		return err
	}
	for _, account := range accounts {
		if !c.messengerStoriesEnabled(ctx) {
			return nil
		}
		login, err := c.bridgeLogin(account)
		if err != nil {
			// Not ready yet (startup or reconnect): read the tray once the bridge connects.
			c.storyRefreshWait.hold("messenger")
			continue
		}
		start := c.graph.MessengerStoryReadStart
		if manual {
			start = func(ctx context.Context, account string, _ bool) (bool, error) {
				return c.graph.MessengerStoryManualStart(ctx, account)
			}
		}
		allowed, err := start(ctx, account.ID, false)
		if err != nil {
			return err
		}
		if !allowed {
			continue
		}
		buckets, status, err := networks.MessengerStoryTray(ctx, login)
		if err != nil {
			c.messengerStoryFailed(ctx, account.ID, status, err)
			continue
		}
		if !c.messengerStoriesEnabled(ctx) {
			return nil
		}
		var stories []graph.ProviderStory
		now := time.Now().Unix()
		for _, bucket := range buckets {
			owner := bucket.Owner
			id, parseErr := strconv.ParseInt(owner.ID, 10, 64)
			if parseErr != nil || id <= 0 || owner.ID == account.LoginID ||
				(owner.Type != "" && owner.Type != "User") || !messengerStoryToken(bucket.ID) {
				continue
			}
			start := len(stories)
			for _, edge := range bucket.Items.Edges[:min(25, len(bucket.Items.Edges))] {
				item := edge.Node
				if !messengerStoryToken(item.ID) || item.Created <= 0 || item.Expires <= now ||
					item.Expires <= item.Created || item.Expires > now+int64(7*24*time.Hour/time.Second) {
					continue
				}
				isNote := strings.Contains(strings.ToLower(item.Card.Type), "note")
				if isNote && strings.TrimSpace(item.Card.Text) == "" {
					continue
				}
				story := graph.ProviderStory{Author: owner.ID, Identity: owner.ID, Reel: bucket.ID, Media: item.ID, Story: graph.Story{
					Key: messengerStoryKey(account.ID, bucket.ID, item.ID), Network: "messenger", Kind: "text",
					Text: "Facebook story", Stub: true, TS: item.Created * 1000, Expire: item.Expires * 1000, Viewed: item.Seen.Viewed,
				}}
				if isNote {
					story.Story.Text, story.Stub = item.Card.Text, false
				}
				stories = append(stories, story)
			}
			if len(stories) > start {
				identity, created, err := c.Store.EnsureIdentity(ctx, "messenger", owner.ID, "")
				if err != nil {
					return err
				}
				if created && owner.Name != "" {
					if err := c.Store.SetIdentityName(ctx, identity, owner.Name); err != nil {
						return err
					}
				}
				if err := c.Store.AddIdentitySource(ctx, identity, account.ID, store.OriginLookup, "", 0); err != nil {
					return err
				}
				if _, err := people.Resolve(ctx, c.Store, identity); err != nil {
					return err
				}
			}
		}
		if err := c.graph.SaveMessengerStories(ctx, account.ID, stories); err != nil {
			return err
		}
		outcome := "stories_projected"
		if len(buckets) == 0 {
			outcome = "empty_collection"
		} else if len(stories) == 0 {
			outcome = "no_eligible_items"
		}
		c.log.Info().Str("outcome", outcome).Int("buckets", len(buckets)).Int("items", len(stories)).Msg("Messenger story tray refreshed")
		if len(stories) > 0 {
			c.storiesChanged()
		}
	}
	return nil
}

func messengerStoryToken(id string) bool {
	return id != "" && len(id) <= 512
}

func messengerStoryKey(account, bucket, item string) string {
	return "fb:" + base64.RawURLEncoding.EncodeToString([]byte(account)) + ":" +
		base64.RawURLEncoding.EncodeToString([]byte(bucket)) + ":" + base64.RawURLEncoding.EncodeToString([]byte(item))
}

func (c *Core) messengerStoryFailed(ctx context.Context, account string, status int, err error) {
	reason := "response_unavailable"
	var diagnostic networks.MessengerStoryDiagnostic
	if errors.As(err, &diagnostic) {
		reason = diagnostic.Reason
	} else if errors.Is(err, networks.ErrMessengerStorySession) {
		reason = "session_unavailable"
	} else if errors.Is(err, networks.ErrMessengerStoryRateLimit) {
		reason = "rate_limited"
	}
	event := c.log.Info().Str("reason", reason).Int("http_class", status/100)
	if diagnostic.Class != "" {
		event.Str("error_class", diagnostic.Class)
	}
	if diagnostic.Code > 0 {
		event.Int("graphql_code", diagnostic.Code)
	}
	if len(diagnostic.Keys) != 0 {
		event.Strs("response_keys", diagnostic.Keys)
	}
	event.Msg("Messenger story read stopped")

	challenge := errors.Is(err, networks.ErrMessengerStoryChallenge)
	if !challenge && !errors.Is(err, networks.ErrMessengerStoryRateLimit) {
		return
	}
	if c.graph.MessengerStoryStop(ctx, account, 24*time.Hour, challenge) != nil {
		c.log.Warn().Msg("Could not persist Messenger story backoff")
	}
}

func (c *Core) loadMessengerStory(ctx context.Context, personID int64, key string, accounts map[string]bool) error {
	if !c.messengerStoriesEnabled(ctx) || !c.graphMessenger.TryLock() {
		return networks.ErrMessengerStoryResponse
	}
	defer c.graphMessenger.Unlock()
	accountID, target, err := c.graph.MessengerStoryForLoad(ctx, personID, key, accounts)
	if err != nil {
		return err
	}
	account, err := c.Store.GetAccount(ctx, accountID)
	if err != nil {
		return err
	}
	login, err := c.bridgeLogin(account)
	if err != nil {
		return err
	}
	allowed, err := c.graph.MessengerStoryReadStart(ctx, accountID, true)
	if err != nil {
		return err
	}
	if !allowed {
		return networks.ErrMessengerStoryResponse
	}
	mediaURL, kind, status, err := networks.MessengerStoryMedia(ctx, login, target.Reel, target.Media)
	if err != nil {
		c.messengerStoryFailed(ctx, accountID, status, err)
		return err
	}
	data, mime, err := downloadMessengerStory(ctx, mediaURL, kind)
	if err != nil {
		c.messengerStoryFailed(ctx, accountID, 0, err)
		return err
	}
	if !c.messengerStoriesEnabled(ctx) || target.Expire <= time.Now().UnixMilli() {
		return networks.ErrMessengerStoryResponse
	}
	target.BlobRef, err = c.blobs.Put(data)
	if err != nil {
		return err
	}
	target.Stub, target.Kind, target.Mime, target.Text = false, kind, mime, ""
	if err = c.graph.SaveMessengerStories(ctx, accountID, []graph.ProviderStory{target}); err != nil {
		return err
	}
	c.log.Info().Str("kind", kind).Int("http_class", status/100).Msg("Messenger story media loaded")
	c.storiesChanged()
	return nil
}

func downloadMessengerStory(ctx context.Context, raw, kind string) ([]byte, string, error) {
	uri, err := url.Parse(raw)
	if err != nil || uri.Scheme != "https" || uri.User != nil || uri.Port() != "" ||
		!strings.HasSuffix(uri.Hostname(), ".fbcdn.net") {
		return nil, "", networks.ErrMessengerStoryResponse
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, uri.String(), nil)
	if err != nil {
		return nil, "", networks.ErrMessengerStoryResponse
	}
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		return nil, "", networks.ErrMessengerStoryResponse
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusTooManyRequests {
		return nil, "", networks.ErrMessengerStoryRateLimit
	}
	const limit = 20 << 20
	if response.StatusCode != http.StatusOK || response.ContentLength > limit {
		return nil, "", networks.ErrMessengerStoryResponse
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	mime := http.DetectContentType(data)
	if err != nil || len(data) > limit || !strings.HasPrefix(mime, kind+"/") {
		return nil, "", networks.ErrMessengerStoryResponse
	}
	return data, mime, nil
}

func (c *Core) markMessengerStorySeen(target *graph.SeenTarget, permit networks.StoryReceiptPermit) networks.WhatsAppStoryReceipt {
	account, err := c.reads.GetAccount(c.ctx, target.AccountID)
	if err != nil || account == nil || account.Network != "messenger" {
		return networks.WhatsAppReceiptUnavailable
	}
	login, err := c.bridgeLogin(account)
	if err != nil {
		return networks.WhatsAppReceiptDisconnected
	}
	outcome, status, err := networks.MessengerMarkStorySeen(c.ctx, login, target.MessengerBucketID, target.MessengerStoryID, permit)
	if err != nil {
		c.messengerStoryFailed(c.ctx, target.AccountID, status, err)
	}
	c.log.Info().Str("outcome", string(outcome)).Msg("Messenger story seen receipt")
	return outcome
}
