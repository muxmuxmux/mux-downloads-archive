//go:build goolm && !no_matrix

package networks

import (
	"context"
	"errors"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/networks/matrix"
)

// Matrix is the user's own Matrix accounts on any homeserver (matrix.md). It builds only with the
// goolm tag, which its end-to-end encryption needs.
func init() {
	register(&Network{
		ID:              "matrix",
		DisplayName:     "Matrix",
		New:             newMatrix,
		Wake:            wakeMatrix,
		Reset:           resetMatrix,
		LoginFlows:      []string{matrix.LoginFlowIDPassword, matrix.LoginFlowIDSSO},
		Recommended:     matrix.LoginFlowIDPassword,
		RecommendReason: "Works on most servers",
		LiveLocation:    &LiveSender{Start: matrixLiveStart, Update: matrixLiveUpdate, Stop: matrixLiveStop},
		Requests:        matrixRequests,
	})
	matrixEncryption = func(ctx context.Context, login *bridgev2.UserLogin) (any, bool, error) {
		c, ok := login.Client.(*matrix.MatrixClient)
		if !ok {
			return nil, false, nil
		}
		info, err := c.Encryption(ctx)
		return info, true, err
	}
	matrixVerify = func(ctx context.Context, login *bridgev2.UserLogin, key string) (any, bool, error) {
		c, ok := login.Client.(*matrix.MatrixClient)
		if !ok {
			return nil, false, nil
		}
		res, err := c.VerifyRecoveryKey(ctx, key)
		return res, true, err
	}
}

// MatrixPresenceTTL bounds how long an online presence counts without a newer one. Servers send
// unavailable after a few idle minutes, but a missed update must not keep someone online.
const MatrixPresenceTTL = 30 * time.Minute

// matrixContactPresence is one received Matrix presence as the core's event.
func matrixContactPresence(login *bridgev2.UserLogin, peer networkid.UserID, online bool, now time.Time) ContactPresenceEvent {
	c := ContactPresence{NativeID: string(peer), Online: online}
	if online {
		c.Expires = now.Add(MatrixPresenceTTL)
	}
	return ContactPresenceEvent{Network: "matrix", Login: login, Contacts: []ContactPresence{c}}
}

func newMatrix(s *Settings) (bridgev2.NetworkConnector, error) {
	mc := matrix.New(s.DeviceName, s.MatrixPickleKey)
	mc.PrivateReceipts = s.Matrix.PrivateReceipts
	mc.MuteLargeRooms = !s.Matrix.UnmuteLargeRooms
	if s.ProfileAbout != nil {
		mc.OnProfileStatus = func(login *bridgev2.UserLogin, peer networkid.UserID, text string) {
			s.ProfileAbout(ProfileAboutEvent{Network: "matrix", Login: login, NativeIDs: []string{string(peer)},
				Text: text, Updated: time.Now()})
		}
	}
	if s.ContactPresence != nil {
		publish := s.ContactPresence
		mc.OnPresence = func(login *bridgev2.UserLogin, peer networkid.UserID, online bool) {
			publish(matrixContactPresence(login, peer, online, time.Now()))
		}
	}
	mc.OnLive = func(u matrix.LiveUpdate) {
		emitLive(LiveEvent{Network: "matrix", Login: u.Login, MessageID: u.MessageID, Receivers: []networkid.UserLoginID{u.Login.ID, ""},
			Lat: u.Lat, Lng: u.Lng, Updated: u.Updated, Until: u.Until, Stopped: u.Stopped})
	}
	return mc, nil
}

// matrixRequests lists the pending room invitations the sync kept, read-only (requests.md): it
// makes no request, and mux never accepts or declines them, so there is no AnswerRequest.
func matrixRequests(ctx context.Context, login *bridgev2.UserLogin) ([]PolledRequest, error) {
	if login == nil {
		return nil, errors.New("matrix is not connected")
	}
	c, ok := login.Client.(*matrix.MatrixClient)
	if !ok {
		return nil, errors.New("matrix is not connected")
	}
	var out []PolledRequest
	for roomID, inv := range c.Invites() {
		name := inv.InviterName
		if name == "" {
			name = string(inv.Inviter)
		}
		context := "Room invitation"
		if inv.Direct {
			context = "Chat invitation"
		}
		if inv.RoomName != "" {
			context += ": " + inv.RoomName
		}
		out = append(out, PolledRequest{Kind: "chat", NativeID: string(roomID), Name: name, Handle: string(inv.Inviter),
			Context: context, URL: matrix.InviteLink(roomID, inv.Inviter), TS: inv.TS})
	}
	return out, nil
}

// Matrix live locations (location-sharing.md "Matrix"): MSC3489 beacons, sent by most's own
// connector.
func matrixClient(login *bridgev2.UserLogin) (*matrix.MatrixClient, error) {
	c, ok := login.Client.(*matrix.MatrixClient)
	if !ok || !c.IsLoggedIn() {
		return nil, errors.New("matrix is not connected")
	}
	return c, nil
}

func matrixLiveStart(ctx context.Context, login *bridgev2.UserLogin, portal networkid.PortalKey, lat, lng float64, d time.Duration) (networkid.MessageID, error) {
	c, err := matrixClient(login)
	if err != nil {
		return "", err
	}
	return c.StartLive(ctx, portal, lat, lng, d)
}

func matrixLiveUpdate(ctx context.Context, login *bridgev2.UserLogin, portal networkid.PortalKey, msg networkid.MessageID, lat, lng float64) error {
	c, err := matrixClient(login)
	if err != nil {
		return err
	}
	return c.UpdateLive(ctx, portal, msg, lat, lng)
}

func matrixLiveStop(ctx context.Context, login *bridgev2.UserLogin, portal networkid.PortalKey, msg networkid.MessageID) error {
	c, err := matrixClient(login)
	if err != nil {
		return err
	}
	return c.StopLive(ctx, portal, msg)
}

// wakeMatrix interrupts the waiting long-poll, so the next sync runs at once on the phone's new
// network, and reports whether it was answered (matrix.md "Sync and battery").
func wakeMatrix(ctx context.Context, login *bridgev2.UserLogin) WakeResult {
	c, ok := login.Client.(*matrix.MatrixClient)
	if !ok {
		return WakeResult{}
	}
	checked, unanswered := c.Wake(ctx)
	return WakeResult{Checked: checked, Unanswered: unanswered}
}

func resetMatrix(login *bridgev2.UserLogin) bool {
	c, ok := login.Client.(*matrix.MatrixClient)
	return ok && c.Reset()
}
