// Package api is the request router and event bus between the UI and the core (core-api.md).
//
// Requests are JSON objects {"method": "...", "params": {...}}. Responses are {"ok": true, "result": …}
// or {"ok": false, "error": "…"}. Events pushed through the callback are JSON objects with a "type".
package api

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	srctracking "most/core/sources/tracking"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/dbutil"
	_ "go.mau.fi/util/dbutil/litestream" // registers the sqlite3-fk-wal drivers
	"golang.org/x/sync/singleflight"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/commands"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/diagnostics"
	"most/core/graph"
	"most/core/links"
	"most/core/localmx"
	"most/core/loginseal"
	"most/core/muxai"
	"most/core/networks"
	"most/core/outbound"
	"most/core/people"
	"most/core/phonetools"
	"most/core/secrets"
	"most/core/store"
	"most/core/toolbroker"
	"most/core/writegate"
)

// Version of the core API.
const Version = "0.1.0"

// Config is the JSON passed to most_init.
type Config struct {
	// InstagramArchiveCookies resolves the current WebView session for one approved download URL.
	InstagramArchiveCookies func(location, profile string) (string, bool) `json:"-"`
	MacHost                 bool                                          `json:"mac_host,omitempty"`
	SteamAndroid            bool                                          `json:"steam_android,omitempty"`
	DataDir                 string                                        `json:"data_dir"`
	CacheDir                string                                        `json:"cache_dir,omitempty"`
	// Networks to run; empty means every linked network.
	Networks         []string `json:"networks,omitempty"`
	LogLevel         string   `json:"log_level,omitempty"`
	LogStderr        bool     `json:"log_stderr,omitempty"`
	ManageClosedLogs bool     `json:"manage_closed_logs,omitempty"`
	DeviceName       string   `json:"device_name,omitempty"`
	// SendReadReceipts forwards "read" to the networks when a conversation is opened (default true).
	SendReadReceipts *bool `json:"send_read_receipts,omitempty"`
	// DefaultRegion is the ISO 3166 region phone numbers without a country code are read in
	// (people.md); the UI passes the device locale's country when the user set none.
	DefaultRegion string `json:"default_region,omitempty"`
	// SecretsKey is the base64 32-byte key of the encrypted secret store; on Android the app unwraps
	// it with its Keystore key, and on the Mac the helper reads it from the login Keychain
	// (data-model.md, "Secrets"). Empty means the plaintext file store.
	SecretsKey string `json:"secrets_key,omitempty"`
	// Now and Location stand in for the wall clock and the device's time zone in tests; nil means
	// time.Now and time.Local.
	Now      func() time.Time `json:"-"`
	Location *time.Location   `json:"-"`
	// SendScheduled stands in for sending a scheduled message in tests; nil sends it.
	SendScheduled func(convID int64, text, replyTo string) (*store.Item, error) `json:"-"`
	// OnEvent is the event handler from the start, so no event of the start is missed (tests);
	// SetEventHandler replaces it.
	OnEvent func([]byte) `json:"-"`
}

// now is the core's clock (Config.Now in tests).
func (c *Core) now() time.Time {
	if c.cfg.Now != nil {
		return c.cfg.Now()
	}
	return time.Now()
}

func (cfg Config) secretsKey() ([]byte, error) {
	if cfg.SecretsKey == "" {
		return nil, nil
	}
	key, err := base64.StdEncoding.DecodeString(cfg.SecretsKey)
	if err != nil || len(key) != 32 {
		return nil, errors.New("secrets_key must be 32 bytes in base64")
	}
	return key, nil
}

type bridgeHandle struct {
	net      *networks.Network
	br       *bridgev2.Bridge
	mx       *localmx.Connector
	running  bool
	startErr string
	state    string
}

// Core is one running instance of the most core.
type Core struct {
	rootLock         *os.File
	callMu           sync.Mutex
	callWG           sync.WaitGroup
	callsClosed      bool
	shutdownOnce     sync.Once
	historyMu        sync.Mutex
	historyRunning   bool
	encHist          encHistoryRuntime
	steamMu          sync.Mutex
	muxai            muxAIState
	muxaiRules       muxAIRulesState
	muxaiFollowups   muxAIFollowupsState
	autoSends        autoSendLimiter
	steamRosterDirty atomic.Bool
	steamPresence    sync.Map // account ID -> immutable map of friend ID to session persona
	presenceMu       sync.Mutex
	presence         contactPresence
	waPresenceMu     sync.Mutex
	waPresence       map[string]*waOwnPresence
	// waPresenceSend, waPresenceSubscribe and waPresenceLogin replace the WhatsApp calls in tests.
	waPresenceSend      func(context.Context, *bridgev2.UserLogin, bool) error
	waPresenceSubscribe func(context.Context, *bridgev2.UserLogin, []string) (int, error)
	waPresenceLogin     func(*store.Account) (*bridgev2.UserLogin, error)
	// watch is when each account's state was first seen, for the attention rule (attention.go).
	watch stateWatch
	// live holds the user's running live location shares (location-sharing.md).
	liveLoc liveLocState
	// phone runs the broker's private phone.* tools on the native host (phone-tools.md).
	phone     *phonetools.Device
	cfg       Config
	log       zerolog.Logger
	logFile   *closedSafeFile
	baseLevel zerolog.Level
	logLevel  atomic.Int32 // the lowest zerolog.Level written to the log
	db        *dbutil.Database
	// sealers keep sealed networks' login secrets out of db (data-model.md "Secrets").
	sealers *loginseal.Registry
	Store   *store.Store
	// reads is the store over readDB, the read-only pool the hub's first-screen queries use, so
	// writers queued on the shared pool (bridges catching up after a start) never delay them
	// (architecture.md "The UI's reads").
	reads     *store.Store
	readDB    *sql.DB
	startedAt time.Time
	// firstHub is set once the first hub list was answered and logged.
	firstHub atomic.Bool
	blobs    *localmx.Blobs
	// pictureGet overrides the product-picture fetch, for tests.
	pictureGet func(ctx context.Context, url string) ([]byte, error)
	// unsub overrides how unsubscribing reaches the network, for tests (email.md "Unsubscribe").
	unsub                  unsubHooks
	emailReportMu          sync.Mutex
	chatBlockingMu         sync.Mutex
	calendarReplyTransport func(accountID string) calendarReplyTransport

	ctx    context.Context
	cancel context.CancelFunc

	mu       sync.Mutex
	settings networks.Settings
	// Unreadable privacy settings must never authorize an automatic story receipt.
	storyPrivacyUnknown bool
	// tgHashInSecrets is set once the Telegram api_hash is kept in the secret store.
	tgHashInSecrets bool
	bridges         map[string]*bridgeHandle
	logins          map[string]*loginSession
	dir             dirRuntime
	ready           bool
	startWG         sync.WaitGroup

	emit atomic.Pointer[func([]byte)]
	// receiptHook, when set (tests), sees every read receipt the core is about to send.
	receiptHook func(convID int64)
	// explicitReceipt, when set (tests), stands in for the network in the user's explicit "Send read
	// receipt": it gets the event the receipt is for.
	explicitReceipt func(conv *store.Conversation, eventID string) error
	receiptLocks    [32]sync.Mutex
	receiptWorkMu   sync.Mutex
	receiptWork     sync.WaitGroup

	// broker is the shared tool broker for MCP clients, the mux assistant and device tools (mcp-server.md).
	broker *toolbroker.Broker
	mcp    mcpHost

	device    deviceTracker
	keepalive keepaliveState
	battery   batteryState
	nearby    nearbyState
	keeper    *loginKeeper
	calls     callTracker
	sched     scheduler
	profiles  profileState

	// diag is the on-device health recorder (diagnostics.md).
	diag *diagnostics.Recorder

	// handles caches the accounts' own handles for Connect (connect.go).
	handles ownHandles
	// dmMedia caches, per bridge login, what the network takes in a 1:1 (media.go).
	dmMedia sync.Map

	people *people.Engine
	// peopleReads answers people search over the read pool, so search never waits for a
	// recomputation or another writer (architecture.md "The UI's reads").
	peopleReads *people.Engine
	peopleDirty chan struct{}
	// graphSettle publishes graph.changed once people changes settle (graphPeopleChanged).
	graphSettleMu        sync.Mutex
	graphSettleFirst     time.Time
	graphSettleTimer     *time.Timer
	discoveryDirty       chan struct{}
	peopleWG             sync.WaitGroup
	suggestionRefresh    singleflight.Group
	suggestionSettingsMu sync.Mutex

	// Native sources (email.md): credentials and the running Gmail accounts.
	secrets             secrets.Store
	archiveMu           sync.Mutex
	archiveReviews      map[string]*archiveTransferReview
	archiveScratchReady bool
	gmail               map[string]*gmailHandle
	gmailServers        gmailServers
	genericMailMu       sync.Mutex
	sourcesWG           sync.WaitGroup
	// tracking is the Tracking source (tracking.md); trk its scan and poll state.
	tracking *srctracking.Engine
	trk      trackingState
	// liveUpd is the Android Live Updates' tick (tracking.md "How it updates").
	liveUpd     liveState
	emailDrafts emailDraftSync
	// requests remembers when each account's requests are next read (requests.go).
	requests requestsRuntime
	// logos runs the sender-logo lookups (logos.go, sender-logos.md).
	logos logosRuntime
	// signatures reads email signatures (signatures.go, email.md "Signatures").
	signatures sigsRuntime
	// mosaic batches the email thread mosaics' refreshes (emailmosaic.go).
	mosaic mosaicRuntime
	// github holds the running GitHub accounts (github.go).
	github githubRuntime
	// bitchat is the opt-in Bluetooth mesh (bitchat.go).
	bitchat bitchatRuntime
	// localsend is the opt-in LocalSend peer on the local network (localsend.go).
	localsend localsendRuntime
	// kdeconnect is the opt-in KDE Connect device (kdeconnect.go).
	kdeconnect kdeconnectRuntime
	// nearbyHealth drives LocalSend's and KDE Connect's checks from events (nearby_health.go).
	nearbyHealth nearbyHealthState
	// gphotos reads Google Photos Takeout parts (gphotos.go, google-photos.md).
	gphotos gphotosRuntime

	// User-curated state (curated.go): debounced drafts and the reminder timer.
	drafts       drafts
	reminderWake chan struct{}
	// refresher paces the hub's pull-to-refresh (hub_refresh.go).
	refresher        hubRefresher
	reminderMu       sync.Mutex
	summaryMu        sync.Mutex // one profile-summary pass at a time
	noticeCategoryMu sync.Mutex

	// graph is Graph (graph.go, graph.md): optional, in its own graph.db; nil only if it failed to open.
	graph *graph.Graph
	// graphScanning is set while a Graph scan pass runs (graph.go).
	graphScanning atomic.Bool
	// graphFetching is set while Graph's calendar feeds are fetched (graph.go).
	graphFetching atomic.Bool
	// graphTG schedules Graph's Telegram story and birthday polls (graphstories.go).
	profileReadMu   sync.Mutex
	lastProfileRead time.Time
	graphTG         graphTelegram
	graphInstagram  sync.Mutex
	// storyRefreshWait holds open/resume story refreshes until a bridge connects.
	storyRefreshWait storyRefreshWait
	graphMessenger   sync.Mutex
	storyPrefetch    storyPrefetch
	// graphTGLogin replaces bridgeLogin for Graph's Telegram polls in tests.
	graphTGLogin func(*store.Account) (*bridgev2.UserLogin, error)

	// replies is the learned suggested-reply bank (replies.go, suggested-replies.md).
	replies replyEngine
	// lm is the language model of suggested replies (replymodel.go).
	lm langModel

	// linkSB is the optional Safe Browsing check of links (links.go, links.md "Safe Browsing").
	linkSB links.SafeBrowsing

	// Broadcasts (broadcasts.go): the throttled sender of confirmed broadcasts.
	broadcasts    *outbound.Runner
	macMessagesMu sync.Mutex
	smsMu         sync.Mutex // serializes device SMS imports, account removal and bridge overlap checks
	broadcastWake chan struct{}
	blastReviews  blastReviews

	calendarSubscriptionMu  sync.Mutex
	calendarNoticeReviews   calendarNoticeReviews
	calendarAudienceReviews calendarAudienceReviews
	personMultiSendReviews  personMultiSendReviews

	// chatgpt holds the mux assistant's ChatGPT sign-ins (mux-ai.md "ChatGPT sign-in").
	chatgpt chatgptRegistry
}

// New opens the store and starts every configured network in the background.
func New(cfg Config) (*Core, error) {
	if cfg.DataDir == "" {
		return nil, errors.New("data_dir is required")
	}
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	rootLock, lockErr := lockCoreRoot(cfg.DataDir)
	if lockErr != nil {
		return nil, lockErr
	}
	started := false
	defer func() {
		if !started {
			_ = rootLock.Close()
		}
	}()
	if cfg.CacheDir == "" {
		cfg.CacheDir = filepath.Join(cfg.DataDir, "cache")
	}
	if err := os.MkdirAll(cfg.CacheDir, 0o700); err != nil {
		return nil, fmt.Errorf("create cache dir: %w", err)
	}
	// Connectors create temp files with os.CreateTemp(""); Android has no writable /tmp and no HOME.
	_ = os.Setenv("TMPDIR", cfg.CacheDir)
	if os.Getenv("HOME") == "" {
		_ = os.Setenv("HOME", cfg.DataDir)
	}

	c := &Core{rootLock: rootLock, cfg: cfg, startedAt: time.Now(), bridges: map[string]*bridgeHandle{}, logins: map[string]*loginSession{}, gmail: map[string]*gmailHandle{},
		reminderWake:  make(chan struct{}, 1),
		encHist:       encHistoryRuntime{wake: make(chan struct{}, 1)},
		broadcastWake: make(chan struct{}, 1)}
	c.keeper = newLoginKeeper(c.restartLogin)
	// The mux assistant reaches ChatGPT sign-ins through the registry that owns their refresh lock.
	c.muxai.chatgpt = c.chatgptForInference
	c.phone = phonetools.New(phonetools.Options{Emit: c.publish})
	if err := c.openLog(); err != nil {
		return nil, err
	}
	c.diag = diagnostics.New(filepath.Join(c.cfg.DataDir, "logs"), c.now)
	c.ctx, c.cancel = context.WithCancel(c.log.WithContext(context.Background()))
	c.keeper.logf = func(accountID, msg string) { c.log.Info().Str("account", accountID).Msg(msg) }
	if err := c.loadSettings(); err != nil {
		c.storyPrivacyUnknown = true
		c.log.Warn().Err(err).Msg("Failed to read settings; using defaults")
	}
	if cfg.DeviceName != "" && c.settings.DeviceName == "" {
		c.settings.DeviceName = cfg.DeviceName
	}

	var err error
	c.sealers = loginseal.NewRegistry()
	c.db, err = openDB(filepath.Join(cfg.DataDir, "most.db"), c.sealers, c.log.With().Str("component", "db").Logger())
	if err != nil {
		c.closeLog()
		return nil, fmt.Errorf("open database: %w", err)
	}
	c.Store = store.New(c.db.RawDB)
	if err = c.Store.Upgrade(c.ctx); err != nil {
		_ = c.db.Close()
		c.closeLog()
		return nil, fmt.Errorf("upgrade store: %w", err)
	}
	if err = c.Store.ClearDiscordPresence(c.ctx); err != nil {
		c.log.Warn().Err(err).Msg("Failed to clear cached Discord presence")
	}
	if err = muxai.RenameLegacyTitle(c.ctx, c.Store); err != nil {
		c.log.Warn().Err(err).Msg("Failed to rename the mux assistant chat")
	}
	if c.readDB, err = openReadPool(filepath.Join(cfg.DataDir, "most.db")); err != nil {
		_ = c.db.Close()
		c.closeLog()
		return nil, fmt.Errorf("open read pool: %w", err)
	}
	c.Store.ParticipantIcons = c.participantIcons
	c.Store.HeaderParticipants = c.headerParticipants
	// A slow hub list logs where its time went (diagnostics.md), counts and milliseconds only.
	c.Store.SlowList = func(total time.Duration, rows int, phases []string, ms []int64) {
		ev := c.log.Warn().Int64("total_ms", total.Milliseconds()).Int("rows", rows)
		for i, p := range phases {
			ev = ev.Int64(p+"_ms", ms[i])
		}
		ev.Msg("Hub list slow")
	}
	c.reads = c.Store.Reader(c.readDB)
	c.broker = c.newBroker()
	if err := c.phone.Register(c.broker); err != nil {
		c.closeDB()
		c.closeLog()
		return nil, err
	}
	c.AddBrokerObserver(c.phone.Observe)
	if settings, err := c.Store.LogoSettings(c.ctx); err == nil {
		c.logos.favicons = settings.Favicon
	}
	c.log.Info().Dur("took", time.Since(c.startedAt)).Msg("Store open; the hub can be answered")
	if c.blobs, err = localmx.NewBlobs(filepath.Join(cfg.DataDir, "blobs")); err != nil {
		c.closeDB()
		c.closeLog()
		return nil, err
	}

	if id, account, err := c.Store.ConversationIDByNativeID(c.ctx, muxai.ConversationNativeID); err != nil {
		c.log.Warn().Err(err).Msg("Failed to find the mux assistant chat")
	} else if account == muxai.HostAccountID {
		if err := c.ensureMuxAssistantAvatar(id); err != nil {
			c.log.Warn().Err(err).Msg("Failed to set the mux assistant avatar")
		}
	}

	if err = c.openSecrets(); err != nil {
		c.closeDB()
		c.closeLog()
		return nil, fmt.Errorf("open secret store: %w", err)
	}
	c.reclaimExpiredStatusMedia()
	c.openGraph()
	c.startPeople()
	networks.SetCallHandler(c.onCallEvent)
	networks.SetLiveHandler(c.onLiveEvent)
	// Shares a previous run left running are stopped, never resumed (location-sharing.md "Sending").
	if left := c.leftoverLiveShares(); len(left) > 0 {
		go c.stopLeftoverLiveShares(left)
	}
	c.startSources()

	want := cfg.Networks
	if cfg.MacHost {
		want = macBridgeNetworks()
	} else if len(want) == 0 {
		want = networks.IDs()
	}
	for _, id := range want {
		n, err := networks.Get(id)
		if err != nil {
			c.log.Warn().Err(err).Msg("Skipping network")
			continue
		}
		c.bridges[id] = &bridgeHandle{net: n}
	}
	if cfg.OnEvent != nil {
		c.SetEventHandler(cfg.OnEvent)
	}
	c.startWG.Add(1)
	go func() {
		defer c.startWG.Done()
		c.startAll()
	}()
	started = true
	return c, nil
}

func (c *Core) openLog() error {
	dir := filepath.Join(c.cfg.DataDir, "logs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	path := filepath.Join(dir, "most.log")
	if fi, err := os.Stat(path); err == nil && !c.cfg.ManageClosedLogs && fi.Size() > 20<<20 {
		_ = os.Rename(path, path+".1")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	// Connector goroutines can still log while the core shuts down; after the file closes, their
	// lines are dropped instead of failing (closedSafeFile).
	c.logFile = &closedSafeFile{f: f}
	if c.cfg.ManageClosedLogs {
		c.logFile.path = path
		c.logFile.rotationBytes = 4 << 20
		if info, err := f.Stat(); err == nil {
			c.logFile.size = info.Size()
		}
	}
	var w io.Writer = c.logFile
	if c.cfg.LogStderr {
		w = io.MultiWriter(c.logFile, zerolog.ConsoleWriter{Out: os.Stderr, TimeFormat: time.TimeOnly})
	}
	// Every line passes the redactor: the log never holds secrets or message text.
	w = redactWriter{w}
	level, err := zerolog.ParseLevel(c.cfg.LogLevel)
	if err != nil || c.cfg.LogLevel == "" {
		level = zerolog.InfoLevel
	}
	// The logger itself passes debug and the writer filters by c.logLevel, so the Logs screen's debug
	// switch reaches every bridge logger derived from it without touching zerolog's global level.
	c.baseLevel = level
	c.logLevel.Store(int32(level))
	c.log = zerolog.New(&levelWriter{w: w, min: &c.logLevel, benign: networks.BenignErrors()}).Level(min(level, zerolog.DebugLevel)).With().Timestamp().Logger()
	return nil
}

// openReadPool opens the read-only pool on most.db that the UI's waited-on reads use
// (architecture.md "The UI's reads"). In WAL mode its readers never wait for a writer, and having
// their own connections they never queue behind writers waiting for the write lock.
// openDB opens the shared database. Its connections pass user_login writes through sealers, which
// keep sealed networks' login secrets in the secret store (data-model.md "Secrets"). The bridges
// and the store write through one pool, so a write gate queues them in arrival order instead of
// letting them poll for SQLite's write lock until the busy timeout fails one.
func openDB(path string, sealers *loginseal.Registry, log zerolog.Logger) (*dbutil.Database, error) {
	logger := dbutil.ZeroLogger(log)
	// FULL sync: this file holds the networks' session keys, which must never be lost.
	const driver = "sqlite3-fk-wal-fullsync"
	sealing, err := loginseal.NewConnector(driver, "file:"+path+"?_txlock=immediate", sealers)
	if err != nil {
		return nil, err
	}
	gate := writegate.New()
	gate.LongHold = time.Second
	gate.OnLongHold = func(held time.Duration, caller string) {
		log.Warn().Float64("held_seconds", held.Seconds()).Str("caller", caller).Msg("Database write gate held long")
	}
	raw := sql.OpenDB(gate.Connector(sealing))
	db, err := dbutil.NewWithDB(raw, driver)
	if err != nil {
		_ = raw.Close()
		return nil, err
	}
	db.Owner, db.Log = "most", logger
	// A writer waiting for the gate keeps the connection database/sql gave it. If waiting writers
	// held every connection, the gate's holder could not get one for a read outside its
	// transaction, and nothing would move until their MaxWait ran out. The pool is therefore far
	// larger than the handful of writers that wait at once after a start, which leaves connections
	// for the holder and the bridges' reads. Connections beyond the idle four close after a burst.
	if err = db.Configure(dbutil.Config{PoolConfig: dbutil.PoolConfig{MaxOpenConns: 32, MaxIdleConns: 4}}); err != nil {
		_ = raw.Close()
		return nil, err
	}
	return db, nil
}

func openReadPool(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite3-fk-wal", "file:"+path+"?_query_only=true")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(3)
	db.SetMaxIdleConns(3)
	return db, nil
}

// closeDB closes the read pool and the shared database.
func (c *Core) closeDB() {
	if c.readDB != nil {
		_ = c.readDB.Close()
	}
	_ = c.db.Close()
}

func (c *Core) closeLog() {
	// Issues recorded from here on stay in memory: the data directory may be going away.
	c.diag.Close()
	if c.logFile != nil {
		_ = c.logFile.Close()
	}
}

func (c *Core) settingsPath() string { return filepath.Join(c.cfg.DataDir, "settings.json") }

func (c *Core) loadSettings() error {
	data, err := os.ReadFile(c.settingsPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return json.Unmarshal(data, &c.settings)
}

// saveSettings writes settings.json. The Telegram api_hash lives in the secret store, so the file
// carries it only while it could not be moved there.
func (c *Core) saveSettings() error {
	onDisk := c.settings
	if c.tgHashInSecrets {
		onDisk.Telegram.APIHash = ""
	}
	data, err := json.MarshalIndent(&onDisk, "", "  ")
	if err != nil {
		return err
	}
	tmp := c.settingsPath() + ".tmp"
	if err = os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, c.settingsPath())
}

// SetEventHandler registers the function that receives every event as JSON.
func (c *Core) SetEventHandler(fn func([]byte)) {
	if fn == nil {
		c.emit.Store(nil)
		return
	}
	c.emit.Store(&fn)
}

func (c *Core) publish(evt map[string]any) {
	fn := c.emit.Load()
	if fn == nil {
		return
	}
	data, err := json.Marshal(evt)
	if err != nil {
		c.log.Err(err).Msg("Failed to marshal event")
		return
	}
	if typ, ok := evt["type"].(string); ok {
		c.diag.Event(typ)
	}
	(*fn)(data)
}

// startAll starts the configured networks one by one; they share one database, so not concurrently.
func (c *Core) startAll() {
	c.mu.Lock()
	ids := make([]string, 0, len(c.bridges))
	for _, id := range networks.IDs() {
		if _, ok := c.bridges[id]; ok {
			ids = append(ids, id)
		}
	}
	c.mu.Unlock()
	if changed, err := c.Store.RecoverInterruptedChatSends(c.ctx, c.startedAt); err != nil {
		c.log.Err(err).Msg("Could not recover interrupted chat sends")
	} else {
		for _, item := range changed {
			c.publish(map[string]any{"type": "item.changed", "conversation_id": item.ConversationID, "native_id": item.NativeID})
		}
	}
	// Meta cards stored before localmx read their text show it now (chat-networks.md).
	if n, err := c.Store.RefreshCardSummaries(c.ctx, func(evtType string, payload []byte) (string, bool) {
		m, ok := localmx.MapEvent(evtType, payload, "")
		return m.Summary, ok && m.RelationType == ""
	}); err != nil {
		c.log.Err(err).Msg("Failed to refresh card summaries")
	} else if n > 0 {
		c.log.Info().Int("items", n).Msg("Refreshed Meta card summaries")
	}
	// WhatsApp placeholders stored before localmx read their marker (chat-networks.md "WhatsApp
	// messages waiting for decryption").
	if n, err := c.Store.RefreshPlaceholders(c.ctx, func(evtType string, payload []byte) (string, string, bool) {
		m, ok := localmx.MapEvent(evtType, payload, "")
		return m.Kind, m.Summary, ok && m.RelationType == ""
	}); err != nil {
		c.log.Err(err).Msg("Failed to refresh WhatsApp placeholders")
	} else if n > 0 {
		c.log.Info().Int("items", n).Msg("Refreshed WhatsApp placeholders")
	}
	if changed, err := c.Store.RecoverInterruptedEmailSends(c.ctx, c.startedAt.UnixMilli()); err != nil {
		c.log.Err(err).Msg("Could not recover interrupted email sends")
	} else {
		for _, item := range changed {
			c.publish(map[string]any{"type": "item.changed", "conversation_id": item.ConversationID, "native_id": item.NativeID})
		}
	}
	for _, id := range ids {
		if c.ctx.Err() != nil {
			return
		}
		if err := c.startBridge(id); err != nil {
			c.log.Err(err).Str("network", id).Msg("Network did not start")
		}
	}
	c.mu.Lock()
	c.ready = true
	c.mu.Unlock()
	c.publish(map[string]any{"type": "core.ready"})
	// The reply bank's first build, or a rebuild after a model update, in the background
	// (suggested-replies.md "Backfill and Rebuild").
	// It loads a downloaded language model first, so it runs on its own goroutine.
	c.peopleWG.Add(1)
	go func() {
		defer c.peopleWG.Done()
		c.maybeBackfillReplies()
	}()
	// Reminders start once the UI listens, so ones that came due while the device was off notify.
	c.peopleWG.Add(1)
	go c.reminderLoop()
	// Telegram's connection stays open while the phone is awake anyway (chat-networks.md).
	c.peopleWG.Add(1)
	go c.telegramAwakeLoop()
	c.peopleWG.Add(1)
	go c.calendarSubscriptionLoop()
	// Messenger's encrypted history restore resumes where it stopped (chat-networks.md).
	c.peopleWG.Add(1)
	go c.encHistoryLoop()
	c.broadcasts = outbound.NewRunner(c.Store, (*broadcastSender)(c))
	c.peopleWG.Add(1)
	go c.broadcastLoop()
	c.publishNextTimer()
	c.peopleWG.Add(1)
	go func() {
		defer c.peopleWG.Done()
		c.startScheduled()
	}()
	// Graph's Telegram stories and birthdays poll right away, then on the timer within their limits.
	c.pollGraphTelegram()
	// The Graph page's network is computed in the background shortly after start.
	c.warmGraph()
	// Requests are read once at start, then on the timer (requests.md "Polling").
	c.pollRequests()
}

func (c *Core) startBridge(networkID string) error {
	c.mu.Lock()
	h := c.bridges[networkID]
	if h == nil {
		c.mu.Unlock()
		return fmt.Errorf("network %s is not enabled", networkID)
	}
	if h.running {
		c.mu.Unlock()
		return nil
	}
	settings := c.settings
	c.mu.Unlock()
	settings.MatrixPickleKey = c.matrixPickleKey
	settings.Secrets = c.secrets
	settings.ProfileAbout = c.onProfileAbout
	settings.ContactPresence = c.onContactPresence
	settings.ChatCustomization = c.onChatCustomization
	settings.ChatThemes = c.onChatThemes
	settings.MayBroadcast = c.connectorMayBroadcast
	settings.NearbyChanged = func() {
		c.markPeopleDirty()
		c.publish(map[string]any{"type": "nearby.endpoints_changed"})
	}

	if need := h.net.NeedsConfig(&settings); need != "" {
		c.setStartErr(h, "")
		c.publishNetwork(networkID)
		return nil
	}
	connector, err := h.net.New(&settings)
	if err != nil {
		c.setStartErr(h, err.Error())
		return err
	}
	// A connector that seals its logins keeps their secrets in the secret store (data-model.md
	// "Secrets"), from before the bridge first writes a login.
	if s, ok := connector.(loginseal.Sealer); ok {
		c.sealers.Set(networkID, s)
	}
	log := c.log.With().Str("network", networkID).Logger()
	mx := localmx.New(networkID, networkID, c.Store, c.blobs, (*sink)(c), log)
	mx.StartMuted = h.net.StartMuted
	mx.RequestChanged = c.requestChanged
	mx.PostConfirmed = c.postConfirmed
	mx.InvitesAsRequests = h.net.InvitesAsRequests
	mx.StoriesChanged = c.storiesChanged
	if source, ok := connector.(interface {
		SetTelegramStoryUpdates(func(context.Context, networkid.UserLoginID, networks.TelegramStoryUpdate))
	}); ok {
		source.SetTelegramStoryUpdates(func(ctx context.Context, loginID networkid.UserLoginID, update networks.TelegramStoryUpdate) {
			if accountID := mx.StoryAccount(ctx, loginID); accountID != "" {
				c.onTelegramStoryUpdate(ctx, accountID, update)
			}
		})
	}
	if source, ok := connector.(interface {
		SetTelegramGroupReadOutbox(func(context.Context, networkid.PortalKey, networkid.MessageID))
	}); ok {
		source.SetTelegramGroupReadOutbox(mx.MarkOwnReadUpTo)
	}
	configureSignalStories(c.ctx, connector, mx)
	mx.CanKeepRevokedContent = h.net.CanKeepRevokedContent
	bcfg := networks.BridgeConfig("!" + networkID)
	if h.net.AdjustBridge != nil {
		h.net.AdjustBridge(bcfg)
	}
	// Messenger pages its encrypted history restore 25 messages at a time (chat-networks.md
	// "Messenger encrypted history"); the queue itself stays off.
	if supportsOlderHistory(networkID) || networkID == "messenger" {
		bcfg.Backfill.Queue.BatchSize = 25
		bcfg.Backfill.Queue.MaxBatches = -1
	}
	br := bridgev2.NewBridge(networkid.BridgeID(networkID), c.db, log, bcfg, mx, connector, commands.NewProcessor)
	if !bcfg.SplitPortals {
		// A network whose connector keys shared rooms without a receiver runs without split portals
		// (chat-networks.md "Google Chat"). bridgev2 refuses to start once it has recorded them on,
		// which the shared default did at this network's first start; its connector always set the
		// receivers of the rooms it does scope, so turning them off loses nothing.
		if err := br.DB.KV.DeleteWithError(c.ctx, database.KeySplitPortalsEnabled); err != nil {
			log.Debug().Err(err).Msg("Could not clear the split portals flag")
		}
	}
	if h.net.AppVisible != nil {
		// Before the logins connect, so While most is open connections know (irc.md).
		h.net.AppVisible(br, c.nearbyOn())
	}
	if err = br.Start(c.ctx); err != nil {
		c.setStartErr(h, err.Error())
		c.publishNetwork(networkID)
		return err
	}
	c.mu.Lock()
	h.br, h.mx, h.running, h.startErr = br, mx, true, ""
	c.mu.Unlock()
	c.syncAccounts(networkID, br)
	c.publishNetwork(networkID)
	return nil
}

func (c *Core) setStartErr(h *bridgeHandle, msg string) {
	c.mu.Lock()
	h.startErr = msg
	c.mu.Unlock()
}

// syncAccounts makes sure every existing bridgev2 login has its most_account row.
func (c *Core) syncAccounts(networkID string, br *bridgev2.Bridge) {
	user, err := br.GetUserByMXID(c.ctx, localmx.OwnerMXID)
	if err != nil {
		c.log.Err(err).Msg("Failed to load owner")
		return
	}
	for _, login := range user.GetUserLogins() {
		c.upsertLoginAccount(networkID, login.ID, login.RemoteName)
	}
}

func (c *Core) upsertLoginAccount(networkID string, loginID networkid.UserLoginID, remoteName string) {
	acc := &store.Account{
		ID: localmx.AccountID(networkID, loginID), Kind: "chat", Network: networkID,
		BridgeID: networkID, LoginID: string(loginID), RemoteName: accountName(networkID, remoteName),
	}
	if err := c.Store.UpsertAccount(c.ctx, acc); err != nil {
		c.log.Err(err).Msg("Failed to save account")
		return
	}
	c.publishAccount(acc.ID)
}

func (c *Core) publishAccount(accountID string) {
	c.markDiscoveryDirty()
	acc, err := c.Store.GetAccount(c.ctx, accountID)
	if err == nil && acc != nil {
		c.publish(map[string]any{"type": "account.changed", "account": c.accountView(c.ctx, acc)})
	}
}

func (c *Core) publishNetwork(networkID string) {
	c.publish(map[string]any{"type": "network.changed", "network": c.networkInfo(networkID)})
}

func (c *Core) bridge(networkID string) (*bridgeHandle, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	h := c.bridges[networkID]
	if h == nil {
		return nil, fmt.Errorf("network %s is not enabled", networkID)
	}
	if !h.running {
		if h.startErr != "" {
			return nil, fmt.Errorf("network %s failed to start: %s", networkID, h.startErr)
		}
		return nil, fmt.Errorf("network %s is not running yet", networkID)
	}
	return h, nil
}

// Shutdown stops every bridge and closes the database.
func (c *Core) Shutdown() {
	c.shutdownOnce.Do(c.shutdown)
}

func (c *Core) shutdown() {
	c.callMu.Lock()
	c.callsClosed = true
	c.callMu.Unlock()
	c.closeMCP()
	c.cancel()
	c.callWG.Wait()
	for token := range c.archiveReviews {
		c.discardArchiveTransfer(token)
	}
	c.receiptWorkMu.Lock()
	c.receiptWorkMu.Unlock()
	// Close admission to history workers before waiting for them below.
	c.historyMu.Lock()
	c.historyMu.Unlock()
	c.keeper.stopAll()
	c.startWG.Wait()
	c.mu.Lock()
	var running []*bridgev2.Bridge
	for _, h := range c.bridges {
		if h.running {
			running = append(running, h.br)
			h.running = false
		}
	}
	for _, s := range c.logins {
		s.cancel()
	}
	c.mu.Unlock()
	for _, br := range running {
		br.StopWithTimeout(5 * time.Second)
	}
	c.peopleWG.Wait()
	// A pending Tracking kick must not start a scan while the sources are being waited for.
	if t := c.trk.kickTimer.Swap(nil); t != nil {
		t.Stop()
	}
	c.receiptWork.Wait()
	c.sourcesWG.Wait()
	c.bitchat.mu.Lock()
	c.bitchatStopLocked()
	c.bitchat.mu.Unlock()
	c.localsendShutdown()
	c.kdeconnectShutdown()
	c.flushDrafts()
	if c.graph != nil {
		c.graph.Close()
	}
	c.closeDB()
	c.log.Info().Msg("Core stopped")
	c.closeLog()
	_ = c.rootLock.Close()
}

// accountName is the name most shows for a login of the network, such as a Slack workspace's name
// (login-and-health.md "Several accounts per network").
func accountName(networkID, remoteName string) string {
	n, err := networks.Get(networkID)
	if err != nil {
		return remoteName
	}
	return n.AccountNameOf(remoteName)
}
