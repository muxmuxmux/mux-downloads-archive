package api

import (
	"encoding/json"
	"errors"
	"time"
)

func (c *Core) handleCalendarDeliveries(method string, params json.RawMessage) (any, error) {
	p, err := parse[struct {
		ProfileID      string `json:"profile_id"`
		From           int64  `json:"from"`
		To             int64  `json:"to"`
		Zone           string `json:"zone"`
		ConversationID int64  `json:"conversation_id"`
	}](params)
	if err != nil {
		return nil, err
	}
	zone, err := time.LoadLocation(p.Zone)
	if p.Zone == "" || err != nil {
		return nil, errors.New("invalid Calendar display time zone")
	}
	var from, to int64
	if method == "calendar.delivery_estimates" {
		interval := p.To - p.From
		if p.ConversationID != 0 || p.To <= p.From || interval <= 0 || interval > (734*24*time.Hour).Milliseconds() {
			return nil, errors.New("invalid delivery estimate interval")
		}
		from, to = p.From, p.To
	} else if p.ConversationID <= 0 {
		return nil, errors.New("invalid delivery conversation")
	}

	estimates, err := c.reads.CalendarDeliveryEstimates(c.ctx, p.ProfileID, from, to, c.now(), c.location(), zone)
	if err != nil {
		return nil, err
	}
	if method == "calendar.delivery_estimate" {
		for _, entry := range estimates {
			if entry.ConversationID == p.ConversationID {
				return entry, nil
			}
		}
		return nil, nil
	}
	return estimates, nil
}
