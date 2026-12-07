//go:build goolm

package matrix

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

// Live locations (location-sharing.md "Matrix"): MSC3489. A share is a beacon_info state event
// whose state key is the sharer, with live, timeout and its start; each position is a beacon
// message event referencing it; the share ends with a new beacon_info with live false. mautrix-go
// has no types for them, so they are defined here, with the unstable names Element uses.

const (
	beaconInfoStable   = "m.beacon_info"
	beaconInfoUnstable = "org.matrix.msc3672.beacon_info"
	beaconStable       = "m.beacon"
	beaconUnstable     = "org.matrix.msc3672.beacon"
)

func isBeaconInfo(t string) bool { return t == beaconInfoStable || t == beaconInfoUnstable }
func isBeacon(t string) bool     { return t == beaconStable || t == beaconUnstable }

type beaconAsset struct {
	Type string `json:"type"`
}

// beaconInfoContent is a beacon_info state event's content.
type beaconInfoContent struct {
	Description string       `json:"description,omitempty"`
	Live        bool         `json:"live"`
	Timeout     int64        `json:"timeout"`
	TSUnstable  int64        `json:"org.matrix.msc3488.ts,omitempty"`
	TSStable    int64        `json:"m.ts,omitempty"`
	Asset       *beaconAsset `json:"org.matrix.msc3488.asset,omitempty"`
}

func (b *beaconInfoContent) start(fallback int64) int64 {
	switch {
	case b.TSStable > 0:
		return b.TSStable
	case b.TSUnstable > 0:
		return b.TSUnstable
	}
	return fallback
}

type locationContent struct {
	URI         string `json:"uri"`
	Description string `json:"description,omitempty"`
}

type beaconRelation struct {
	RelType string `json:"rel_type"`
	EventID string `json:"event_id"`
}

// beaconContent is a beacon message event's content.
type beaconContent struct {
	RelatesTo   *beaconRelation  `json:"m.relates_to,omitempty"`
	LocUnstable *locationContent `json:"org.matrix.msc3488.location,omitempty"`
	LocStable   *locationContent `json:"m.location,omitempty"`
	TSUnstable  int64            `json:"org.matrix.msc3488.ts,omitempty"`
	TSStable    int64            `json:"m.ts,omitempty"`
}

func (b *beaconContent) uri() string {
	if b.LocStable != nil && b.LocStable.URI != "" {
		return b.LocStable.URI
	}
	if b.LocUnstable != nil {
		return b.LocUnstable.URI
	}
	return ""
}

func (b *beaconContent) ts(fallback int64) int64 {
	switch {
	case b.TSStable > 0:
		return b.TSStable
	case b.TSUnstable > 0:
		return b.TSUnstable
	}
	return fallback
}

// parseGeo reads "geo:48.1,17.1;u=35".
func parseGeo(uri string) (lat, lng float64, ok bool) {
	rest, found := strings.CutPrefix(strings.TrimSpace(uri), "geo:")
	if !found {
		return 0, 0, false
	}
	if i := strings.IndexAny(rest, ";?"); i >= 0 {
		rest = rest[:i]
	}
	parts := strings.Split(rest, ",")
	if len(parts) < 2 {
		return 0, 0, false
	}
	var err1, err2 error
	lat, err1 = strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	lng, err2 = strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	return lat, lng, err1 == nil && err2 == nil && lat >= -90 && lat <= 90 && lng >= -180 && lng <= 180
}

func geoURI(lat, lng float64) string {
	return "geo:" + strconv.FormatFloat(lat, 'f', 6, 64) + "," + strconv.FormatFloat(lng, 'f', 6, 64)
}

// rawContent is an event's content as sent.
func rawContent(evt *event.Event) []byte {
	if len(evt.Content.VeryRaw) > 0 {
		return evt.Content.VeryRaw
	}
	b, _ := json.Marshal(evt.Content.Raw)
	return b
}

// LiveUpdate is a position of a live location whose start message the connector bridged.
type LiveUpdate struct {
	Login     *bridgev2.UserLogin
	MessageID networkid.MessageID
	Lat, Lng  float64
	Updated   time.Time
	Until     time.Time
	Stopped   bool
}

// beacon is one share this client knows of.
type beacon struct {
	key     networkid.PortalKey
	sender  id.UserID
	start   int64
	until   int64
	created bool
}

type beaconState struct {
	mu sync.Mutex
	// byInfo is each share by its beacon_info event ID; bySender is the share each sender runs
	// in each room, for the stop.
	byInfo   map[id.EventID]*beacon
	bySender map[string]id.EventID
}

func (s *beaconState) get(infoID id.EventID) *beacon {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.byInfo[infoID]
}

func (s *beaconState) put(infoID id.EventID, b *beacon) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.byInfo == nil {
		s.byInfo, s.bySender = map[id.EventID]*beacon{}, map[string]id.EventID{}
	}
	s.byInfo[infoID] = b
	s.bySender[string(b.key.ID)+"|"+string(b.sender)] = infoID
}

func (s *beaconState) endOf(key networkid.PortalKey, sender id.UserID) (id.EventID, *beacon) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := string(key.ID) + "|" + string(sender)
	infoID := s.bySender[k]
	delete(s.bySender, k)
	return infoID, s.byInfo[infoID]
}

func (c *MatrixClient) emitLive(u LiveUpdate) {
	if c.mc.OnLive != nil {
		u.Login = c.login
		c.mc.OnLive(u)
	}
}

// handleBeaconInfo notes a share starting, or ends the sender's share when live is false.
func (c *MatrixClient) handleBeaconInfo(key networkid.PortalKey, evt *event.Event) {
	var info beaconInfoContent
	if json.Unmarshal(rawContent(evt), &info) != nil {
		return
	}
	sender := evt.Sender
	if evt.StateKey != nil && strings.HasPrefix(*evt.StateKey, "@") {
		sender = id.UserID(*evt.StateKey)
	}
	if info.Live {
		start := info.start(evt.Timestamp)
		c.beacons.put(evt.ID, &beacon{key: key, sender: sender, start: start, until: start + info.Timeout})
		return
	}
	infoID, b := c.beacons.endOf(key, sender)
	if b == nil || !b.created {
		return
	}
	c.emitLive(LiveUpdate{MessageID: networkid.MessageID(infoID), Updated: time.UnixMilli(evt.Timestamp), Stopped: true})
}

// handleBeacon turns a position into the share's start message the first time, and into a live
// update every time.
func (c *MatrixClient) handleBeacon(ctx context.Context, key networkid.PortalKey, evt *event.Event) {
	var bc beaconContent
	if json.Unmarshal(rawContent(evt), &bc) != nil || bc.RelatesTo == nil || bc.RelatesTo.EventID == "" {
		return
	}
	lat, lng, ok := parseGeo(bc.uri())
	if !ok {
		return
	}
	infoID := id.EventID(bc.RelatesTo.EventID)
	b := c.beacons.get(infoID)
	if b == nil {
		// A share that started before this session: its beacon_info is read once.
		info, err := c.cli.GetEvent(ctx, evt.RoomID, infoID)
		if err != nil || info == nil || !isBeaconInfo(info.Type.Type) {
			return
		}
		var content beaconInfoContent
		if json.Unmarshal(rawContent(info), &content) != nil || !content.Live {
			return
		}
		sender := info.Sender
		if info.StateKey != nil && strings.HasPrefix(*info.StateKey, "@") {
			sender = id.UserID(*info.StateKey)
		}
		start := content.start(info.Timestamp)
		b = &beacon{key: key, sender: sender, start: start, until: start + content.Timeout}
		c.beacons.put(infoID, b)
	}
	ts := bc.ts(evt.Timestamp)
	c.beacons.mu.Lock()
	first := !b.created
	b.created = true
	c.beacons.mu.Unlock()
	if first {
		until := b.until
		uri := geoURI(lat, lng)
		c.queue(&simplevent.Message[*event.Event]{
			EventMeta: simplevent.EventMeta{Type: bridgev2.RemoteEventMessage, PortalKey: key, Sender: c.sender(b.sender),
				Timestamp: time.UnixMilli(b.start), CreatePortal: true},
			ID: networkid.MessageID(infoID), Data: evt,
			ConvertMessageFunc: func(context.Context, *bridgev2.Portal, bridgev2.MatrixAPI, *event.Event) (*bridgev2.ConvertedMessage, error) {
				return &bridgev2.ConvertedMessage{Parts: []*bridgev2.ConvertedMessagePart{{
					Type:    event.EventMessage,
					Content: &event.MessageEventContent{MsgType: event.MsgLocation, Body: "Live location", GeoURI: uri},
					Extra:   map[string]any{"io.most.live": map[string]any{"until_ts": until}},
				}}}, nil
			},
		})
	}
	c.emitLive(LiveUpdate{MessageID: networkid.MessageID(infoID), Lat: lat, Lng: lng, Updated: time.UnixMilli(ts), Until: time.UnixMilli(b.until)})
}

// StartLive starts the user's live location in a room: a beacon_info for them, then the first
// beacon. It is called only for a share the user started.
func (c *MatrixClient) StartLive(ctx context.Context, portal networkid.PortalKey, lat, lng float64, d time.Duration) (networkid.MessageID, error) {
	roomID := id.RoomID(portal.ID)
	if _, err := c.prepareSend(ctx, roomID); err != nil {
		return "", err
	}
	now := time.Now().UnixMilli()
	info := &beaconInfoContent{Live: true, Timeout: d.Milliseconds(), TSUnstable: now, Asset: &beaconAsset{Type: "m.self"}}
	resp, err := c.cli.SendStateEvent(ctx, roomID, event.Type{Type: beaconInfoUnstable, Class: event.StateEventType}, string(c.ownID()), info)
	if err != nil {
		return "", sendError(ctx, err)
	}
	c.beacons.put(resp.EventID, &beacon{key: portal, sender: c.ownID(), start: now, until: now + info.Timeout})
	if err = c.sendBeacon(ctx, roomID, resp.EventID, lat, lng); err != nil {
		return "", err
	}
	return networkid.MessageID(resp.EventID), nil
}

func (c *MatrixClient) sendBeacon(ctx context.Context, roomID id.RoomID, infoID id.EventID, lat, lng float64) error {
	content := &beaconContent{
		RelatesTo:   &beaconRelation{RelType: "m.reference", EventID: string(infoID)},
		LocUnstable: &locationContent{URI: geoURI(lat, lng)},
		TSUnstable:  time.Now().UnixMilli(),
	}
	_, err := c.cli.SendMessageEvent(ctx, roomID, event.Type{Type: beaconUnstable, Class: event.MessageEventType}, content)
	return sendError(ctx, err)
}

// UpdateLive sends a new position of the user's share.
func (c *MatrixClient) UpdateLive(ctx context.Context, portal networkid.PortalKey, msg networkid.MessageID, lat, lng float64) error {
	roomID := id.RoomID(portal.ID)
	if _, err := c.prepareSend(ctx, roomID); err != nil {
		return err
	}
	return c.sendBeacon(ctx, roomID, id.EventID(msg), lat, lng)
}

// StopLive ends the user's share: a beacon_info with live false.
func (c *MatrixClient) StopLive(ctx context.Context, portal networkid.PortalKey, msg networkid.MessageID) error {
	b := c.beacons.get(id.EventID(msg))
	if b == nil {
		return errors.New("this live location is not running here")
	}
	info := &beaconInfoContent{Live: false, Timeout: b.until - b.start, TSUnstable: b.start, Asset: &beaconAsset{Type: "m.self"}}
	_, err := c.cli.SendStateEvent(ctx, id.RoomID(portal.ID), event.Type{Type: beaconInfoUnstable, Class: event.StateEventType}, string(c.ownID()), info)
	return sendError(ctx, err)
}
