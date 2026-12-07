package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Store wraps the shared SQLite database. It only reads and writes the most_* tables.
type Store struct {
	DB *sql.DB
	// Hooks are told about writes that change person grouping or thread classification.
	Hooks Hooks
	// fts5 is true when the SQLite build has FTS5; otherwise the index uses FTS4.
	fts5               bool
	readTx             *sql.Tx
	githubCommentLocks sync.Map
	// ParticipantIcons returns the cached website icons that email thread participants without a
	// picture may show, by lowercased address (sender-logos.md "Website icons"). recipients maps
	// each address to its person ID, 0 without one. Nil shows initials.
	ParticipantIcons func(ctx context.Context, recipients map[string]int64) (map[string]string, error)
	// HeaderParticipants builds the faces of email threads that have no participant identities
	// from their stored From, To and Cc headers (views.md "Hub rows"). exactAccount, when set,
	// limits the threads to that account; limit 0 returns every participant. Nil keeps them empty.
	HeaderParticipants func(ctx context.Context, conversationIDs []int64, exactAccount string, limit int) (map[int64][]AvatarMember, error)
	// SlowList is told the phases of a hub list that took SlowListThreshold or more, for the log.
	SlowList func(total time.Duration, rows int, phases []string, ms []int64)
	// mentions caches UnreadMentions per conversation; shared by the Reader and read snapshots.
	mentions *mentionCache
}

// Hooks lets the core react to store writes without the writers knowing about people/ or the API.
// Each hook may be nil. Hooks run synchronously after the write and must only mark work as due.
type Hooks struct {
	// IdentityChanged fires when an identity is created or its keys, name or picture change, so
	// person grouping is recomputed (people.md).
	IdentityChanged func(identityID int64)
	// ConversationChanged fires when a conversation's participants or kind change, so its thread
	// is reclassified (views.md).
	ConversationChanged func(conversationID int64)
}

func (s *Store) identityChanged(id int64) {
	if f := s.Hooks.IdentityChanged; f != nil {
		f(id)
	}
}

// MarkThreadsDirty asks for thread classification to be recomputed, for writers that change
// participants outside the store's own helpers (dedup attaching items to activities, sources
// linking item participants).
func (s *Store) MarkThreadsDirty() { s.conversationChanged(0) }

func (s *Store) conversationChanged(id int64) {
	if f := s.Hooks.ConversationChanged; f != nil {
		f(id)
	}
}

// New wraps an already opened database. Call Upgrade before use.
func New(db *sql.DB) *Store {
	return &Store{DB: db, mentions: newMentionCache()}
}

// Reader returns a Store over db, a read-only pool on the same file, for the queries the UI waits
// on (architecture.md "The UI's reads"). Call it after Upgrade. Writes through it fail, and it
// fires no hooks.
func (s *Store) Reader(db *sql.DB) *Store {
	return &Store{DB: db, fts5: s.fts5, ParticipantIcons: s.ParticipantIcons, HeaderParticipants: s.HeaderParticipants, mentions: s.mentions, SlowList: s.SlowList}
}

type readQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (s *Store) queryer() readQueryer {
	if s.readTx != nil {
		return s.readTx
	}
	return s.DB
}

func (s *Store) readSnapshot(ctx context.Context) (*Store, func(), error) {
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, nil, err
	}
	return &Store{fts5: s.fts5, readTx: tx, mentions: s.mentions}, func() { _ = tx.Rollback() }, nil
}

// Upgrade creates or migrates the most_* tables.
func (s *Store) Upgrade(ctx context.Context) error {
	return s.upgradeTo(ctx, CurrentSchemaVersion())
}

// CurrentSchemaVersion returns the last registered store migration.
func CurrentSchemaVersion() int { return len(upgrades) }

// SchemaTemplate returns an empty in-memory store created using the migration
// history up to version. The caller closes it. This never opens an input store.
func SchemaTemplate(ctx context.Context, version int) (*sql.DB, error) {
	if version < 1 || version > CurrentSchemaVersion() {
		return nil, errors.New("unsupported store schema")
	}
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := New(db).upgradeTo(ctx, version); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func (s *Store) upgradeTo(ctx context.Context, target int) error {
	if _, err := s.DB.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS most_version (version INTEGER NOT NULL)`); err != nil {
		return fmt.Errorf("create version table: %w", err)
	}
	var version int
	err := s.DB.QueryRowContext(ctx, `SELECT version FROM most_version LIMIT 1`).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		if _, err = s.DB.ExecContext(ctx, `INSERT INTO most_version (version) VALUES (0)`); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	hasFTS5 := false
	if _, perr := s.DB.ExecContext(ctx, `CREATE VIRTUAL TABLE IF NOT EXISTS temp.most_fts_probe USING fts5(x)`); perr == nil {
		hasFTS5 = true
		_, _ = s.DB.ExecContext(ctx, `DROP TABLE temp.most_fts_probe`)
	}
	var existing string
	err = s.DB.QueryRowContext(ctx, `SELECT sql FROM sqlite_master WHERE name = 'most_fts'`).Scan(&existing)
	if err == nil {
		s.fts5 = strings.Contains(strings.ToLower(existing), "fts5")
	} else {
		s.fts5 = hasFTS5
	}
	fts, idFTS := ftsFour, idFTSFour
	if s.fts5 {
		fts, idFTS = ftsFive, idFTSFive
	}
	fill := strings.NewReplacer("{{FTS}}", fts, "{{IDFTS}}", idFTS)
	for v := version; v < target; v++ {
		tx, err := s.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		migration := upgrades[v]
		// A replay of upgrade history may encounter the column already installed.
		if v+1 == profileAboutExpiryVersion {
			var exists bool
			err = tx.QueryRowContext(ctx, `SELECT EXISTS (
				SELECT 1 FROM pragma_table_info('most_profile_about') WHERE name = 'expires_ts')`).Scan(&exists)
			if err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("check profile About expiry column: %w", err)
			}
			if exists {
				migration = ""
			}
		}
		if v+1 == providerFactRevisionVersion {
			if err = ensureProviderFactRevision(ctx, tx); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("upgrade provider field evidence: %w", err)
			}
		}
		if _, err = tx.ExecContext(ctx, fill.Replace(migration)); err == nil && v+1 == archiveTransferVersion {
			err = projectArchiveLibrary(ctx, tx, "")
		}
		if err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("upgrade mux schema to v%d: %w", v+1, err)
		}
		if _, err = tx.ExecContext(ctx, `UPDATE most_version SET version = ?`, v+1); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err = tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func now() int64 { return time.Now().UnixMilli() }

// ---- accounts ----

type Account struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"`
	Network      string `json:"network"`
	BridgeID     string `json:"bridge_id,omitempty"`
	LoginID      string `json:"login_id,omitempty"`
	RemoteName   string `json:"remote_name"`
	State        string `json:"state"`
	StateError   string `json:"state_error,omitempty"`
	StateMessage string `json:"state_message,omitempty"`
	CreatedTS    int64  `json:"created_ts"`
	UpdatedTS    int64  `json:"updated_ts"`
}

// UpsertAccount creates the account or refreshes its descriptive fields; state is left alone when empty.
func (s *Store) UpsertAccount(ctx context.Context, a *Account) error {
	ts := now()
	_, err := s.DB.ExecContext(ctx, `
		INSERT INTO most_account (id, kind, network, bridge_id, login_id, remote_name, state, created_ts, updated_ts)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET
			remote_name = CASE WHEN excluded.remote_name <> '' THEN excluded.remote_name ELSE most_account.remote_name END,
			state = CASE WHEN excluded.state <> '' THEN excluded.state ELSE most_account.state END,
			updated_ts = excluded.updated_ts`,
		a.ID, a.Kind, a.Network, a.BridgeID, a.LoginID, a.RemoteName, a.State, ts, ts)
	return err
}

func (s *Store) SetAccountState(ctx context.Context, id, state, stateErr, msg, remoteName string) (bool, error) {
	res, err := s.DB.ExecContext(ctx, `
		UPDATE most_account SET state = ?, state_error = ?, state_message = ?,
			remote_name = CASE WHEN ? <> '' THEN ? ELSE remote_name END, updated_ts = ?
		WHERE id = ?`, state, stateErr, msg, remoteName, remoteName, now(), id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

const accountCols = `id, kind, network, COALESCE(bridge_id, ''), COALESCE(login_id, ''), remote_name, state, state_error, state_message, created_ts, updated_ts`

func scanAccount(row interface{ Scan(...any) error }) (*Account, error) {
	var a Account
	err := row.Scan(&a.ID, &a.Kind, &a.Network, &a.BridgeID, &a.LoginID, &a.RemoteName, &a.State, &a.StateError, &a.StateMessage, &a.CreatedTS, &a.UpdatedTS)
	return &a, err
}

func (s *Store) GetAccount(ctx context.Context, id string) (*Account, error) {
	a, err := scanAccount(s.queryer().QueryRowContext(ctx, `SELECT `+accountCols+` FROM most_account WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return a, err
}

func (s *Store) ListAccounts(ctx context.Context) ([]*Account, error) {
	rows, err := s.queryer().QueryContext(ctx, `SELECT `+accountCols+` FROM most_account ORDER BY created_ts`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Account{}
	for rows.Next() {
		a, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ---- identities ----

type Identity struct {
	ID          int64  `json:"id"`
	Network     string `json:"network"`
	NativeID    string `json:"native_id"`
	MXID        string `json:"-"`
	DisplayName string `json:"display_name"`
	Avatar      string `json:"avatar,omitempty"`
}

// EnsureIdentity returns the identity for (network, nativeID), creating it if needed.
func (s *Store) EnsureIdentity(ctx context.Context, network, nativeID, mxid string) (int64, bool, error) {
	var mx any
	if mxid != "" {
		mx = mxid
	}
	res, err := s.DB.ExecContext(ctx, `INSERT INTO most_identity (network, native_id, mxid) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, network, nativeID, mx)
	if err != nil {
		return 0, false, err
	}
	n, _ := res.RowsAffected()
	var id int64
	err = s.DB.QueryRowContext(ctx, `SELECT id FROM most_identity WHERE network = ? AND native_id = ?`, network, nativeID).Scan(&id)
	if err == nil && n > 0 {
		s.identityChanged(id)
	}
	return id, n > 0, err
}

func (s *Store) IdentityByMXID(ctx context.Context, mxid string) (*Identity, error) {
	var i Identity
	err := s.DB.QueryRowContext(ctx, `SELECT id, network, native_id, COALESCE(mxid, ''), display_name, avatar FROM most_identity WHERE mxid = ?`, mxid).
		Scan(&i.ID, &i.Network, &i.NativeID, &i.MXID, &i.DisplayName, &i.Avatar)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &i, err
}

func (s *Store) GetIdentity(ctx context.Context, id int64) (*Identity, error) {
	var i Identity
	err := s.DB.QueryRowContext(ctx, `SELECT id, network, native_id, COALESCE(mxid, ''), display_name, avatar FROM most_identity WHERE id = ?`, id).
		Scan(&i.ID, &i.Network, &i.NativeID, &i.MXID, &i.DisplayName, &i.Avatar)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &i, err
}

func (s *Store) SetIdentityName(ctx context.Context, id int64, name string) error {
	return s.execIdentityChange(ctx, id, `UPDATE most_identity SET display_name = ? WHERE id = ? AND display_name <> ?`, name, id, name)
}

func (s *Store) SetIdentityAvatar(ctx context.Context, id int64, avatar string) error {
	return s.execIdentityChange(ctx, id, `UPDATE most_identity SET avatar = ? WHERE id = ? AND avatar <> ?`, avatar, id, avatar)
}

// RestoreIdentityAvatar reprojects a cached bridge photo without overwriting a concurrent update.
func (s *Store) RestoreIdentityAvatar(ctx context.Context, id int64, previous, avatar string) error {
	if previous == avatar {
		return nil
	}
	return s.execIdentityChange(ctx, id, `UPDATE most_identity SET avatar=? WHERE id=? AND avatar=?`, avatar, id, previous)
}

func (s *Store) AddIdentityKey(ctx context.Context, identityID int64, typ, value string) error {
	return s.execIdentityChange(ctx, identityID, `INSERT INTO most_identity_key (identity_id, type, value) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, identityID, typ, value)
}

// SetIdentityHandle sets the handle in an identity's extras (data-model.md), such as an Instagram
// username, which people search matches.
func (s *Store) SetIdentityHandle(ctx context.Context, id int64, handle string) error {
	return s.execIdentityChange(ctx, id, `UPDATE most_identity SET extra = json_set(CASE WHEN json_valid(extra) THEN extra ELSE '{}' END, '$.handle', ?)
		WHERE id = ? AND COALESCE(json_extract(extra, '$.handle'), '') <> ?`, handle, id, handle)
}

// IdentityRawPhones returns the phone numbers kept as written in an identity's extras: a contact
// card's numbers that could not be read as E.164 (contacts.md), shown but never used as keys.
func (s *Store) IdentityRawPhones(ctx context.Context, id int64) ([]string, error) {
	var out []string
	return out, s.identityExtra(ctx, id, "raw_phones", &out)
}

// SetIdentityRawPhones replaces the numbers kept as written in an identity's extras, removing the
// field when phones is empty. It reports whether anything changed.
func (s *Store) SetIdentityRawPhones(ctx context.Context, id int64, phones []string) (bool, error) {
	cur, err := s.IdentityRawPhones(ctx, id)
	if err != nil || slices.Equal(cur, phones) {
		return false, err
	}
	return true, s.setIdentityExtra(ctx, id, "raw_phones", phones, len(phones) == 0)
}

// IdentityPhoneHints returns which hint gave the country of each of a contact card's numbers read in
// a hinted country (contacts.md): E.164 number → "address" or "identity".
func (s *Store) IdentityPhoneHints(ctx context.Context, id int64) (map[string]string, error) {
	var out map[string]string
	return out, s.identityExtra(ctx, id, "phone_country_hint", &out)
}

// SetIdentityPhoneHints replaces the card's phone country hints, removing the field when empty. It
// reports whether anything changed.
func (s *Store) SetIdentityPhoneHints(ctx context.Context, id int64, hints map[string]string) (bool, error) {
	cur, err := s.IdentityPhoneHints(ctx, id)
	if err != nil || maps.Equal(cur, hints) {
		return false, err
	}
	return true, s.setIdentityExtra(ctx, id, "phone_country_hint", hints, len(hints) == 0)
}

// ConnectionDegreeField is the identity extra holding the network distance a provider reported
// from the user, such as LinkedIn's 1 for a first-degree connection.
const ConnectionDegreeField = "connection_degree"

// IdentityHandle returns the identity's saved handle, or "".
func (s *Store) IdentityHandle(ctx context.Context, id int64) (string, error) {
	var handle string
	err := s.DB.QueryRowContext(ctx, `SELECT COALESCE(CASE WHEN json_valid(extra) THEN json_extract(extra, '$.handle') END, '')
		FROM most_identity WHERE id = ?`, id).Scan(&handle)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return handle, err
}

// identityExtra decodes one field of an identity's extras into dst; a missing or malformed field
// leaves dst as it is, and the next write replaces it.
func (s *Store) identityExtra(ctx context.Context, id int64, field string, dst any) error {
	var raw string
	err := s.DB.QueryRowContext(ctx, `SELECT COALESCE(CASE WHEN json_valid(extra) THEN json_extract(extra, '$.' || ?) END, '')
		FROM most_identity WHERE id = ?`, field, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) || raw == "" {
		return nil
	} else if err != nil {
		return err
	}
	_ = json.Unmarshal([]byte(raw), dst)
	return nil
}

// IdentityDeviceType reports the last type recorded for a nearby identity.
func (s *Store) IdentityDeviceType(ctx context.Context, id int64) (string, error) {
	var device struct {
		Type string `json:"type"`
	}
	err := s.identityExtra(ctx, id, "nearby_device", &device)
	return device.Type, err
}

// SetIdentityDeviceType records known nearby device metadata.
func (s *Store) SetIdentityDeviceType(ctx context.Context, id int64, deviceType string) error {
	if deviceType == "" {
		return nil
	}
	saved, err := s.IdentityDeviceType(ctx, id)
	if err != nil || deviceType == saved {
		return err
	}
	return s.SetIdentityExtraField(ctx, id, "nearby_device", map[string]string{"type": deviceType})
}

// IdentityExtraField decodes one field of an identity's extras into dst (left as it is when
// missing).
func (s *Store) IdentityExtraField(ctx context.Context, id int64, field string, dst any) error {
	return s.identityExtra(ctx, id, field, dst)
}

// SetIdentityExtraField writes one field of an identity's extras; a nil value removes it.
func (s *Store) SetIdentityExtraField(ctx context.Context, id int64, field string, value any) error {
	return s.setIdentityExtra(ctx, id, field, value, value == nil)
}

// setIdentityExtra writes one field of an identity's extras, or removes it.
func (s *Store) setIdentityExtra(ctx context.Context, id int64, field string, value any, remove bool) error {
	if remove {
		return s.execIdentityChange(ctx, id, `UPDATE most_identity SET extra = json_remove(extra, '$.' || ?)
			WHERE id = ? AND json_valid(extra)`, field, id)
	}
	b, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return s.execIdentityChange(ctx, id, `UPDATE most_identity SET extra = json_set(CASE WHEN json_valid(extra) THEN extra ELSE '{}' END, '$.' || ?, json(?))
		WHERE id = ?`, field, string(b), id)
}

// PersonPhoneKeys lists the phone keys of the other identities in the person an identity belongs to.
func (s *Store) PersonPhoneKeys(ctx context.Context, identityID int64) ([]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT k.value FROM most_person_identity a
		JOIN most_person_identity b ON b.person_id = a.person_id AND b.identity_id <> a.identity_id
		JOIN most_identity_key k ON k.identity_id = b.identity_id AND k.type = 'phone'
		WHERE a.identity_id = ? ORDER BY k.value`, identityID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err = rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// RemoveIdentityKey deletes one key of an identity.
func (s *Store) RemoveIdentityKey(ctx context.Context, identityID int64, typ, value string) error {
	return s.execIdentityChange(ctx, identityID, `DELETE FROM most_identity_key WHERE identity_id = ? AND type = ? AND value = ?`, identityID, typ, value)
}

// IdentityKeys lists the (type, value) keys of an identity.
func (s *Store) IdentityKeys(ctx context.Context, identityID int64) ([][2]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT type, value FROM most_identity_key WHERE identity_id = ? ORDER BY type, value`, identityID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][2]string
	for rows.Next() {
		var k [2]string
		if err = rows.Scan(&k[0], &k[1]); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *Store) execIdentityChange(ctx context.Context, identityID int64, q string, args ...any) error {
	res, err := s.DB.ExecContext(ctx, q, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		s.identityChanged(identityID)
	}
	return nil
}

// ---- conversations ----

type Conversation struct {
	ID              int64  `json:"id"`
	AccountID       string `json:"account_id"`
	Network         string `json:"network"`
	ArchiveProfile  string `json:"-"`
	ArchiveReadOnly bool   `json:"archive_read_only,omitempty"`
	NativeID        string `json:"native_id"`
	Kind            string `json:"kind"`
	Title           string `json:"title"`
	Avatar          string `json:"avatar,omitempty"`
	LastActivityTS  int64  `json:"last_activity_ts"`
	UnreadCount     int    `json:"unread_count"`
	Muted           bool   `json:"muted"`
	Archived        bool   `json:"archived"`
	Pinned          bool   `json:"pinned"`
	ThreadKind      string `json:"thread_kind"`
	ThreadPersonID  *int64 `json:"thread_person_id,omitempty"`
	// ThreadGroupID is the anchor conversation of the merged group this one belongs to (views.md).
	ThreadGroupID *int64 `json:"thread_group_id,omitempty"`
	Preview       string `json:"preview"`
	PreviewFromMe bool   `json:"preview_from_me"`
	PreviewSender string `json:"preview_sender,omitempty"`
	// GitHubRepo is "owner/name" of a GitHub conversation (github.md "Repositories").
	GitHubRepo string `json:"github_repo,omitempty"`
	// Space and SpaceName are the ID and name of the Discord guild a guild channel belongs to, read
	// from its room's m.bridge state (chat-networks.md "Discord").
	Space     string `json:"space,omitempty"`
	SpaceName string `json:"space_name,omitempty"`
	// Request is set while the chat is a pending message request (requests.md): it is not in the hub
	// and does not notify as a message.
	Request bool `json:"request,omitempty"`
	// PreviewCall describes the preview item when it is a call (views.md "Hub list").
	PreviewCall  *CallPreview  `json:"preview_call,omitempty"`
	PreviewEvent *EventPreview `json:"preview_event,omitempty"`
	// AvatarMembers is the scoped participant picture for a channel header or notification.
	AvatarMembers         []AvatarMember `json:"avatar_members,omitempty"`
	messengerTitleMissing bool
}

// CallPreview is a call item's direction, state, type and duration, for a hub row's preview line.
type CallPreview struct {
	State       string `json:"state,omitempty"`
	Direction   string `json:"direction"`
	Video       bool   `json:"video,omitempty"`
	DurationSec int    `json:"duration_sec,omitempty"`
}

// EnsureConversation returns the conversation for a native (room) ID, creating it if needed.
func (s *Store) EnsureConversation(ctx context.Context, nativeID, accountID, kind string) (int64, bool, error) {
	res, err := s.DB.ExecContext(ctx, `
		INSERT INTO most_conversation (account_id, native_id, kind, thread_kind) VALUES (?, ?, ?, ?)
		ON CONFLICT (native_id) DO NOTHING`, accountID, nativeID, kind, conversationThreadKind(kind))
	if err != nil {
		return 0, false, err
	}
	n, _ := res.RowsAffected()
	var id int64
	err = s.DB.QueryRowContext(ctx, `SELECT id FROM most_conversation WHERE native_id = ?`, nativeID).Scan(&id)
	return id, n > 0, err
}

func (s *Store) ConversationIDByNativeID(ctx context.Context, nativeID string) (int64, string, error) {
	var id int64
	var account string
	err := s.DB.QueryRowContext(ctx, `SELECT id, account_id FROM most_conversation WHERE native_id = ?`, nativeID).Scan(&id, &account)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", nil
	}
	return id, account, err
}

func (s *Store) SetConversationTitle(ctx context.Context, id int64, title string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE most_conversation SET title = ? WHERE id = ?`, title, id)
	return err
}

func (s *Store) SetConversationAvatar(ctx context.Context, id int64, avatar string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE most_conversation SET avatar = ? WHERE id = ?`, avatar, id)
	return err
}

func conversationThreadKind(kind string) string {
	switch kind {
	case "dm":
		return "person"
	case KindStoryFeed:
		return KindStoryFeed
	default:
		return "group"
	}
}

func (s *Store) SetConversationKind(ctx context.Context, id int64, kind string) error {
	res, err := s.DB.ExecContext(ctx, `UPDATE most_conversation SET kind = ?, thread_kind = ? WHERE id = ? AND kind <> ?`,
		kind, conversationThreadKind(kind), id, kind)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		s.conversationChanged(id)
	}
	return nil
}

func (s *Store) SetConversationThreadPerson(ctx context.Context, id int64, personID int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE most_conversation SET thread_person_id = ? WHERE id = ? AND thread_kind = 'person'`, personID, id)
	return err
}

func (s *Store) SetConversationMuted(ctx context.Context, id int64, muted bool) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE most_conversation SET muted = ? WHERE id = ?`, muted, id)
	return err
}

func (s *Store) SetConversationArchived(ctx context.Context, id int64, archived bool) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE most_conversation SET archived = ? WHERE id = ?`, archived, id)
	return err
}

func (s *Store) SetConversationPinned(ctx context.Context, id int64, pinned bool) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE most_conversation SET pinned = ? WHERE id = ?`, pinned, id)
	return err
}

func (s *Store) AddConversationIdentity(ctx context.Context, convID, identityID int64) error {
	if err := s.execMembersChange(ctx, convID, `INSERT INTO most_conversation_identity (conversation_id, identity_id) VALUES (?, ?) ON CONFLICT DO NOTHING`, convID, identityID); err != nil {
		return err
	}
	// The account now knows the identity from a chat (directory.md "Provenance").
	ts := now()
	_, err := s.DB.ExecContext(ctx, `
		INSERT INTO most_identity_source (identity_id, account_id, origin, first_seen, last_seen)
		SELECT ?, account_id, 'chat', ?, ? FROM most_conversation WHERE id = ?
		ON CONFLICT (identity_id, account_id, origin) DO NOTHING`, identityID, ts, ts, convID)
	return err
}

func (s *Store) RemoveConversationIdentity(ctx context.Context, convID, identityID int64) error {
	return s.execMembersChange(ctx, convID, `DELETE FROM most_conversation_identity WHERE conversation_id = ? AND identity_id = ?`, convID, identityID)
}

// RemoveConversationIdentityByNative unlinks an existing participant without creating the identity.
func (s *Store) RemoveConversationIdentityByNative(ctx context.Context, convID int64, network, nativeID string) error {
	return s.execMembersChange(ctx, convID, `DELETE FROM most_conversation_identity WHERE conversation_id = ?
		AND identity_id = (SELECT id FROM most_identity WHERE network = ? AND native_id = ?)`, convID, network, nativeID)
}

func (s *Store) execMembersChange(ctx context.Context, convID int64, q string, args ...any) error {
	res, err := s.DB.ExecContext(ctx, q, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		s.conversationChanged(convID)
	}
	return nil
}

// ConversationIdentities lists the participant identities of a conversation.
func (s *Store) ConversationIdentities(ctx context.Context, convID int64) ([]int64, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT identity_id FROM most_conversation_identity WHERE conversation_id = ?`, convID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (s *Store) MarkConversationRead(ctx context.Context, id int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE most_conversation SET unread_count = 0 WHERE id = ? AND NOT `+unreadStartExists, id)
	return err
}

func (s *Store) SetConversationUnread(ctx context.Context, id int64, unread bool) error {
	if !unread {
		return s.MarkConversationRead(ctx, id)
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE most_conversation SET unread_count = MAX(unread_count, 1) WHERE id = ?`, id)
	return err
}

// conversationSelect yields the legacy participant title and the saved source title. A DM without a
// picture falls back to its contact's picture, and the preview is the latest timeline item.
const conversationSelect = `
	SELECT c.id, c.account_id, coalesce(a.network, ac.network, ''), c.native_id, c.kind,
		CASE WHEN c.title <> '' THEN c.title ELSE COALESCE((
			SELECT group_concat(name, ', ') FROM (
				SELECT i.display_name AS name FROM most_conversation_identity ci
				JOIN most_identity i ON i.id = ci.identity_id
				WHERE ci.conversation_id = c.id AND i.display_name <> '' LIMIT 4)
		), '') END,
		CASE WHEN c.avatar <> '' OR c.kind <> 'dm' THEN c.avatar ELSE COALESCE((
			SELECT i.avatar FROM most_conversation_identity ci
			JOIN most_identity i ON i.id = ci.identity_id
			WHERE ci.conversation_id = c.id AND i.avatar <> '' LIMIT 1), '') END,
		c.last_activity_ts, c.unread_count, c.muted, c.archived, c.pinned, c.thread_kind, c.thread_person_id, c.thread_group_id,
		CASE WHEN p.kind = '` + KindReactionActivity + `' THEN
			COALESCE(NULLIF(TRIM(pi.display_name), ''), 'Someone') || ' ' ||
				COALESCE(CASE WHEN json_valid(p.payload) THEN
					json_extract(p.payload, '$."` + reactionLineField + `"') END, 'reacted to your message')
			ELSE COALESCE(p.summary, '') END,
		COALESCE(p.from_me, 0), CASE WHEN p.kind = '` + KindReactionActivity + `' THEN ''
			ELSE COALESCE(pi.display_name, '') END,
		CASE WHEN c.account_id LIKE 'discord:%' THEN COALESCE((
			SELECT CASE WHEN json_valid(st.content) THEN json_extract(st.content, '$.network.id') || char(31) ||
				COALESCE(json_extract(st.content, '$.network.displayname'), '') END
			FROM most_mx_state st WHERE st.room_id = c.native_id AND st.type = 'm.bridge' AND st.state_key = ''
		), '') ELSE '' END,
		EXISTS (SELECT 1 FROM most_request_chat rc WHERE rc.conversation_id = c.id),
		CASE WHEN p.kind = 'call' AND json_valid(p.payload) THEN json_object(
			'state', COALESCE(json_extract(p.payload, '$."most.call_state"'), ''),
			'direction', COALESCE(json_extract(p.payload, '$."most.call_direction"'), ''),
			'type', COALESCE(json_extract(p.payload, '$."com.beeper.action_message".call_type'), ''),
			'duration', COALESCE(json_extract(p.payload, '$."most.call_duration"'), 0))
			WHEN p.kind = 'call' THEN '{}' ELSE '' END,
		c.title,coalesce(ap.profile_id,''),
		CASE WHEN p.kind = 'event' THEN p.id END,
		CASE WHEN p.kind = 'event' THEN p.ts END,
		CASE WHEN p.kind = 'event' AND json_valid(p.payload)
			THEN COALESCE(json_extract(p.payload, '$.all_day'), 0) ELSE 0 END
	FROM most_conversation c
	LEFT JOIN most_account a ON a.id = c.account_id
	LEFT JOIN most_archive_chat ap ON c.account_id='archive-chat:'||ap.archive_chat_id AND ap.conversation_id=c.id
	LEFT JOIN most_current_archive_conversation ac ON ac.id=ap.archive_chat_id
	LEFT JOIN most_item p ON p.id = CASE WHEN c.kind = 'event' THEN (
		SELECT it.id FROM most_item it WHERE it.conversation_id = c.id AND it.kind = 'event'
			AND it.relation_type = '' AND it.ts = c.last_activity_ts
		ORDER BY it.ts DESC, it.id DESC LIMIT 1)
		WHEN c.native_id LIKE 'tracking/trip/%' THEN (
		SELECT id FROM most_item WHERE conversation_id IN (SELECT tt.conversation_id FROM most_tracking_trip tt WHERE tt.trip_conversation_id = c.id)
			AND relation_type = '' ORDER BY ts DESC, id DESC LIMIT 1) ELSE (
		SELECT activity.id FROM most_item activity WHERE activity.conversation_id = c.id
			AND ((activity.relation_type = '' AND activity.kind <> 'pending') OR (` + visibleReactionActivity + `))
		ORDER BY activity.ts DESC, activity.id DESC LIMIT 1) END
	LEFT JOIN most_identity pi ON pi.id = p.sender_identity_id`

func scanConversation(row interface{ Scan(...any) error }) (*Conversation, error) {
	var c Conversation
	var personID, groupID sql.NullInt64
	var space, call, sourceTitle string
	var eventID, eventStart sql.NullInt64
	var eventAllDay bool
	err := row.Scan(&c.ID, &c.AccountID, &c.Network, &c.NativeID, &c.Kind, &c.Title, &c.Avatar, &c.LastActivityTS,
		&c.UnreadCount, &c.Muted, &c.Archived, &c.Pinned, &c.ThreadKind, &personID, &groupID, &c.Preview, &c.PreviewFromMe, &c.PreviewSender,
		&space, &c.Request, &call, &sourceTitle, &c.ArchiveProfile, &eventID, &eventStart, &eventAllDay)
	if eventID.Valid {
		c.PreviewEvent = &EventPreview{ItemID: eventID.Int64, Start: eventStart.Int64, AllDay: eventAllDay}
	}
	c.ArchiveReadOnly = c.ArchiveProfile != ""
	c.markMessengerTitle(sourceTitle)
	c.Space, c.SpaceName, _ = strings.Cut(space, "\x1f")
	if call != "" {
		c.PreviewCall = callPreviewOf(call, c.PreviewFromMe)
	}
	if groupID.Valid {
		c.ThreadGroupID = &groupID.Int64
	}
	if personID.Valid {
		c.ThreadPersonID = &personID.Int64
	}
	c.GitHubRepo = GitHubRepoOf(&c)
	return &c, err
}

// callPreviewOf reads conversationSelect's call column. A call without a recorded direction is
// outgoing when it is from the user, as the timeline's call rows read it.
func callPreviewOf(raw string, fromMe bool) *CallPreview {
	var v struct {
		State     string  `json:"state"`
		Direction string  `json:"direction"`
		Type      string  `json:"type"`
		Duration  float64 `json:"duration"`
	}
	_ = json.Unmarshal([]byte(raw), &v)
	p := &CallPreview{State: v.State, Direction: v.Direction, Video: v.Type == "video", DurationSec: int(v.Duration)}
	if p.Direction == "" {
		p.Direction = "incoming"
		if fromMe {
			p.Direction = "outgoing"
		}
	}
	return p
}

func (s *Store) GetConversation(ctx context.Context, id int64) (*Conversation, error) {
	c, err := scanConversation(s.DB.QueryRowContext(ctx, conversationSelect+` WHERE c.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return c, err
}

// ListHub returns conversations sorted by last activity, pinned first. Empty conversations are hidden.
func (s *Store) ListHub(ctx context.Context, limit int, includeArchived bool) ([]*Conversation, error) {
	if limit <= 0 {
		limit = 200
	}
	where := ` WHERE c.last_activity_ts > 0 AND c.kind <> 'story_feed' AND NOT EXISTS (SELECT 1 FROM most_request_chat rc WHERE rc.conversation_id = c.id)
		AND NOT EXISTS (SELECT 1 FROM most_tracking_trip tt WHERE tt.conversation_id = c.id)
		AND NOT EXISTS (SELECT 1 FROM most_tracking_folded tf WHERE tf.conversation_id = c.id)`
	if !includeArchived {
		where += ` AND c.archived = 0`
	}
	rows, err := s.DB.QueryContext(ctx, conversationSelect+where+` ORDER BY c.pinned DESC, c.last_activity_ts DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Conversation{}
	for rows.Next() {
		c, err := scanConversation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ---- items ----

type Reaction struct {
	Key    string `json:"key"`
	Count  int    `json:"count"`
	FromMe bool   `json:"from_me"`
	// MyEventID is the user's own reaction event, which removing the reaction redacts.
	MyEventID string `json:"my_event_id,omitempty"`
	// Shortcode names a custom emoji reaction whose key is an image (com.beeper.reaction.shortcode,
	// chat-networks.md "Chat customizations"), for its fallback and accessibility label.
	Shortcode string `json:"shortcode,omitempty"`
}

// ReplyPreview is what a reply quotes: the target's sender and text.
type ReplyPreview struct {
	NativeID   string `json:"native_id"`
	Found      bool   `json:"found"`
	FromMe     bool   `json:"from_me,omitempty"`
	SenderName string `json:"sender_name,omitempty"`
	Summary    string `json:"summary,omitempty"`
	Redacted   bool   `json:"redacted,omitempty"`
}

type Item struct {
	ID                int64           `json:"id"`
	AccountID         string          `json:"account_id"`
	ConversationID    int64           `json:"conversation_id"`
	Kind              string          `json:"kind"`
	NativeID          string          `json:"native_id"`
	EventType         string          `json:"event_type"`
	SenderIdentityID  *int64          `json:"sender_identity_id,omitempty"`
	SenderName        string          `json:"sender_name,omitempty"`
	SenderMXID        string          `json:"-"`
	FromMe            bool            `json:"from_me"`
	TS                int64           `json:"ts"`
	Summary           string          `json:"summary"`
	Payload           json.RawMessage `json:"payload"`
	BlobRef           string          `json:"blob_ref,omitempty"`
	RelatesTo         string          `json:"relates_to,omitempty"`
	RelationType      string          `json:"relation_type,omitempty"`
	SendStatus        string          `json:"send_status,omitempty"`
	SendError         string          `json:"send_error,omitempty"`
	ArchiveReadOnly   bool            `json:"archive_read_only,omitempty"`
	CanRetrySend      bool            `json:"can_retry_send,omitempty"`
	ChatSendProfileID string          `json:"chat_send_profile_id,omitempty"`
	NativeSendAttempt int64           `json:"native_send_attempt,omitempty"`

	// Aggregated from related items when listing a timeline.
	Edited bool `json:"edited,omitempty"`
	// EditCount is how many times the user edited it, for networks that limit edits.
	EditCount         int        `json:"edit_count,omitempty"`
	Redacted          bool       `json:"redacted,omitempty"`
	Reactions         []Reaction `json:"reactions,omitempty"`
	HasDeletedContent bool       `json:"has_deleted_content,omitempty"`
	// Reply is the quoted message when this item replies to one (data-model.md).
	Reply *ReplyPreview `json:"reply,omitempty"`
	// Via marks an item shown in a view that gathers it from its own conversation, such as a
	// tracking chat or a trip (tracking.md "What is in a chat").
	Via *ItemVia `json:"via,omitempty"`
	// Live is set on a live location's start, with its newest point (location-sharing.md).
	Live *LiveLocation `json:"live,omitempty"`
	// MentionsMe marks an incoming message that mentions the user or replies to them
	// (chat-networks.md "Mentions").
	MentionsMe bool `json:"mentions_me,omitempty"`
	// Poll is a poll message's question, options and results (chat-networks.md "Polls").
	Poll *Poll `json:"poll,omitempty"`
}

// ItemVia says where a gathered item comes from.
type ItemVia struct {
	// Label is "from Amazon email", "from UPS text".
	Label string `json:"label"`
	// Authenticated is false for a source that did not pass the authentication gate.
	Authenticated bool `json:"authenticated"`
	// ConversationID is the item's own conversation.
	ConversationID int64 `json:"conversation_id"`
}

// ItemsByNativeIDs returns the stored items with these native IDs, with their relations folded,
// in no particular order.
func (s *Store) ItemsByNativeIDs(ctx context.Context, ids []string) ([]*Item, error) {
	var out []*Item
	for start := 0; start < len(ids); start += 400 {
		batch := ids[start:min(start+400, len(ids))]
		args := make([]any, len(batch))
		for i, id := range batch {
			args[i] = id
		}
		rows, err := s.DB.QueryContext(ctx, `SELECT `+itemCols+itemFrom+` WHERE it.native_id IN (`+placeholders(len(batch))+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			it, err := scanItem(rows)
			if err != nil {
				rows.Close()
				return nil, err
			}
			out = append(out, it)
		}
		rows.Close()
	}
	if len(out) == 0 {
		return out, nil
	}
	return out, s.foldRelations(ctx, out)
}

// KindPending is the item kind of a WhatsApp message that could not be decrypted yet: a silent
// placeholder until ResolvePending turns it into a message (chat-networks.md "WhatsApp messages
// waiting for decryption").
const KindPending = "pending"

// InsertItem stores an item unless one with the same native ID exists. Timeline items (no relation)
// move the conversation's last activity forward; bumpUnread also counts it as unread. A pending
// placeholder does neither.
func (s *Store) InsertItem(ctx context.Context, it *Item, bumpUnread bool) (bool, error) {
	return s.insertItem(ctx, it, bumpUnread, true, nil)
}

// InsertHistoricalItem stores a backward page without changing unread or activity state.
func (s *Store) InsertHistoricalItem(ctx context.Context, it *Item) (bool, error) {
	return s.insertItem(ctx, it, false, false, nil)
}

func (s *Store) insertItem(ctx context.Context, it *Item, bumpUnread, updateActivity bool, reactionActivity *string) (bool, error) {
	if len(it.Payload) == 0 {
		it.Payload = json.RawMessage("{}")
	}
	var sender any
	if it.SenderIdentityID != nil {
		sender = *it.SenderIdentityID
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	if reactionActivity != nil {
		*reactionActivity, err = recordReactionActivity(ctx, tx, it)
		if err != nil {
			return false, err
		}
	}
	res, err := tx.ExecContext(ctx, `
		INSERT INTO most_item (account_id, conversation_id, kind, native_id, event_type, sender_identity_id, from_me, ts,
			summary, payload, blob_ref, relates_to, relation_type, send_status, send_error)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (native_id) DO NOTHING`,
		it.AccountID, it.ConversationID, it.Kind, it.NativeID, it.EventType, sender, it.FromMe, it.TS,
		it.Summary, string(it.Payload), it.BlobRef, it.RelatesTo, it.RelationType, it.SendStatus, it.SendError)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		origin, _ := ctx.Value(deletionOriginKey{}).(deletionOrigin)
		if origin.purge && it.RelationType == "redaction" {
			// Some adapters reuse the revoke's event ID when deleting the same message for me.
			if err = applyMessageDeletion(ctx, tx, it); err != nil {
				return false, err
			}
			if err = tx.Commit(); err != nil {
				return false, err
			}
			return true, nil
		}
		return false, nil
	}
	it.ID, _ = res.LastInsertId()
	if route, ok := ctx.Value(chatSendRouteKey{}).(ChatSendRoute); ok {
		if err = bindChatSend(ctx, tx, it, route); err != nil {
			return false, err
		}
	}
	if err = bindNativeSend(ctx, tx, it); err != nil {
		return false, err
	}
	if err = applyMessageDeletion(ctx, tx, it); err != nil {
		return false, err
	}
	if err = scrubDeletedArrival(ctx, tx, it); err != nil {
		return false, err
	}
	if recipientID := BlastRecipientInContext(ctx); recipientID != 0 {
		if err = bindBlastAttempt(ctx, tx, recipientID, it); err != nil {
			return false, err
		}
	}
	if it.SenderIdentityID != nil {
		role := "from"
		if _, err = tx.ExecContext(ctx, `INSERT INTO most_item_identity (item_id, identity_id, role) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, it.ID, *it.SenderIdentityID, role); err != nil {
			return false, err
		}
	}
	if updateActivity && (it.RelationType == "" || reactionActivity != nil && *reactionActivity != "") &&
		it.Kind != KindPending && it.Kind != KindStory && !it.Redacted {
		if err = bumpConversation(ctx, tx, it.ConversationID, it.TS, it.FromMe, bumpUnread); err != nil {
			return false, err
		}
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	if it.Kind != "message" && it.Kind != "call" && it.Kind != KindPending && it.Kind != KindStory && it.Kind != KindReactionActivity {
		// Email, event and meeting participants decide their thread (views.md).
		s.conversationChanged(it.ConversationID)
	}
	return true, nil
}

// bumpConversation moves a conversation's last activity to a new timeline item; bumpUnread counts an
// incoming one as unread.
func bumpConversation(ctx context.Context, tx *sql.Tx, convID, ts int64, fromMe, bumpUnread bool) error {
	var err error
	if fromMe {
		// Sending from another device means the chat was read there.
		_, err = tx.ExecContext(ctx, `UPDATE most_conversation SET last_activity_ts = MAX(last_activity_ts, ?),
			unread_count = CASE WHEN `+unreadStartExists+` THEN unread_count ELSE 0 END WHERE id = ?`, ts, convID)
	} else {
		unread := 0
		if bumpUnread {
			unread = 1
		}
		_, err = tx.ExecContext(ctx, `UPDATE most_conversation SET last_activity_ts = MAX(last_activity_ts, ?), unread_count = unread_count + ? WHERE id = ?`, ts, unread, convID)
	}
	return err
}

// ResolvePending replaces a pending placeholder with the message it was waiting for, in place: the
// item becomes a message with the new content, and the conversation is bumped as for a new item
// (chat-networks.md "WhatsApp messages waiting for decryption"). It returns the updated item, or nil
// when nativeID is not a pending item.
func (s *Store) ResolvePending(ctx context.Context, nativeID, kind, eventType, summary string, payload json.RawMessage, blobRef string, bumpUnread bool) (*Item, error) {
	if len(payload) == 0 {
		payload = json.RawMessage("{}")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	var convID, ts int64
	var fromMe bool
	err = tx.QueryRowContext(ctx, `UPDATE most_item SET kind = ?, event_type = ?, summary = ?, payload = ?, blob_ref = ?
		WHERE native_id = ? AND kind = ? AND relation_type = '' RETURNING conversation_id, ts, from_me`,
		kind, eventType, summary, string(payload), blobRef, nativeID, KindPending).Scan(&convID, &ts, &fromMe)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	resolved := &Item{NativeID: nativeID, ConversationID: convID, Kind: kind}
	if err = scrubDeletedArrival(ctx, tx, resolved); err != nil {
		return nil, err
	}
	if kind != KindStory && !resolved.Redacted {
		if err = bumpConversation(ctx, tx, convID, ts, fromMe, bumpUnread); err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	if resolved.Redacted {
		return resolved, nil
	}
	return s.ItemByNativeID(ctx, nativeID)
}

const itemBaseCols = `it.id, it.account_id, it.conversation_id, it.kind, it.native_id, it.event_type, it.sender_identity_id,
	COALESCE(si.display_name, ''), COALESCE(si.mxid, ''), it.from_me, it.ts, it.summary, it.payload, it.blob_ref,
	it.relates_to, it.relation_type, it.send_status, it.send_error`

const itemCols = itemBaseCols + `, COALESCE((SELECT cs.profile_id FROM most_chat_send cs WHERE cs.item_id = it.id), (SELECT ns.profile_id FROM most_native_send ns WHERE ns.item_id = it.id), ''),
	COALESCE((SELECT ns.attempt FROM most_native_send ns WHERE ns.item_id = it.id), 0)`

const itemFrom = ` FROM most_item it LEFT JOIN most_identity si ON si.id = it.sender_identity_id`

func scanItem(row interface{ Scan(...any) error }) (*Item, error) {
	var it Item
	var sender sql.NullInt64
	var payload string
	err := row.Scan(&it.ID, &it.AccountID, &it.ConversationID, &it.Kind, &it.NativeID, &it.EventType, &sender,
		&it.SenderName, &it.SenderMXID, &it.FromMe, &it.TS, &it.Summary, &payload, &it.BlobRef,
		&it.RelatesTo, &it.RelationType, &it.SendStatus, &it.SendError, &it.ChatSendProfileID, &it.NativeSendAttempt)
	it.CanRetrySend = it.SendStatus == "failed" && it.ChatSendProfileID != ""
	if sender.Valid {
		it.SenderIdentityID = &sender.Int64
	}
	it.Payload = json.RawMessage(payload)
	if strings.HasPrefix(it.AccountID, "archive-chat:") {
		it.ArchiveReadOnly = true
		var archived struct {
			Sender string `json:"archive_sender"`
		}
		if json.Unmarshal(it.Payload, &archived) == nil {
			it.SenderName = archived.Sender
		}
	}
	if it.RelationType == "" {
		it.Live = LiveOf(it.Payload, it.TS)
	}
	it.MentionsMe = itemMentionsOwner(&it)
	if it.RelationType == "" {
		it.Poll = PollOf(it.Payload)
	}
	return &it, err
}

func (s *Store) ItemByNativeID(ctx context.Context, nativeID string) (*Item, error) {
	it, err := scanItem(s.DB.QueryRowContext(ctx, `SELECT `+itemCols+itemFrom+` WHERE it.native_id = ?`, nativeID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return it, err
}

// statusRank orders the statuses that only move forward: sent, delivered, read.
func statusRank(expr string) string {
	return `(CASE ` + expr + ` WHEN 'sent' THEN 1 WHEN 'delivered' THEN 2 WHEN 'read' THEN 3 ELSE 0 END)`
}

// DeleteItemForMe removes a message from this device with its edits, reactions and redactions, and
// the redactions of those reactions (chat-networks.md "Chat actions").
func (s *Store) DeleteItemForMe(ctx context.Context, nativeID string) error {
	_, err := s.DB.ExecContext(ctx, deleteLocalMessage, nativeID)
	return err
}

const deleteLocalMessage = `DELETE FROM most_item WHERE native_id = ?1
	OR relates_to = ?1
	OR relates_to IN (SELECT native_id FROM most_item WHERE relates_to = ?1)`

// MarkOwnMessagesRead marks the user's messages up to upToTS as read by the other side. It returns
// the newest message it changed, or "" when none changed.
func (s *Store) MarkOwnMessagesRead(ctx context.Context, convID, upToTS int64) (string, error) {
	rows, err := s.DB.QueryContext(ctx, `
		UPDATE most_item SET send_status = 'read', send_error = ''
		WHERE conversation_id = ? AND from_me = 1 AND relation_type = '' AND ts <= ?
			AND send_status IN ('', 'sent', 'delivered')
		RETURNING native_id, ts`, convID, upToTS)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var newest string
	var newestTS int64 = -1
	for rows.Next() {
		var nativeID string
		var ts int64
		if err = rows.Scan(&nativeID, &ts); err != nil {
			return "", err
		}
		if ts > newestTS {
			newest, newestTS = nativeID, ts
		}
	}
	return newest, rows.Err()
}

// LatestIncomingItem returns the newest message of a conversation that someone else sent, and its
// time in milliseconds: what a read receipt points at. nativeID is "" when there is none.
func (s *Store) LatestIncomingItem(ctx context.Context, convID int64) (nativeID string, ts int64, err error) {
	err = s.DB.QueryRowContext(ctx, `SELECT native_id, ts FROM most_item WHERE conversation_id = ? AND relation_type = '' AND kind <> 'pending' AND from_me = 0 ORDER BY ts DESC, id DESC LIMIT 1`, convID).Scan(&nativeID, &ts)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, nil
	}
	return nativeID, ts, err
}

// RefreshCardSummaries recomputes the summary of every stored message whose payload holds a Meta
// card's text (chat-networks.md "Facebook Marketplace"), with summarize. It returns how many changed.
func (s *Store) RefreshCardSummaries(ctx context.Context, summarize func(eventType string, payload []byte) (string, bool)) (int, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, event_type, payload, summary FROM most_item
		WHERE relation_type = '' AND (CAST(payload AS TEXT) LIKE '%com.beeper.meta.full_post_title%'
			OR CAST(payload AS TEXT) LIKE '%com.beeper.meta.caption_body_text%')`)
	if err != nil {
		return 0, err
	}
	type fix struct {
		id      int64
		summary string
	}
	var fixes []fix
	for rows.Next() {
		var id int64
		var evtType, summary string
		var payload []byte
		if err = rows.Scan(&id, &evtType, &payload, &summary); err != nil {
			rows.Close()
			return 0, err
		}
		if next, ok := summarize(evtType, payload); ok && next != "" && next != summary {
			fixes = append(fixes, fix{id, next})
		}
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return 0, err
	}
	for _, f := range fixes {
		if _, err = s.DB.ExecContext(ctx, `UPDATE most_item SET summary = ? WHERE id = ?`, f.summary, f.id); err != nil {
			return 0, err
		}
	}
	return len(fixes), nil
}

// RefreshPlaceholders gives every stored WhatsApp placeholder (chat-networks.md "WhatsApp messages
// waiting for decryption") the kind and text mapItem computes from its content. Unread counts are left
// as they are. It returns how many changed.
func (s *Store) RefreshPlaceholders(ctx context.Context, mapItem func(eventType string, payload []byte) (kind, summary string, ok bool)) (int, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, event_type, payload, kind, summary FROM most_item
		WHERE relation_type = '' AND kind = 'message' AND CAST(payload AS TEXT) LIKE '%fi.mau.whatsapp.undecryptable%'`)
	if err != nil {
		return 0, err
	}
	type fix struct {
		id            int64
		kind, summary string
	}
	var fixes []fix
	for rows.Next() {
		var id int64
		var evtType, kind, summary string
		var payload []byte
		if err = rows.Scan(&id, &evtType, &payload, &kind, &summary); err != nil {
			rows.Close()
			return 0, err
		}
		if nextKind, next, ok := mapItem(evtType, payload); ok && next != "" && (next != summary || nextKind != kind) {
			fixes = append(fixes, fix{id, nextKind, next})
		}
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return 0, err
	}
	for _, f := range fixes {
		if _, err = s.DB.ExecContext(ctx, `UPDATE most_item SET kind = ?, summary = ? WHERE id = ?`, f.kind, f.summary, f.id); err != nil {
			return 0, err
		}
	}
	return len(fixes), nil
}

// IncomingFrom counts the messages from others in a conversation from the item (ts, id) on, that item
// included (Mark unread from a message).
func (s *Store) IncomingFrom(ctx context.Context, convID, ts, id int64) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_item WHERE conversation_id = ? AND relation_type = ''
		AND kind <> 'pending' AND from_me = 0 AND (ts > ? OR (ts = ? AND id >= ?))`, convID, ts, ts, id).Scan(&n)
	return n, err
}

// OldestItemTS is the time of a conversation's oldest message, or 0 when it has none.
func (s *Store) OldestItemTS(ctx context.Context, convID int64) (int64, error) {
	var ts sql.NullInt64
	err := s.DB.QueryRowContext(ctx, `SELECT MIN(ts) FROM most_item WHERE conversation_id = ? AND relation_type = ''`, convID).Scan(&ts)
	return ts.Int64, err
}

// ListItems returns a page of a conversation's timeline, oldest first, ending before beforeTS (0 = newest).
// Edits, reactions and redactions are folded into the items they relate to.
func (s *Store) ListItems(ctx context.Context, convID int64, beforeTS int64, limit int) ([]*Item, error) {
	if limit <= 0 {
		limit = 50
	}
	if beforeTS <= 0 {
		beforeTS = 1<<62 - 1
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT `+itemCols+itemFrom+`
		WHERE it.conversation_id = ? AND it.relation_type = '' AND it.ts < ? AND `+EventSurfacedSQL+`
		AND NOT EXISTS (SELECT 1 FROM most_conversation c WHERE c.id = it.conversation_id AND c.kind = 'story_feed')
		ORDER BY it.ts DESC, it.id DESC LIMIT ?`, convID, beforeTS, now(), limit)
	if err != nil {
		return nil, err
	}
	var items []*Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		items = append(items, it)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	// Reverse into chronological order.
	for i, j := 0, len(items)-1; i < j; i, j = i+1, j-1 {
		items[i], items[j] = items[j], items[i]
	}
	if len(items) == 0 {
		return []*Item{}, nil
	}
	if err = s.foldRelations(ctx, items); err != nil {
		return nil, err
	}
	return items, nil
}

// RecentStickerItems lists stickers and GIFs stored on this device since sinceTS, newest first, one
// per file (chat-networks.md "Sending media").
func (s *Store) RecentStickerItems(ctx context.Context, limit int, sinceTS int64) ([]*Item, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+itemCols+itemFrom+`
		WHERE it.id IN (
			SELECT MAX(x.id) FROM most_item x
			WHERE x.blob_ref <> '' AND x.relation_type = '' AND x.ts >= ?
				AND (x.event_type = 'm.sticker' OR (x.event_type = 'm.room.message' AND (
					CAST(x.payload AS TEXT) LIKE '%"fi.mau.gif":true%'
					OR CAST(x.payload AS TEXT) LIKE '%"fi.mau.loop":true%'
					OR CAST(x.payload AS TEXT) LIKE '%"fi.mau.autoplay":true%'
					OR CAST(x.payload AS TEXT) LIKE '%"mimetype":"image/gif"%')))
				AND NOT EXISTS (SELECT 1 FROM most_item d WHERE d.relates_to = x.native_id AND d.relation_type = 'redaction')
			GROUP BY x.blob_ref)
		ORDER BY it.ts DESC LIMIT ?`, sinceTS, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []*Item{}
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

func (s *Store) foldRelations(ctx context.Context, items []*Item) error {
	byNative := make(map[string]*Item, len(items))
	args := make([]any, 0, len(items))
	for _, it := range items {
		byNative[it.NativeID] = it
		args = append(args, it.NativeID)
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(args)), ",")
	rows, err := s.queryer().QueryContext(ctx, `
		SELECT r.relates_to, r.relation_type, r.summary, r.from_me, r.native_id,
			EXISTS (SELECT 1 FROM most_item x WHERE x.relates_to <> '' AND x.relates_to = r.native_id AND x.relation_type = 'redaction'
				AND x.send_status <> 'failed'),
			r.relation_type = 'edit' AND json_valid(CAST(r.payload AS TEXT))
				AND COALESCE(json_extract(CAST(r.payload AS TEXT), '$."com.beeper.dont_render_edited"'), 0) = 1,
			CASE WHEN r.relation_type = 'live' THEN CAST(r.payload AS TEXT) ELSE '' END,
			r.conversation_id, r.send_status,
			CASE WHEN r.relation_type IN ('edit', 'vote') OR (r.relation_type = 'reaction' AND r.summary LIKE 'mxc://%')
				THEN CAST(r.payload AS TEXT) ELSE '' END,
			COALESCE(r.sender_identity_id, 0),
			CASE WHEN r.relation_type = 'redaction' THEN EXISTS (SELECT 1 FROM most_deleted_content k
				WHERE k.item_id = (SELECT id FROM most_item target WHERE target.native_id = r.relates_to)) ELSE 0 END
		FROM most_item r WHERE r.relates_to <> '' AND r.relates_to IN (`+placeholders+`) AND r.send_status <> 'failed' ORDER BY r.ts, r.id`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	lastOwnEdit := map[string]string{}
	tallies := map[*Item]*pollTally{}
	for rows.Next() {
		var target, relType, summary, nativeID string
		var fromMe, redacted, quiet, hasDeletedContent bool
		var livePayload, status, relPayload string
		var convID, senderIdentity int64
		if err = rows.Scan(&target, &relType, &summary, &fromMe, &nativeID, &redacted, &quiet, &livePayload, &convID, &status,
			&relPayload, &senderIdentity, &hasDeletedContent); err != nil {
			return err
		}
		it := byNative[target]
		if it == nil || it.ConversationID != convID {
			continue
		}
		switch relType {
		case RelationLive:
			var u LiveLocation
			if it.Live != nil && json.Unmarshal([]byte(livePayload), &u) == nil {
				it.Live.mergeLive(&u)
			}
		case "edit":
			// An edit marked com.beeper.dont_render_edited replaces the content without showing
			// "edited" (chat-networks.md "Message features"). A poll's edit is the network's
			// newer snapshot of its options, not an edit by its author (chat-networks.md "Polls").
			if !redacted {
				if it.Poll != nil {
					p, results := PollOf([]byte(relPayload)), PollResultsOf([]byte(relPayload))
					if p != nil {
						closed := it.Poll.Closed
						it.Poll.Question, it.Poll.Options, it.Poll.Undisclosed, it.Poll.Voters = p.Question, p.Options, p.Undisclosed, p.Voters
						it.Poll.Closed = closed || p.Closed
						if p.MaxSelections > 0 {
							it.Poll.MaxSelections = p.MaxSelections
						}
					} else if results != nil {
						// Results alone keep the poll's text and summary.
						it.Poll.applyResults(results)
						summary = it.Summary
					}
					quiet = quiet || p != nil || results != nil
				}
				it.Summary = summary
				it.Edited = it.Edited || !quiet
				// A network that echoes the user's edit back stores it twice, with the same text.
				if fromMe && lastOwnEdit[target] != summary {
					it.EditCount++
					lastOwnEdit[target] = summary
				}
			}
		case RelationVote:
			if redacted || it.Poll == nil {
				continue
			}
			answers, ok := PollAnswers([]byte(relPayload))
			if !ok {
				continue
			}
			voter := "me"
			if !fromMe {
				voter = nativeID
				if senderIdentity != 0 {
					voter = strconv.FormatInt(senderIdentity, 10)
				}
			}
			if tallies[it] == nil {
				tallies[it] = &pollTally{}
			}
			tallies[it].add(voter, fromMe, answers)
		case RelationPollEnd:
			if !redacted && it.Poll != nil {
				it.Poll.Closed = true
			}
		case "redaction":
			if status == "" || status == "sent" || status == "delivered" || status == "read" {
				it.Redacted = true
				it.HasDeletedContent = hasDeletedContent
			}
		case "reaction":
			if redacted {
				continue
			}
			found := false
			for i := range it.Reactions {
				if it.Reactions[i].Key == summary {
					if fromMe && it.Reactions[i].FromMe {
						// The user reacted twice with one emoji (an echo from another device).
						found = true
						break
					}
					it.Reactions[i].Count++
					if fromMe {
						it.Reactions[i].FromMe, it.Reactions[i].MyEventID = true, nativeID
					}
					found = true
					break
				}
			}
			if !found {
				r := Reaction{Key: summary, Count: 1, FromMe: fromMe, Shortcode: reactionShortcode(relPayload)}
				if fromMe {
					r.MyEventID = nativeID
				}
				it.Reactions = append(it.Reactions, r)
			}
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for it, tally := range tallies {
		tally.apply(it.Poll)
	}
	for _, it := range items {
		if it.Redacted {
			it.Summary, it.Payload, it.BlobRef, it.Live, it.Poll = "", json.RawMessage("{}"), "", nil, nil
		} else if isWhatsAppMetadataNotice(it) {
			it.Summary = "WhatsApp message unavailable"
		}
	}
	return s.fillReplies(ctx, items)
}

// replyTarget reads the event a message replies to from its Matrix content.
func replyTarget(payload json.RawMessage) string {
	var c struct {
		RelatesTo *struct {
			InReplyTo *struct {
				EventID string `json:"event_id"`
			} `json:"m.in_reply_to"`
		} `json:"m.relates_to"`
	}
	if len(payload) == 0 || json.Unmarshal(payload, &c) != nil || c.RelatesTo == nil || c.RelatesTo.InReplyTo == nil {
		return ""
	}
	return c.RelatesTo.InReplyTo.EventID
}

// fillReplies attaches the quoted message to every reply, from the store (edits and deletes of the
// quoted message applied).
func (s *Store) fillReplies(ctx context.Context, items []*Item) error {
	var targets []*Item
	for _, it := range items {
		if it.Kind != "message" || it.Redacted {
			continue
		}
		if target := replyTarget(it.Payload); target != "" {
			it.Reply = &ReplyPreview{NativeID: target}
			targets = append(targets, it)
		}
	}
	for _, it := range targets {
		target := it.Reply.NativeID
		var fromMe, redacted bool
		var sender, summary string
		err := s.queryer().QueryRowContext(ctx, `
			SELECT q.from_me, COALESCE(si.display_name, ''),
				COALESCE((SELECT e.summary FROM most_item e WHERE e.relates_to = q.native_id AND e.relation_type = 'edit'
					AND e.send_status <> 'failed' ORDER BY e.ts DESC, e.id DESC LIMIT 1), q.summary),
				EXISTS (SELECT 1 FROM most_item d WHERE d.relates_to = q.native_id AND d.relation_type = 'redaction'
					AND d.send_status <> 'failed')
			FROM most_item q LEFT JOIN most_identity si ON si.id = q.sender_identity_id
			WHERE q.native_id = ?`, target).Scan(&fromMe, &sender, &summary, &redacted)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		} else if err != nil {
			return err
		}
		it.Reply = &ReplyPreview{NativeID: target, Found: true, FromMe: fromMe, SenderName: sender, Summary: summary, Redacted: redacted}
		if redacted {
			it.Reply.Summary = ""
		}
	}
	return nil
}

// ---- search ----

type SearchHit struct {
	Kind    string `json:"kind"`
	Ref     int64  `json:"ref"`
	Text    string `json:"text"`
	Snippet string `json:"snippet"`
}

// Search runs a full-text query over item summaries and person names.
func (s *Store) Search(ctx context.Context, query string, limit int) ([]*SearchHit, error) {
	if limit <= 0 {
		limit = 50
	}
	terms := strings.Fields(query)
	if len(terms) == 0 {
		return []*SearchHit{}, nil
	}
	for i, t := range terms {
		terms[i] = `"` + strings.ReplaceAll(t, `"`, `""`) + `"*`
	}
	q := `SELECT kind, ref, text, snippet(most_fts, 0, '[', ']', '…', 12) FROM most_fts
		WHERE most_fts MATCH ? ORDER BY rank LIMIT ?`
	if !s.fts5 {
		for i, t := range terms {
			terms[i] = strings.TrimSuffix(t, `"*`) + `*"`
		}
		q = `SELECT kind, ref, text, snippet(most_fts, '[', ']', '…', 0, 12) FROM most_fts
		WHERE most_fts MATCH ? ORDER BY rowid DESC LIMIT ?`
	}
	rows, err := s.DB.QueryContext(ctx, q, strings.Join(terms, " "), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*SearchHit{}
	for rows.Next() {
		var h SearchHit
		if err = rows.Scan(&h.Kind, &h.Ref, &h.Text, &h.Snippet); err != nil {
			return nil, err
		}
		out = append(out, &h)
	}
	return out, rows.Err()
}

// SearchAnyWord is Search with any of the words matching instead of all of them, for tools that
// broaden a search that found nothing.
func (s *Store) SearchAnyWord(ctx context.Context, words []string, limit int) ([]*SearchHit, error) {
	if len(words) == 0 {
		return []*SearchHit{}, nil
	}
	var hits []*SearchHit
	seen := map[string]bool{}
	for _, w := range words {
		hs, err := s.Search(ctx, w, limit)
		if err != nil {
			return nil, err
		}
		for _, h := range hs {
			k := h.Kind + ":" + fmt.Sprint(h.Ref)
			if !seen[k] && len(hits) < limit {
				seen[k] = true
				hits = append(hits, h)
			}
		}
	}
	return hits, nil
}

// GetItem returns one item by its row ID.
func (s *Store) GetItem(ctx context.Context, id int64) (*Item, error) {
	it, err := scanItem(s.DB.QueryRowContext(ctx, `SELECT `+itemCols+itemFrom+` WHERE it.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return it, err
}

// ---- Matrix room state (localmx bookkeeping) ----

type StateEvent struct {
	RoomID   string
	Type     string
	StateKey string
	Sender   string
	Content  json.RawMessage
	TS       int64
}

func (s *Store) PutState(ctx context.Context, st *StateEvent) error {
	_, err := s.DB.ExecContext(ctx, `
		INSERT INTO most_mx_state (room_id, type, state_key, sender, content, ts) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (room_id, type, state_key) DO UPDATE SET sender = excluded.sender, content = excluded.content, ts = excluded.ts`,
		st.RoomID, st.Type, st.StateKey, st.Sender, string(st.Content), st.TS)
	return err
}

func (s *Store) GetState(ctx context.Context, roomID, typ, stateKey string) (*StateEvent, error) {
	st := StateEvent{RoomID: roomID, Type: typ, StateKey: stateKey}
	var content string
	err := s.DB.QueryRowContext(ctx, `SELECT sender, content, ts FROM most_mx_state WHERE room_id = ? AND type = ? AND state_key = ?`,
		roomID, typ, stateKey).Scan(&st.Sender, &content, &st.TS)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	st.Content = json.RawMessage(content)
	return &st, err
}

func (s *Store) StatesOfType(ctx context.Context, roomID, typ string) ([]*StateEvent, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT state_key, sender, content, ts FROM most_mx_state WHERE room_id = ? AND type = ?`, roomID, typ)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*StateEvent
	for rows.Next() {
		st := StateEvent{RoomID: roomID, Type: typ}
		var content string
		if err = rows.Scan(&st.StateKey, &st.Sender, &content, &st.TS); err != nil {
			return nil, err
		}
		st.Content = json.RawMessage(content)
		out = append(out, &st)
	}
	return out, rows.Err()
}

// RoomsWithMember lists rooms where stateKey has a member event, used to refresh per-room profiles.
func (s *Store) RoomsWithMember(ctx context.Context, userID string) ([]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT room_id FROM most_mx_state WHERE type = 'm.room.member' AND state_key = ?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var r string
		if err = rows.Scan(&r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// reactionShortcode reads the shortcode a bridge put on an image reaction, or "".
func reactionShortcode(payload string) string {
	if payload == "" {
		return ""
	}
	var v struct {
		Shortcode string `json:"com.beeper.reaction.shortcode"`
	}
	if json.Unmarshal([]byte(payload), &v) != nil {
		return ""
	}
	return strings.TrimSpace(v.Shortcode)
}
