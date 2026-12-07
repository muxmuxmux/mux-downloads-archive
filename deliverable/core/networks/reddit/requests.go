package reddit

import (
	"context"
	"errors"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/id"
)

// AnswerChatRequest accepts (joins) or declines (leaves) one pending chat request on Reddit's chat
// server, only on the user's tap in Requests (requests.md, safety.md). An accepted room is resynced
// at once, so its chat appears without waiting for the sync to show it.
func (c *RedditClient) AnswerChatRequest(ctx context.Context, roomID id.RoomID, accept bool) error {
	c.mu.Lock()
	_, pending := c.meta().Invites[roomID]
	c.mu.Unlock()
	if !pending {
		return errors.New("this chat request is no longer pending")
	}
	cli := c.client()
	if cli == nil {
		return errors.New("Reddit is not connected")
	}
	var err error
	if accept {
		_, err = cli.JoinRoomByID(ctx, roomID)
	} else {
		_, err = cli.LeaveRoom(ctx, roomID)
	}
	if err != nil {
		return err
	}
	c.mu.Lock()
	delete(c.meta().Invites, roomID)
	c.mu.Unlock()
	if c.login.Bridge != nil {
		if err = c.login.Save(ctx); err != nil {
			c.log.Warn().Err(err).Msg("Failed to save the answered chat request")
		}
	}
	if accept && c.rc != nil && c.rc.br != nil {
		c.queue(&simplevent.ChatResync{
			EventMeta:       simplevent.EventMeta{Type: bridgev2.RemoteEventChatResync, PortalKey: c.portalKey(roomID), CreatePortal: true},
			GetChatInfoFunc: c.GetChatInfo,
		})
	}
	return nil
}
