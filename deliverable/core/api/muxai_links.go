package api

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"

	"most/core/store"
	tb "most/core/toolbroker"
)

const muxAILinkPrefix = "mux-local://v1/"

type muxAILink struct {
	Profile string `json:"p"`
	Account string `json:"a"`
	Chat    int64  `json:"c"`
	Kind    string `json:"k"`
	Target  int64  `json:"t,omitempty"`
}

// Keep the signing key with the local Store so existing replies work across Core restarts.
func (c *Core) muxAILinkKey(ctx context.Context, create bool) []byte {
	c.muxai.linkKeyMu.Lock()
	defer c.muxai.linkKeyMu.Unlock()
	if c.muxai.linkKey != nil {
		return c.muxai.linkKey
	}
	const scope, name = "muxai.local", "link_key"
	prefs, err := c.Store.Prefs(ctx, scope)
	if err != nil {
		return nil
	}
	key, err := base64.RawURLEncoding.DecodeString(prefs[name])
	if err == nil && len(key) == sha256.Size {
		c.muxai.linkKey = key
		return key
	}
	if !create || prefs[name] != "" {
		return nil
	}
	key = make([]byte, sha256.Size)
	if _, err := rand.Read(key); err != nil {
		return nil
	}
	if err := c.Store.SetPref(ctx, scope, name, base64.RawURLEncoding.EncodeToString(key)); err != nil {
		return nil
	}
	c.muxai.linkKey = key
	return key
}

func muxAILinkMAC(key []byte, token string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(muxAILinkPrefix + token))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (l muxAILink) url(key []byte) string {
	raw, _ := json.Marshal(l)
	token := base64.RawURLEncoding.EncodeToString(raw)
	return muxAILinkPrefix + token + "." + muxAILinkMAC(key, token)
}

func (c *Core) muxAILinkRecord(ctx context.Context, call *tb.Call, record tb.Record, cv *store.Conversation) tb.Record {
	if call.Source != tb.SourceMuxAI || cv.AccountID == "" {
		return record
	}
	link := muxAILink{Profile: call.Profile, Account: cv.AccountID, Chat: cv.ID, Kind: record.Kind}
	switch record.Kind {
	case "chat":
	case "message", "email", "person", "event":
		id, err := parseID(record.ItemID, record.Kind)
		if err != nil {
			return record
		}
		link.Target = id
	default:
		return record
	}
	if key := c.muxAILinkKey(ctx, true); key != nil {
		record.LocalLink = link.url(key)
	}
	return record
}

func (c *Core) muxAIItemLink(ctx context.Context, call *tb.Call, record tb.Record, cv *store.Conversation, it *store.Item) tb.Record {
	if call.Source != tb.SourceMuxAI || !muxAILinkItemMatches(cv, it, record.Kind) {
		return record
	}
	if it.Kind == "event" && !c.muxAILinkEventSurfaced(ctx, it) {
		return record
	}
	return c.muxAILinkRecord(ctx, call, record, cv)
}

func muxAILinkItemMatches(cv *store.Conversation, it *store.Item, kind string) bool {
	if it == nil || it.Kind != kind || it.ConversationID != cv.ID || it.AccountID != cv.AccountID ||
		it.Redacted || it.RelationType != "" {
		return false
	}
	switch kind {
	case "email":
		return chatDomain(cv) == tb.ScopeEmail
	case "message":
		return chatDomain(cv) == tb.ScopeChats
	case "event":
		_, ok := eventPayload(it)
		return ok && cv.Kind == store.ConversationKindEvent
	}
	return false
}

func (c *Core) muxAILinkEventSurfaced(ctx context.Context, it *store.Item) bool {
	page, err := c.reads.ChannelTimeline(ctx, it.ConversationID, store.TimelineQuery{
		AfterTS: it.TS, AfterID: it.ID, Limit: 1,
	})
	return err == nil && len(page) == 1 && page[0].ID == it.ID
}

type muxAILinkDestination struct {
	ConversationID int64       `json:"conversation_id,omitempty"`
	Title          string      `json:"title,omitempty"`
	Item           *store.Item `json:"item,omitempty"`
	PersonID       int64       `json:"person_id,omitempty"`
}

var errMuxAILinkUnavailable = errors.New("This Mux link is no longer available in the active profile.")

func (c *Core) resolveMuxAILink(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := parse[struct {
		Link    string `json:"link"`
		Profile string `json:"profile_id"`
	}](raw)
	if err != nil {
		return nil, errMuxAILinkUnavailable
	}
	suffix, ok := strings.CutPrefix(p.Link, muxAILinkPrefix)
	token, signature, signed := strings.Cut(suffix, ".")
	if !ok || !signed || len(token) > 2048 || len(signature) != 43 {
		return nil, errMuxAILinkUnavailable
	}
	key := c.muxAILinkKey(ctx, false)
	if key == nil || !hmac.Equal([]byte(signature), []byte(muxAILinkMAC(key, token))) {
		return nil, errMuxAILinkUnavailable
	}
	data, err := base64.RawURLEncoding.DecodeString(token)
	var link muxAILink
	if err != nil || json.Unmarshal(data, &link) != nil ||
		link.Profile == "" || link.Profile != p.Profile || link.Account == "" || link.Chat <= 0 {
		return nil, errMuxAILinkUnavailable
	}

	members, err := c.reads.LoadMembership(ctx)
	if err != nil || (p.Profile != store.EverythingProfile && members.Profile(p.Profile) == nil) {
		return nil, errMuxAILinkUnavailable
	}
	cv, err := c.reads.GetConversation(ctx, link.Chat)
	if err != nil || cv == nil || cv.AccountID != link.Account || !members.In(cv, p.Profile) {
		return nil, errMuxAILinkUnavailable
	}
	account, err := c.reads.GetAccount(ctx, link.Account)
	if err != nil || account == nil || account.Network != cv.Network {
		return nil, errMuxAILinkUnavailable
	}
	dest := muxAILinkDestination{ConversationID: cv.ID, Title: cv.Title}
	switch link.Kind {
	case "chat":
		if link.Target == 0 && chatDomain(cv) == tb.ScopeChats {
			return dest, nil
		}
	case "email", "message", "event":
		it, err := c.reads.GetItem(ctx, link.Target)
		if err == nil && muxAILinkItemMatches(cv, it, link.Kind) &&
			(link.Kind != "event" || c.muxAILinkEventSurfaced(ctx, it)) {
			// The native timeline loads the body and surrounding rows by exact item ID/time.
			dest.Item = &store.Item{ID: it.ID, Kind: it.Kind, ConversationID: it.ConversationID, TS: it.TS}
			return dest, nil
		}
	case "person":
		if chatDomain(cv) == "" {
			break
		}
		_, exists, err := c.reads.PersonDisplayName(ctx, link.Target)
		if err == nil && exists {
			convs, _, err := c.reads.PersonConversations(ctx, link.Target)
			if err == nil {
				for _, personChat := range convs {
					if personChat.ID == cv.ID {
						return muxAILinkDestination{PersonID: link.Target}, nil
					}
				}
			}
		}
	}
	return nil, errMuxAILinkUnavailable
}
