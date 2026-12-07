//go:build goolm

package matrix

import (
	"context"
	"errors"
	"fmt"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

var _ bridgev2.IdentifierResolvingNetworkAPI = (*MatrixClient)(nil)

// ResolveIdentifier resolves a Matrix user ID. With createChat it opens the direct chat with that
// user: the account's existing m.direct room with them, or a new encrypted direct room that
// invites them and joins m.direct (matrix.md "Messages", people.md "Connect and add"). The core
// calls it only for the user's tap on Start chat or their first send.
func (c *MatrixClient) ResolveIdentifier(ctx context.Context, identifier string, createChat bool) (*bridgev2.ResolveIdentifierResponse, error) {
	user := id.UserID(identifier)
	if _, _, err := user.Parse(); err != nil {
		return nil, fmt.Errorf("not a Matrix user ID: %w", err)
	}
	if user == c.ownID() {
		return nil, errors.New("you can't start a chat with yourself")
	}
	resp := &bridgev2.ResolveIdentifierResponse{UserID: GhostID(user), UserInfo: c.userInfo(user, "", "")}
	if !createChat {
		return resp, nil
	}
	if room := c.directWith(user); room != "" {
		resp.Chat = &bridgev2.CreateChatResponse{PortalKey: c.portalKey(room)}
		return resp, nil
	}
	created, err := c.cli.CreateRoom(ctx, &mautrix.ReqCreateRoom{
		Preset:   "trusted_private_chat",
		IsDirect: true,
		Invite:   []id.UserID{user},
		InitialState: []*event.Event{{
			Type:    event.StateEncryption,
			Content: event.Content{Parsed: &event.EncryptionEventContent{Algorithm: id.AlgorithmMegolmV1}},
		}},
	})
	if err != nil {
		return nil, fmt.Errorf("create the chat: %w", err)
	}
	if err = c.addDirect(ctx, user, created.RoomID); err != nil {
		// The room exists and the person is invited; other clients just won't list it as direct.
		c.log.Warn().Err(err).Msg("Couldn't record the new chat in m.direct")
	}
	resp.Chat = &bridgev2.CreateChatResponse{PortalKey: c.portalKey(created.RoomID)}
	return resp, nil
}

// directWith returns the account's m.direct room with user, if any.
func (c *MatrixClient) directWith(user id.UserID) id.RoomID {
	c.mu.Lock()
	defer c.mu.Unlock()
	for room, with := range c.meta().Direct {
		if with == user {
			return room
		}
	}
	return ""
}

// addDirect adds the room to the account's m.direct for user, keeping every other entry.
func (c *MatrixClient) addDirect(ctx context.Context, user id.UserID, room id.RoomID) error {
	direct := event.DirectChatsEventContent{}
	if err := c.cli.GetAccountData(ctx, event.AccountDataDirectChats.Type, &direct); err != nil && !errors.Is(err, mautrix.MNotFound) {
		return err
	}
	direct[user] = append(direct[user], room)
	if err := c.cli.SetAccountData(ctx, event.AccountDataDirectChats.Type, &direct); err != nil {
		return err
	}
	c.mu.Lock()
	if c.meta().Direct == nil {
		c.meta().Direct = map[id.RoomID]id.UserID{}
	}
	c.meta().Direct[room] = user
	c.mu.Unlock()
	return nil
}
