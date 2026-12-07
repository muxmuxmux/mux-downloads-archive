package api

import (
	"errors"

	"most/core/store"
)

// personMultiSendFailures exposes only failures the current scoped dispatch can still retry.
func (c *Core) personMultiSendFailures() ([]store.PersonMultiSendFailure, error) {
	ctx := c.ctx
	candidates, err := c.Store.PersonMultiSendFailureCandidates(ctx)
	if err != nil {
		return nil, err
	}
	out := []store.PersonMultiSendFailure{}
	byDispatch := map[int64]map[int64]*store.BroadcastRecipient{}
	for _, candidate := range candidates {
		owner := store.PersonMultiSendOwner{ID: candidate.ID, PersonID: candidate.PersonID, ProfileID: candidate.ProfileID}
		lanes, checked := byDispatch[candidate.ID]
		if !checked {
			lanes = map[int64]*store.BroadcastRecipient{}
			byDispatch[candidate.ID] = lanes
			current, err := c.Store.GetPersonMultiSend(ctx, owner, store.TimelineQuery{})
			if err != nil {
				return nil, err
			}
			if current == nil {
				continue
			}
			retryable := map[int64]bool{}
			for _, route := range current.Routes {
				retryable[route.ID] = route.CanRetry
			}
			broadcast, err := c.Store.GetBroadcast(ctx, candidate.ID)
			if err != nil {
				return nil, err
			}
			if broadcast != nil {
				for _, lane := range broadcast.Recipients {
					if retryable[lane.ID] {
						lanes[lane.ID] = lane
					}
				}
			}
		}
		if lane := lanes[candidate.RecipientID]; lane != nil {
			if err := c.validatePersonMultiSendLane(ctx, &owner, lane); err == nil {
				out = append(out, candidate)
			} else if !errors.Is(err, errPersonMultiSendUnavailable) && !errors.Is(err, errReviewedAddressUnavailable) {
				return nil, err
			}
		}
	}
	return out, nil
}
