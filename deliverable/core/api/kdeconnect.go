package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/rs/zerolog"

	"most/core/secrets"
	"most/core/sources"
	"most/core/sources/kdeconnect"
	"most/core/store"
)

// KDE Connect, the opt-in local-network device (kdeconnect.md). The core runs the whole protocol;
// the platform only holds a Wi-Fi multicast lock while kdeconnect.state says it is running.

const (
	kdeconnectConfigKey   = "kdeconnect.config"
	kdeconnectIdentityKey = "kdeconnect/identity"
	kdeconnectModeOpen    = "open"
	kdeconnectModeAlways  = "always"
	kdeconnectMaxAddrs    = 8
)

type kdeconnectConfig struct {
	Enabled   bool                       `json:"enabled"`
	Mode      string                     `json:"mode"`
	Name      string                     `json:"name"`
	Addresses []string                   `json:"addresses,omitempty"`
	Trusted   []kdeconnect.TrustedDevice `json:"trusted,omitempty"`
}

type kdeconnectRuntime struct {
	// run serialises starting and stopping; events never take it.
	run     sync.Mutex
	mu      sync.Mutex
	cfg     kdeconnectConfig
	loaded  bool
	visible bool
	id      *kdeconnect.Identity
	node    *kdeconnect.Node
	inbox   *kdeconnect.Inbox
	// loopback is for tests: the node binds 127.0.0.1 on ephemeral ports.
	loopback bool
}

// KDEConnectStatus is the KDE Connect card's state.
type KDEConnectStatus struct {
	Enabled   bool                `json:"enabled"`
	Mode      string              `json:"mode"`
	Name      string              `json:"name"`
	DeviceID  string              `json:"device_id,omitempty"`
	AccountID string              `json:"account_id,omitempty"`
	Running   bool                `json:"running"`
	Addresses []string            `json:"addresses"`
	Devices   []kdeconnect.Device `json:"devices"`
}

func (c *Core) kdeconnectLoadLocked() {
	k := &c.kdeconnect
	if k.loaded {
		return
	}
	k.loaded = true
	k.cfg.Mode = kdeconnectModeOpen
	if raw, err := c.Store.Meta(c.ctx, kdeconnectConfigKey); err == nil && raw != "" {
		_ = json.Unmarshal([]byte(raw), &k.cfg)
	}
	if k.cfg.Mode != kdeconnectModeAlways {
		k.cfg.Mode = kdeconnectModeOpen
	}
	if k.cfg.Name == "" {
		k.cfg.Name = "mux"
	}
}

func (c *Core) kdeconnectSaveLocked() error {
	raw, _ := json.Marshal(c.kdeconnect.cfg)
	return c.Store.SetMeta(c.ctx, kdeconnectConfigKey, string(raw))
}

// kdeconnectIdentityLocked loads the device identity, creating one the first time.
func (c *Core) kdeconnectIdentityLocked(create bool) (*kdeconnect.Identity, error) {
	k := &c.kdeconnect
	if k.id != nil {
		return k.id, nil
	}
	raw, err := c.secrets.Get(kdeconnectIdentityKey)
	if err == nil {
		id := &kdeconnect.Identity{}
		if err = json.Unmarshal([]byte(raw), id); err != nil {
			return nil, err
		}
		k.id = id
		return id, nil
	}
	if !errors.Is(err, secrets.ErrNotFound) || !create {
		return nil, err
	}
	id, err := kdeconnect.NewIdentity(nil)
	if err != nil {
		return nil, err
	}
	data, _ := json.Marshal(id)
	if err = c.secrets.Put(kdeconnectIdentityKey, string(data)); err != nil {
		return nil, err
	}
	k.id = id
	return id, nil
}

// startKDEConnect restores offline contacts and starts the node when enabled in Always mode.
func (c *Core) startKDEConnect() {
	k := &c.kdeconnect
	k.mu.Lock()
	c.kdeconnectLoadLocked()
	cfg := k.cfg
	var id *kdeconnect.Identity
	if len(cfg.Trusted) != 0 && !(cfg.Enabled && (cfg.Mode == kdeconnectModeAlways || k.visible)) {
		id, _ = c.kdeconnectIdentityLocked(false)
	}
	k.mu.Unlock()
	if id != nil {
		accountID := kdeconnect.AccountID(id.DeviceID)
		if account, err := c.Store.GetAccount(c.ctx, accountID); err == nil && account != nil {
			in := &kdeconnect.Inbox{AccountID: accountID, Store: c.Store, Sink: (*sink)(c)}
			c.restoreKDEConnectContacts(in, cfg.Trusted)
		}
	}
	if err := c.kdeconnectApply(); err != nil {
		c.kdeconnectLog().Err(err).Msg("KDE Connect did not start")
	}
}

// kdeconnectSetVisible follows the app on and off screen: Only while open mode runs only then.
func (c *Core) kdeconnectSetVisible(on bool) {
	k := &c.kdeconnect
	k.mu.Lock()
	changed := k.visible != on
	k.visible = on
	node := k.node
	k.mu.Unlock()
	if changed {
		if err := c.kdeconnectApply(); err != nil {
			c.kdeconnectLog().Err(err).Msg("KDE Connect did not start")
		}
	}
	if node, _ = c.kdeconnectNode(); node != nil {
		node.SetForeground(on)
		if on {
			node.Announce()
		}
	}
}

// kdeconnectApply starts or stops the node to match the switch, the mode and the screen.
func (c *Core) kdeconnectApply() error {
	k := &c.kdeconnect
	k.run.Lock()
	defer k.run.Unlock()
	k.mu.Lock()
	c.kdeconnectLoadLocked()
	want := k.cfg.Enabled && (k.cfg.Mode == kdeconnectModeAlways || k.visible)
	running := k.node != nil
	k.mu.Unlock()
	var err error
	switch {
	case want && !running:
		err = c.kdeconnectStart()
	case !want && running:
		c.kdeconnectStop()
	}
	c.nearbyWatchSync()
	go c.publishKDEConnectState()
	return err
}

func (c *Core) kdeconnectStart() error {
	k := &c.kdeconnect
	k.mu.Lock()
	id, err := c.kdeconnectIdentityLocked(true)
	if err != nil {
		k.mu.Unlock()
		return err
	}
	cfg := k.cfg
	accountID := kdeconnect.AccountID(id.DeviceID)
	in := &kdeconnect.Inbox{AccountID: accountID, Store: c.Store, Sink: (*sink)(c)}
	k.inbox = in
	k.mu.Unlock()
	acc := &store.Account{ID: accountID, Kind: "chat", Network: kdeconnect.Network, LoginID: id.DeviceID,
		RemoteName: cfg.Name, State: sources.StateConnected}
	if err = c.Store.UpsertAccount(c.ctx, acc); err != nil {
		return err
	}
	c.restoreKDEConnectContacts(in, cfg.Trusted)
	if err = in.ExpirePendingPairRequests(c.ctx); err != nil {
		return err
	}
	node, err := kdeconnect.NewNode(kdeconnect.Options{Identity: id, Name: cfg.Name, DeviceType: "phone",
		Events: (*kdeconnectEvents)(c), Log: *c.kdeconnectLog(),
		Trusted: cfg.Trusted, Addresses: cfg.Addresses, Loopback: k.loopback, Foreground: c.kdeconnectVisible()})
	if err == nil {
		err = node.Start()
	}
	if err != nil {
		(*sink)(c).AccountState(c.ctx, accountID, "UNKNOWN_ERROR", err.Error())
		return err
	}
	k.mu.Lock()
	k.node = node
	k.mu.Unlock()
	(*sink)(c).AccountState(c.ctx, accountID, sources.StateConnected, "")
	c.publishAccount(accountID)
	c.kdeconnectLog().Info().Msg("KDE Connect on")
	return nil
}

func (c *Core) restoreKDEConnectContacts(in *kdeconnect.Inbox, trusted []kdeconnect.TrustedDevice) {
	changed := false
	for _, peer := range trusted {
		if !kdeconnect.ValidDeviceID(peer.ID) || len(peer.Cert) == 0 {
			continue
		}
		device := kdeconnect.Device{ID: peer.ID, Name: peer.Name, Type: peer.Type, Paired: true,
			Fingerprint: kdeconnect.CertFingerprint(peer.Cert)}
		if _, err := in.Conversation(c.ctx, device); err != nil {
			c.log.Warn().Err(err).Msg("KDE Connect: could not restore paired contact")
		} else {
			changed = true
		}
	}
	if changed {
		c.markPeopleDirty()
	}
}

func (c *Core) kdeconnectStop() {
	k := &c.kdeconnect
	k.mu.Lock()
	node, in, cfg := k.node, k.inbox, k.cfg
	k.node = nil
	k.mu.Unlock()
	if node == nil {
		return
	}
	node.Stop()
	if in != nil {
		if cfg.Enabled {
			(*sink)(c).AccountState(c.ctx, in.AccountID, "PAUSED", "Runs only while the app is open")
		} else {
			(*sink)(c).AccountState(c.ctx, in.AccountID, "OFF", "KDE Connect is off")
		}
	}
	c.kdeconnectLog().Info().Msg("KDE Connect off")
}

func (c *Core) kdeconnectNode() (*kdeconnect.Node, *kdeconnect.Inbox) {
	k := &c.kdeconnect
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.node, k.inbox
}

func (c *Core) kdeconnectStatus() *KDEConnectStatus {
	k := &c.kdeconnect
	k.mu.Lock()
	c.kdeconnectLoadLocked()
	st := &KDEConnectStatus{Enabled: k.cfg.Enabled, Mode: k.cfg.Mode, Name: k.cfg.Name, Running: k.node != nil,
		Addresses: append([]string{}, k.cfg.Addresses...), Devices: []kdeconnect.Device{}}
	if id, err := c.kdeconnectIdentityLocked(false); err == nil && id != nil {
		st.DeviceID, st.AccountID = id.DeviceID, kdeconnect.AccountID(id.DeviceID)
	}
	node, trusted := k.node, append([]kdeconnect.TrustedDevice(nil), k.cfg.Trusted...)
	k.mu.Unlock()
	if node != nil {
		st.Devices = node.Devices()
	} else {
		for _, t := range trusted {
			st.Devices = append(st.Devices, kdeconnect.Device{ID: t.ID, Name: t.Name, Type: t.Type, Paired: true,
				State: kdeconnect.PairPaired, Fingerprint: kdeconnect.CertFingerprint(t.Cert)})
		}
	}
	return st
}

func (c *Core) publishKDEConnectState() {
	c.publish(map[string]any{"type": "kdeconnect.state", "state": c.kdeconnectStatus()})
}

// kdeconnectCleanAddress checks one host the user added: an IPv4 or IPv6 address, or a host name,
// with an optional port.
func kdeconnectCleanAddress(a string) (string, error) {
	a = strings.TrimSpace(a)
	host := a
	if h, _, err := net.SplitHostPort(a); err == nil {
		host = h
	}
	if host == "" || strings.ContainsAny(host, " /") || len(a) > 255 {
		return "", fmt.Errorf("%q is not an address", a)
	}
	return a, nil
}

// kdeconnectConfigure turns KDE Connect on or off and sets its mode, name and addresses, only on
// the user's tap.
func (c *Core) kdeconnectConfigure(enabled *bool, mode, name *string, addrs *[]string) (*KDEConnectStatus, error) {
	k := &c.kdeconnect
	k.mu.Lock()
	c.kdeconnectLoadLocked()
	cfg := k.cfg
	if mode != nil {
		if *mode != kdeconnectModeOpen && *mode != kdeconnectModeAlways {
			k.mu.Unlock()
			return nil, errors.New("mode must be open or always")
		}
		cfg.Mode = *mode
	}
	if name != nil {
		clean := kdeconnect.CleanName(*name)
		if clean == "" {
			k.mu.Unlock()
			return nil, errors.New("the device name needs 1 to 32 characters, without \"',;:.!?()[]<>")
		}
		cfg.Name = clean
	}
	if addrs != nil {
		var out []string
		for _, a := range *addrs {
			if strings.TrimSpace(a) == "" {
				continue
			}
			clean, err := kdeconnectCleanAddress(a)
			if err != nil {
				k.mu.Unlock()
				return nil, err
			}
			out = append(out, clean)
		}
		if len(out) > kdeconnectMaxAddrs {
			k.mu.Unlock()
			return nil, fmt.Errorf("at most %d addresses", kdeconnectMaxAddrs)
		}
		cfg.Addresses = out
	}
	if enabled != nil {
		cfg.Enabled = *enabled
	}
	k.cfg = cfg
	err := c.kdeconnectSaveLocked()
	node, in, id := k.node, k.inbox, k.id
	k.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if node != nil {
		if name != nil {
			node.SetName(cfg.Name)
		}
		if addrs != nil {
			node.SetAddresses(cfg.Addresses)
		}
	}
	if name != nil && in != nil && id != nil {
		_ = c.Store.UpsertAccount(c.ctx, &store.Account{ID: in.AccountID, Kind: "chat", Network: kdeconnect.Network,
			LoginID: id.DeviceID, RemoteName: cfg.Name})
		c.publishAccount(in.AccountID)
	}
	if err = c.kdeconnectApply(); err != nil {
		return nil, err
	}
	return c.kdeconnectStatus(), nil
}

// kdeconnectForget unpairs the connected devices, stops, and deletes the identity and pairings.
func (c *Core) kdeconnectForget() (*KDEConnectStatus, error) {
	if node, _ := c.kdeconnectNode(); node != nil {
		for _, d := range node.Devices() {
			if d.Paired && d.Reachable {
				_ = node.Unpair(d.ID)
			}
		}
	}
	k := &c.kdeconnect
	k.mu.Lock()
	c.kdeconnectLoadLocked()
	k.cfg.Enabled, k.cfg.Trusted = false, nil
	err := c.kdeconnectSaveLocked()
	k.mu.Unlock()
	_ = c.kdeconnectApply()
	k.mu.Lock()
	k.id = nil
	k.mu.Unlock()
	if derr := c.secrets.Delete(kdeconnectIdentityKey); derr != nil && !errors.Is(derr, secrets.ErrNotFound) {
		err = derr
	}
	go c.publishKDEConnectState()
	c.markPeopleDirty()
	if err != nil {
		return nil, err
	}
	return c.kdeconnectStatus(), nil
}

// kdeconnectRemoveAccount turns KDE Connect off when its account is removed; the identity and
// pairings stay.
func (c *Core) kdeconnectRemoveAccount() {
	k := &c.kdeconnect
	k.mu.Lock()
	c.kdeconnectLoadLocked()
	k.cfg.Enabled = false
	_ = c.kdeconnectSaveLocked()
	k.mu.Unlock()
	_ = c.kdeconnectApply()
}

// kdeconnectShutdown stops the node when the core stops.
func (c *Core) kdeconnectShutdown() {
	c.kdeconnect.run.Lock()
	defer c.kdeconnect.run.Unlock()
	c.kdeconnectStop()
	c.nearbyWatchSync()
}

// kdeconnectConversation reports whether a conversation is a KDE Connect device's.
func kdeconnectConversation(conv *store.Conversation) bool {
	return conv != nil && conv.Network == kdeconnect.Network
}

// kdeconnectTarget is a conversation's running node, inbox and device.
func (c *Core) kdeconnectTarget(conv *store.Conversation) (*kdeconnect.Node, *kdeconnect.Inbox, kdeconnect.Device, error) {
	node, in := c.kdeconnectNode()
	if node == nil || in == nil || conv.AccountID != in.AccountID {
		return nil, nil, kdeconnect.Device{}, errors.New("KDE Connect is off; turn it on in Accounts")
	}
	devID, ok := in.DeviceOfConversation(conv.NativeID)
	if !ok {
		return nil, nil, kdeconnect.Device{}, errors.New("this conversation cannot be sent to")
	}
	d, ok := node.Device(devID)
	switch {
	case !ok || !d.Paired:
		return nil, nil, d, fmt.Errorf("%s is not paired", conv.Title)
	case !d.Reachable:
		return nil, nil, d, fmt.Errorf("%s is not connected", d.Name)
	}
	return node, in, d, nil
}

func (c *Core) kdeconnectFeatures(conv *store.Conversation, f *Features) {
	node, in := c.kdeconnectNode()
	if node == nil || in == nil || conv.AccountID != in.AccountID {
		f.UnavailableReason = "KDE Connect is off"
		return
	}
	id, ok := in.DeviceOfConversation(conv.NativeID)
	if d, found := node.Device(id); !ok || !found || !d.Paired {
		f.UnavailableReason = "Pair with this device before sending"
		return
	}
	any := &MediaKind{MimeTypes: map[string]int{}}
	f.Media = &MediaFeatures{Kinds: map[string]*MediaKind{"image": any, "video": any, "file": any, "audio": any}}
}

// handleKDEConnect answers the kdeconnect.* methods; ok is false for any other.
func (c *Core) handleKDEConnect(method string, params json.RawMessage) (result any, ok bool, err error) {
	ok = true
	device := func() (string, *kdeconnect.Node, error) {
		p, err := parse[struct {
			DeviceID string `json:"device_id"`
		}](params)
		if err != nil {
			return "", nil, err
		}
		node, _ := c.kdeconnectNode()
		if node == nil {
			return "", nil, errors.New("KDE Connect is off")
		}
		return p.DeviceID, node, nil
	}
	switch method {
	case "kdeconnect.status":
		return c.kdeconnectStatus(), ok, nil
	case "kdeconnect.configure":
		p, err := parse[struct {
			Enabled   *bool     `json:"enabled"`
			Mode      *string   `json:"mode"`
			Name      *string   `json:"name"`
			Addresses *[]string `json:"addresses"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		st, err := c.kdeconnectConfigure(p.Enabled, p.Mode, p.Name, p.Addresses)
		return st, ok, err
	case "kdeconnect.forget":
		st, err := c.kdeconnectForget()
		return st, ok, err
	case "kdeconnect.refresh":
		if node, _ := c.kdeconnectNode(); node != nil {
			c.kdeconnectLog().Info().Msg("KDE Connect network changed; announcing again")
			node.NetworkChanged()
		}
		return c.kdeconnectStatus(), ok, nil
	case "kdeconnect.pair.respond":
		return c.kdeconnectRespond(params)
	case "kdeconnect.ping":
		p, err := parse[struct {
			DeviceID string `json:"device_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if err = c.sendKDEPing(p.DeviceID); err != nil {
			return nil, ok, err
		}
		return c.kdeconnectStatus(), ok, nil
	case "kdeconnect.pair", "kdeconnect.reject", "kdeconnect.unpair":
		id, node, err := device()
		if err != nil {
			return nil, ok, err
		}
		switch method {
		case "kdeconnect.pair":
			err = node.RequestPair(id)
		case "kdeconnect.reject":
			err = node.RejectPair(id)
		case "kdeconnect.unpair":
			err = node.Unpair(id)
		}
		if errors.Is(err, kdeconnect.ErrNotConnected) {
			err = errors.New("the device is not connected")
		}
		if err != nil {
			return nil, ok, err
		}
		return c.kdeconnectStatus(), ok, nil
	}
	return nil, false, nil
}

func (c *Core) kdeconnectRespond(params json.RawMessage) (any, bool, error) {
	p, err := parse[struct {
		ItemID         int64  `json:"item_id"`
		ConversationID int64  `json:"conversation_id"`
		ProfileID      string `json:"profile_id"`
		RequestID      string `json:"request_id"`
		Answer         string `json:"answer"`
	}](params)
	if err != nil {
		return nil, true, err
	}
	if p.Answer != "accept" && p.Answer != "decline" {
		return nil, true, errors.New("choose Accept or Decline")
	}
	node, in := c.kdeconnectNode()
	if node == nil || in == nil {
		return nil, true, errors.New("KDE Connect is off")
	}
	item, err := c.reads.GetItem(c.ctx, p.ItemID)
	if err != nil {
		return nil, true, err
	}
	conv, err := c.reads.GetConversation(c.ctx, p.ConversationID)
	if err != nil {
		return nil, true, err
	}
	request, ok := in.RequestForItem(item, conv, p.RequestID)
	if !ok {
		return nil, true, errors.New("the pairing request is unavailable in this conversation")
	}
	accounts, all, err := c.reads.ProfileAccounts(c.ctx, p.ProfileID)
	if err != nil {
		return nil, true, err
	}
	membership, err := c.reads.LoadMembership(c.ctx)
	if err != nil {
		return nil, true, err
	}
	if (!all && !accounts[in.AccountID]) || !membership.In(conv, p.ProfileID) {
		return nil, true, errors.New("the pairing request is unavailable in this profile")
	}
	if err := node.RespondPair(request.DeviceID, request.RequestID, p.Answer == "accept"); err != nil {
		return nil, true, err
	}
	state := "declined"
	if p.Answer == "accept" {
		state = "accepted"
	}
	if err := in.FinishPairRequest(c.ctx, p.RequestID, state); err != nil {
		return nil, true, err
	}
	return state, true, nil
}

// kdeconnectEvents writes what paired devices send into the store. It runs on the node's
// goroutines and never holds the runtime's lock while calling the node.
type kdeconnectEvents Core

func (e *kdeconnectEvents) core() *Core { return (*Core)(e) }

func (e *kdeconnectEvents) inbox() *kdeconnect.Inbox {
	k := &e.core().kdeconnect
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.inbox
}

func (e *kdeconnectEvents) DevicesChanged() {
	c := e.core()
	// A paired device's new name follows into the pairings and its conversation.
	if node, in := c.kdeconnectNode(); node != nil {
		k := &c.kdeconnect
		var renamed []kdeconnect.Device
		k.mu.Lock()
		for _, d := range node.Devices() {
			for i := range k.cfg.Trusted {
				if t := &k.cfg.Trusted[i]; t.ID == d.ID && d.Paired && d.Fingerprint == kdeconnect.CertFingerprint(t.Cert) &&
					((d.Name != "" && d.Name != t.Name) || (d.Type != "" && d.Type != t.Type)) {
					if d.Name != "" {
						t.Name = d.Name
					}
					if d.Type != "" {
						t.Type = d.Type
					}
					renamed = append(renamed, d)
				}
			}
		}
		if len(renamed) > 0 {
			_ = c.kdeconnectSaveLocked()
		}
		k.mu.Unlock()
		for _, d := range renamed {
			if in != nil {
				if _, err := in.Conversation(c.ctx, d); err == nil {
					c.markPeopleDirty()
				}
			}
		}
	}
	go c.publishKDEConnectState()
}

func (e *kdeconnectEvents) PairRequested(d kdeconnect.Device) {
	c := e.core()
	if in := e.inbox(); in != nil {
		if err := in.PairRequest(c.ctx, d, c.now()); err != nil {
			c.log.Warn().Err(err).Msg("KDE Connect: could not store pairing request")
		}
	}
}

func (e *kdeconnectEvents) Paired(t kdeconnect.TrustedDevice) {
	c := e.core()
	k := &c.kdeconnect
	k.mu.Lock()
	out := k.cfg.Trusted[:0:0]
	for _, o := range k.cfg.Trusted {
		if o.ID != t.ID {
			out = append(out, o)
		}
	}
	k.cfg.Trusted = append(out, t)
	err := c.kdeconnectSaveLocked()
	in := k.inbox
	k.mu.Unlock()
	if err != nil {
		c.log.Err(err).Msg("KDE Connect: could not save a pairing")
		return
	}
	if in != nil {
		d := kdeconnect.Device{ID: t.ID, Name: t.Name, Type: t.Type, Paired: true, Fingerprint: kdeconnect.CertFingerprint(t.Cert)}
		if conv, err := in.Conversation(c.ctx, d); err != nil {
			c.log.Warn().Err(err).Msg("KDE Connect: could not create a device's conversation")
		} else {
			in.Sink.ConversationChanged(c.ctx, conv)
		}
		c.markPeopleDirty()
	}
	c.publish(map[string]any{"type": "kdeconnect.paired", "device_id": t.ID, "name": t.Name})
}

func (e *kdeconnectEvents) Unpaired(d kdeconnect.Device) {
	c := e.core()
	k := &c.kdeconnect
	k.mu.Lock()
	out := k.cfg.Trusted[:0:0]
	for _, o := range k.cfg.Trusted {
		if o.ID != d.ID {
			out = append(out, o)
		}
	}
	k.cfg.Trusted = out
	if err := c.kdeconnectSaveLocked(); err != nil {
		c.log.Err(err).Msg("KDE Connect: could not save an unpairing")
	}
	k.mu.Unlock()
	c.markPeopleDirty()
}

func (e *kdeconnectEvents) PairFailed(d kdeconnect.Device, reason string) {
	if in := e.inbox(); in != nil && d.RequestID != "" {
		if err := in.FinishPairRequest(e.core().ctx, d.RequestID, "expired"); err != nil {
			e.core().log.Warn().Err(err).Msg("KDE Connect: could not expire pairing request")
		}
	}
	e.core().publish(map[string]any{"type": "kdeconnect.pair_failed", "device": d, "reason": reason})
}

func (e *kdeconnectEvents) store(d kdeconnect.Device, content kdeconnect.Content, blob string, notify bool) {
	c := e.core()
	in := e.inbox()
	if in == nil {
		return
	}
	if _, err := in.Incoming(c.ctx, d, content, blob, notify); err != nil {
		c.log.Warn().Err(err).Msg("KDE Connect: could not save what a device sent")
	}
}

func (e *kdeconnectEvents) Ping(d kdeconnect.Device, message string) {
	e.store(d, kdeconnect.NoticeContent(kdeconnect.PingText(message)), "", true)
}

func (e *kdeconnectEvents) Text(d kdeconnect.Device, text string) {
	e.store(d, kdeconnect.TextContent(text), "", true)
}

func (e *kdeconnectEvents) URL(d kdeconnect.Device, url string) {
	e.store(d, kdeconnect.TextContent(url), "", true)
}

func (e *kdeconnectEvents) File(d kdeconnect.Device, f kdeconnect.IncomingFile, r io.Reader) error {
	c := e.core()
	tmp, err := c.blobs.TempFile()
	if err != nil {
		return err
	}
	n, err := io.Copy(tmp, io.LimitReader(r, kdeconnect.MaxFileSize+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil && n != f.Size {
		err = fmt.Errorf("got %d of %d bytes", n, f.Size)
	}
	if err != nil {
		os.Remove(tmp.Name())
		e.Notice(d, "A file was not received: "+f.Name)
		return err
	}
	hash, err := c.blobs.PutFile(tmp.Name())
	if err != nil {
		return err
	}
	e.store(d, kdeconnect.FileContent(filepath.Base(f.Name), string(c.blobs.URI(hash)), n), hash, true)
	return nil
}

func (e *kdeconnectEvents) Notification(d kdeconnect.Device, n kdeconnect.NotificationBody) {
	if text := kdeconnect.NotificationText(n); text != "" {
		e.store(d, kdeconnect.NoticeContent(text), "", !n.Silent)
	}
}

func (e *kdeconnectEvents) Notice(d kdeconnect.Device, text string) {
	e.store(d, kdeconnect.NoticeContent(text), "", false)
}

func (c *Core) kdeconnectLog() *zerolog.Logger {
	log := c.log.With().Str("network", kdeconnect.Network).Logger()
	return &log
}

func (c *Core) kdeconnectVisible() bool {
	c.kdeconnect.mu.Lock()
	defer c.kdeconnect.mu.Unlock()
	return c.kdeconnect.visible
}
