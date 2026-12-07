package api

import (
	"encoding/json"
	"slices"
	"sort"
	"strings"

	"most/core/directory"
	"most/core/localmx"
	"most/core/networks"
)

// Contact presence for the hub strip's online tier (chat-networks.md "Contact presence"). Only
// presence a connected session already received counts, and only "online" does.

// contactPresence keeps received Messenger, Telegram and WhatsApp presence in memory: account ID -> native ID -> online
// until (Unix ms), with each account's network.
type contactPresence struct {
	accounts map[string]map[string]int64
	network  map[string]string
}

func (c *Core) onContactPresence(e networks.ContactPresenceEvent) {
	if e.Login == nil || e.Network == "" {
		return
	}
	account := localmx.AccountID(e.Network, e.Login.ID)
	if e.Connected {
		c.ownPresenceChanged(account)
		return
	}
	nowMS := c.now().UnixMilli()
	c.presenceMu.Lock()
	if c.presence.accounts == nil {
		c.presence.accounts = make(map[string]map[string]int64)
		c.presence.network = make(map[string]string)
	}
	c.presence.network[account] = e.Network
	online := c.presence.accounts[account]
	changed := false
	if e.Reset && len(online) > 0 {
		online, changed = nil, true
	}
	for _, contact := range e.Contacts {
		if contact.NativeID == "" {
			continue
		}
		until := contact.Expires.UnixMilli()
		if !contact.Online || contact.Expires.IsZero() || until <= nowMS {
			if _, ok := online[contact.NativeID]; ok {
				delete(online, contact.NativeID)
				changed = true
			}
			continue
		}
		if online == nil {
			online = make(map[string]int64)
		}
		if online[contact.NativeID] == 0 {
			changed = true
		}
		online[contact.NativeID] = until
	}
	c.presence.accounts[account] = online
	c.presenceMu.Unlock()
	if changed {
		c.publish(map[string]any{"type": "presence.changed"})
	}
}

// onlineContact is one person in the online tier.
type onlineContact struct {
	PersonID int64    `json:"person_id"`
	Name     string   `json:"name"`
	Avatar   string   `json:"avatar"`
	Networks []string `json:"networks"`
}

func (c *Core) handlePresence(raw json.RawMessage) (any, error) {
	p, err := parse[struct {
		ProfileID string `json:"profile_id"`
	}](raw)
	if err != nil {
		return nil, err
	}
	return c.onlinePeople(p.ProfileID)
}

func (c *Core) onlinePeople(profileID string) ([]onlineContact, error) {
	allowed, all, err := c.reads.ProfileAccounts(c.ctx, profileID)
	if err != nil {
		return nil, err
	}
	inProfile := func(account string) bool { return all || allowed[account] }
	nowMS := c.now().UnixMilli()
	// network -> account -> native IDs online
	sessions := map[string]map[string][]string{}
	add := func(network, account, native string) {
		if !inProfile(account) {
			return
		}
		if sessions[network] == nil {
			sessions[network] = map[string][]string{}
		}
		sessions[network][account] = append(sessions[network][account], native)
	}
	c.presenceMu.Lock()
	for account, online := range c.presence.accounts {
		network := c.presence.network[account]
		for native, until := range online {
			if until > nowMS {
				add(network, account, native)
			}
		}
	}
	c.presenceMu.Unlock()
	c.steamPresence.Range(func(key, value any) bool {
		account := key.(string)
		for friend, persona := range value.(map[string]steamPersona) {
			if steamOnline(persona) {
				add(steamNetwork, account, friend)
			}
		}
		return true
	})
	discord, err := c.Store.DiscordOnline(c.ctx, nowMS)
	if err != nil {
		return nil, err
	}
	for _, row := range discord {
		add("discord", row.AccountID, row.NativeID)
	}
	byPerson := map[int64]*onlineContact{}
	for network, accounts := range sessions {
		for account, natives := range accounts {
			if network == steamNetwork {
				connected, err := c.steamAccountConnected(account)
				if err != nil {
					return nil, err
				}
				if !connected {
					continue
				}
			}
			people, err := c.Store.PeopleForIdentities(c.ctx, network, account, natives)
			if err != nil {
				return nil, err
			}
			for _, person := range people {
				row := byPerson[person.ID]
				if row == nil {
					row = &onlineContact{PersonID: person.ID, Name: person.Name, Avatar: person.Avatar}
					byPerson[person.ID] = row
				}
				if !slices.Contains(row.Networks, network) {
					row.Networks = append(row.Networks, network)
				}
			}
		}
	}
	out := make([]onlineContact, 0, len(byPerson))
	for _, row := range byPerson {
		sort.Strings(row.Networks)
		out = append(out, *row)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name)
		if a != b {
			return a < b
		}
		return out[i].PersonID < out[j].PersonID
	})
	return out, nil
}

// steamOnline is Steam's plain Online state. Busy, away and the looking-to states do not count,
// and a friend in a game is a status, not presence.
func steamOnline(p steamPersona) bool { return p.status == "Online" && !p.inGame }

// steamAccountConnected matches steam.playing: a connected account whose friend directory is on.
func (c *Core) steamAccountConnected(account string) (bool, error) {
	acc, err := c.Store.GetAccount(c.ctx, account)
	if err != nil || acc == nil || acc.State != "CONNECTED" {
		return false, err
	}
	state, err := directory.LoadState(c.ctx, c.Store, account, steamNetwork)
	return err == nil && state.Mode != directory.ModeOff, err
}
