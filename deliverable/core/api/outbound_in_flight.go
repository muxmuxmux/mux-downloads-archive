package api

// handleOutboundInFlight answers outbound.in_flight (core-api.md): how many sends this process has
// in flight, so the direct Android edition defers a silent self-update (apps.md "Direct Android
// updates") rather than turn them uncertain.
func (c *Core) handleOutboundInFlight() (any, error) {
	n, err := c.Store.OutboundInFlight(c.ctx, c.startedAt.UnixMilli())
	if err != nil {
		return nil, err
	}
	return map[string]any{"sends": n}, nil
}
