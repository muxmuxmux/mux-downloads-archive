package api

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/localmx"
	"most/core/networks"
	"most/core/store"
)

// Live locations (location-sharing.md): received positions the connector does not bridge, stored
// on their message, and the user's own shares on networks that keep one moving.

// Update cadence of a share (battery.md "Live location").
const (
	liveMinInterval = 30 * time.Second
	liveMinMove     = 25.0 // metres
	liveHeartbeat   = 5 * time.Minute
	liveMaxDuration = 8 * time.Hour
)

// liveLookupDelays are the waits before looking up a position's message again: a new live
// location's first position can arrive before the connector has bridged its message.
var liveLookupDelays = []time.Duration{0, 2 * time.Second, 6 * time.Second}

// liveCounts are the only things logged about live locations: counts, never places or chats.
type liveCounts struct {
	received, started, updated, stopped atomic.Int64
}

type liveShare struct {
	ID             string
	ConversationID int64
	network        string
	networkName    string
	accountID      string
	title          string
	login          *bridgev2.UserLogin
	portal         networkid.PortalKey
	msg            networkid.MessageID
	Until          time.Time
	lat, lng       float64
	sent           time.Time
	timer          *time.Timer
}

type liveLocState struct {
	// seen are the networks a live location update has come from this run.
	seen   sync.Map
	mu     sync.Mutex
	shares map[string]*liveShare
	counts liveCounts
	// senderOf and loginOf (connected logins only) replace the networks' senders and logins in tests.
	senderOf func(network string) *networks.LiveSender
	loginOf  func(network, account string) *bridgev2.UserLogin
}

func (s *liveLocState) firstFrom(network string) bool {
	_, loaded := s.seen.LoadOrStore(network, true)
	return !loaded
}

// onLiveEvent stores a position on its message's item and tells the UI.
func (c *Core) onLiveEvent(e networks.LiveEvent) {
	if e.Login == nil || e.Login.Bridge == nil {
		return
	}
	c.liveLoc.counts.received.Add(1)
	if c.liveLoc.firstFrom(e.Network) {
		// Only that updates arrive, never what they say (location-sharing.md "Privacy and safety").
		c.log.Info().Str("network", e.Network).Msg("Live location updates arrive")
	}
	go func() {
		for _, wait := range liveLookupDelays {
			if wait > 0 {
				select {
				case <-c.ctx.Done():
					return
				case <-time.After(wait):
				}
			}
			if c.applyLiveEvent(e) {
				return
			}
		}
	}()
}

// applyLiveEvent reports whether the position found its message.
func (c *Core) applyLiveEvent(e networks.LiveEvent) bool {
	mxid := ""
	if e.MessageID == "" {
		mxid = c.liveStartOf(e)
		if mxid == "" {
			return true // no live location of theirs here: nothing to wait for
		}
	}
	for _, r := range e.Receivers {
		if mxid != "" {
			break
		}
		if m, err := e.Login.Bridge.DB.Message.GetFirstPartByID(c.ctx, r, e.MessageID); err == nil && m != nil && m.MXID != "" {
			mxid = string(m.MXID)
			break
		}
	}
	if mxid == "" {
		return false
	}
	u := store.LiveLocation{Lat: e.Lat, Lng: e.Lng, UpdatedTS: e.Updated.UnixMilli(), Stopped: e.Stopped, Follows: true}
	if !e.Until.IsZero() {
		u.UntilTS = e.Until.UnixMilli()
	}
	if e.Stopped {
		u.Lat, u.Lng = 0, 0
	}
	it, err := c.Store.SetLiveLocation(c.ctx, mxid, u)
	if err != nil {
		// Not a live location stored here (yet): nothing to retry once the item exists.
		return !errors.Is(err, store.ErrNotLive)
	}
	(*sink)(c).ItemChanged(c.ctx, it.ConversationID, it.NativeID)
	return true
}

// liveStartOf is the newest live location from the update's sender in its account, for networks
// whose updates name no message.
func (c *Core) liveStartOf(e networks.LiveEvent) string {
	account := localmx.AccountID(e.Network, e.Login.ID)
	since := time.Now().Add(-liveMaxDuration).UnixMilli()
	for _, uid := range e.SenderIDs {
		ident, err := c.Store.IdentityByMXID(c.ctx, string(localmx.GhostMXID(e.Network, uid)))
		if err != nil || ident == nil {
			continue
		}
		if it, err := c.Store.LatestLiveStartFrom(c.ctx, account, ident.ID, since); err == nil && it != nil {
			return it.NativeID
		}
	}
	return ""
}

// geoDistanceM is the great-circle distance between two points in metres.
func geoDistanceM(lat1, lng1, lat2, lng2 float64) float64 {
	const r = 6371000.0
	rad := math.Pi / 180
	dLat, dLng := (lat2-lat1)*rad, (lng2-lng1)*rad
	a := math.Sin(dLat/2)*math.Sin(dLat/2) + math.Cos(lat1*rad)*math.Cos(lat2*rad)*math.Sin(dLng/2)*math.Sin(dLng/2)
	return 2 * r * math.Asin(math.Sqrt(a))
}

// liveDue reports whether a share sends a new position now: moved far enough and not too soon,
// or the heartbeat while still.
func liveDue(now, last time.Time, moved float64) bool {
	since := now.Sub(last)
	return since >= liveHeartbeat || since >= liveMinInterval && moved >= liveMinMove
}

func validLivePoint(lat, lng float64) bool {
	return lat >= -90 && lat <= 90 && lng >= -180 && lng <= 180 && !(lat == 0 && lng == 0)
}

// LiveShareInfo is one running share, for the app's notification, the chat's Stop and the
// Sharing live location list. UntilTS is 0 for a share that runs until the user stops it.
type LiveShareInfo struct {
	ID             string `json:"share_id"`
	ConversationID int64  `json:"conversation_id"`
	UntilTS        int64  `json:"until_ts"`
	Network        string `json:"network"`
	Title          string `json:"title,omitempty"`
}

func (s *liveShare) info() LiveShareInfo {
	i := LiveShareInfo{ID: s.ID, ConversationID: s.ConversationID, Network: s.networkName, Title: s.title}
	if !s.Until.IsZero() {
		i.UntilTS = s.Until.UnixMilli()
	}
	return i
}

// running reports whether the share has not reached its end at now.
func (s *liveShare) running(now time.Time) bool { return s.Until.IsZero() || now.Before(s.Until) }

// liveShareScope is the preference scope recording running shares, so the next start stops any a
// crash, reboot or update left behind (location-sharing.md "Sending").
const liveShareScope = "live_share"

// liveShareRecord is what the next start needs to send a share's stop.
type liveShareRecord struct {
	Network        string `json:"network"`
	AccountID      string `json:"account_id"`
	PortalID       string `json:"portal_id"`
	Receiver       string `json:"receiver,omitempty"`
	Msg            string `json:"msg"`
	ConversationID int64  `json:"conversation_id"`
}

// liveTarget is the chat a share goes to.
type liveTarget struct {
	ConversationID int64
	Network        string
	NetworkName    string
	AccountID      string
	Title          string
	Login          *bridgev2.UserLogin
	Portal         networkid.PortalKey
}

func (c *Core) liveSenderFor(network string) *networks.LiveSender {
	if c.liveLoc.senderOf != nil {
		return c.liveLoc.senderOf(network)
	}
	return networks.LiveSenderOf(network)
}

// startLiveShare starts sharing the user's live location in one chat, after their Share tap. A
// zero d runs until the user stops it, where the network keeps a live location with no end.
func (c *Core) startLiveShare(convID int64, lat, lng float64, d time.Duration) (*LiveShareInfo, error) {
	if !validLivePoint(lat, lng) {
		return nil, errors.New("not a valid location")
	}
	if d < 0 || d > liveMaxDuration {
		return nil, errors.New("a live location runs for 15 minutes to 8 hours")
	}
	r, err := c.chatRoom(convID)
	if err != nil {
		return nil, err
	}
	login := r.login
	if login == nil {
		_, login, _ = c.chatLogin(r.h.net.ID, r.conv.AccountID)
	}
	if r.h.net.LiveLocation == nil {
		return nil, errors.New(r.h.net.DisplayName + " does not take live locations")
	}
	if r.portal == nil || login == nil || login.Client == nil || !login.Client.IsLoggedIn() {
		return nil, errors.New("Not connected to " + r.h.net.DisplayName)
	}
	return c.beginLiveShare(liveTarget{ConversationID: convID, Network: r.h.net.ID, NetworkName: r.h.net.DisplayName,
		AccountID: r.conv.AccountID, Title: r.conv.Title, Login: login, Portal: r.portal.PortalKey}, lat, lng, d)
}

// beginLiveShare sends the start and records the running share.
func (c *Core) beginLiveShare(t liveTarget, lat, lng float64, d time.Duration) (*LiveShareInfo, error) {
	if !validLivePoint(lat, lng) {
		return nil, errors.New("not a valid location")
	}
	sender := c.liveSenderFor(t.Network)
	if sender == nil {
		return nil, errors.New(t.NetworkName + " does not take live locations")
	}
	switch {
	case d == 0 && !sender.UntilStopped:
		return nil, errors.New(t.NetworkName + " ends a live location after at most 8 hours")
	case d < 0 || d > liveMaxDuration:
		return nil, errors.New("a live location runs for 15 minutes to 8 hours")
	}
	ctx, cancel := context.WithTimeout(c.ctx, 30*time.Second)
	defer cancel()
	msg, err := sender.Start(ctx, t.Login, t.Portal, lat, lng, d)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	s := &liveShare{ID: "live-" + strconv.FormatInt(now.UnixNano(), 36), ConversationID: t.ConversationID, network: t.Network,
		networkName: t.NetworkName, accountID: t.AccountID, title: t.Title, login: t.Login, portal: t.Portal, msg: msg,
		lat: lat, lng: lng, sent: now}
	if d > 0 {
		s.Until = now.Add(d)
	}
	rec, _ := json.Marshal(liveShareRecord{Network: t.Network, AccountID: t.AccountID, PortalID: string(t.Portal.ID),
		Receiver: string(t.Portal.Receiver), Msg: string(msg), ConversationID: t.ConversationID})
	if err := c.Store.SetPref(c.ctx, liveShareScope, s.ID, string(rec)); err != nil {
		// Without the record a crash could leave it running: end it now rather than risk that.
		_ = sender.Stop(ctx, t.Login, t.Portal, msg)
		return nil, err
	}
	c.liveLoc.mu.Lock()
	if c.liveLoc.shares == nil {
		c.liveLoc.shares = map[string]*liveShare{}
	}
	c.liveLoc.shares[s.ID] = s
	if d > 0 {
		// The network ends it at the period too; mux only forgets it.
		s.timer = time.AfterFunc(d, func() { c.forgetLiveShare(s.ID) })
	}
	c.liveLoc.mu.Unlock()
	c.liveLoc.counts.started.Add(1)
	c.log.Info().Int64("started", c.liveLoc.counts.started.Load()).Msg("Live location share started")
	info := s.info()
	return &info, nil
}

func (c *Core) forgetLiveShare(id string) *liveShare {
	c.liveLoc.mu.Lock()
	s := c.liveLoc.shares[id]
	if s != nil {
		delete(c.liveLoc.shares, id)
		if s.timer != nil {
			s.timer.Stop()
		}
	}
	c.liveLoc.mu.Unlock()
	if s != nil {
		_ = c.Store.SetPref(c.ctx, liveShareScope, id, "")
	}
	return s
}

func (c *Core) runningLiveShare(id string) *liveShare {
	c.liveLoc.mu.Lock()
	defer c.liveLoc.mu.Unlock()
	if s := c.liveLoc.shares[id]; s != nil && s.running(time.Now()) {
		return s
	}
	return nil
}

// updateLiveShare sends a new position of a running share when it is due; sent reports whether it was.
func (c *Core) updateLiveShare(id string, lat, lng float64) (bool, error) {
	if !validLivePoint(lat, lng) {
		return false, errors.New("not a valid location")
	}
	s := c.runningLiveShare(id)
	if s == nil {
		return false, errors.New("this live location has ended")
	}
	c.liveLoc.mu.Lock()
	now := time.Now()
	due := liveDue(now, s.sent, geoDistanceM(s.lat, s.lng, lat, lng))
	if due {
		s.sent = now
	}
	c.liveLoc.mu.Unlock()
	if !due {
		return false, nil
	}
	sender := c.liveSenderFor(s.network)
	if sender == nil {
		return false, errors.New("this network does not take live locations")
	}
	ctx, cancel := context.WithTimeout(c.ctx, 30*time.Second)
	defer cancel()
	if err := sender.Update(ctx, s.login, s.portal, s.msg, lat, lng); err != nil {
		return false, err
	}
	c.liveLoc.mu.Lock()
	s.lat, s.lng = lat, lng
	c.liveLoc.mu.Unlock()
	c.liveLoc.counts.updated.Add(1)
	return true, nil
}

// stopLiveShare ends a running share on the user's Stop, sending the network's stop.
func (c *Core) stopLiveShare(id string) error {
	s := c.forgetLiveShare(id)
	if s == nil {
		return nil
	}
	c.liveLoc.counts.stopped.Add(1)
	c.log.Info().Int64("updates", c.liveLoc.counts.updated.Load()).Int64("stopped", c.liveLoc.counts.stopped.Load()).
		Msg("Live location share stopped")
	sender := c.liveSenderFor(s.network)
	if sender == nil || !s.running(time.Now()) {
		return nil
	}
	ctx, cancel := context.WithTimeout(c.ctx, 30*time.Second)
	defer cancel()
	return sender.Stop(ctx, s.login, s.portal, s.msg)
}

// stopLiveSharesWhere stops every running share that match picks: those in a chat being deleted
// or an account being removed. The first error is returned; every share is stopped regardless.
func (c *Core) stopLiveSharesWhere(match func(*liveShare) bool) error {
	c.liveLoc.mu.Lock()
	var ids []string
	for id, s := range c.liveLoc.shares {
		if match(s) {
			ids = append(ids, id)
		}
	}
	c.liveLoc.mu.Unlock()
	var first error
	for _, id := range ids {
		if err := c.stopLiveShare(id); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func (c *Core) listLiveShares() []LiveShareInfo {
	c.liveLoc.mu.Lock()
	defer c.liveLoc.mu.Unlock()
	out := []LiveShareInfo{}
	now := time.Now()
	for _, s := range c.liveLoc.shares {
		if s.running(now) {
			out = append(out, s.info())
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Waits for a leftover share's account to connect before sending its stop.
var (
	liveLeftoverPoll   = 15 * time.Second
	liveLeftoverGiveUp = 10 * time.Minute
)

// leftoverLiveShares reads the shares a previous run left recorded. Called at start, before the
// app can start a new one.
func (c *Core) leftoverLiveShares() map[string]liveShareRecord {
	prefs, err := c.Store.Prefs(c.ctx, liveShareScope)
	if err != nil {
		return nil
	}
	out := map[string]liveShareRecord{}
	for id, v := range prefs {
		var r liveShareRecord
		if json.Unmarshal([]byte(v), &r) != nil || r.Network == "" || r.Msg == "" {
			_ = c.Store.SetPref(c.ctx, liveShareScope, id, "")
			continue
		}
		out[id] = r
	}
	return out
}

// liveLoginFor is the account's login while it is connected, or nil.
func (c *Core) liveLoginFor(network, account string) *bridgev2.UserLogin {
	if c.liveLoc.loginOf != nil {
		return c.liveLoc.loginOf(network, account)
	}
	_, login, err := c.chatLogin(network, account)
	if err != nil || login == nil || login.Client == nil || !login.Client.IsLoggedIn() {
		return nil
	}
	return login
}

// stopLeftoverLiveShares sends the stop of each leftover share once its account is connected, and
// never resumes one. A share whose account does not connect in time stays recorded for the next
// start; one whose network no longer sends live locations is forgotten.
func (c *Core) stopLeftoverLiveShares(left map[string]liveShareRecord) {
	deadline := time.Now().Add(liveLeftoverGiveUp)
	for len(left) > 0 {
		for id, r := range left {
			sender := c.liveSenderFor(r.Network)
			if sender == nil {
				_ = c.Store.SetPref(c.ctx, liveShareScope, id, "")
				delete(left, id)
				continue
			}
			login := c.liveLoginFor(r.Network, r.AccountID)
			if login == nil {
				continue
			}
			ctx, cancel := context.WithTimeout(c.ctx, 30*time.Second)
			err := sender.Stop(ctx, login, networkid.PortalKey{ID: networkid.PortalID(r.PortalID), Receiver: networkid.UserLoginID(r.Receiver)},
				networkid.MessageID(r.Msg))
			cancel()
			if err != nil {
				continue
			}
			_ = c.Store.SetPref(c.ctx, liveShareScope, id, "")
			delete(left, id)
			c.liveLoc.counts.stopped.Add(1)
			c.log.Info().Msg("Live location share left by a previous run stopped")
		}
		if len(left) == 0 || !time.Now().Before(deadline) {
			return
		}
		select {
		case <-c.ctx.Done():
			return
		case <-time.After(liveLeftoverPoll):
		}
	}
}

// LivePosition is a person's active live location, for the Map's live ring
// (location-sharing.md "On the Map").
type LivePosition struct {
	PersonID       int64   `json:"person_id"`
	Name           string  `json:"name"`
	Avatar         string  `json:"avatar,omitempty"`
	Lat            float64 `json:"lat"`
	Lng            float64 `json:"lng"`
	UpdatedTS      int64   `json:"updated_ts"`
	UntilTS        int64   `json:"until_ts,omitempty"`
	ConversationID int64   `json:"conversation_id"`
	NativeID       string  `json:"native_id"`
}

// liveActive reports whether a followed live location still moves at now.
func liveActive(l *store.LiveLocation, now time.Time) bool {
	ms := now.UnixMilli()
	switch {
	case l == nil || !l.Follows || l.Stopped:
		return false
	case l.UntilTS > 0:
		return ms < l.UntilTS
	default:
		return ms-l.UpdatedTS < liveMaxDuration.Milliseconds()
	}
}

// liveOnMap lists the active live locations from other people in the profile's conversations,
// the newest per person.
func (c *Core) liveOnMap(profile string, now time.Time) ([]LivePosition, error) {
	items, err := c.Store.LiveLocationStarts(c.ctx, now.Add(-liveMaxDuration).UnixMilli())
	if err != nil {
		return nil, err
	}
	m, err := c.Store.LoadMembership(c.ctx)
	if err != nil {
		return nil, err
	}
	excluded := c.discoveryHidden(c.ctx)
	out := []LivePosition{}
	seen := map[int64]bool{}
	for _, it := range items {
		if it.FromMe || it.SenderIdentityID == nil || !liveActive(it.Live, now) {
			continue
		}
		if profile != "" {
			conv, err := c.Store.GetConversation(c.ctx, it.ConversationID)
			if err != nil || conv == nil || !m.In(conv, profile) {
				continue
			}
		}
		pid, name, avatar, err := c.Store.PersonOfIdentity(c.ctx, *it.SenderIdentityID)
		if err != nil || pid == 0 || excluded[pid] || seen[pid] {
			continue
		}
		seen[pid] = true
		out = append(out, LivePosition{PersonID: pid, Name: name, Avatar: avatar, Lat: it.Live.Lat, Lng: it.Live.Lng,
			UpdatedTS: it.Live.UpdatedTS, UntilTS: it.Live.UntilTS, ConversationID: it.ConversationID, NativeID: it.NativeID})
	}
	return out, nil
}

// handleLive routes the live.* methods; ok is false for any other method.
func (c *Core) handleLive(method string, params json.RawMessage) (result any, ok bool, err error) {
	type point struct {
		ShareID        string  `json:"share_id"`
		ConversationID int64   `json:"conversation_id"`
		Lat            float64 `json:"lat"`
		Lng            float64 `json:"lng"`
		DurationS      int64   `json:"duration_s"`
	}
	switch method {
	case "live.start":
		p, err := parse[point](params)
		if err != nil {
			return nil, true, err
		}
		res, err := c.startLiveShare(p.ConversationID, p.Lat, p.Lng, time.Duration(p.DurationS)*time.Second)
		return res, true, err
	case "live.update":
		p, err := parse[point](params)
		if err != nil {
			return nil, true, err
		}
		sent, err := c.updateLiveShare(p.ShareID, p.Lat, p.Lng)
		return map[string]bool{"sent": sent}, true, err
	case "live.stop":
		p, err := parse[point](params)
		if err != nil {
			return nil, true, err
		}
		return map[string]bool{"ok": true}, true, c.stopLiveShare(p.ShareID)
	case "live.list":
		return c.listLiveShares(), true, nil
	case "live.map":
		p, err := parse[struct {
			Profile string `json:"profile"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		res, err := c.liveOnMap(p.Profile, time.Now())
		return res, true, err
	}
	return nil, false, nil
}
