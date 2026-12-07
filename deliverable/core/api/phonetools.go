package api

import (
	"encoding/json"
	"fmt"

	"most/core/phonetools"
)

// PhoneTools returns the device that runs the broker's phone.* tools. The mux assistant engine sets its
// egress and decision callbacks and cancels its sessions there (phone-tools.md).
func (c *Core) PhoneTools() *phonetools.Device { return c.phone }

// phoneHost serves the host-only phonetools.* calls the app's native code makes (core-api.md
// "Phone tool bridge"). None of them is a tool, and none returns a tool result.
func (c *Core) phoneHost(method string, params json.RawMessage) (any, error) {
	switch method {
	case "phonetools.host.complete":
		p, err := parse[struct {
			RequestID string             `json:"request_id"`
			Outcome   phonetools.Outcome `json:"outcome"`
			Result    json.RawMessage    `json:"result,omitempty"`
		}](params)
		if err != nil {
			return nil, err
		}
		return map[string]bool{"accepted": c.phone.Complete(p.RequestID, p.Outcome, p.Result)}, nil
	case "phonetools.host.state":
		p, err := parse[struct {
			Visible  bool `json:"visible"`
			Unlocked bool `json:"unlocked"`
		}](params)
		if err != nil {
			return nil, err
		}
		c.phone.SetHostState(p.Visible, p.Unlocked)
		return nil, nil
	case "phonetools.host.capabilities":
		p, err := parse[struct {
			Tools []string `json:"tools"`
		}](params)
		if err != nil {
			return nil, err
		}
		c.phone.SetCapabilities(p.Tools)
		return nil, nil
	case "phonetools.approval.decide":
		p, err := parse[struct {
			ProposalID string `json:"proposal_id"`
			Approve    bool   `json:"approve"`
		}](params)
		if err != nil {
			return nil, err
		}
		return map[string]bool{"accepted": c.phone.DecideApproval(p.ProposalID, p.Approve)}, nil
	}
	return nil, fmt.Errorf("unknown method %q", method)
}
