package api

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"mime"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/event"

	"most/core/localmx"
	"most/core/secrets"
	"most/core/sources"
	"most/core/sources/localsend"
	"most/core/store"
)

// LocalSend, opt-in file sharing with devices on the same Wi-Fi (localsend.md). The core runs the
// whole protocol; Android supplies the current Wi-Fi link and holds its multicast lock. Nothing listens
// until the user turns LocalSend on, nothing is received without the user's Accept, and nothing is
// sent but what the user sent from a device's thread or the share sheet.

const (
	localsendConfigKey   = "localsend.config"
	localsendIdentityKey = "localsend/identity"
	localsendModeOpen    = "open"
	localsendModeAlways  = "always"
	// localsendPINWait is how long a send waits for the PIN the receiver asked for.
	localsendPINWait   = 5 * time.Minute
	localsendBusyWait  = 30 * time.Second
	localsendBusyDelay = time.Second
)

type localsendConfig struct {
	Enabled bool   `json:"enabled"`
	Mode    string `json:"mode"`
	Alias   string `json:"alias"`
}

type localsendRuntime struct {
	mu      sync.Mutex
	cfg     localsendConfig
	loaded  bool
	visible bool
	id      *localsend.Identity
	peer    *localsend.Peer
	// link is the last Wi-Fi link Android supplied; every start applies it (localsend.md "Self-healing").
	link           localsend.DiscoveryLink
	inbox          *localsend.Inbox
	sends          map[string]*localsendSend
	lastSendDone   <-chan struct{}
	verificationMu sync.Mutex
	comparisons    map[string]localSendComparison
	// options, when set (tests), adjusts the peer's options before it starts.
	options func(*localsend.Options)
}

// LocalSendStatus is LocalSend's state for its card and settings.
type LocalSendStatus struct {
	Enabled     bool   `json:"enabled"`
	Mode        string `json:"mode"`
	Alias       string `json:"alias"`
	Fingerprint string `json:"fingerprint,omitempty"`
	AccountID   string `json:"account_id,omitempty"`
	Port        int    `json:"port,omitempty"`
	Nearby      int    `json:"nearby"`
	Scanning    bool   `json:"scanning"`
	Running     bool   `json:"running"`
	// Link: discovery has the network it needs. Android resends its Wi-Fi link while it is false.
	Link bool `json:"link"`
}

// LocalSendDevice is a device nearby, as the UI lists it.
type LocalSendDevice struct {
	Fingerprint string `json:"fingerprint"`
	Alias       string `json:"alias"`
	Model       string `json:"model,omitempty"`
	Type        string `json:"type"`
}

// LocalSendOffer is an incoming transfer waiting for Accept or Decline.
type LocalSendOffer struct {
	ID             string               `json:"id"`
	ConversationID int64                `json:"conversation_id"`
	Device         LocalSendDevice      `json:"device"`
	Verified       bool                 `json:"verified"`
	Text           bool                 `json:"text"`
	Size           int64                `json:"size"`
	Files          []LocalSendOfferFile `json:"files"`
}

// LocalSendOfferFile is one file of an offer; Preview is a text message's text.
type LocalSendOfferFile struct {
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	Mime    string `json:"mime"`
	Preview string `json:"preview,omitempty"`
}

// LocalSendTransfer is one of the user's sends, as the UI shows its progress.
type LocalSendTransfer struct {
	ID             string `json:"id"`
	ConversationID int64  `json:"conversation_id"`
	Fingerprint    string `json:"fingerprint"`
	Alias          string `json:"alias"`
	Files          int    `json:"files"`
	Sent           int    `json:"sent"`
	// State is queued, waiting, receiver_busy, pin_required, sending, sent, failed or cancelled.
	State         string `json:"state"`
	WrongPIN      bool   `json:"wrong_pin,omitempty"`
	PINGeneration int    `json:"pin_generation,omitempty"`
	Error         string `json:"error,omitempty"`
}

type localsendSend struct {
	info            LocalSendTransfer
	device          localsend.Device
	files           []localsend.OutFile
	items           map[string]string // file ID -> item native ID
	pin             chan string
	cancel          context.CancelFunc
	cancelRequested bool
}

func (c *Core) localsendLoadConfig() {
	l := &c.localsend
	if l.loaded {
		return
	}
	l.loaded = true
	l.cfg.Mode = localsendModeOpen
	if raw, err := c.Store.Meta(c.ctx, localsendConfigKey); err == nil && raw != "" {
		_ = json.Unmarshal([]byte(raw), &l.cfg)
	}
	if l.cfg.Mode != localsendModeAlways {
		l.cfg.Mode = localsendModeOpen
	}
}

func (c *Core) localsendSaveConfig() error {
	raw, _ := json.Marshal(c.localsend.cfg)
	return c.Store.SetMeta(c.ctx, localsendConfigKey, string(raw))
}

// localsendWanted: on, and either Always or the app is on screen (localsend.md "Modes").
func (l *localsendRuntime) wanted() bool {
	return l.cfg.Enabled && (l.cfg.Mode == localsendModeAlways || l.visible)
}

// startLocalSend runs LocalSend at start when the user left it on in Always mode; in the default
// mode it starts when the app comes on screen.
func (c *Core) startLocalSend() {
	// A previous Core may have exited while a send was queued or awaiting confirmation.
	// There is no safe way to resume an offer that may already have been accepted.
	_, err := c.Store.DB.ExecContext(c.ctx, `UPDATE most_item
		SET send_status = 'failed', send_error = 'Interrupted; check the chat before retrying'
		WHERE from_me = 1 AND send_status = 'pending'
		AND NOT EXISTS (SELECT 1 FROM most_chat_send WHERE item_id = most_item.id) AND account_id IN
			(SELECT id FROM most_account WHERE network = ?)`, localsend.Network)
	if err != nil {
		c.log.Err(err).Msg("Could not mark interrupted LocalSend sends")
	}
	l := &c.localsend
	l.mu.Lock()
	id, _ := c.localsendIdentityLocked(false)
	active := ""
	if id != nil {
		active = id.Fingerprint()
	}
	if err := c.Store.SetLocalSendActiveIdentity(c.ctx, active); err != nil {
		c.log.Err(err).Msg("Could not record active LocalSend identity")
	}
	l.mu.Unlock()
	c.markPeopleDirty()
	c.localsendApply()
}

// localsendSetVisible follows the app on and off screen.
func (c *Core) localsendSetVisible(on bool) {
	c.localsend.mu.Lock()
	c.localsend.visible = on
	c.localsend.mu.Unlock()
	c.localsendApply()
	// Always mode keeps running off screen; its periodic check runs only on screen.
	if peer, _ := c.localsendPeer(); peer != nil {
		peer.SetForeground(on)
	}
}

// localsendApply starts or stops the peer to match the switch, the mode and the app's visibility.
func (c *Core) localsendApply() {
	l := &c.localsend
	l.mu.Lock()
	c.localsendLoadConfig()
	var stop *localsend.Peer
	var err error
	if l.wanted() {
		err = c.localsendRunLocked()
	} else if l.peer != nil {
		stop = c.localsendDetachLocked()
	}
	l.mu.Unlock()
	if err != nil {
		c.localsendLog().Err(err).Msg("LocalSend did not start")
	}
	if stop != nil {
		stop.Stop()
		c.localsendLog().Info().Msg("LocalSend off")
	}
	c.nearbyWatchSync()
	go c.publishLocalSendState()
}

// localsendIdentityLocked loads the identity, creating one the first time.
func (c *Core) localsendIdentityLocked(create bool) (*localsend.Identity, error) {
	l := &c.localsend
	if l.id != nil {
		return l.id, nil
	}
	raw, err := c.secrets.Get(localsendIdentityKey)
	if err == nil {
		id := &localsend.Identity{}
		if err = json.Unmarshal([]byte(raw), id); err != nil {
			return nil, err
		}
		l.id = id
		return id, nil
	}
	if !errors.Is(err, secrets.ErrNotFound) || !create {
		return nil, err
	}
	id, err := localsend.NewIdentity()
	if err != nil {
		return nil, err
	}
	data, _ := json.Marshal(id)
	if err = c.secrets.Put(localsendIdentityKey, string(data)); err != nil {
		return nil, err
	}
	l.id = id
	return id, nil
}

func localsendDeviceType() (model, kind string) {
	switch runtime.GOOS {
	case "android":
		return "Android", "mobile"
	case "darwin":
		return "macOS", "desktop"
	}
	return runtime.GOOS, "desktop"
}

func (c *Core) localsendRunLocked() error {
	l := &c.localsend
	if l.peer != nil {
		return nil
	}
	id, err := c.localsendIdentityLocked(true)
	if err != nil {
		return err
	}
	fp := id.Fingerprint()
	if l.cfg.Alias == "" {
		l.cfg.Alias = "mux " + fp[:4]
		_ = c.localsendSaveConfig()
	}
	accountID := localsend.AccountID(fp)
	acc := &store.Account{ID: accountID, Kind: "chat", Network: localsend.Network, LoginID: fp,
		RemoteName: l.cfg.Alias, State: sources.StateConnected}
	if err = c.Store.UpsertAccount(c.ctx, acc); err != nil {
		return err
	}
	if err = c.Store.SetLocalSendActiveIdentity(c.ctx, fp); err != nil {
		return err
	}
	l.inbox = &localsend.Inbox{AccountID: accountID, Store: c.Store, Sink: (*sink)(c)}
	model, kind := localsendDeviceType()
	opt := localsend.Options{Identity: id, Alias: l.cfg.Alias, DeviceModel: model, DeviceType: kind,
		ManagedLink: runtime.GOOS == "android", Events: (*localsendEvents)(c), TempFile: c.blobs.TempFile, Log: *c.localsendLog(),
		NeedLink: func() { go c.publishLocalSendState() }, Foreground: l.visible}
	opt.RequireCertificate = func(ctx context.Context, peer string) (bool, error) {
		alias, err := c.Store.LocalSendTrust(ctx, fp, peer)
		return alias != "", err
	}
	if l.options != nil {
		l.options(&opt)
	}
	peer, err := localsend.NewPeer(opt)
	if err != nil {
		return err
	}
	if err = peer.Start(); err != nil {
		(*sink)(c).AccountState(c.ctx, accountID, sources.StateTransient, "LocalSend could not listen: "+err.Error())
		return err
	}
	l.peer = peer
	if l.link.IPv4.IsValid() {
		// A restarted peer gets the link Android already reported; Android may not send it again.
		peer.SetDiscoveryLink(l.link)
	}
	if l.sends == nil {
		l.sends = map[string]*localsendSend{}
	}
	(*sink)(c).AccountState(c.ctx, accountID, sources.StateConnected, "")
	c.localsendLog().Info().Int("port", peer.Port()).Bool("link", l.link.IPv4.IsValid()).Msg("LocalSend on")
	return nil
}

func (c *Core) localsendLog() *zerolog.Logger {
	log := c.log.With().Str("network", localsend.Network).Logger()
	return &log
}

// localsendDetachLocked takes the running peer out and cancels the sends; the caller stops it
// without the lock, as stopping waits for its handlers.
func (c *Core) localsendDetachLocked() *localsend.Peer {
	l := &c.localsend
	peer := l.peer
	l.peer = nil
	for _, s := range l.sends {
		s.cancel()
	}
	if l.inbox != nil {
		(*sink)(c).AccountState(c.ctx, l.inbox.AccountID, "OFF", "LocalSend is off")
	}
	return peer
}

// localsendShutdown stops LocalSend with the core.
func (c *Core) localsendShutdown() {
	l := &c.localsend
	l.mu.Lock()
	peer := c.localsendDetachLocked()
	l.mu.Unlock()
	if peer != nil {
		peer.Stop()
	}
	c.nearbyWatchSync()
}

func (c *Core) localsendStatus() *LocalSendStatus {
	l := &c.localsend
	l.mu.Lock()
	defer l.mu.Unlock()
	c.localsendLoadConfig()
	st := &LocalSendStatus{Enabled: l.cfg.Enabled, Mode: l.cfg.Mode, Alias: l.cfg.Alias, Running: l.peer != nil}
	if id, err := c.localsendIdentityLocked(false); err == nil && id != nil {
		st.Fingerprint = id.Fingerprint()
		st.AccountID = localsend.AccountID(st.Fingerprint)
	}
	if l.peer != nil {
		st.Port = l.peer.Port()
		discovery := l.peer.DiscoveryStatus()
		st.Nearby, st.Scanning = discovery.Nearby, discovery.Scanning
		st.Link = l.peer.HasLink()
	}
	return st
}

func (c *Core) publishLocalSendState() {
	c.publish(map[string]any{"type": "localsend.state", "state": c.localsendStatus()})
}

// localsendConfigure turns LocalSend on or off and sets its mode and alias, on the user's tap.
func (c *Core) localsendConfigure(enabled *bool, mode, alias *string) (*LocalSendStatus, error) {
	l := &c.localsend
	l.mu.Lock()
	c.localsendLoadConfig()
	cfg := l.cfg
	if mode != nil {
		if *mode != localsendModeOpen && *mode != localsendModeAlways {
			l.mu.Unlock()
			return nil, errors.New("mode must be open or always")
		}
		cfg.Mode = *mode
	}
	if alias != nil {
		a := strings.TrimSpace(*alias)
		if a == "" || utf8.RuneCountInString(a) > 64 || strings.ContainsFunc(a, func(r rune) bool { return r < 0x20 }) {
			l.mu.Unlock()
			return nil, errors.New("the name needs 1 to 64 characters")
		}
		cfg.Alias = a
	}
	if enabled != nil {
		cfg.Enabled = *enabled
	}
	l.cfg = cfg
	err := c.localsendSaveConfig()
	if err == nil && alias != nil {
		if l.peer != nil {
			l.peer.SetAlias(cfg.Alias)
			l.peer.Announce()
		}
		if l.inbox != nil {
			fp := ""
			if l.id != nil {
				fp = l.id.Fingerprint()
			}
			_ = c.Store.UpsertAccount(c.ctx, &store.Account{ID: l.inbox.AccountID, Kind: "chat", Network: localsend.Network,
				LoginID: fp, RemoteName: cfg.Alias})
			defer c.publishAccount(l.inbox.AccountID)
		}
	}
	l.mu.Unlock()
	if err != nil {
		return nil, err
	}
	c.localsendApply()
	if enabled != nil && *enabled {
		// The account exists from the first switch-on, even before the app shows it running.
		c.localsendEnsureAccount()
	}
	return c.localsendStatus(), nil
}

// localsendEnsureAccount creates the account (and identity) when LocalSend is on but not running,
// as in the default mode while the app is in the background.
func (c *Core) localsendEnsureAccount() {
	l := &c.localsend
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.peer != nil {
		return
	}
	id, err := c.localsendIdentityLocked(true)
	if err != nil {
		return
	}
	fp := id.Fingerprint()
	if l.cfg.Alias == "" {
		l.cfg.Alias = "mux " + fp[:4]
		_ = c.localsendSaveConfig()
	}
	accountID := localsend.AccountID(fp)
	_ = c.Store.UpsertAccount(c.ctx, &store.Account{ID: accountID, Kind: "chat", Network: localsend.Network, LoginID: fp,
		RemoteName: l.cfg.Alias, State: "OFF"})
	_ = c.Store.SetLocalSendActiveIdentity(c.ctx, fp)
	if l.inbox == nil {
		l.inbox = &localsend.Inbox{AccountID: accountID, Store: c.Store, Sink: (*sink)(c)}
	}
	go c.publishAccount(accountID)
}

// localsendRemoveAccount turns LocalSend off when its account is removed; the identity stays.
func (c *Core) localsendRemoveAccount() {
	l := &c.localsend
	l.mu.Lock()
	c.localsendLoadConfig()
	l.cfg.Enabled = false
	_ = c.localsendSaveConfig()
	peer := c.localsendDetachLocked()
	if id, _ := c.localsendIdentityLocked(false); id != nil {
		if err := c.Store.ClearLocalSendTrust(c.ctx, id.Fingerprint()); err != nil {
			c.log.Err(err).Msg("Could not clear LocalSend verification marks")
		}
	}
	l.inbox = nil
	l.mu.Unlock()
	if peer != nil {
		peer.Stop()
	}
	go c.publishLocalSendState()
}

func (c *Core) localsendPeer() (*localsend.Peer, *localsend.Inbox) {
	l := &c.localsend
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.peer, l.inbox
}

// localsendConversation reports whether a conversation is a LocalSend device's thread.
func localsendConversation(conv *store.Conversation) bool {
	return conv != nil && conv.Network == localsend.Network
}

func (c *Core) localsendFeatures(conv *store.Conversation, f *Features) {
	peer, in := c.localsendPeer()
	if peer == nil || in == nil || conv.AccountID != in.AccountID {
		f.UnavailableReason = "LocalSend is off"
		return
	}
	// Any file goes; the receiver decides (localsend.md "Sending").
	anyType := func() *MediaKind { return &MediaKind{MimeTypes: map[string]int{}, rejected: map[string]bool{}} }
	f.Media = &MediaFeatures{Kinds: map[string]*MediaKind{"image": anyType(), "video": anyType(), "audio": anyType(), "file": anyType()}}
}

func toDevice(d localsend.Device) LocalSendDevice {
	return LocalSendDevice{Fingerprint: d.Fingerprint, Alias: d.Alias, Model: d.Model, Type: d.Type}
}

func toOffer(o localsend.Offer, conversationID int64) *LocalSendOffer {
	out := &LocalSendOffer{ID: o.ID, ConversationID: conversationID, Device: toDevice(o.Device), Verified: o.Verified, Text: o.Text, Size: o.Size}
	for _, f := range o.Files {
		of := LocalSendOfferFile{Name: f.FileName, Size: f.Size, Mime: f.FileType}
		if f.IsText() {
			of.Preview = *f.Preview
		}
		out.Files = append(out.Files, of)
	}
	return out
}

// guessMime fills a missing or generic file type from the name.
func guessMime(name, given string) string {
	given = strings.TrimSpace(given)
	if given != "" && given != "application/octet-stream" {
		return given
	}
	if t := mime.TypeByExtension(strings.ToLower(filepath.Ext(name))); t != "" {
		return strings.TrimSpace(strings.SplitN(t, ";", 2)[0])
	}
	if given == "" {
		return "application/octet-stream"
	}
	return given
}

// localsendFileContent is a file's message content, rendered like any chat network's file.
func (c *Core) localsendFileContent(name, mimeType string, size int64, hash, path string) localsend.Content {
	mimeType = guessMime(name, mimeType)
	info := &event.FileInfo{MimeType: mimeType, Size: int(size)}
	content := &event.MessageEventContent{Body: name, FileName: name, URL: c.blobs.URI(hash), Info: info}
	switch {
	case strings.HasPrefix(mimeType, "image/") && mimeType != "image/svg+xml":
		content.MsgType = event.MsgImage
		if f, err := os.Open(path); err == nil {
			if cfg, _, err := image.DecodeConfig(f); err == nil {
				info.Width, info.Height = cfg.Width, cfg.Height
			}
			f.Close()
		}
	case strings.HasPrefix(mimeType, "video/"):
		content.MsgType = event.MsgVideo
	case strings.HasPrefix(mimeType, "audio/"):
		content.MsgType = event.MsgAudio
	default:
		content.MsgType = event.MsgFile
	}
	raw, _ := json.Marshal(content)
	mapped, _ := localmx.MapEvent("m.room.message", raw, "")
	return localsend.Content{Payload: raw, Summary: mapped.Summary, BlobRef: hash}
}

func localsendTextContent(text string) localsend.Content {
	raw, _ := json.Marshal(textContent{MsgType: "m.text", Body: text})
	mapped, _ := localmx.MapEvent("m.room.message", raw, "")
	return localsend.Content{Payload: raw, Summary: mapped.Summary}
}

type textContent struct {
	MsgType string `json:"msgtype"`
	Body    string `json:"body"`
}

// localsendOutFile is one file the user picked to send.
type localsendOutFile struct {
	Path string `json:"path"`
	Mime string `json:"mime"`
	Name string `json:"name"`
}

func (c *Core) localsendSendToChat(convID int64, fingerprint, pickedAlias string, files []localsendOutFile, text, profileID string) (*LocalSendTransfer, []*store.Item, error) {
	return c.localsendSendToChatContext(c.ctx, convID, fingerprint, pickedAlias, files, text, profileID)
}

func (c *Core) localsendSendToChatContext(ctx context.Context, convID int64, fingerprint, pickedAlias string, files []localsendOutFile, text, profileID string) (*LocalSendTransfer, []*store.Item, error) {
	peer, in := c.localsendPeer()
	if convID == 0 && in == nil {
		status := c.localsendStatus()
		if status.AccountID == "" {
			return nil, nil, errors.New("LocalSend has no account")
		}
		in = &localsend.Inbox{AccountID: status.AccountID, Store: c.Store, Sink: (*sink)(c)}
	}
	if len(files) == 0 && strings.TrimSpace(text) == "" {
		return nil, nil, errors.New("nothing to send")
	}
	cid := convID
	var conv *store.Conversation
	if convID != 0 {
		var err error
		conv, err = c.Store.GetConversation(c.ctx, convID)
		if err != nil {
			return nil, nil, err
		}
		if !localsendConversation(conv) {
			return nil, nil, errors.New("this conversation is not a LocalSend device")
		}
		if err = c.chatSendAccess(conv, profileID); err != nil {
			return nil, nil, err
		}
		if in == nil || in.AccountID != conv.AccountID {
			in = &localsend.Inbox{AccountID: conv.AccountID, Store: c.Store, Sink: (*sink)(c)}
			peer = nil
		}
		var ok bool
		fingerprint, ok = in.DeviceOf(conv.NativeID)
		if !ok {
			return nil, nil, errors.New("this conversation is not a LocalSend device")
		}
	}
	var dev localsend.Device
	var routeIssue string
	if peer != nil {
		dev, _ = peer.Device(fingerprint)
	}
	if dev.Fingerprint == "" {
		name := "The device"
		if conv != nil && conv.Title != "" {
			name = conv.Title
		}
		routeIssue = name + " is not nearby right now"
		if peer == nil {
			routeIssue = "LocalSend is off"
		}
		if convID == 0 && pickedAlias == "" {
			return nil, nil, errors.New(routeIssue)
		}
	}
	if convID == 0 {
		var err error
		destination := dev
		if destination.Fingerprint == "" {
			destination.Fingerprint, destination.Alias = fingerprint, pickedAlias
		}
		cid, _, err = in.Conversation(c.ctx, destination)
		if err != nil {
			return nil, nil, err
		}
	}
	ctx = store.WithChatSend(ctx, store.ChatSendRoute{
		ProfileID: profileID, NativeID: in.ConversationID(fingerprint), Network: localsend.Network, TargetKey: strings.ToUpper(fingerprint),
	})
	sendID := randomHex(8)
	s := &localsendSend{device: dev, items: map[string]string{}, pin: make(chan string, 1),
		info: LocalSendTransfer{ID: sendID, ConversationID: cid, Fingerprint: dev.Fingerprint, Alias: dev.Alias, State: "queued"}}
	// Every file is checked before anything is stored, so a bad pick leaves no half-made send.
	for _, f := range files {
		if st, err := os.Stat(f.Path); err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
			return nil, nil, errors.New("the file cannot be read")
		}
	}
	now := time.Now()
	var items []*store.Item
	abandon := func(err error) (*LocalSendTransfer, []*store.Item, error) {
		for _, native := range s.items {
			_ = in.SetStatus(c.ctx, native, "failed", err.Error())
		}
		return nil, nil, err
	}
	for i, f := range files {
		hash, err := c.copyIntoBlobs(f.Path)
		if err != nil {
			return abandon(err)
		}
		blob, err := c.blobs.PathFor(c.blobs.URI(hash))
		if err != nil {
			return abandon(err)
		}
		st, err := os.Stat(blob)
		if err != nil {
			return abandon(err)
		}
		name := strings.TrimSpace(f.Name)
		if name == "" {
			name = filepath.Base(f.Path)
		}
		fileID := strconv.Itoa(i + 1)
		content := c.localsendFileContent(name, f.Mime, st.Size(), hash, blob)
		native := in.ItemID(sendID, fileID)
		it, err := in.Outgoing(ctx, cid, native, content, now.Add(time.Duration(i)*time.Millisecond), "pending")
		if err != nil {
			return abandon(err)
		}
		items = append(items, it)
		s.items[fileID] = native
		s.files = append(s.files, localsend.OutFile{ID: fileID, Name: name, Mime: guessMime(name, f.Mime), Path: blob})
	}
	if t := strings.TrimSpace(text); t != "" {
		fileID := "text"
		native := in.ItemID(sendID, fileID)
		it, err := in.Outgoing(ctx, cid, native, localsendTextContent(t), now.Add(time.Duration(len(files))*time.Millisecond), "pending")
		if err != nil {
			return abandon(err)
		}
		items = append(items, it)
		s.items[fileID] = native
		s.files = append(s.files, localsend.OutFile{ID: fileID, Name: "message.txt", Mime: "text/plain", Text: &t})
	}
	if routeIssue == "" {
		info, err := c.localsendEnqueue(peer, in, s)
		if err == nil {
			return info, items, nil
		}
		routeIssue = err.Error()
	}
	for i, item := range items {
		if err := in.SetStatus(c.ctx, item.NativeID, "failed", routeIssue); err != nil {
			return nil, nil, err
		}
		var err error
		items[i], err = c.Store.GetItem(c.ctx, item.ID)
		if err != nil {
			return nil, nil, err
		}
	}
	s.info.State, s.info.Error, s.info.Fingerprint = "failed", routeIssue, fingerprint
	if s.info.Alias == "" {
		s.info.Alias = pickedAlias
		if conv != nil {
			s.info.Alias = conv.Title
		}
	}
	return &s.info, items, nil
}

func (c *Core) localsendEnqueue(peer *localsend.Peer, in *localsend.Inbox, s *localsendSend) (*LocalSendTransfer, error) {
	s.info.Files = len(s.files)
	ctx, cancel := context.WithCancel(c.ctx)
	s.cancel = cancel
	l := &c.localsend
	l.mu.Lock()
	if l.peer != peer || peer == nil {
		l.mu.Unlock()
		cancel()
		return nil, errors.New("LocalSend is off")
	}
	previous := l.lastSendDone
	done := make(chan struct{})
	l.lastSendDone = done
	l.sends[s.info.ID] = s
	info := s.info
	l.mu.Unlock()
	c.publishLocalSendTransfer(s)
	go c.localsendRun(ctx, peer, in, s, previous, done)
	return &info, nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%x", b)
}

func (c *Core) publishLocalSendTransfer(s *localsendSend) {
	c.localsend.mu.Lock()
	info := s.info
	c.localsend.mu.Unlock()
	c.publish(map[string]any{"type": "localsend.transfer", "transfer": info})
}

func (c *Core) localsendSetState(s *localsendSend, state, errMsg string, wrongPIN bool) {
	c.localsend.mu.Lock()
	s.info.State, s.info.Error, s.info.WrongPIN = state, errMsg, wrongPIN
	if state == "pin_required" {
		s.info.PINGeneration++
	}
	c.localsend.mu.Unlock()
	c.publishLocalSendTransfer(s)
}

// localsendRun carries one send through the receiver's decision, a PIN when asked, and the uploads.
func (c *Core) localsendRun(ctx context.Context, peer *localsend.Peer, in *localsend.Inbox, s *localsendSend, previous <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	defer s.cancel()
	pin := ""
	sent := map[string]bool{}
	// shown holds text the offer itself carried to the device's screen (localsend.md "Sending").
	shown := map[string]bool{}
	var mu sync.Mutex
	offered := func() {
		mu.Lock()
		defer mu.Unlock()
		for _, f := range s.files {
			if f.Text != nil && !shown[f.ID] && !sent[f.ID] {
				shown[f.ID] = true
				_ = in.SetStatus(c.ctx, s.items[f.ID], "sent", "")
			}
		}
	}
	progress := func(fileID string) {
		mu.Lock()
		sent[fileID] = true
		n := len(sent)
		mu.Unlock()
		// The receiver answered the upload, or took the text from the offer.
		_ = in.SetStatus(c.ctx, s.items[fileID], "delivered", "")
		c.localsend.mu.Lock()
		s.info.Sent = n
		c.localsend.mu.Unlock()
		c.localsendSetState(s, "sending", "", false)
	}
	failRest := func(state, msg, status string, result *localsend.SendResult) {
		mu.Lock()
		defer mu.Unlock()
		for id, native := range s.items {
			if !sent[id] && !shown[id] {
				itemStatus := status
				if status == "uncertain" && result != nil && id != "text" && !result.UploadStarted[id] {
					itemStatus = "failed"
				}
				_ = in.SetStatus(c.ctx, native, itemStatus, msg)
			}
		}
		c.localsendSetState(s, state, msg, false)
	}
	if previous != nil {
		select {
		case <-previous:
		case <-ctx.Done():
			failRest("cancelled", "Cancelled", "failed", nil)
			// Keep the next send behind the predecessor even when this one is cancelled.
			<-previous
			return
		}
	}
	var busyUntil time.Time
	for {
		if ctx.Err() != nil {
			failRest("cancelled", "Cancelled", "failed", nil)
			return
		}
		device, nearby := peer.Device(s.device.Fingerprint)
		if !nearby {
			failRest("failed", s.device.Alias+" is not nearby right now", "failed", nil)
			return
		}
		c.localsendSetState(s, "waiting", "", false)
		res, err := peer.SendWith(ctx, device, s.files, pin, localsend.SendHooks{Offered: offered, Uploaded: progress})
		switch {
		case err == nil:
			for _, id := range res.Accepted {
				mu.Lock()
				done := sent[id]
				mu.Unlock()
				if !done {
					progress(id)
				}
			}
			if res.Seen {
				// A person on the receiver acknowledged it (localsend.md "Acknowledgement").
				for _, id := range res.Accepted {
					_ = in.SetStatus(c.ctx, s.items[id], "read", "")
				}
			}
			if len(res.Skipped) > 0 {
				failRest("sent", "Not accepted by "+s.device.Alias, "failed", nil)
			} else {
				c.localsendSetState(s, "sent", "", false)
			}
			return
		case errors.Is(err, localsend.ErrPINRequired):
			busyUntil = time.Time{}
			c.localsendSetState(s, "pin_required", "", pin != "")
			select {
			case pin = <-s.pin:
				continue
			case <-ctx.Done():
				failRest("cancelled", "Cancelled", "failed", nil)
				return
			case <-time.After(localsendPINWait):
				failRest("failed", "No PIN was given", "failed", nil)
				return
			}
		case errors.Is(err, localsend.ErrDeviceUnreachable):
			c.log.Debug().Err(err).Msg("LocalSend could not connect to the device")
			failRest("failed", "Device not reachable — LocalSend isn’t running or is on another network", "failed", nil)
			return
		case errors.Is(err, localsend.ErrOfferNotSent):
			failRest("failed", "The message could not be sent", "failed", nil)
			return
		case errors.Is(err, context.Canceled) || ctx.Err() != nil:
			failRest("cancelled", "Delivery could not be confirmed", "uncertain", res)
			return
		case errors.Is(err, localsend.ErrDeclined):
			failRest("failed", "Declined on "+s.device.Alias, "failed", nil)
			return
		case errors.Is(err, localsend.ErrBusy):
			// ErrBusy only represents explicit rejection of preparation, before any upload.
			if busyUntil.IsZero() {
				busyUntil = time.Now().Add(localsendBusyWait)
			}
			c.localsendSetState(s, "receiver_busy", "", false)
			timer := time.NewTimer(min(localsendBusyDelay, time.Until(busyUntil)))
			select {
			case <-ctx.Done():
				timer.Stop()
				failRest("cancelled", "Cancelled", "failed", nil)
				return
			case <-timer.C:
			}
			if !time.Now().Before(busyUntil) {
				failRest("failed", s.device.Alias+" is busy with another transfer", "failed", nil)
				return
			}
		case errors.Is(err, localsend.ErrTooManyAttempts):
			failRest("failed", "Too many wrong PINs", "failed", nil)
			return
		case errors.Is(err, localsend.ErrFingerprint) && res == nil:
			failRest("failed", "This device's certificate changed; it was not sent", "failed", nil)
			return
		default:
			c.log.Debug().Err(err).Msg("LocalSend delivery could not be confirmed")
			failRest("failed", "Delivery could not be confirmed", "uncertain", res)
			return
		}
	}
}

// handleLocalSend answers the localsend.* methods; ok is false for any other.
func (c *Core) handleLocalSend(method string, params json.RawMessage) (result any, ok bool, err error) {
	ok = true
	switch method {
	case "localsend.status":
		return c.localsendStatus(), ok, nil
	case "localsend.compare_device", "localsend.mark_verified", "localsend.revoke_verification", "localsend.verification_trust":
		p, err := parse[localsendTrustParams](params)
		if err != nil {
			return nil, ok, err
		}
		out, err := c.localsendTrustAction(p, method)
		return out, ok, err
	case "localsend.configure":
		p, err := parse[struct {
			Enabled *bool   `json:"enabled"`
			Mode    *string `json:"mode"`
			Alias   *string `json:"alias"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		st, err := c.localsendConfigure(p.Enabled, p.Mode, p.Alias)
		return st, ok, err
	case "localsend.devices":
		peer, _ := c.localsendPeer()
		out := []LocalSendDevice{}
		if peer != nil {
			for _, d := range peer.Devices() {
				out = append(out, toDevice(d))
			}
		}
		return map[string]any{"devices": out}, ok, nil
	case "localsend.discovery":
		peer, _ := c.localsendPeer()
		if peer == nil {
			return localsend.DiscoveryStatus{}, ok, nil
		}
		return peer.DiscoveryStatus(), ok, nil
	case "localsend.link":
		link, err := parse[struct {
			Interface string `json:"interface"`
			Index     int    `json:"index"`
			Network   uint64 `json:"network"`
			IPv4      string `json:"ipv4"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		target := localsend.DiscoveryLink{}
		if link.IPv4 != "" {
			prefix, err := netip.ParsePrefix(link.IPv4)
			if err != nil || !prefix.Addr().Is4() ||
				(!prefix.Addr().IsGlobalUnicast() && !prefix.Addr().IsLinkLocalUnicast()) || link.Index < 0 || link.Interface == "" {
				return nil, ok, errors.New("invalid LocalSend Wi-Fi link")
			}
			target = localsend.DiscoveryLink{Interface: link.Interface, Index: link.Index, Network: link.Network, IPv4: prefix}
		}
		c.localsend.mu.Lock()
		c.localsend.link = target
		peer := c.localsend.peer
		c.localsend.mu.Unlock()
		if peer != nil {
			peer.SetDiscoveryLink(target)
			go c.publishLocalSendState()
		}
		return map[string]bool{"ok": true}, ok, nil
	case "localsend.resume":
		if peer, _ := c.localsendPeer(); peer != nil {
			peer.Resume()
		}
		return map[string]bool{"ok": true}, ok, nil
	case "localsend.refresh":
		peer, _ := c.localsendPeer()
		if peer == nil {
			return nil, ok, errors.New("LocalSend is off")
		}
		peer.Refresh()
		return map[string]bool{"ok": true}, ok, nil
	case "localsend.chat_state", "localsend.respond", "localsend.pin", "localsend.cancel":
		p, err := parse[localsendChatParams](params)
		if err != nil {
			return nil, ok, err
		}
		out, err := c.localsendChat(p, method)
		if err == nil && method == "localsend.respond" {
			c.publish(map[string]any{"type": "localsend.offer_answered", "conversation_id": p.ConversationID, "offer_id": p.OfferID})
		}
		return out, ok, err
	case "localsend.send":
		p, err := parse[struct {
			ConversationID int64              `json:"conversation_id"`
			Fingerprint    string             `json:"fingerprint"`
			PickedAlias    string             `json:"picked_alias"`
			Files          []localsendOutFile `json:"files"`
			Text           string             `json:"text"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if p.ConversationID == 0 && p.Fingerprint == "" {
			return nil, ok, errors.New("pick a device")
		}
		t, _, err := c.localsendSendToChat(p.ConversationID, p.Fingerprint, p.PickedAlias, p.Files, p.Text, store.EverythingProfile)
		return t, ok, err

	}
	return nil, false, nil
}

// localsendEvents writes what devices send into the store and tells the UI.
type localsendEvents Core

func (e *localsendEvents) core() *Core { return (*Core)(e) }

func (e *localsendEvents) inbox() *localsend.Inbox {
	c := e.core()
	c.localsend.mu.Lock()
	defer c.localsend.mu.Unlock()
	return c.localsend.inbox
}

func (e *localsendEvents) DevicesChanged() {
	c := e.core()
	go func() {
		c.refreshLocalSendDeviceNames()
		c.publish(map[string]any{"type": "localsend.devices"})
		c.publishLocalSendState()
	}()
}

func (e *localsendEvents) Offer(o localsend.Offer) {
	c := e.core()
	in := e.inbox()
	if in == nil {
		return
	}
	conversationID, _, err := c.Store.ConversationIDByNativeID(c.ctx, in.ConversationID(o.Device.Fingerprint))
	if err != nil {
		return
	}
	if conversationID == 0 {
		conversationID, _, err = in.Conversation(c.ctx, o.Device)
		if err != nil {
			return
		}
		(*sink)(c).ConversationChanged(c.ctx, conversationID)
	}
	// The notification and chat refresh use the route only. The chat loads its
	// file names or text after the profile and conversation scope are checked.
	c.publish(map[string]any{"type": "localsend.offer", "offer": LocalSendOffer{
		ID: o.ID, ConversationID: conversationID, Device: toDevice(o.Device), Verified: o.Verified,
	}})
}

func (e *localsendEvents) OfferEnded(id, reason string) {
	e.core().publish(map[string]any{"type": "localsend.offer_ended", "offer_id": id, "reason": reason})
}

func (e *localsendEvents) checkOfferCertificate(in *localsend.Inbox, o localsend.Offer) error {
	if o.Verified {
		return nil
	}
	c := e.core()
	account, err := c.Store.GetAccount(c.ctx, in.AccountID)
	if err != nil {
		return err
	}
	if account == nil {
		return errors.New("LocalSend account unavailable")
	}
	alias, err := c.Store.LocalSendTrust(c.ctx, account.LoginID, o.Device.Fingerprint)
	if err != nil {
		return err
	}
	if alias != "" {
		return errors.New("a matching LocalSend client certificate is required")
	}
	return nil
}

func (e *localsendEvents) FileReceived(o localsend.Offer, f localsend.FileMeta, path string) error {
	c := e.core()
	in := e.inbox()
	if in == nil {
		return errors.New("LocalSend is off")
	}
	if err := e.checkOfferCertificate(in, o); err != nil {
		return err
	}
	hash, err := c.blobs.PutFile(path)
	if err != nil {
		return err
	}
	blob, err := c.blobs.PathFor(c.blobs.URI(hash))
	if err != nil {
		return err
	}
	content := c.localsendFileContent(f.FileName, f.FileType, f.Size, hash, blob)
	_, err = in.Incoming(c.ctx, o.Device, in.ItemID(o.ID, f.ID), content, time.Now())
	c.markPeopleDirty()
	return err
}

func (e *localsendEvents) TextReceived(o localsend.Offer, f localsend.FileMeta, text string) error {
	c := e.core()
	in := e.inbox()
	if in == nil {
		return errors.New("LocalSend is off")
	}
	if err := e.checkOfferCertificate(in, o); err != nil {
		return err
	}
	_, err := in.Incoming(c.ctx, o.Device, in.ItemID(o.ID, f.ID), localsendTextContent(text), time.Now())
	c.markPeopleDirty()
	return err
}
