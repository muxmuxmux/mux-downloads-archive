//go:build !no_telegram

package networks

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"time"
	"unsafe"

	telegram "go.mau.fi/mautrix-telegram/pkg/connector"
	"go.mau.fi/mautrix-telegram/pkg/connector/ids"
	gotd "go.mau.fi/mautrix-telegram/pkg/gotd/telegram"
	"go.mau.fi/mautrix-telegram/pkg/gotd/tg"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
)

// Telegram live locations (location-sharing.md "Telegram updates"). Telegram moves a live
// location by editing its message; the connector drops those edits, as its content hash covers
// only text and file IDs. most puts its own handler in front of the connector's on the login's
// gotd client: every update still reaches the connector unchanged, and the live location ones
// are also read here. Sending uses the same gotd client, and hands Telegram's answer to that
// handler so the connector bridges the sent message as it would one sent from another device.

func init() {
	registry["telegram"].LiveLocation = &LiveSender{UntilStopped: true, Start: telegramLiveStart, Update: telegramLiveUpdate, Stop: telegramLiveStop}
}

// tgConnector adds most's update handler to each login. Every other method is the connector's.
type tgConnector struct {
	*telegram.TelegramConnector
	presence func(ContactPresenceEvent)
}

func (c *tgConnector) LoadUserLogin(ctx context.Context, login *bridgev2.UserLogin) error {
	if err := c.TelegramConnector.LoadUserLogin(ctx, login); err != nil {
		return err
	}
	if tc, ok := login.Client.(*telegram.TelegramClient); ok {
		teeTelegramUpdates(gotdClient(tc), login, c.presence)
	}
	return nil
}

// liveTee passes every update on to the connector's handler and reads the live locations in it.
type liveTee struct {
	next     gotd.UpdateHandler
	login    *bridgev2.UserLogin
	presence func(ContactPresenceEvent)
}

func (t *liveTee) Handle(ctx context.Context, u tg.UpdatesClass) error {
	for _, e := range telegramLiveEvents(u, t.login.ID) {
		e.Login = t.login
		emitLive(e)
	}
	if t.presence != nil {
		if p, ok := telegramPresence(u); ok {
			p.Login = t.login
			t.presence(p)
		}
	}
	return t.next.Handle(ctx, u)
}

// telegramPresence reads a batch's presence (chat-networks.md "Contact presence"): the status of
// each full user the batch carries, then updateUserStatus, so the explicit update wins. Only
// userStatusOnline counts, until its expiry; every other status is not online. A user without a
// status (a min user) says nothing.
func telegramPresence(u tg.UpdatesClass) (ContactPresenceEvent, bool) {
	evt := ContactPresenceEvent{Network: "telegram"}
	add := func(userID int64, status tg.UserStatusClass) {
		p := ContactPresence{NativeID: strconv.FormatInt(userID, 10)}
		if online, ok := status.(*tg.UserStatusOnline); ok && online.Expires > 0 {
			p.Online, p.Expires = true, time.Unix(int64(online.Expires), 0)
		}
		evt.Contacts = append(evt.Contacts, p)
	}
	var users []tg.UserClass
	switch v := u.(type) {
	case *tg.Updates:
		users = v.Users
	case *tg.UpdatesCombined:
		users = v.Users
	}
	for _, uc := range users {
		user, ok := uc.(*tg.User)
		if !ok || user.ID == 0 || user.Self || user.Min || user.Status == nil {
			continue
		}
		add(user.ID, user.Status)
	}
	for _, up := range telegramUpdateList(u) {
		if s, ok := up.(*tg.UpdateUserStatus); ok && s.UserID != 0 && s.Status != nil {
			add(s.UserID, s.Status)
		}
	}
	return evt, len(evt.Contacts) > 0
}

func telegramUpdateList(u tg.UpdatesClass) []tg.UpdateClass {
	switch v := u.(type) {
	case *tg.Updates:
		return v.Updates
	case *tg.UpdatesCombined:
		return v.Updates
	case *tg.UpdateShort:
		return []tg.UpdateClass{v.Update}
	}
	return nil
}

// gotdHandlerField is the gotd client's update handler, read and replaced by reflection as
// gotdClient reads the client; TestTelegramUpdateHandlerField guards it against a rename.
func gotdHandlerField(cli *gotd.Client) *gotd.UpdateHandler {
	if cli == nil {
		return nil
	}
	f := reflect.ValueOf(cli).Elem().FieldByName("updateHandler")
	if !f.IsValid() || f.Type() != reflect.TypeOf((*gotd.UpdateHandler)(nil)).Elem() {
		return nil
	}
	return (*gotd.UpdateHandler)(unsafe.Pointer(f.UnsafeAddr()))
}

// teeTelegramUpdates installs the tee once, before the client connects.
func teeTelegramUpdates(cli *gotd.Client, login *bridgev2.UserLogin, presence func(ContactPresenceEvent)) {
	h := gotdHandlerField(cli)
	if h == nil || *h == nil {
		return
	}
	if _, done := (*h).(*liveTee); done {
		return
	}
	*h = &liveTee{next: *h, login: login, presence: presence}
}

// telegramLiveEvents reads the live locations in an update batch: new and edited messages whose
// media is messageMediaGeoLive.
func telegramLiveEvents(u tg.UpdatesClass, receiver networkid.UserLoginID) []LiveEvent {
	list := telegramUpdateList(u)
	var out []LiveEvent
	for _, up := range list {
		var m tg.MessageClass
		switch v := up.(type) {
		case *tg.UpdateNewMessage:
			m = v.Message
		case *tg.UpdateNewChannelMessage:
			m = v.Message
		case *tg.UpdateEditMessage:
			m = v.Message
		case *tg.UpdateEditChannelMessage:
			m = v.Message
		}
		if e, ok := telegramLiveOf(m, receiver); ok {
			out = append(out, e)
		}
	}
	return out
}

// telegramLiveForever is the period of a live location shared until stopped.
const telegramLiveForever = 0x7FFFFFFF

func telegramLiveOf(m tg.MessageClass, receiver networkid.UserLoginID) (LiveEvent, bool) {
	msg, ok := m.(*tg.Message)
	if !ok || msg.Media == nil {
		return LiveEvent{}, false
	}
	geo, ok := msg.Media.(*tg.MessageMediaGeoLive)
	if !ok {
		return LiveEvent{}, false
	}
	e := LiveEvent{Network: "telegram", MessageID: ids.GetMessageIDFromMessage(msg), Receivers: []networkid.UserLoginID{receiver, ""}}
	e.Updated = time.Unix(int64(msg.Date), 0)
	if msg.EditDate > msg.Date {
		e.Updated = time.Unix(int64(msg.EditDate), 0)
	}
	if geo.Period > 0 && geo.Period != telegramLiveForever {
		e.Until = time.Unix(int64(msg.Date)+int64(geo.Period), 0)
		// A stopped live location keeps its message; Telegram ends its period at the stop.
		e.Stopped = !e.Until.After(e.Updated)
	}
	if p, ok := geo.Geo.(*tg.GeoPoint); ok {
		e.Lat, e.Lng = p.Lat, p.Long
	} else {
		e.Stopped = true
	}
	return e, true
}

// telegramLivePeriods are the periods Telegram takes, in seconds: 15 min, 1 h, 8 h.
var telegramLivePeriods = []int{15 * 60, 60 * 60, 8 * 60 * 60}

// telegramLivePeriod is the shortest period Telegram takes that covers d; zero is until stopped.
func telegramLivePeriod(d time.Duration) int {
	if d == 0 {
		return telegramLiveForever
	}
	for _, p := range telegramLivePeriods {
		if time.Duration(p)*time.Second >= d {
			return p
		}
	}
	return telegramLivePeriods[len(telegramLivePeriods)-1]
}

type telegramLiveTarget struct {
	cli  *gotd.Client
	tee  gotd.UpdateHandler
	peer tg.InputPeerClass
}

func telegramLiveTargetOf(ctx context.Context, login *bridgev2.UserLogin, portal networkid.PortalKey) (*telegramLiveTarget, error) {
	tc, ok := login.Client.(*telegram.TelegramClient)
	if !ok || !tc.IsLoggedIn() {
		return nil, errors.New("telegram is not connected")
	}
	cli := gotdClient(tc)
	h := gotdHandlerField(cli)
	if cli == nil || h == nil || *h == nil {
		return nil, errors.New("telegram client unavailable")
	}
	pt, id, topic, err := ids.ParsePortalID(portal.ID)
	if err != nil {
		return nil, err
	} else if topic != 0 {
		return nil, errors.New("live locations are not sent in forum topics")
	}
	t := &telegramLiveTarget{cli: cli, tee: *h}
	switch pt {
	case ids.PeerTypeUser:
		hash, err := tc.ScopedStore.GetAccessHash(ctx, ids.PeerTypeUser, id)
		if err != nil {
			return nil, err
		}
		t.peer = &tg.InputPeerUser{UserID: id, AccessHash: hash}
	case ids.PeerTypeChat:
		t.peer = &tg.InputPeerChat{ChatID: id}
	case ids.PeerTypeChannel:
		hash, err := tc.ScopedStore.GetAccessHash(ctx, ids.PeerTypeChannel, id)
		if err != nil {
			return nil, err
		}
		t.peer = &tg.InputPeerChannel{ChannelID: id, AccessHash: hash}
	default:
		return nil, fmt.Errorf("unknown Telegram chat type %q", pt)
	}
	return t, nil
}

// hand gives Telegram's answer to the update handler, so the connector bridges it.
func (t *telegramLiveTarget) hand(ctx context.Context, u tg.UpdatesClass) {
	if u != nil {
		_ = t.tee.Handle(ctx, u)
	}
}

func telegramLiveStart(ctx context.Context, login *bridgev2.UserLogin, portal networkid.PortalKey, lat, lng float64, d time.Duration) (networkid.MessageID, error) {
	t, err := telegramLiveTargetOf(ctx, login, portal)
	if err != nil {
		return "", err
	}
	var rnd [8]byte
	_, _ = rand.Read(rnd[:])
	media := &tg.InputMediaGeoLive{GeoPoint: &tg.InputGeoPoint{Lat: lat, Long: lng}}
	media.SetPeriod(telegramLivePeriod(d))
	res, err := t.cli.API().MessagesSendMedia(ctx, &tg.MessagesSendMediaRequest{
		Peer: t.peer, Media: media, RandomID: int64(binary.LittleEndian.Uint64(rnd[:])),
	})
	if err != nil {
		return "", err
	}
	msgID := telegramSentID(res, t.peer)
	t.hand(ctx, res)
	if msgID == "" {
		return "", errors.New("telegram did not say which message it sent")
	}
	return msgID, nil
}

// telegramSentID is the message ID in a send's answer.
func telegramSentID(res tg.UpdatesClass, peer tg.InputPeerClass) networkid.MessageID {
	var channel any
	if c, ok := peer.(*tg.InputPeerChannel); ok {
		channel = c.ChannelID
	}
	switch v := res.(type) {
	case *tg.UpdateShortSentMessage:
		return ids.MakeMessageID(channel, v.ID)
	case *tg.Updates:
		for _, u := range v.Updates {
			switch m := u.(type) {
			case *tg.UpdateNewMessage:
				return ids.GetMessageIDFromMessage(m.Message)
			case *tg.UpdateNewChannelMessage:
				return ids.GetMessageIDFromMessage(m.Message)
			}
		}
		for _, u := range v.Updates {
			if m, ok := u.(*tg.UpdateMessageID); ok {
				return ids.MakeMessageID(channel, m.ID)
			}
		}
	}
	return ""
}

func telegramLiveEdit(ctx context.Context, login *bridgev2.UserLogin, portal networkid.PortalKey, msg networkid.MessageID, media *tg.InputMediaGeoLive) error {
	t, err := telegramLiveTargetOf(ctx, login, portal)
	if err != nil {
		return err
	}
	_, id, err := ids.ParseMessageID(msg)
	if err != nil {
		return err
	}
	req := &tg.MessagesEditMessageRequest{Peer: t.peer, ID: id}
	req.SetMedia(media)
	res, err := t.cli.API().MessagesEditMessage(ctx, req)
	if err != nil {
		return err
	}
	t.hand(ctx, res)
	return nil
}

func telegramLiveUpdate(ctx context.Context, login *bridgev2.UserLogin, portal networkid.PortalKey, msg networkid.MessageID, lat, lng float64) error {
	return telegramLiveEdit(ctx, login, portal, msg, &tg.InputMediaGeoLive{GeoPoint: &tg.InputGeoPoint{Lat: lat, Long: lng}})
}

func telegramLiveStop(ctx context.Context, login *bridgev2.UserLogin, portal networkid.PortalKey, msg networkid.MessageID) error {
	return telegramLiveEdit(ctx, login, portal, msg, &tg.InputMediaGeoLive{Stopped: true, GeoPoint: &tg.InputGeoPointEmpty{}})
}
