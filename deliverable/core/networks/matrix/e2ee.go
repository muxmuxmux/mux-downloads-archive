//go:build goolm

package matrix

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/crypto"
	"maunium.net/go/mautrix/crypto/backup"
	"maunium.net/go/mautrix/crypto/cryptohelper"
	"maunium.net/go/mautrix/crypto/ssss"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

// Errors of the recovery key (matrix.md "Verification and key backup").
var (
	ErrNoSecretStorage  = errors.New("this account has no secure backup to verify with; set it up in another Matrix app first")
	ErrWrongRecoveryKey = errors.New("that recovery key doesn't match this account")
)

// Bounds of the key bookkeeping (matrix.md "Messages waiting for their key").
const (
	// requestTTL is how long a session counts as already looked for; after it, a new event of the
	// session looks again.
	requestTTL = 10 * time.Minute
	// waitingTTL drops an edit or reaction whose key never came.
	waitingTTL = time.Hour
	// maxWaitingPerSession and maxWaitingSessions cap the edits and reactions held in memory.
	maxWaitingPerSession = 50
	maxWaitingSessions   = 500
)

// defaultRetryDelays are the waits before a key that arrived finds its message again, when the
// placeholder or edit was not stored yet the first time.
var defaultRetryDelays = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}

// waitingEvent is an encrypted edit or reaction held until its key arrives.
type waitingEvent struct {
	evt   *event.Event
	since time.Time
}

// e2eeState is the client's bookkeeping around the crypto machine.
type e2eeState struct {
	mu sync.Mutex
	// requested marks sessions whose key is being looked for in this run, with when the search began.
	requested map[id.SessionID]time.Time
	// retrying marks sessions whose waiting messages are being retried right now.
	retrying map[id.SessionID]bool
	// waiting holds encrypted edits and reactions until their key arrives.
	waiting map[id.SessionID][]waitingEvent
	// retryDelays are the waits between retries of a pending session that found nothing.
	retryDelays []time.Duration
	// now is the clock (tests replace it).
	now func() time.Time
	// spaces marks rooms that are spaces.
	spaces map[id.RoomID]bool
	// backupKey and backupVersion read the key backup once the recovery key unlocked it.
	backupKey     *backup.MegolmBackupKey
	backupVersion id.KeyBackupVersion
	// restoring is set while a whole backup is imported, so each key does not retry on its own.
	restoring atomic.Bool
}

func (s *e2eeState) init() {
	s.requested = map[id.SessionID]time.Time{}
	s.retrying = map[id.SessionID]bool{}
	s.waiting = map[id.SessionID][]waitingEvent{}
	s.spaces = map[id.RoomID]bool{}
	s.retryDelays = defaultRetryDelays
	s.now = time.Now
}

// request marks a session as looked for and reports whether this is the first look within
// requestTTL.
func (s *e2eeState) request(session id.SessionID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if at, ok := s.requested[session]; ok && now.Sub(at) < requestTTL {
		return false
	}
	for sess, at := range s.requested {
		if now.Sub(at) >= requestTTL {
			delete(s.requested, sess)
		}
	}
	s.requested[session] = now
	return true
}

// forget stops looking for a session's key, so a later event of it looks again.
func (s *e2eeState) forget(session id.SessionID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.requested, session)
}

// later holds an edit or reaction until its key arrives, dropping expired ones and keeping within
// the caps.
func (s *e2eeState) later(session id.SessionID, evt *event.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for sess, evts := range s.waiting {
		kept := evts[:0]
		for _, w := range evts {
			if now.Sub(w.since) < waitingTTL {
				kept = append(kept, w)
			}
		}
		if len(kept) == 0 {
			delete(s.waiting, sess)
		} else {
			s.waiting[sess] = kept
		}
	}
	evts := s.waiting[session]
	if evts == nil && len(s.waiting) >= maxWaitingSessions {
		// Make room by dropping the session that has waited longest.
		var oldest id.SessionID
		var oldestAt time.Time
		for sess, ws := range s.waiting {
			if oldest == "" || ws[0].since.Before(oldestAt) {
				oldest, oldestAt = sess, ws[0].since
			}
		}
		delete(s.waiting, oldest)
	}
	if len(evts) >= maxWaitingPerSession {
		evts = evts[1:]
	}
	s.waiting[session] = append(evts, waitingEvent{evt: evt, since: now})
}

func (s *e2eeState) takeWaiting(session id.SessionID) []*event.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	ws := s.waiting[session]
	delete(s.waiting, session)
	evts := make([]*event.Event, 0, len(ws))
	for _, w := range ws {
		evts = append(evts, w.evt)
	}
	return evts
}

// retryPending runs pass, which retries what waited for a session that just got its key and
// reports how much it found. A pending session whose messages were not stored yet (the key raced
// them) is tried again after each of the retry delays until something is found. Afterwards the
// session is no longer looked for. Only one retry of a session runs at a time.
func (s *e2eeState) retryPending(ctx context.Context, session id.SessionID, pass func() int) {
	s.mu.Lock()
	if s.retrying[session] {
		s.mu.Unlock()
		return
	}
	s.retrying[session] = true
	_, pending := s.requested[session]
	delays := s.retryDelays
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.retrying, session)
		delete(s.requested, session)
		s.mu.Unlock()
	}()
	if pass() > 0 || !pending {
		return
	}
	for _, d := range delays {
		select {
		case <-ctx.Done():
			return
		case <-time.After(d):
		}
		if pass() > 0 {
			return
		}
	}
}

func (s *e2eeState) markSpace(room id.RoomID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.spaces[room] = true
}

func (s *e2eeState) isSpace(room id.RoomID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.spaces[room]
}

func (s *e2eeState) backup() (*backup.MegolmBackupKey, id.KeyBackupVersion) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.backupKey, s.backupVersion
}

func (s *e2eeState) setBackup(key *backup.MegolmBackupKey, version id.KeyBackupVersion) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.backupKey, s.backupVersion = key, version
}

// cryptoAccountID keys this login's crypto account in the shared crypto tables: one per Matrix ID
// and device.
func cryptoAccountID(userID id.UserID, deviceID id.DeviceID) string {
	return "most-matrix/" + string(userID) + "/" + string(deviceID)
}

// machine is the client's crypto machine, or nil before ensureCrypto.
func (c *MatrixClient) machine() *crypto.OlmMachine {
	c.cryptoMu.Lock()
	defer c.cryptoMu.Unlock()
	if c.helper == nil {
		return nil
	}
	return c.helper.Machine()
}

// ensureCrypto sets up end-to-end encryption once per client: the crypto and state stores in the
// core's database, this device's keys on the server, and encryption of everything sent to an
// encrypted room (matrix.md "End-to-end encryption").
func (c *MatrixClient) ensureCrypto(ctx context.Context) error {
	c.cryptoMu.Lock()
	defer c.cryptoMu.Unlock()
	if c.helper != nil {
		return nil
	}
	if c.mc.PickleKey == nil {
		return errors.New("no key for the encryption store")
	}
	pickle, err := c.mc.PickleKey()
	if err != nil {
		return fmt.Errorf("couldn't read the encryption store's key: %w", err)
	}
	cli := c.cli
	cli.Syncer = mautrix.NewDefaultSyncer()
	helper, err := cryptohelper.NewCryptoHelper(cli, pickle, c.mc.br.DB.Database)
	if err != nil {
		return err
	}
	helper.DBAccountID = cryptoAccountID(cli.UserID, cli.DeviceID)
	if err = helper.Init(ctx); err != nil {
		cli.StateStore = nil
		return fmt.Errorf("couldn't set up encryption: %w", err)
	}
	mach := helper.Machine()
	mach.SessionReceived = c.sessionReceived
	cli.Crypto = helper
	c.helper = helper
	if raw, err := mach.CryptoStore.GetSecret(ctx, id.SecretMegolmBackupV1); err == nil && raw != "" {
		if key, err := backupKeyFromSecret(raw); err == nil {
			c.mu.Lock()
			version := c.meta().BackupVersion
			c.mu.Unlock()
			c.e2ee.setBackup(key, version)
		}
	}
	return nil
}

// stopCrypto drops the crypto machine when the client stops.
func (c *MatrixClient) stopCrypto() {
	c.cryptoMu.Lock()
	defer c.cryptoMu.Unlock()
	if c.helper != nil {
		c.helper.Machine().Destroy()
		c.helper = nil
		c.cli.Crypto = nil
	}
}

func backupKeyFromSecret(raw string) (*backup.MegolmBackupKey, error) {
	data, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(raw, "="))
	if err != nil {
		return nil, err
	}
	return backup.MegolmBackupKeyFromBytes(data)
}

// decrypt decrypts a Megolm event.
func (c *MatrixClient) decrypt(ctx context.Context, evt *event.Event) (*event.Event, error) {
	mach := c.machine()
	if mach == nil {
		return nil, errors.New("encryption is not set up")
	}
	parse(evt)
	dec, err := mach.DecryptMegolmEvent(ctx, evt)
	if err != nil {
		return nil, err
	}
	dec.RoomID = evt.RoomID
	dec.Type.Class = event.MessageEventType
	parse(dec)
	return dec, nil
}

// prepareSend makes sure an encrypted room can be sent to: encryption is set up and the room's full
// member list is known, so every member's devices get the room key. It reports whether the room is
// encrypted.
func (c *MatrixClient) prepareSend(ctx context.Context, roomID id.RoomID) (bool, error) {
	if err := c.ensureCrypto(ctx); err != nil {
		return false, err
	}
	encrypted, err := c.cli.StateStore.IsEncrypted(ctx, roomID)
	if err != nil || !encrypted {
		return false, err
	}
	c.membersMu.Lock()
	fetched := c.members[roomID]
	c.membersMu.Unlock()
	if !fetched {
		if _, err = c.cli.Members(ctx, roomID); err != nil {
			return true, fmt.Errorf("couldn't read the room's members: %w", err)
		}
		c.membersMu.Lock()
		c.members[roomID] = true
		c.membersMu.Unlock()
	}
	return true, nil
}

// findKey looks for a missing room key once per session: in the key backup when it is unlocked,
// else from the user's other devices and the sender after a short wait. The session counts as
// looked for until its key arrives, the request fails or requestTTL passes.
func (c *MatrixClient) findKey(evt *event.Event) {
	enc, _ := evt.Content.Parsed.(*event.EncryptedEventContent)
	mach := c.machine()
	if enc == nil || mach == nil {
		return
	}
	if !c.e2ee.request(enc.SessionID) {
		return
	}
	roomID, sender, deviceID := evt.RoomID, evt.Sender, enc.DeviceID
	go func() {
		ctx, cancel := context.WithTimeout(c.log.WithContext(context.Background()), time.Minute)
		defer cancel()
		if sess, err := mach.CryptoStore.GetGroupSession(ctx, roomID, enc.SessionID); err == nil && sess != nil {
			// The key arrived between the failed decryption and this search, before the session was
			// pending: its own retry found nothing, so retry now.
			c.retrySession(ctx, roomID, enc.SessionID)
			return
		}
		if c.fromBackup(ctx, roomID, enc.SessionID) {
			return
		}
		if mach.WaitForSession(ctx, roomID, enc.SenderKey, enc.SessionID, c.mc.KeyWait) {
			return
		}
		if deviceID == "" {
			deviceID = "*"
		}
		err := mach.SendRoomKeyRequest(ctx, roomID, enc.SenderKey, enc.SessionID, "", map[id.UserID][]id.DeviceID{
			sender: {deviceID}, c.ownID(): {"*"},
		})
		if err != nil {
			c.e2ee.forget(enc.SessionID)
			c.log.Warn().Err(err).Str("session_id", enc.SessionID.String()).Msg("Failed to request a room key")
		}
	}()
}

// fromBackup imports one session from the key backup, if the backup is unlocked and holds it.
func (c *MatrixClient) fromBackup(ctx context.Context, roomID id.RoomID, session id.SessionID) bool {
	key, version := c.e2ee.backup()
	mach := c.machine()
	if key == nil || version == "" || mach == nil {
		return false
	}
	data, err := c.cli.GetKeyBackupForRoomAndSession(ctx, version, roomID, session)
	if err != nil || data == nil {
		return false
	}
	sess, err := data.SessionData.Decrypt(key)
	if err != nil {
		c.log.Warn().Err(err).Msg("Failed to decrypt a key from the backup")
		return false
	}
	_, err = mach.ImportRoomKeyFromBackup(ctx, version, roomID, session, sess)
	return err == nil
}

// sessionReceived is the crypto machine's callback for a new room key: messages waiting for it are
// tried again.
func (c *MatrixClient) sessionReceived(ctx context.Context, roomID id.RoomID, session id.SessionID, _ uint32) {
	if c.e2ee.restoring.Load() {
		return
	}
	go c.retrySession(c.log.WithContext(context.Background()), roomID, session)
}

// retrySession decrypts what waited for one session: placeholders stored in the bridge's message
// table, replaced in place, and edits and reactions held in memory. An empty room looks in every
// room. A pending session that finds nothing yet is retried shortly (see retryPending).
func (c *MatrixClient) retrySession(ctx context.Context, roomID id.RoomID, session id.SessionID) {
	c.e2ee.retryPending(ctx, session, func() int { return c.retrySessionOnce(ctx, roomID, session) })
}

// retrySessionOnce is one pass of retrySession and reports how many events it found.
func (c *MatrixClient) retrySessionOnce(ctx context.Context, roomID id.RoomID, session id.SessionID) int {
	waiting := c.e2ee.takeWaiting(session)
	for _, evt := range waiting {
		c.handleTimelineEvent(ctx, c.portalKey(evt.RoomID), evt)
	}
	br := c.mc.br
	rows, err := br.DB.Query(ctx, `SELECT id, metadata FROM message
		WHERE bridge_id=$1 AND room_receiver=$2 AND ($3='' OR room_id=$3) AND json_extract(metadata, '$.session_id')=$4`,
		br.ID, c.login.ID, string(roomID), string(session))
	if err != nil {
		c.log.Warn().Err(err).Msg("Failed to look up messages waiting for a key")
		return len(waiting)
	}
	type pending struct {
		id   networkid.MessageID
		meta MessageMetadata
	}
	var found []pending
	for rows.Next() {
		var p pending
		var raw []byte
		if rows.Scan(&p.id, &raw) == nil && json.Unmarshal(raw, &p.meta) == nil && len(p.meta.Encrypted) > 0 {
			found = append(found, p)
		}
	}
	_ = rows.Close()
	for _, p := range found {
		var evt event.Event
		if json.Unmarshal(p.meta.Encrypted, &evt) != nil {
			continue
		}
		prepare(&evt, evt.RoomID)
		dec, err := c.decrypt(ctx, &evt)
		if err != nil {
			continue
		}
		if !isShown(dec) {
			// It was not a message after all: handle it as what it is.
			c.handleTimelineEvent(ctx, c.portalKey(dec.RoomID), dec)
			continue
		}
		c.queue(&simplevent.Message[*event.Event]{
			EventMeta: simplevent.EventMeta{
				Type: bridgev2.RemoteEventEdit, PortalKey: c.portalKey(dec.RoomID), Sender: c.sender(dec.Sender),
				Timestamp: time.UnixMilli(dec.Timestamp),
			},
			ID: networkid.MessageID(string(dec.ID) + "/decrypted"), TargetMessage: p.id, Data: dec,
			ConvertEditFunc: c.convertLateDecrypt,
		})
	}
	return len(waiting) + len(found)
}

// retryAllPending tries every placeholder of this login again, after a backup restore.
func (c *MatrixClient) retryAllPending(ctx context.Context) {
	br := c.mc.br
	rows, err := br.DB.Query(ctx, `SELECT DISTINCT json_extract(metadata, '$.session_id') FROM message
		WHERE bridge_id=$1 AND room_receiver=$2 AND json_extract(metadata, '$.session_id') IS NOT NULL`,
		br.ID, c.login.ID)
	if err != nil {
		return
	}
	var sessions []id.SessionID
	for rows.Next() {
		var s string
		if rows.Scan(&s) == nil && s != "" {
			sessions = append(sessions, id.SessionID(s))
		}
	}
	_ = rows.Close()
	c.e2ee.mu.Lock()
	for s := range c.e2ee.waiting {
		sessions = append(sessions, s)
	}
	c.e2ee.mu.Unlock()
	for _, s := range sessions {
		c.retrySession(ctx, "", s)
	}
}

// HasSecretStorage reports whether the account has secure backup set up by another client.
func (c *MatrixClient) HasSecretStorage(ctx context.Context) bool {
	if err := c.ensureCrypto(ctx); err != nil {
		return false
	}
	keyID, keyData, err := c.machine().SSSS.GetDefaultKeyData(ctx)
	return err == nil && keyID != "" && keyData != nil
}

// RecoveryResult is what verifying with the recovery key did.
type RecoveryResult struct {
	Verified      bool                `json:"verified"`
	BackupVersion id.KeyBackupVersion `json:"backup_version,omitempty"`
	BackupKeys    int                 `json:"backup_keys"`
}

// VerifyRecoveryKey verifies this device with the account's recovery key or security phrase and
// restores the key backup it unlocks (matrix.md "Verification and key backup"). The key is used
// once and never stored.
func (c *MatrixClient) VerifyRecoveryKey(ctx context.Context, input string) (*RecoveryResult, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return nil, errors.New("enter the recovery key or security phrase")
	}
	if err := c.ensureCrypto(ctx); err != nil {
		return nil, err
	}
	mach := c.machine()
	keyID, keyData, err := mach.SSSS.GetDefaultKeyData(ctx)
	if errors.Is(err, mautrix.MNotFound) || errors.Is(err, ssss.ErrNoDefaultKeyAccountDataEvent) || errors.Is(err, ssss.ErrNoKeyFieldInAccountDataEvent) {
		return nil, ErrNoSecretStorage
	} else if err != nil {
		return nil, fmt.Errorf("couldn't read the account's secure backup: %w", err)
	}
	key, err := keyData.VerifyRecoveryKey(keyID, input)
	if err != nil && keyData.Passphrase != nil {
		key, err = keyData.VerifyPassphrase(keyID, input)
	}
	if err != nil {
		return nil, ErrWrongRecoveryKey
	}
	if err = mach.FetchCrossSigningKeysFromSSSS(ctx, key); err != nil {
		return nil, fmt.Errorf("couldn't read the cross-signing keys: %w", err)
	}
	if err = mach.SignOwnDevice(ctx, mach.OwnIdentity()); err != nil {
		return nil, fmt.Errorf("couldn't sign this device: %w", err)
	}
	if err = mach.SignOwnMasterKey(ctx); err != nil {
		return nil, fmt.Errorf("couldn't sign the master key: %w", err)
	}
	res := &RecoveryResult{Verified: true}
	c.mu.Lock()
	c.meta().Verified = true
	c.mu.Unlock()
	if raw, err := mach.SSSS.GetDecryptedAccountData(ctx, event.AccountDataMegolmBackupKey, key); err == nil {
		if bk, err := backup.MegolmBackupKeyFromBytes(raw); err == nil {
			if err = mach.CryptoStore.PutSecret(ctx, id.SecretMegolmBackupV1, base64.RawStdEncoding.EncodeToString(raw)); err != nil {
				c.log.Warn().Err(err).Msg("Failed to keep the backup key")
			}
			res.BackupVersion, res.BackupKeys, err = c.restoreBackup(ctx, bk)
			if err != nil {
				c.log.Warn().Err(err).Msg("Failed to restore the key backup")
			}
		}
	} else {
		c.log.Info().Err(err).Msg("The secure backup holds no key backup key")
	}
	c.mu.Lock()
	c.meta().BackupVersion, c.meta().BackupKeys = res.BackupVersion, res.BackupKeys
	c.mu.Unlock()
	if err = c.login.Save(ctx); err != nil {
		c.log.Warn().Err(err).Msg("Failed to save the verification")
	}
	go c.retryAllPending(c.log.WithContext(context.Background()))
	return res, nil
}

// restoreBackup imports every room key of the latest trusted key backup and reports how many.
func (c *MatrixClient) restoreBackup(ctx context.Context, key *backup.MegolmBackupKey) (id.KeyBackupVersion, int, error) {
	mach := c.machine()
	info, err := mach.GetAndVerifyLatestKeyBackupVersion(ctx, key)
	if err != nil {
		return "", 0, err
	} else if info == nil {
		return "", 0, nil
	}
	c.e2ee.setBackup(key, info.Version)
	keys, err := c.cli.GetKeyBackup(ctx, info.Version)
	if err != nil {
		return info.Version, 0, err
	}
	c.e2ee.restoring.Store(true)
	defer c.e2ee.restoring.Store(false)
	count := 0
	for roomID, room := range keys.Rooms {
		for sessionID, data := range room.Sessions {
			sess, err := data.SessionData.Decrypt(key)
			if err != nil {
				continue
			}
			if _, err = mach.ImportRoomKeyFromBackup(ctx, info.Version, roomID, sessionID, sess); err == nil {
				count++
			}
		}
	}
	c.log.Info().Int("count", count).Str("version", string(info.Version)).Msg("Restored the key backup")
	return info.Version, count, nil
}

// EncryptionInfo is the account's encryption state for its settings (matrix.md "Verification and key
// backup").
type EncryptionInfo struct {
	DeviceID      id.DeviceID         `json:"device_id"`
	Fingerprint   string              `json:"fingerprint"`
	Verified      bool                `json:"verified"`
	SecretStorage bool                `json:"secret_storage"`
	BackupVersion id.KeyBackupVersion `json:"backup_version,omitempty"`
	BackupKeys    int                 `json:"backup_keys"`
}

// Encryption reads the account's encryption state.
func (c *MatrixClient) Encryption(ctx context.Context) (*EncryptionInfo, error) {
	if err := c.ensureCrypto(ctx); err != nil {
		return nil, err
	}
	mach := c.machine()
	c.mu.Lock()
	meta := *c.meta()
	c.mu.Unlock()
	info := &EncryptionInfo{
		DeviceID: meta.DeviceID, Fingerprint: mach.Fingerprint(), Verified: meta.Verified,
		BackupVersion: meta.BackupVersion, BackupKeys: meta.BackupKeys,
	}
	if own, err := mach.CryptoStore.GetDevice(ctx, meta.UserID, meta.DeviceID); err == nil && own != nil {
		info.Verified = mach.IsDeviceTrusted(ctx, own) || info.Verified
	}
	info.SecretStorage = c.HasSecretStorage(ctx)
	return info, nil
}
