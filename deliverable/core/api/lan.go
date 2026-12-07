package api

import (
	"encoding/json"

	"most/core/networks"
)

// The local-network hook (xmpp.md "Bonjour chat"): the app asks which networks want the Wi-Fi
// link (lan.status), holds Android's multicast lock while one does and the app is open (or one
// runs Always), and hands the link to the core (lan.link), or takes it away with active false.

// LANStatus says whether any network wants the Wi-Fi link, and whether one wants it in the
// background too.
type LANStatus struct {
	Want     bool     `json:"want"`
	Always   bool     `json:"always"`
	Networks []string `json:"networks"`
}

func (c *Core) lanStatus() *LANStatus {
	st := &LANStatus{Networks: []string{}}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, id := range networks.IDs() {
		h := c.bridges[id]
		if h == nil || !h.running || h.net == nil || h.net.LAN == nil || h.net.LAN.Want == nil {
			continue
		}
		want, mode := h.net.LAN.Want(h.br.Network)
		if !want {
			continue
		}
		st.Want = true
		st.Always = st.Always || mode == "always"
		st.Networks = append(st.Networks, id)
	}
	return st
}

func (c *Core) setLANLink(link *networks.LANLink) int {
	type target struct {
		hooks *networks.LANHooks
		h     *bridgeHandle
	}
	var targets []target
	c.mu.Lock()
	for _, h := range c.bridges {
		if h.running && h.net != nil && h.net.LAN != nil && h.net.LAN.SetLink != nil {
			targets = append(targets, target{h.net.LAN, h})
		}
	}
	c.mu.Unlock()
	for _, t := range targets {
		t.hooks.SetLink(t.h.br.Network, link)
	}
	if link == nil {
		c.log.Info().Msg("Local network link off")
	} else {
		c.log.Info().Str("interface", link.Interface).Int("index", link.Index).Int("addresses", len(link.IPv4)).Msg("Local network link on")
	}
	return len(targets)
}

// handleLAN answers the lan.* methods (core-api.md).
func (c *Core) handleLAN(method string, params json.RawMessage) (any, bool, error) {
	switch method {
	case "lan.status":
		return c.lanStatus(), true, nil
	case "lan.link":
		p, err := parse[struct {
			Active bool `json:"active"`
			networks.LANLink
		}](params)
		if err != nil {
			return nil, true, err
		}
		var link *networks.LANLink
		if p.Active {
			l := p.LANLink
			link = &l
		}
		n := c.setLANLink(link)
		return map[string]any{"active": link != nil, "networks": n}, true, nil
	}
	return nil, false, nil
}
