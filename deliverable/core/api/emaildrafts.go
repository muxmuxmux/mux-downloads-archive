package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"go.mau.fi/util/random"

	"most/core/sources/gmail"
)

// Email drafts synced with Gmail (email.md, Drafts). A reply draft is the composer draft of its email
// thread (most_draft, key conv:<native_id>); a new-email draft is a standalone draft kept in the
// account's source state. Sync state per draft remembers the Gmail UID and the text last synced.

const (
	draftExportDelay  = 10 * time.Second
	draftImportPeriod = 5 * time.Minute
	threadSyncPrefix  = "draftsync/"
	standalonePrefix  = "edraft/"
)

// draftTestDelay, when set by a test, replaces the export debounce.
var draftTestDelay time.Duration

type emailDraftSync struct {
	mu     sync.Mutex
	timers map[string]*time.Timer
	// busy serializes draft work per account, so an import and an export never race.
	busy map[string]*sync.Mutex
}

type draftSyncState struct {
	UID      uint32 `json:"uid"`
	Validity uint32 `json:"validity"`
	// MessageID finds the Gmail draft when its UID is not known (email.md, Drafts).
	MessageID string `json:"message_id,omitempty"`
	Hash      string `json:"hash"`
	Synced    int64  `json:"synced"`
}

// StandaloneDraft is a draft of a new email (no thread), for the Drafts view.
type StandaloneDraft struct {
	ID        string   `json:"id"`
	AccountID string   `json:"account_id"`
	To        []string `json:"to"`
	Cc        []string `json:"cc,omitempty"`
	Subject   string   `json:"subject"`
	Body      string   `json:"body"`
	UpdatedTS int64    `json:"updated_ts"`
	UID       uint32   `json:"uid,omitempty"`
	Validity  uint32   `json:"validity,omitempty"`
	ThrID     string   `json:"thrid,omitempty"`
	MessageID string   `json:"message_id,omitempty"`
	Hash      string   `json:"hash,omitempty"`
}

// inGmail reports whether a draft was saved to Gmail, by UID or at least by Message-ID.
func (d *StandaloneDraft) inGmail() bool { return d.UID != 0 || d.MessageID != "" }

func (d *StandaloneDraft) saved() gmail.SavedDraft {
	return gmail.SavedDraft{UID: d.UID, Validity: d.Validity, ThrID: d.ThrID, MessageID: d.MessageID}
}

func (st draftSyncState) saved() gmail.SavedDraft {
	return gmail.SavedDraft{UID: st.UID, Validity: st.Validity, MessageID: st.MessageID}
}

func textHash(s string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))))
	return hex.EncodeToString(sum[:8])
}

func (c *Core) draftLock(accountID string) *sync.Mutex {
	d := &c.emailDrafts
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.busy == nil {
		d.busy = map[string]*sync.Mutex{}
	}
	if d.busy[accountID] == nil {
		d.busy[accountID] = &sync.Mutex{}
	}
	return d.busy[accountID]
}

// schedule runs fn after the export debounce, replacing an earlier schedule for the same key.
func (c *Core) scheduleDraft(key string, fn func()) {
	delay := draftExportDelay
	if draftTestDelay > 0 {
		delay = draftTestDelay
	}
	d := &c.emailDrafts
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.timers == nil {
		d.timers = map[string]*time.Timer{}
	}
	if t := d.timers[key]; t != nil {
		t.Stop()
	}
	d.timers[key] = time.AfterFunc(delay, func() {
		d.mu.Lock()
		delete(d.timers, key)
		d.mu.Unlock()
		if c.ctx.Err() == nil {
			fn()
		}
	})
}

// emailDraftTouched is called whenever a composer draft changes; drafts of Gmail email threads are
// saved to Gmail after the debounce.
func (c *Core) emailDraftTouched(key string) {
	native, ok := strings.CutPrefix(key, "conv:")
	if !ok {
		return
	}
	convID, accountID, err := c.Store.ConversationIDByNativeID(c.ctx, native)
	if err != nil || convID == 0 || c.draftAccount(accountID) == nil {
		return
	}
	c.scheduleDraft(accountID+"|"+key, func() { c.exportThreadDraft(accountID, convID, key) })
}

func (c *Core) loadSync(accountID, key string) draftSyncState {
	var st draftSyncState
	_, _ = c.Store.SourceStateJSON(c.ctx, accountID, threadSyncPrefix+key, &st)
	return st
}

func (c *Core) saveSync(accountID, key string, st *draftSyncState) {
	if st == nil {
		_ = c.Store.SetSourceState(c.ctx, accountID, threadSyncPrefix+key, "")
		return
	}
	_ = c.Store.SetSourceStateJSON(c.ctx, accountID, threadSyncPrefix+key, st)
}

func (c *Core) exportThreadDraft(accountID string, convID int64, key string) {
	acc := c.draftAccount(accountID)
	if acc == nil {
		return
	}
	lock := c.draftLock(accountID)
	lock.Lock()
	defer lock.Unlock()
	ctx := c.ctx
	text, err := c.getDraft(key) // includes text the draft debounce has not written yet
	if err != nil {
		return
	}
	st := c.loadSync(accountID, key)
	if strings.TrimSpace(text) == "" {
		if st.UID != 0 || st.MessageID != "" {
			if err = acc.DeleteDraft(ctx, st.saved()); err != nil {
				c.log.Warn().Err(err).Msg("Failed to delete a Gmail draft")
				return
			}
		}
		c.saveSync(accountID, key, nil)
		return
	}
	if (st.UID != 0 || st.MessageID != "") && st.Hash == textHash(text) {
		return // Gmail already has this text
	}
	out, err := acc.ReplyDraft(ctx, convID, text)
	if err != nil {
		c.log.Warn().Err(err).Msg("Cannot save this draft to Gmail")
		return
	}
	saved, err := acc.SaveDraft(ctx, out, st.saved())
	if err != nil {
		c.log.Warn().Err(err).Msg("Failed to save a draft to Gmail")
		return
	}
	c.saveSync(accountID, key, &draftSyncState{UID: saved.UID, Validity: saved.Validity, MessageID: saved.MessageID,
		Hash: textHash(text), Synced: time.Now().UnixMilli()})
}

// ---- standalone drafts ----

func (c *Core) standaloneDrafts(accountID string) ([]*StandaloneDraft, error) {
	raw, err := c.Store.SourceStatesWithPrefix(c.ctx, accountID, standalonePrefix)
	if err != nil {
		return nil, err
	}
	var out []*StandaloneDraft
	for _, v := range raw {
		var d StandaloneDraft
		if json.Unmarshal([]byte(v), &d) == nil && d.ID != "" {
			out = append(out, &d)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedTS > out[j].UpdatedTS })
	return out, nil
}

func (c *Core) putStandalone(d *StandaloneDraft) error {
	return c.Store.SetSourceStateJSON(c.ctx, d.AccountID, standalonePrefix+d.ID, d)
}

func (c *Core) dropStandalone(accountID, id string) error {
	return c.Store.SetSourceState(c.ctx, accountID, standalonePrefix+id, "")
}

func (c *Core) findStandalone(id string) (*StandaloneDraft, error) {
	for _, acc := range c.connectedGmailAll() {
		list, err := c.standaloneDrafts(acc)
		if err != nil {
			return nil, err
		}
		for _, d := range list {
			if d.ID == id {
				return d, nil
			}
		}
	}
	return nil, errors.New("no such draft")
}

// draftAccount returns the running account of accountID if its drafts sync with the server
// (email.md, Drafts); Outlook's stay on the device.
func (c *Core) draftAccount(accountID string) *gmail.Account {
	if acc := c.gmailByID(accountID); acc != nil && acc.SyncsDrafts() {
		return acc
	}
	return nil
}

// connectedGmailAll lists every email account ID (Gmail and Outlook), connected or not.
func (c *Core) connectedGmailAll() []string {
	accounts, err := c.emailAccounts()
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(accounts))
	for _, a := range accounts {
		out = append(out, a.ID)
	}
	return out
}

func standaloneBody(d *StandaloneDraft) string {
	return d.Subject + "\n" + d.Body + "\n" + strings.Join(d.To, ",")
}

// setStandalone saves a new-email draft and schedules its export. An empty body and subject
// deletes it.
func (c *Core) setStandalone(d *StandaloneDraft) (*StandaloneDraft, error) {
	if d.ID != "" {
		cur, err := c.findStandalone(d.ID)
		if err != nil {
			return nil, err
		}
		d.UID, d.Validity, d.ThrID, d.Hash, d.MessageID = cur.UID, cur.Validity, cur.ThrID, cur.Hash, cur.MessageID
		if d.AccountID == "" {
			d.AccountID = cur.AccountID
		}
	} else {
		d.ID = "m" + random.String(12)
	}
	if d.AccountID == "" && len(d.To) > 0 {
		d.AccountID = c.defaultEmailAccount(d.To[0])
	}
	if d.AccountID == "" {
		if all := c.connectedGmail(); len(all) > 0 {
			d.AccountID = all[0].ID
		}
	}
	if d.AccountID == "" {
		return nil, errors.New("no Gmail account to keep the draft in")
	}
	d.UpdatedTS = time.Now().UnixMilli()
	if strings.TrimSpace(d.Body) == "" && strings.TrimSpace(d.Subject) == "" {
		return d, c.deleteStandalone(d)
	}
	if err := c.putStandalone(d); err != nil {
		return nil, err
	}
	accountID, id := d.AccountID, d.ID
	c.scheduleDraft(accountID+"|"+standalonePrefix+id, func() { c.exportStandalone(accountID, id) })
	c.publish(map[string]any{"type": "email.drafts.changed"})
	return d, nil
}

func (c *Core) deleteStandalone(d *StandaloneDraft) error {
	if err := c.dropStandalone(d.AccountID, d.ID); err != nil {
		return err
	}
	if d.inGmail() {
		if acc := c.draftAccount(d.AccountID); acc != nil {
			prev := d.saved()
			go func() {
				lock := c.draftLock(d.AccountID)
				lock.Lock()
				defer lock.Unlock()
				if err := acc.DeleteDraft(c.ctx, prev); err != nil {
					c.log.Warn().Err(err).Msg("Failed to delete a Gmail draft")
				}
			}()
		}
	}
	c.publish(map[string]any{"type": "email.drafts.changed"})
	return nil
}

func addrs(list []string) []gmail.Address {
	out := make([]gmail.Address, 0, len(list))
	for _, a := range list {
		if a = strings.TrimSpace(a); a != "" {
			out = append(out, gmail.Address{Addr: a})
		}
	}
	return out
}

func (c *Core) exportStandalone(accountID, id string) {
	acc := c.draftAccount(accountID)
	if acc == nil {
		return
	}
	lock := c.draftLock(accountID)
	lock.Lock()
	defer lock.Unlock()
	d, err := c.findStandalone(id)
	if err != nil || d.AccountID != accountID {
		return
	}
	if d.inGmail() && d.Hash == textHash(standaloneBody(d)) {
		return
	}
	saved, err := acc.SaveDraft(c.ctx, gmail.DraftOut{To: addrs(d.To), Cc: addrs(d.Cc), Subject: d.Subject, Text: d.Body}, d.saved())
	if err != nil {
		c.log.Warn().Err(err).Msg("Failed to save a draft to Gmail")
		return
	}
	d.UID, d.ThrID, d.Validity, d.MessageID, d.Hash = saved.UID, saved.ThrID, saved.Validity, saved.MessageID, textHash(standaloneBody(d))
	_ = c.putStandalone(d)
}

// ---- import ----

// runDraftImport reads Gmail's drafts on connect and every 5 minutes while the account runs.
func (c *Core) runDraftImport(ctx context.Context, accountID string) {
	t := time.NewTimer(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if err := c.importDrafts(accountID); err != nil {
			c.log.Debug().Err(err).Str("account", accountID).Msg("Draft import failed")
		}
		t.Reset(draftImportPeriod)
	}
}

// importDrafts applies Gmail's drafts to most (email.md, Drafts): the newest edit wins, and when both
// sides changed the Gmail version is kept and the most version saved as a separate draft.
func (c *Core) importDrafts(accountID string) error {
	acc := c.draftAccount(accountID)
	if acc == nil {
		return nil
	}
	lock := c.draftLock(accountID)
	lock.Lock()
	defer lock.Unlock()
	ctx := c.ctx
	drafts, validity, err := acc.ListDrafts(ctx)
	if err != nil {
		return err
	}
	standalone, err := c.standaloneDrafts(accountID)
	if err != nil {
		return err
	}
	byThrID := map[string]*StandaloneDraft{}
	byUID := map[uint32]*StandaloneDraft{}
	byMessageID := map[string]*StandaloneDraft{}
	for _, d := range standalone {
		if d.ThrID != "" {
			byThrID[d.ThrID] = d
		}
		if d.UID != 0 {
			byUID[d.UID] = d
		}
		if d.MessageID != "" {
			byMessageID[d.MessageID] = d
		}
	}
	seenThreadKeys := map[string]bool{}
	seenStandalone := map[string]bool{}
	changed := false
	for _, g := range drafts {
		native := acc.DraftThread(g)
		convID, _, _ := c.Store.ConversationIDByNativeID(ctx, native)
		if convID != 0 && g.InReplyTo != "" {
			key := "conv:" + native
			seenThreadKeys[key] = true
			st := c.loadSync(accountID, key)
			if (st.UID == g.UID && st.Validity == validity) || (st.MessageID != "" && st.MessageID == g.MessageID) {
				// Ours, unchanged; learn its UID if the save could not see it.
				if st.UID != g.UID || st.Validity != validity {
					st.UID, st.Validity = g.UID, validity
					c.saveSync(accountID, key, &st)
				}
				continue
			}
			local, _ := c.getDraft(key)
			localChanged := strings.TrimSpace(local) != "" && textHash(local) != st.Hash
			if localChanged && textHash(local) != textHash(g.Text) && (st.UID != 0 || st.MessageID != "") {
				// Both sides changed: keep Gmail's, and the most version as a draft of its own.
				out, _ := acc.ReplyDraft(ctx, convID, local)
				keep := &StandaloneDraft{ID: "m" + random.String(12), AccountID: accountID, Subject: out.Subject, Body: local,
					UpdatedTS: time.Now().UnixMilli()}
				for _, a := range out.To {
					keep.To = append(keep.To, a.Addr)
				}
				for _, a := range out.Cc {
					keep.Cc = append(keep.Cc, a.Addr)
				}
				_ = c.putStandalone(keep)
				id := keep.ID
				c.scheduleDraft(accountID+"|"+standalonePrefix+id, func() { c.exportStandalone(accountID, id) })
			}
			if err = c.replaceDraft(key, g.Text); err != nil {
				return err
			}
			c.saveSync(accountID, key, &draftSyncState{UID: g.UID, Validity: validity, MessageID: g.MessageID,
				Hash: textHash(g.Text), Synced: time.Now().UnixMilli()})
			changed = true
			continue
		}
		// A new-email draft.
		d := byUID[g.UID]
		if d == nil && g.MessageID != "" {
			d = byMessageID[g.MessageID]
		}
		if d == nil {
			d = byThrID[g.ThrID]
		}
		if d != nil && ((d.UID == g.UID && d.Validity == validity) || (d.MessageID != "" && d.MessageID == g.MessageID)) {
			// Ours, unchanged; learn its UID and thread if the save could not see them.
			seenStandalone[d.ID] = true
			if d.UID != g.UID || d.Validity != validity || d.ThrID == "" {
				d.UID, d.Validity, d.ThrID = g.UID, validity, g.ThrID
				_ = c.putStandalone(d)
			}
			continue
		}
		incoming := &StandaloneDraft{AccountID: accountID, Subject: g.Subject, Body: g.Text, UID: g.UID, Validity: validity,
			ThrID: g.ThrID, MessageID: g.MessageID, UpdatedTS: g.Date.UnixMilli()}
		for _, a := range g.To {
			incoming.To = append(incoming.To, a.Addr)
		}
		for _, a := range g.Cc {
			incoming.Cc = append(incoming.Cc, a.Addr)
		}
		incoming.Hash = textHash(standaloneBody(incoming))
		if d == nil {
			incoming.ID = "g" + g.ThrID
			if g.ThrID == "" {
				incoming.ID = "g" + random.String(12)
			}
		} else {
			incoming.ID = d.ID
			if d.Hash != "" && textHash(standaloneBody(d)) != d.Hash && textHash(standaloneBody(d)) != incoming.Hash {
				// Both changed: the most version becomes its own draft.
				keep := *d
				keep.ID, keep.UID, keep.Validity, keep.ThrID, keep.Hash, keep.MessageID = "m"+random.String(12), 0, 0, "", "", ""
				_ = c.putStandalone(&keep)
				id := keep.ID
				c.scheduleDraft(accountID+"|"+standalonePrefix+id, func() { c.exportStandalone(accountID, id) })
				seenStandalone[keep.ID] = true
			}
		}
		seenStandalone[incoming.ID] = true
		_ = c.putStandalone(incoming)
		changed = true
	}
	// Drafts deleted in Gmail go in most too, unless edited in most since the last sync.
	threadStates, err := c.Store.SourceStatesWithPrefix(ctx, accountID, threadSyncPrefix)
	if err != nil {
		return err
	}
	for k, v := range threadStates {
		key := strings.TrimPrefix(k, threadSyncPrefix)
		var st draftSyncState
		if v == "" || json.Unmarshal([]byte(v), &st) != nil || (st.UID == 0 && st.MessageID == "") || seenThreadKeys[key] {
			continue
		}
		local, _ := c.getDraft(key)
		if textHash(local) == st.Hash {
			_ = c.replaceDraft(key, "")
			changed = true
		}
		c.saveSync(accountID, key, nil)
	}
	for _, d := range standalone {
		if !d.inGmail() || seenStandalone[d.ID] {
			continue
		}
		if textHash(standaloneBody(d)) == d.Hash {
			_ = c.dropStandalone(accountID, d.ID)
		} else {
			d.UID, d.Validity, d.Hash, d.MessageID = 0, 0, "", ""
			_ = c.putStandalone(d)
			id := d.ID
			c.scheduleDraft(accountID+"|"+standalonePrefix+id, func() { c.exportStandalone(accountID, id) })
		}
		changed = true
	}
	if changed {
		c.publishHubChanged()
		c.publish(map[string]any{"type": "email.drafts.changed"})
	}
	return nil
}

// emailDraftsList lists the standalone drafts of every Gmail account, newest first.
func (c *Core) emailDraftsList(allowed map[string]bool) ([]*StandaloneDraft, error) {
	var out []*StandaloneDraft
	for _, acc := range c.connectedGmailAll() {
		if allowed != nil && !allowed[acc] {
			continue
		}
		list, err := c.standaloneDrafts(acc)
		if err != nil {
			return nil, err
		}
		out = append(out, list...)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedTS > out[j].UpdatedTS })
	if out == nil {
		out = []*StandaloneDraft{}
	}
	return out, nil
}

// replaceDraft writes a draft that came from Gmail, dropping any local text still waiting for the
// draft debounce, which would otherwise overwrite it.
func (c *Core) replaceDraft(key, text string) error {
	d := &c.drafts
	d.mu.Lock()
	if t := d.timers[key]; t != nil {
		t.Stop()
		delete(d.timers, key)
	}
	delete(d.pending, key)
	d.mu.Unlock()
	return c.Store.SetDraft(c.ctx, key, text)
}
