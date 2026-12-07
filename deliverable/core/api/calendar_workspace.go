package api

import (
	"encoding/json"
	"errors"

	"most/core/sources/devicecalendar"
	"most/core/store"
)

type workspaceCalendar struct {
	devicecalendar.Calendar
	AccountID   string `json:"account_id"`
	Shown       bool   `json:"shown"`
	Writable    bool   `json:"writable"`
	Source      string `json:"source,omitempty"`
	Origin      string `json:"origin,omitempty"`
	Status      string `json:"status,omitempty"`
	RefreshedAt int64  `json:"refreshed_at,omitempty"`
}

type calendarWorkspace struct {
	Calendars []workspaceCalendar `json:"calendars"`
	DefaultID string              `json:"default_id"`
}

func (c *Core) handleCalendarWorkspace(method string, params json.RawMessage) (*calendarWorkspace, error) {
	p, err := parse[struct {
		ProfileID string `json:"profile_id"`
		ID        string `json:"id"`
		On        bool   `json:"on"`
	}](params)
	if err != nil {
		return nil, err
	}
	scope := p.ProfileID
	if scope == "" {
		scope = store.EverythingProfile
	}
	out, err := c.calendarWorkspace(scope)
	if err != nil || method == "calendar.workspace" {
		return out, err
	}
	for _, cal := range out.Calendars {
		if cal.ID != p.ID {
			continue
		}
		prefScope := "calendar.workspace/" + scope
		switch method {
		case "calendar.workspace_visibility":
			v := "off"
			if p.On {
				v = "on"
			}
			err = c.Store.SetPref(c.ctx, prefScope, "show/"+cal.ID, v)
		case "calendar.workspace_default":
			if !cal.Writable || !cal.Shown {
				return nil, errors.New("choose a visible writable calendar")
			}
			err = c.Store.SetPref(c.ctx, prefScope, "default", cal.ID)
		}
		if err != nil {
			return nil, err
		}
		return c.calendarWorkspace(scope)
	}
	return nil, errors.New("calendar is unavailable in this profile")
}

func (c *Core) calendarWorkspace(profileID string) (*calendarWorkspace, error) {
	ctx := c.ctx
	accounts, all, err := c.Store.ProfileAccounts(ctx, profileID)
	if err != nil {
		return nil, err
	}
	sourcePrefs, err := c.Store.Prefs(ctx, devicecalendar.PrefScope)
	if err != nil {
		return nil, err
	}
	profilePrefs, err := c.Store.Prefs(ctx, "calendar.workspace/"+profileID)
	if err != nil {
		return nil, err
	}
	network := devicecalendar.NetworkAndroid
	if c.cfg.MacHost {
		network = devicecalendar.NetworkMac
	}
	var calendars []devicecalendar.Calendar
	if _, err := c.Store.SourceStateJSON(ctx, network, "calendars", &calendars); err != nil {
		return nil, err
	}
	out := &calendarWorkspace{Calendars: []workspaceCalendar{}}
	for _, cal := range calendars {
		accountID := devicecalendar.AccountID(network, cal.AccountType, cal.AccountName)
		if !all && !accounts[accountID] {
			continue
		}
		shown := devicecalendar.Included(cal, sourcePrefs)
		if v := profilePrefs["show/"+cal.ID]; v != "" {
			shown = v == "on"
		}
		writable := network == devicecalendar.NetworkAndroid && cal.Access >= 500
		out.Calendars = append(out.Calendars, workspaceCalendar{Calendar: cal, AccountID: accountID, Shown: shown, Writable: writable})
		if shown && writable && (out.DefaultID == "" || cal.ID == profilePrefs["default"]) {
			out.DefaultID = cal.ID
		}
	}
	subs, err := c.Store.ListAccountsByNetwork(ctx, store.CalendarFeedNetwork)
	if err != nil {
		return nil, err
	}
	for _, account := range subs {
		if !all && !accounts[account.ID] {
			continue
		}
		sub, ok, err := c.calendarSubscriptionState(account.ID)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		cal := devicecalendar.Calendar{ID: account.ID, Name: sub.Name, AccountType: store.CalendarFeedNetwork, Color: sub.Color, Visible: true}
		out.Calendars = append(out.Calendars, workspaceCalendar{Calendar: cal, AccountID: account.ID,
			Shown: profilePrefs["show/"+cal.ID] != "off", Source: "subscription", Origin: sub.Origin,
			Status: sub.Status, RefreshedAt: sub.RefreshedAt})
	}
	return out, nil
}

func (c *Core) calendarActivitySources(params json.RawMessage) ([]store.ActivitySource, error) {
	p, err := parse[struct {
		ItemID     int64  `json:"item_id"`
		ProfileID  string `json:"profile_id"`
		AccountID  string `json:"account_id"`
		CalendarID string `json:"calendar_id"`
		EventID    string `json:"event_id"`
		Start      *int64 `json:"start"`
	}](params)
	if err != nil {
		return nil, err
	}
	ctx := c.ctx
	accounts, all, err := c.Store.ProfileAccounts(ctx, p.ProfileID)
	if err != nil {
		return nil, err
	}
	empty := []store.ActivitySource{}
	itemID := p.ItemID
	if itemID == 0 {
		if p.AccountID == "" || p.CalendarID == "" || p.EventID == "" || p.Start == nil {
			return empty, nil
		}
		if !all && !accounts[p.AccountID] {
			return empty, nil
		}
		scope := p.ProfileID
		if scope == "" {
			scope = store.EverythingProfile
		}
		workspace, err := c.calendarWorkspace(scope)
		if err != nil {
			return nil, err
		}
		visible := false
		for _, calendar := range workspace.Calendars {
			if calendar.ID == p.CalendarID && calendar.AccountID == p.AccountID && calendar.Shown {
				visible = true
				break
			}
		}
		if !visible {
			return empty, nil
		}
		itemID, err = c.Store.CalendarOccurrenceItemID(ctx, p.AccountID, p.CalendarID, p.EventID, *p.Start)
		if err != nil || itemID == 0 {
			return empty, err
		}
	} else if !all {
		item, err := c.Store.GetItem(ctx, itemID)
		if err != nil || item == nil || !accounts[item.AccountID] {
			return empty, err
		}
	}
	sources, err := c.Store.ActivitySources(ctx, itemID)
	if all || err != nil {
		return sources, err
	}
	for _, source := range sources {
		if accounts[source.AccountID] {
			empty = append(empty, source)
		}
	}
	return empty, nil
}
