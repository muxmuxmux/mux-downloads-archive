package api

import (
	"context"
	"encoding/json"
	"errors"

	"most/core/store"
	trk "most/core/tracking"
)

const (
	noticeChat     = "chat"
	noticeEmail    = "email"
	noticeCalendar = "calendar"
	noticeShopping = "shopping"
	noticeFlights  = "flights"
	noticeRides    = "rides"
	noticeStays    = "stays"
	noticeScope    = "notification_categories"
)

var noticeCategories = []string{noticeChat, noticeEmail, noticeCalendar, noticeShopping, noticeFlights, noticeRides, noticeStays}

type categoryNoticeSetting struct {
	Enabled bool  `json:"enabled"`
	SinceTS int64 `json:"since_ts,omitempty"`
}

type notificationCategorySettings struct {
	Categories map[string]categoryNoticeSetting `json:"categories"`
}

func (ns notificationCategorySettings) allows(category string, ts int64) bool {
	s, ok := ns.Categories[category]
	return !ok || s.Enabled && (ts == 0 || ts >= s.SinceTS)
}

func (ns notificationCategorySettings) earliest(category string, to int64) int64 {
	if !ns.allows(category, 0) {
		return to
	}
	return ns.Categories[category].SinceTS
}

func (c *Core) notificationCategories(ctx context.Context) (notificationCategorySettings, error) {
	prefs, err := c.Store.Prefs(ctx, noticeScope)
	out := notificationCategorySettings{Categories: make(map[string]categoryNoticeSetting, len(noticeCategories))}
	if err != nil {
		return out, err
	}
	for _, key := range noticeCategories {
		s := categoryNoticeSetting{Enabled: true}
		if v := prefs[key]; v != "" {
			if err := json.Unmarshal([]byte(v), &s); err != nil {
				return out, err
			}
		}
		out.Categories[key] = s
	}
	return out, nil
}

func (c *Core) noticeAllowed(ctx context.Context, kind string, ts int64) bool {
	if kind == "" {
		return true
	}
	ns, err := c.notificationCategories(ctx)
	return err == nil && ns.allows(kind, ts)
}

func (c *Core) handleNotificationCategories(method string, raw json.RawMessage) (any, error) {
	switch method {
	case "notifications.categories":
		return c.notificationCategories(c.ctx)
	case "notifications.category.set":
		p, err := parse[struct {
			Category string `json:"category"`
			Enabled  *bool  `json:"enabled"`
		}](raw)
		if err != nil {
			return nil, err
		}
		c.noticeCategoryMu.Lock()
		defer c.noticeCategoryMu.Unlock()
		ns, err := c.notificationCategories(c.ctx)
		if err != nil {
			return nil, err
		}
		current, exists := ns.Categories[p.Category]
		if !exists || p.Enabled == nil {
			return nil, errors.New("choose a notification category and whether it is enabled")
		}
		if current.Enabled == *p.Enabled {
			return ns, nil
		}
		next := categoryNoticeSetting{Enabled: *p.Enabled, SinceTS: c.now().UnixMilli()}
		encoded, err := json.Marshal(next)
		if err != nil {
			return nil, err
		}
		if err = c.Store.SetPref(c.ctx, noticeScope, p.Category, string(encoded)); err != nil {
			return nil, err
		}
		ns.Categories[p.Category] = next
		c.publish(map[string]any{"type": "notifications.categories.changed", "categories": ns.Categories})
		return ns, nil
	default:
		return nil, errors.New("unknown notification categories method")
	}
}

func trackingNoticeCategory(kind string) string {
	switch kind {
	case trk.KindDelivery, trk.KindOrder, trk.KindPriceWatch, trk.KindListing:
		return noticeShopping
	case trk.KindFlight:
		return noticeFlights
	case trk.KindRide, trk.KindCar:
		return noticeRides
	case trk.KindLodging:
		return noticeStays
	default:
		return ""
	}
}

func conversationNoticeCategory(conv *store.Conversation) string {
	if conv == nil {
		return noticeChat
	}
	switch {
	case conv.Kind == store.ConversationKindEvent:
		return noticeCalendar
	case conv.Kind == "email_thread" || isEmailNetwork(conv.Network):
		return noticeEmail
	case conv.Kind == "tracking" || conv.Network == "tracking":
		return ""
	default:
		return noticeChat
	}
}

func (c *Core) itemNoticeCategory(ctx context.Context, conv *store.Conversation, it *store.Item) (kind string, ts int64) {
	ts = it.TS
	switch it.Kind {
	case "tracking":
		kind = c.trackingConversationNotice(ctx, it.ConversationID)
		var p struct {
			DueTS int64 `json:"notice_due_ts"`
		}
		_ = json.Unmarshal(it.Payload, &p)
		if p.DueTS > 0 {
			ts = p.DueTS
		}
	case "email":
		kind = noticeEmail
	default:
		kind = conversationNoticeCategory(conv)
	}
	return kind, ts
}

func (c *Core) trackingConversationNotice(ctx context.Context, convID int64) string {
	var kind string
	if err := c.Store.DB.QueryRowContext(ctx, "SELECT kind FROM most_tracking WHERE conversation_id = ?", convID).Scan(&kind); err != nil {
		return ""
	}
	return trackingNoticeCategory(kind)
}
