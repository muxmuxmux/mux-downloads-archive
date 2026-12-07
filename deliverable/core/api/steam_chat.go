package api

import (
	"errors"
	"maps"
	"strings"
	"unicode"

	"most/core/directory"
	"most/core/people"
	"most/core/store"
)

func (c *Core) steamChatOptions(person *people.PersonDetail, allowed map[string]bool, all bool) []*NewChatOption {
	out := []*NewChatOption{}
	if !c.steamEnabled() || person.IsSelf {
		return out
	}
	for _, identity := range person.Identities {
		if identity.Network != steamNetwork || !steamID(identity.NativeID) {
			continue
		}
		for _, source := range identity.Sources {
			if !steamFriendSource(source) || !all && !allowed[source.AccountID] {
				continue
			}
			account, err := c.Store.GetAccount(c.ctx, source.AccountID)
			if err != nil || account == nil || account.Network != steamNetwork || account.LoginID == identity.NativeID {
				continue
			}
			option := &NewChatOption{
				Network: steamNetwork, DisplayName: "Steam", IdentityID: identity.ID, AccountID: account.ID,
				Handle: identityHandle(identity), Known: "Steam friend",
				ProfileURL: "https://steamcommunity.com/profiles/" + identity.NativeID,
				Available:  account.State == "CONNECTED",
			}
			state, err := directory.LoadState(c.ctx, c.Store, account.ID, steamNetwork)
			session, ready := c.steamPresence.Load(account.ID)
			switch {
			case err != nil || state.Mode == directory.ModeOff:
				option.Available = false
				option.Reason = "Steam Friends sync is disabled for this account"
			case !option.Available:
				option.Reason = "Connect this Steam account to message this friend"
			case !ready:
				option.Available = false
				option.Reason = "Steam is loading friends for this account"
			default:
				presence := session.(map[string]steamPersona)[identity.NativeID]
				option.SteamStatus, option.SteamGame = presence.status, presence.game
				option.SteamInGame = presence.inGame
				option.SteamRichPresence = presence.richPresence
				option.SteamLastOnline = presence.lastOnline
			}

			for _, channel := range person.Channels {
				if channel.AccountID == account.ID && channel.NativeID == account.ID+"/"+identity.NativeID && !channel.Request {
					option.Available = false
					option.Reason = "Open the existing Steam conversation"
					break
				}
			}
			out = append(out, option)
		}
	}
	return out
}

func steamFriendSource(source *store.IdentitySource) bool {
	return source.Origin == store.OriginDirectory && source.Relation == "friend"
}

func (c *Core) steamFriendTarget(account string, personID, identityID int64, profileID string) (map[string]string, error) {
	unavailable := errors.New("This Steam friend is unavailable on the selected account")
	allowed, all, err := c.reads.ProfileAccounts(c.ctx, profileID)
	if err != nil || !all && !allowed[account] {
		return nil, unavailable
	}
	state, err := directory.LoadState(c.ctx, c.Store, account, steamNetwork)
	if err != nil || state.Mode == directory.ModeOff {
		return nil, unavailable
	}
	person, err := c.people.Person(c.ctx, personID)
	if err != nil || person == nil || person.IsSelf {
		return nil, unavailable
	}
	sources, err := c.Store.IdentitySources(c.ctx, []int64{identityID})
	if err != nil {
		return nil, err
	}
	for _, identity := range person.Identities {
		if identity.ID != identityID || identity.Network != steamNetwork || !steamID(identity.NativeID) ||
			account == steamNetwork+"/"+identity.NativeID {
			continue
		}
		for _, source := range sources[identityID] {
			if source.AccountID == account && steamFriendSource(source) {
				return map[string]string{"id": account, "peer": identity.NativeID}, nil
			}
		}
	}
	return nil, unavailable
}

type steamPersona struct {
	status, game, richPresence string
	inGame                     bool
	lastOnline                 int64
}

func steamPresenceText(value string) string {
	value = strings.TrimSpace(value)
	if len(value) > 480 || strings.ContainsFunc(value, unicode.IsControl) {
		return ""
	}
	return value
}

func (c *Core) updateSteamPresence(account string, friends []steamRosterFriend) {
	next := make(map[string]steamPersona)
	for _, f := range friends {
		if account == steamNetwork+"/"+f.ID {
			continue
		}
		var status string
		switch f.Status {
		case "Online", "Busy", "Away":
			status = f.Status
		case "Snooze":
			status = "Away"
		case "Offline", "Invisible":
			status = "Offline"
		case "LookingToTrade":
			status = "Looking to trade"
		case "LookingToPlay":
			status = "Looking to play"
		}
		if status == "" {
			continue
		}
		presence := steamPersona{status: status}
		if status == "Offline" {
			if f.LastOnline > 0 && f.LastOnline <= c.now().UnixMilli() {
				presence.lastOnline = f.LastOnline
			}
		} else {
			presence.game = steamPresenceText(f.Game)
			presence.inGame = f.InGame || presence.game != ""
			if presence.inGame {
				presence.richPresence = steamPresenceText(f.RichPresence)
			}
		}
		next[f.ID] = presence
	}
	if previous, ok := c.steamPresence.Load(account); ok && maps.Equal(previous.(map[string]steamPersona), next) {
		return
	}
	c.steamPresence.Store(account, next)
	c.publish(map[string]any{"type": "steam.presence.changed"})
}

type steamPlayingContact struct {
	PersonID int64  `json:"person_id"`
	Name     string `json:"name"`
	Avatar   string `json:"avatar"`
	Game     string `json:"game"`
}

func (c *Core) steamPlaying(profileID string) ([]steamPlayingContact, error) {
	out := []steamPlayingContact{}
	allowed, all, err := c.reads.ProfileAccounts(c.ctx, profileID)
	if err != nil {
		return nil, err
	}
	accounts, err := c.Store.ListAccountsByNetwork(c.ctx, steamNetwork)
	if err != nil {
		return nil, err
	}
	sessions := make(map[string]map[string]steamPersona)
	for _, account := range accounts {
		if account.State != "CONNECTED" || !all && !allowed[account.ID] {
			continue
		}
		session, ready := c.steamPresence.Load(account.ID)
		if !ready {
			continue
		}
		state, err := directory.LoadState(c.ctx, c.Store, account.ID, steamNetwork)
		if err != nil {
			return nil, err
		}
		if state.Mode != directory.ModeOff {
			sessions[account.ID] = session.(map[string]steamPersona)
		}
	}
	if len(sessions) == 0 {
		return out, nil
	}
	rows, err := c.Store.DB.QueryContext(c.ctx, `
		SELECT p.id, p.display_name, p.avatar, i.native_id, src.account_id
		FROM most_identity_source src
		JOIN most_identity i ON i.id = src.identity_id
		JOIN most_person_identity pi ON pi.identity_id = i.id
		JOIN most_person p ON p.id = pi.person_id
		WHERE i.network = 'steam' AND src.origin = 'directory' AND src.relation = 'friend' AND p.is_self = 0
		ORDER BY p.display_name COLLATE NOCASE, p.id, src.account_id, i.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := make(map[steamPlayingContact]bool)
	for rows.Next() {
		var contact steamPlayingContact
		var peer, account string
		if err := rows.Scan(&contact.PersonID, &contact.Name, &contact.Avatar, &peer, &account); err != nil {
			return nil, err
		}
		presence := sessions[account][peer]
		if !presence.inGame {
			continue
		}
		contact.Game = presence.game
		if !seen[contact] {
			out = append(out, contact)
			seen[contact] = true
		}
	}
	return out, rows.Err()
}
