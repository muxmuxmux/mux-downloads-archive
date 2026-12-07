package api

import (
	"context"
	"slices"
	"sort"
	"strings"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/directory"
	"most/core/localmx"
	"most/core/networks"
	"most/core/people"
)

// bridgeTarget is one logged-in connector account as a directory.Target (directory.md "Directory
// sources"): its contact list, user search and identifier resolution through bridgev2's optional
// network interfaces. Results become identities through the store, never through portals, so no
// conversation is created.
type bridgeTarget struct {
	network   string
	accountID string
	bridgeID  string
	login     *bridgev2.UserLogin
	// listPage, when set, replaces GetContactList (a network-specific paged directory).
	listPage func(ctx context.Context, cursor string, size int) (directory.Page, error)
	// noList turns the directory off for this account (Google Messages beside phone contacts).
	noList         bool
	rememberAvatar func(*bridgeTarget, networkid.UserID, *bridgev2.Avatar)
	// roster is the account's roster reads, nil when the network has none (directory.md "Rosters").
	roster rosterSource
}

func (t *bridgeTarget) Network() string   { return t.network }
func (t *bridgeTarget) AccountID() string { return t.accountID }

func (t *bridgeTarget) CanList() bool {
	if t.noList {
		return false
	}
	if t.listPage != nil {
		return true
	}
	_, ok := t.login.Client.(bridgev2.ContactListingNetworkAPI)
	return ok
}

// noSearch lists networks whose connector search most never calls (directory.md "Directory
// sources"): LINE's looks every query up as a LINE ID and reloads the whole friends list.
var noSearch = map[string]bool{"line": true}

func (t *bridgeTarget) CanSearch() bool {
	if noSearch[t.network] {
		return false
	}
	_, ok := t.login.Client.(bridgev2.UserSearchingNetworkAPI)
	return ok
}

// resolvable lists the identifier kinds each network resolves.
var resolvable = map[string][]string{
	"whatsapp":  {"phone"},
	"telegram":  {"phone", "username"},
	"gmessages": {"phone"},
	"slack":     {"email"},
	"x":         {"username"}, // an @handle (chat-networks.md "X")
	// A phone number: the device's Signal contacts first, else one contact discovery (CDSI)
	// request to Signal's enclave (directory.md "Signal contact discovery").
	"signal": {"phone"},
}

func (t *bridgeTarget) CanResolve(identifier string) bool {
	if _, ok := t.login.Client.(bridgev2.IdentifierResolvingNetworkAPI); !ok {
		return false
	}
	kind := directory.LooksLikeIdentifier(identifier)
	for _, k := range resolvable[t.network] {
		if k == kind {
			return true
		}
	}
	return false
}

func (t *bridgeTarget) ListPage(ctx context.Context, cursor string, size int) (directory.Page, error) {
	if t.listPage != nil {
		return t.listPage(ctx, cursor, size)
	}
	api, ok := t.login.Client.(bridgev2.ContactListingNetworkAPI)
	if !ok {
		return directory.Page{Completion: directory.PagePartial}, nil
	}
	resp, err := api.GetContactList(ctx)
	if err != nil {
		return directory.Page{}, err
	}
	if err := ctx.Err(); err != nil {
		return directory.Page{}, err
	}
	// These pinned list APIs read the entire local or provider address book, or return an error.
	// Other optional lists can omit failed lookups or return an uninitialized or stale cache.
	// Google Messages returns cached contacts without an error when the paired phone is offline.
	completion := directory.PagePartial
	switch t.network {
	case "whatsapp", "telegram":
		completion = directory.PageComplete
	}
	for _, contact := range resp {
		if contact == nil || contact.UserID == "" {
			completion = directory.PagePartial
			break
		}
	}
	return directory.Page{Entries: t.entries(resp, "directory"), Completion: completion}, nil
}

func (t *bridgeTarget) Search(ctx context.Context, query string) ([]directory.Entry, error) {
	api, ok := t.login.Client.(bridgev2.UserSearchingNetworkAPI)
	if !ok {
		return nil, nil
	}
	resp, err := api.SearchUsers(ctx, query)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return t.entries(resp, "search"), nil
}

func (t *bridgeTarget) Resolve(ctx context.Context, identifier string) (*directory.Entry, error) {
	api, ok := t.login.Client.(bridgev2.IdentifierResolvingNetworkAPI)
	if !ok {
		return nil, nil
	}
	if directory.LooksLikeIdentifier(identifier) == "phone" {
		identifier = "+" + digitsOf(identifier)
	}
	resp, err := api.ResolveIdentifier(ctx, strings.TrimPrefix(strings.TrimPrefix(identifier, "https://"), "t.me/"), false)
	if err != nil || resp == nil {
		return nil, err
	}
	es := t.entries([]*bridgev2.ResolveIdentifierResponse{resp}, "")
	if len(es) == 0 {
		return nil, nil
	}
	return &es[0], nil
}

func digitsOf(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// relationOf is the directory relation of a network's contact list (directory.md "Directory
// sources").
var relationOf = map[string]string{"whatsapp": "address_book", "telegram": "contact", "gmessages": "address_book", "slack": "member",
	"signal": "contact", "discord": "friend"}

// entries turns connector results into directory entries, skipping the account's own user.
func (t *bridgeTarget) entries(resp []*bridgev2.ResolveIdentifierResponse, kind string) []directory.Entry {
	out := make([]directory.Entry, 0, len(resp))
	seen := map[networkid.UserID]bool{}
	photos := 0
	for _, r := range resp {
		if r == nil || r.UserID == "" || seen[r.UserID] || t.login.Client.IsThisUser(context.Background(), r.UserID) {
			continue
		}
		seen[r.UserID] = true
		e := directory.Entry{UserID: string(r.UserID)}
		e.Network = t.network
		e.NativeID = string(r.UserID)
		e.MXID = string(localmx.GhostMXID(t.bridgeID, r.UserID))
		e.Extra = map[string]string{}
		var identifiers []string
		if r.Ghost != nil {
			e.Name = r.Ghost.Name
			identifiers = append(identifiers, r.Ghost.Identifiers...)
		}
		if r.UserInfo != nil {
			if r.UserInfo.Name != nil && *r.UserInfo.Name != "" {
				e.Name = *r.UserInfo.Name
			}
			identifiers = append(identifiers, r.UserInfo.Identifiers...)
			if kind == "search" {
				photo := r.UserInfo.Avatar
				if t.rememberAvatar != nil {
					t.rememberAvatar(t, r.UserID, photo)
				}
				if photos < 16 && photo != nil && !photo.Remove && photo.ID != "" && photo.Get != nil {
					e.SearchAvatar = t.searchAvatar(photo.Get)
					photos++
				}
			}
		}
		e.Keys = people.KeysFromIdentifiers(identifiers)
		e.Keys = append(e.Keys, people.KeysFromNativeID(t.network, e.NativeID)...)
		for _, id := range identifiers {
			if u, ok := strings.CutPrefix(id, "telegram:"); ok && e.Extra["handle"] == "" {
				e.Extra["handle"] = u
			}
			// X reports a user's @handle as twitter:<handle> (chat-networks.md "X").
			if u, ok := strings.CutPrefix(id, "twitter:"); ok && u != "" && e.Extra["handle"] == "" {
				e.Extra["handle"] = u
			}
			// LinkedIn reports a member's public profile slug as linkedin-public:<slug>
			// (data-exports.md "File imports").
			if u, ok := strings.CutPrefix(id, "linkedin-public:"); ok && u != "" && t.network == "linkedin" && e.Extra["handle"] == "" {
				e.Extra["handle"] = u
			}
		}
		if kind == "directory" {
			e.Relation = relationOf[t.network]
		}
		out = append(out, e)
	}
	return out
}

func (t *bridgeTarget) searchAvatar(fetch func(context.Context) ([]byte, error)) func(context.Context) ([]byte, error) {
	login, client := t.login, t.login.Client
	return func(ctx context.Context) ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if login.User == nil || !slices.Contains(login.User.GetUserLogins(), login) ||
			login.Client != client || !client.IsLoggedIn() {
			return nil, nil
		}
		return fetch(ctx)
	}
}

// directoryTargets lists every logged-in chat account as a directory target, in account order.
func (c *Core) directoryTargets() []directory.Target {
	c.mu.Lock()
	handles := make(map[string]*bridgeHandle, len(c.bridges))
	for id, h := range c.bridges {
		if h.running {
			handles[id] = h
		}
	}
	c.mu.Unlock()
	phoneContacts := false
	if accts, err := c.Store.ListAccountsByNetwork(c.ctx, "androidcontacts"); err == nil && len(accts) > 0 {
		phoneContacts = true
	}
	var out []directory.Target
	for network, h := range handles {
		user, err := h.br.GetUserByMXID(c.ctx, localmx.OwnerMXID)
		if err != nil || user == nil {
			continue
		}
		for _, l := range user.GetUserLogins() {
			if l.Client == nil || !l.Client.IsLoggedIn() {
				continue
			}
			t := &bridgeTarget{network: network, accountID: localmx.AccountID(h.mx.BridgeID, l.ID), bridgeID: h.mx.BridgeID, login: l}
			// Every network's search avatar can be kept for the result the user then opens
			// (directory.md "Live search").
			t.rememberAvatar = c.rememberSearchAvatar
			if network == "gmessages" && phoneContacts {
				t.noList = true // the same address book is read directly
			}
			if lp := c.nativeDirectory(network, l); lp != nil {
				t.listPage = lp
			}
			t.roster = c.rosterOf(network, t.accountID, h.mx, h.br, l)
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].AccountID() < out[j].AccountID() })
	return out
}

// directoryTarget returns the target of one account.
func (c *Core) directoryTarget(accountID string) directory.Target {
	for _, t := range c.directoryTargets() {
		if t.AccountID() == accountID {
			return t
		}
	}
	return nil
}

// directoryReady is the chat-first rule (directory.md "Rate limits"): the account is connected,
// not backfilling, connected for at least 2 minutes, and the user has not sent on it in the last
// 2 minutes.
func (c *Core) directoryReady(accountID string) bool {
	c.dir.mu.Lock()
	since, ok := c.dir.connectedSince[accountID]
	c.dir.mu.Unlock()
	if !ok || time.Since(since) < 2*time.Minute {
		return false
	}
	cut := time.Now().Add(-2 * time.Minute).UnixMilli()
	var recent int
	_ = c.Store.DB.QueryRowContext(c.ctx, `SELECT COUNT(*) FROM most_item WHERE account_id = ? AND from_me = 1 AND ts > ?`, accountID, cut).Scan(&recent)
	return recent == 0
}

// noteConnected remembers when an account last became connected.
func (c *Core) noteConnected(accountID string, connected bool) {
	c.dir.mu.Lock()
	defer c.dir.mu.Unlock()
	if c.dir.connectedSince == nil {
		c.dir.connectedSince = map[string]time.Time{}
	}
	if !connected {
		delete(c.dir.connectedSince, accountID)
	} else if _, ok := c.dir.connectedSince[accountID]; !ok {
		c.dir.connectedSince[accountID] = time.Now()
	}
}

// nativeDirectory returns a network's own paged directory where the connector lists none, or nil.
func (c *Core) nativeDirectory(network string, login *bridgev2.UserLogin) func(ctx context.Context, cursor string, size int) (directory.Page, error) {
	n, err := networks.Get(network)
	if err != nil || n.Directory == nil {
		return nil
	}
	return func(ctx context.Context, cursor string, size int) (directory.Page, error) {
		page, err := n.Directory(ctx, login, cursor, size)
		for i := range page.Entries {
			if page.Entries[i].MXID == "" {
				page.Entries[i].MXID = string(localmx.GhostMXID(network, networkid.UserID(page.Entries[i].NativeID)))
			}
		}
		return page, err
	}
}
