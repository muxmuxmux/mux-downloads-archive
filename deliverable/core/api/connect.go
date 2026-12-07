package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/localmx"
	"most/core/networks"
	"most/core/people"
	"most/core/sources/bitchat"
	"most/core/sources/kdeconnect"
	"most/core/sources/localsend"
	"most/core/store"
)

// Connect (views.md "Connect", people.md "Connect codes"): the user's own identifiers for the QR
// codes, matching and saving scanned codes on the device, and starting the 1:1 a scanned code names,
// only on the user's tap.

// QRContactsNetwork is the contacts network of cards saved from scanned codes.
const QRContactsNetwork = "qrcontacts"

// QRContactsAccount is the account those cards belong to.
const QRContactsAccount = QRContactsNetwork + ":device"

// SelfAccount is one logged-in account's own identifiers.
type SelfAccount struct {
	Network     string `json:"network"`
	AccountID   string `json:"account_id"`
	AccountName string `json:"account_name,omitempty"`
	// NativeID is the account's own user ID on the network (its login ID).
	NativeID string `json:"native_id,omitempty"`
	Phone    string `json:"phone,omitempty"`
	Email    string `json:"email,omitempty"`
	Username string `json:"username,omitempty"`
	Name     string `json:"name,omitempty"`
	// Link is the network's own link to the account when it can't be built from the username,
	// such as Signal's username link.
	Link string `json:"link,omitempty"`
}

// SelfCodes is what the user's own codes are built from.
type SelfCodes struct {
	Name string `json:"name"`
	// PersonID and Avatar are the self person's, its chosen photo included (people.md).
	PersonID int64          `json:"person_id,omitempty"`
	Avatar   string         `json:"avatar,omitempty"`
	Phones   []string       `json:"phones"`
	Emails   []string       `json:"emails"`
	Accounts []*SelfAccount `json:"accounts"`
	// BitchatVerify is Bitchat's signed verification code, while Bitchat has an identity.
	BitchatVerify string `json:"bitchat_verify,omitempty"`
}

// remoteProfile is the connector's view of a login's own profile.
type remoteProfile struct{ phone, email, username, name, link string }

// ownHandleTTL is how long an account's own handle is kept before it is read again, and
// ownHandleRetry how long after a failed read.
const (
	ownHandleTTL   = 6 * time.Hour
	ownHandleRetry = 10 * time.Minute
)

type ownHandleEntry struct {
	h  networks.OwnHandle
	at time.Time
	ok bool
}

// ownHandles caches each account's own handle (networks.Network.OwnHandle), by account ID.
type ownHandles struct {
	mu sync.Mutex
	m  map[string]ownHandleEntry
}

// ownHandle returns the login's own handle from the cache, reading it at most once per TTL.
func (c *Core) ownHandle(n *networks.Network, accountID string, l *bridgev2.UserLogin) networks.OwnHandle {
	if n == nil || n.OwnHandle == nil {
		return networks.OwnHandle{}
	}
	c.handles.mu.Lock()
	e, ok := c.handles.m[accountID]
	c.handles.mu.Unlock()
	if ok && (e.ok && time.Since(e.at) < ownHandleTTL || !e.ok && time.Since(e.at) < ownHandleRetry) {
		return e.h
	}
	ctx, cancel := context.WithTimeout(c.ctx, 8*time.Second)
	defer cancel()
	h, err := n.OwnHandle(ctx, l)
	if err != nil {
		c.log.Debug().Err(err).Str("account", accountID).Msg("Couldn't read the account's own handle for Connect")
		if ok && e.ok {
			h = e.h // keep the last good one
		}
	}
	c.handles.mu.Lock()
	if c.handles.m == nil {
		c.handles.m = map[string]ownHandleEntry{}
	}
	c.handles.m[accountID] = ownHandleEntry{h: h, at: time.Now(), ok: err == nil}
	c.handles.mu.Unlock()
	return h
}

// loginProfiles returns the remote profile of every running bridge login, by account ID.
func (c *Core) loginProfiles() map[string]remoteProfile {
	c.mu.Lock()
	handles := make(map[string]*bridgeHandle, len(c.bridges))
	for id, h := range c.bridges {
		if h.running {
			handles[id] = h
		}
	}
	c.mu.Unlock()
	out := map[string]remoteProfile{}
	for network, h := range handles {
		user, err := h.br.GetUserByMXID(c.ctx, localmx.OwnerMXID)
		if err != nil || user == nil {
			continue
		}
		for _, l := range user.GetUserLogins() {
			rp := l.RemoteProfile
			id := localmx.AccountID(network, l.ID)
			p := remoteProfile{phone: rp.Phone, email: rp.Email, username: rp.Username, name: rp.Name}
			if own := c.ownHandle(h.net, id, l); own.Username != "" || own.Link != "" {
				if own.Username != "" {
					p.username = own.Username
				}
				p.link = own.Link
			}
			out[id] = p
		}
	}
	return out
}

// selfCodes lists the user's own identifiers.
func (c *Core) selfCodes(ctx context.Context) (*SelfCodes, error) {
	accounts, err := c.Store.ListAccounts(ctx)
	if err != nil {
		return nil, err
	}
	return c.selfCodesOf(ctx, accounts, c.loginProfiles())
}

func (c *Core) selfCodesOf(ctx context.Context, accounts []*store.Account, profiles map[string]remoteProfile) (*SelfCodes, error) {
	res := &SelfCodes{Phones: []string{}, Emails: []string{}, Accounts: []*SelfAccount{}}
	addPhone := func(p string) {
		if p = people.NormalizePhone(p, ""); p != "" && !containsStr(res.Phones, p) {
			res.Phones = append(res.Phones, p)
		}
	}
	addEmail := func(e string) {
		if e = people.NormalizeEmail(e); e != "" && !containsStr(res.Emails, e) {
			res.Emails = append(res.Emails, e)
		}
	}
	for _, a := range accounts {
		// Only accounts the user is reached at: not the device's own sources (call history, Quick
		// Share arrivals, Tracking), whose login ID is the device, nor the nearby exchanges.
		if a.Kind == "contacts" || a.Kind == "calendar" || a.Network == bitchat.Network || a.Network == kdeconnect.Network || a.Network == localsend.Network || a.Network == "bonjour" ||
			a.Network == "androidcalllog" || a.Network == "quickshare" || a.Network == "tracking" ||
			a.State == "LOGGED_OUT" || a.State == "BAD_CREDENTIALS" || a.LoginID == "" {
			continue
		}
		sa := &SelfAccount{Network: a.Network, AccountID: a.ID, AccountName: a.RemoteName, NativeID: a.LoginID}
		if rp, ok := profiles[a.ID]; ok {
			sa.Phone, sa.Email, sa.Username, sa.Name, sa.Link = rp.phone, rp.email, rp.username, rp.name, rp.link
		}
		switch a.Network {
		case "whatsapp":
			// The login ID is the phone JID's user part, the number without "+".
			if sa.Phone == "" {
				sa.Phone = "+" + a.LoginID
			}
		case "gmail", "outlook", "imap", "pop3":
			sa.Email = a.LoginID
		case "github":
			sa.Username = a.LoginID
		case "xmpp":
			// The login ID is the account's bare JID, which others add as user@server.
			sa.Username = a.LoginID
		case "reddit":
			if sa.Username == "" {
				sa.Username = strings.TrimPrefix(a.RemoteName, "u/")
			}
		}
		if p := people.NormalizePhone(sa.Phone, ""); p != "" {
			sa.Phone = p
		} else {
			sa.Phone = ""
		}
		sa.Email = people.NormalizeEmail(sa.Email)
		sa.Username = strings.TrimPrefix(strings.TrimSpace(sa.Username), "@")
		addPhone(sa.Phone)
		addEmail(sa.Email)
		if res.Name == "" && sa.Name != "" {
			res.Name = sa.Name
		}
		res.Accounts = append(res.Accounts, sa)
	}
	// The self person adds its phones and emails and names the vCard.
	selfIDs, err := c.Store.SelfPersonIDs(ctx)
	if err != nil {
		return nil, err
	}
	if len(selfIDs) > 0 {
		ps, err := c.people.Summaries(ctx, selfIDs)
		if err != nil {
			return nil, err
		}
		for _, id := range selfIDs {
			p := ps[id]
			if p == nil {
				continue
			}
			if p.DisplayName != "" {
				res.Name = p.DisplayName
			}
			if res.PersonID == 0 {
				res.PersonID = p.ID
			}
			if res.Avatar == "" {
				res.Avatar = p.Avatar
			}
			for _, ii := range p.Identities {
				for _, ph := range ii.Phones {
					addPhone(ph)
				}
				for _, e := range ii.Emails {
					addEmail(e)
				}
			}
		}
	}
	if code, err := c.bitchatVerifyCode(); err == nil {
		res.BitchatVerify = code
	}
	return res, nil
}

// bitchatVerifyCode signs a fresh Bitchat verification code, when Bitchat has an identity.
func (c *Core) bitchatVerifyCode() (string, error) {
	b := &c.bitchat
	b.mu.Lock()
	defer b.mu.Unlock()
	c.bitchatLoadConfig()
	id, err := c.bitchatIdentityLocked(false)
	if err != nil || id == nil {
		return "", errors.New("no Bitchat identity")
	}
	return id.VerifyURL(b.cfg.Nickname, time.Now(), nil)
}

// connectRef names an identity by network and native ID, or by the handle the directory learned.
type connectRef struct {
	Network  string `json:"network"`
	NativeID string `json:"native_id,omitempty"`
	Username string `json:"username,omitempty"`
}

type connectMatchParams struct {
	Phones []string     `json:"phones"`
	Emails []string     `json:"emails"`
	Refs   []connectRef `json:"refs"`
	// URLs are the scanned profile links, matched by their canonical keys.
	URLs []string `json:"urls"`
	// Bitchat is a scanned bitchat://verify code.
	Bitchat string `json:"bitchat"`
}

// BitchatScan is what the core read from a scanned Bitchat verification code.
type BitchatScan struct {
	Valid       bool   `json:"valid"`
	Fingerprint string `json:"fingerprint"`
	PeerID      string `json:"peer_id"`
	Nickname    string `json:"nickname"`
}

// ConnectMatch is the persons a scanned code matches.
type ConnectMatch struct {
	Persons []*people.PersonSummary `json:"persons"`
	Bitchat *BitchatScan            `json:"bitchat,omitempty"`
}

// connectMatch looks up, on the device only, the persons a scanned code names.
func (c *Core) connectMatch(ctx context.Context, p connectMatchParams) (*ConnectMatch, error) {
	res := &ConnectMatch{Persons: []*people.PersonSummary{}}
	var clauses []string
	var args []any
	for _, ph := range p.Phones {
		if n := people.NormalizePhone(ph, ""); n != "" {
			clauses = append(clauses, `i.id IN (SELECT identity_id FROM most_identity_key WHERE type = 'phone' AND value = ?)`)
			args = append(args, n)
		}
	}
	for _, e := range p.Emails {
		if n := people.NormalizeEmail(e); n != "" {
			clauses = append(clauses, `i.id IN (SELECT identity_id FROM most_identity_key WHERE type = 'email' AND value = ?)`)
			args = append(args, n)
		}
	}
	for _, r := range p.Refs {
		if r.Network == "" {
			continue
		}
		if r.NativeID != "" {
			clauses = append(clauses, `(i.network = ? AND i.native_id = ?)`)
			args = append(args, r.Network, r.NativeID)
		}
		if u := strings.TrimPrefix(strings.TrimSpace(r.Username), "@"); u != "" {
			clauses = append(clauses, `(i.network = ? AND lower(COALESCE(json_extract(i.extra, '$.handle'), '')) = lower(?))`)
			args = append(args, r.Network, u)
		}
	}
	// Canonical keys (people.md "Connect codes"): a scanned link or username equal to an
	// identity's own key or to a link on one of the user's contact cards.
	keys := people.ScanKeys(p.URLs, "", "", "")
	for _, r := range p.Refs {
		keys = append(keys, people.ScanKeys(nil, r.Network, r.NativeID, r.Username)...)
	}
	if len(keys) > 0 {
		ids, err := people.IdentitiesByKeys(ctx, c.Store.DB, keys)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			clauses = append(clauses, `i.id = ?`)
			args = append(args, id)
		}
	}
	if p.Bitchat != "" {
		v, err := bitchat.ParseVerifyURL(p.Bitchat)
		if err != nil {
			return nil, err
		}
		res.Bitchat = &BitchatScan{Valid: v.Valid(time.Now(), bitchat.VerifyMaxAge), Fingerprint: v.Fingerprint(),
			PeerID: v.PeerID().String(), Nickname: v.Nickname}
		clauses = append(clauses, `i.id IN (SELECT identity_id FROM most_identity_key WHERE type = ? AND value = ?)`)
		args = append(args, bitchat.Network, v.Fingerprint())
	}
	if len(clauses) == 0 {
		return res, nil
	}
	rows, err := c.Store.DB.QueryContext(ctx, `
		SELECT DISTINCT pi.person_id FROM most_identity i
		JOIN most_person_identity pi ON pi.identity_id = i.id
		JOIN most_person p ON p.id = pi.person_id AND p.is_self = 0
		WHERE `+strings.Join(clauses, " OR ")+` ORDER BY pi.person_id LIMIT 10`, args...)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	ps, err := c.people.Summaries(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if s := ps[id]; s != nil {
			res.Persons = append(res.Persons, s)
		}
	}
	return res, nil
}

type connectSaveParams struct {
	Name     string   `json:"name"`
	Phones   []string `json:"phones"`
	Emails   []string `json:"emails"`
	URLs     []string `json:"urls"`
	Network  string   `json:"network"`
	NativeID string   `json:"native_id"`
	Username string   `json:"username"`
	// PersonID links the card to an existing person; 0 makes it a contact of its own.
	PersonID int64 `json:"person_id"`
}

// connectSave writes a scanned code as a contact card on the device and returns its identity and
// person. It makes no network call.
func (c *Core) connectSave(ctx context.Context, p connectSaveParams) (map[string]int64, error) {
	var phones, emails, urls []string
	for _, ph := range p.Phones {
		if n := people.NormalizePhone(ph, ""); n != "" && !containsStr(phones, n) {
			phones = append(phones, n)
		}
	}
	for _, e := range p.Emails {
		if n := people.NormalizeEmail(e); n != "" && !containsStr(emails, n) {
			emails = append(emails, n)
		}
	}
	for _, u := range p.URLs {
		if u = strings.TrimSpace(u); u != "" && !containsStr(urls, u) {
			urls = append(urls, u)
		}
	}
	username := strings.TrimPrefix(strings.TrimSpace(p.Username), "@")
	name := strings.TrimSpace(p.Name)
	if len(phones) == 0 && len(emails) == 0 && len(urls) == 0 && username == "" && p.NativeID == "" {
		return nil, errors.New("this code has nothing to save")
	}
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: QRContactsAccount, Kind: "contacts", Network: QRContactsNetwork,
		RemoteName: "Scanned codes"}); err != nil {
		return nil, err
	}
	// The same code saved twice is the same card.
	sorted := func(l []string) []string { l = append([]string(nil), l...); sort.Strings(l); return l }
	sum := sha256.Sum256([]byte(strings.Join([]string{strings.Join(sorted(phones), ","), strings.Join(sorted(emails), ","),
		strings.Join(sorted(urls), ","), p.Network, p.NativeID, strings.ToLower(username)}, "|")))
	native := "scan/" + hex.EncodeToString(sum[:8])
	id, _, err := c.Store.EnsureIdentity(ctx, QRContactsNetwork, native, "")
	if err != nil {
		return nil, err
	}
	if name == "" && username != "" {
		name = username
	}
	if err = c.Store.SetIdentityName(ctx, id, name); err != nil {
		return nil, err
	}
	for _, ph := range phones {
		if err = c.Store.AddIdentityKey(ctx, id, "phone", ph); err != nil {
			return nil, err
		}
	}
	for _, e := range emails {
		if err = c.Store.AddIdentityKey(ctx, id, "email", e); err != nil {
			return nil, err
		}
	}
	extra := map[string]any{}
	if username != "" {
		extra["handle"] = username
	}
	if len(urls) > 0 {
		extra["urls"] = urls
	}
	if p.Network != "" {
		extra["network"] = p.Network
	}
	if p.NativeID != "" {
		extra["native_id"] = p.NativeID
	}
	raw, _ := json.Marshal(extra)
	if _, err = c.Store.DB.ExecContext(ctx, `UPDATE most_identity SET extra = ? WHERE id = ?`, string(raw), id); err != nil {
		return nil, err
	}
	if err = c.Store.AddIdentitySource(ctx, id, QRContactsAccount, store.OriginCard, "", 0); err != nil {
		return nil, err
	}
	var person int64
	var change *people.Change
	if p.PersonID != 0 {
		person, change, err = c.people.Merge(ctx, []int64{p.PersonID}, []int64{id})
		if err != nil {
			return nil, err
		}
	} else {
		if change, err = c.people.Recompute(ctx); err != nil {
			return nil, err
		}
		if person, err = people.Resolve(ctx, c.Store, id); err != nil {
			return nil, err
		}
	}
	c.publishPeopleChange(change)
	return map[string]int64{"identity_id": id, "person_id": person}, nil
}

type connectMessageParams struct {
	Network   string `json:"network"`
	AccountID string `json:"account_id"`
	// NativeID is the network's user ID when the code carries it (Discord, Messenger, LinkedIn).
	NativeID string `json:"native_id"`
	// Identifier is a phone number (E.164) or "@username" the network resolves, or an email address
	// on a network that starts chats by email (Capabilities.StartByEmail).
	Identifier string `json:"identifier"`
}

// connectMessage starts (or finds) the 1:1 a scanned code names. It runs only on the user's tap of
// "Message on <network>", and is the only Connect call that reaches a network.
func (c *Core) connectMessage(p connectMessageParams) (*store.Conversation, error) {
	if !isChatNetwork(p.Network) {
		return nil, fmt.Errorf("%s can't start chats from mux", networkDisplayName(p.Network))
	}
	if email := people.NormalizeEmail(strings.TrimSpace(p.Identifier)); p.NativeID == "" && email != "" {
		// An email has no lookup on its own; only a connector that opens a DM from one takes it.
		if !networks.StartsByEmail(p.Network) {
			return nil, fmt.Errorf("%s can't start a chat from an email address", networkDisplayName(p.Network))
		}
		accountID := p.AccountID
		if accountID == "" {
			caps := c.chatCaps(p.Network)
			if !caps.StartChat {
				return nil, errors.New(caps.StartReason)
			}
			accountID = caps.AccountID
		}
		return c.startChatByEmail(p.Network, accountID, email)
	}
	identityID, accountID, err := c.connectIdentity(p, false)
	if err != nil {
		return nil, err
	}
	return c.startChat(identityID, accountID)
}

// connectOpen records the identity a scanned code names and returns its person (people.md
// "Connect codes"). It runs only on the user's tap of "Open profile".
func (c *Core) connectOpen(p connectMessageParams) (map[string]int64, error) {
	if strings.Contains(strings.TrimSpace(p.Identifier), "@") && !strings.HasPrefix(strings.TrimSpace(p.Identifier), "@") {
		return nil, errors.New("an email address has no profile to look up")
	}
	identityID, _, err := c.connectIdentity(p, true)
	if err != nil {
		return nil, err
	}
	person, err := people.Resolve(c.ctx, c.Store, identityID)
	if err != nil {
		return nil, err
	}
	c.markPeopleDirty()
	return map[string]int64{"identity_id": identityID, "person_id": person}, nil
}

// connectIdentity finds or records the identity a scanned code names on its network, for a
// logged-in account: by the network ID it carries, with no request, or by one identifier lookup.
// With lookup, the identity gets a lookup source for that account.
func (c *Core) connectIdentity(p connectMessageParams, lookup bool) (int64, string, error) {
	accountID := p.AccountID
	if accountID == "" {
		caps := c.chatCaps(p.Network)
		if !caps.StartChat {
			return 0, "", errors.New(caps.StartReason)
		}
		accountID = caps.AccountID
	}
	if p.NativeID != "" {
		mx := string(localmx.GhostMXID(p.Network, networkid.UserID(p.NativeID)))
		var identityID int64
		err := c.Store.DB.QueryRowContext(c.ctx, `SELECT id FROM most_identity WHERE network = ? AND native_id = ?`, p.Network, p.NativeID).Scan(&identityID)
		if err != nil {
			if identityID, _, err = c.Store.EnsureIdentity(c.ctx, p.Network, p.NativeID, mx); err != nil {
				return 0, "", err
			}
			c.markPeopleDirty()
		}
		if lookup {
			if err = c.Store.UseIdentity(c.ctx, identityID, accountID); err != nil {
				return 0, "", err
			}
		}
		return identityID, accountID, nil
	}
	identifier := strings.TrimSpace(p.Identifier)
	if identifier == "" {
		return 0, "", errors.New("this code names no one to look up")
	}
	t := c.directoryTarget(accountID)
	if t == nil {
		return 0, "", errors.New("that account isn't logged in")
	}
	// Opening a profile takes only an exact identifier lookup, never a search's first result.
	if lookup && !t.CanResolve(identifier) {
		return 0, "", fmt.Errorf("%s can't look that up", networkDisplayName(p.Network))
	}
	ctx, cancel := context.WithTimeout(c.ctx, 45*time.Second)
	defer cancel()
	res := c.live().RunNow(ctx, fmt.Sprint("connect", searchSeq.Add(1)), t, identifier, nil)
	if len(res.Hits) == 0 && res.Error != "" {
		return 0, "", errors.New(res.Error)
	}
	if len(res.Hits) == 0 && (res.State == "backoff" || res.State == "limited") {
		return 0, "", fmt.Errorf("%s is limiting lookups right now; try again later", networkDisplayName(p.Network))
	}
	if len(res.Hits) == 0 {
		// The lookup found no account for it (views.md "Connect"): "Not on Signal".
		return 0, "", fmt.Errorf("Not on %s", networkDisplayName(p.Network))
	}
	hit := res.Hits[0]
	if _, err := c.addLiveIdentity(accountID, hit.UserID); err != nil {
		return 0, "", err
	}
	return hit.IdentityID, accountID, nil
}

func (c *Core) handleConnect(method string, params json.RawMessage) (result any, ok bool, err error) {
	ok = true
	switch method {
	case "connect.self":
		res, err := c.selfCodes(c.ctx)
		return res, ok, err
	case "connect.match":
		p, err := parse[connectMatchParams](params)
		if err != nil {
			return nil, ok, err
		}
		res, err := c.connectMatch(c.ctx, p)
		return res, ok, err
	case "connect.save":
		p, err := parse[connectSaveParams](params)
		if err != nil {
			return nil, ok, err
		}
		res, err := c.connectSave(c.ctx, p)
		return res, ok, err
	case "connect.open":
		p, err := parse[connectMessageParams](params)
		if err != nil {
			return nil, ok, err
		}
		res, err := c.connectOpen(p)
		return res, ok, err
	case "connect.message":
		p, err := parse[connectMessageParams](params)
		if err != nil {
			return nil, ok, err
		}
		res, err := c.connectMessage(p)
		return res, ok, err
	}
	return nil, false, nil
}
