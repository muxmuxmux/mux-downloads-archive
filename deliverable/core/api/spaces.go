package api

import (
	"encoding/json"
	"errors"

	"most/core/networks"
)

// handleSpaces lists and picks the spaces of an account that most bridges, such as Discord's guilds
// (chat-networks.md "Discord"). Picking one only records the choice; it takes effect when the
// account next connects, so toggling several guilds never reconnects more than once.
func (c *Core) handleSpaces(method string, params json.RawMessage) (result any, ok bool, err error) {
	switch method {
	case "account.spaces", "account.set_space":
	default:
		return nil, false, nil
	}
	p, err := parse[struct {
		AccountID string `json:"account_id"`
		SpaceID   string `json:"space_id"`
		Bridged   bool   `json:"bridged"`
	}](params)
	if err != nil {
		return nil, true, err
	}
	acc, err := c.Store.GetAccount(c.ctx, p.AccountID)
	if err != nil {
		return nil, true, err
	} else if acc == nil {
		return nil, true, errors.New("no such account")
	}
	h, err := c.bridge(acc.BridgeID)
	if err != nil {
		return nil, true, err
	}
	if h.net.Spaces == nil || h.net.SetSpace == nil {
		return nil, true, errors.New("this network has no spaces to pick")
	}
	login, err := c.bridgeLogin(acc)
	if err != nil {
		return nil, true, err
	}
	if method == "account.set_space" {
		if err = h.net.SetSpace(c.ctx, login, p.SpaceID, p.Bridged); err != nil {
			return nil, true, err
		}
	}
	spaces, err := h.net.Spaces(login)
	if err != nil {
		return nil, true, err
	}
	if spaces == nil {
		spaces = []networks.Space{}
	}
	return map[string]any{"spaces": spaces, "applies": "next_connect"}, true, nil
}
