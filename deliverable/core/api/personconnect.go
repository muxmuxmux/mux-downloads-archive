package api

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/networks"
	"most/core/people"
	"most/core/sources/github"
	"most/core/store"
)

// The profile's Connect row (people.md "Connect and add", views.md "Header"): one action per network
// where the person can be added, each one tap and paced like the other network-side person actions.

// Connect option kinds.
const (
	// ConnectAdd adds the person on the network through the connector (a contact, a friend
	// request, a roster entry).
	ConnectAdd = "add"
	// ConnectStartChat opens a new direct chat (Matrix).
	ConnectStartChat = "start_chat"
	// ConnectPhoneContact opens the phone's new-contact screen, filled in; the app does it.
	ConnectPhoneContact = "phone_contact"
	// ConnectOpenApp opens the person's profile in the network's own app.
	ConnectOpenApp = "open_app"

	// ActionNetworkAdd is the person-history kind of a network add.
	ActionNetworkAdd = "network_add"
)

// ConnectOption is one button of the Connect row, or a quiet state where the person is already
// connected.
type ConnectOption struct {
	Kind        string `json:"kind"`
	Network     string `json:"network"`
	DisplayName string `json:"display_name"`
	AccountID   string `json:"account_id,omitempty"`
	IdentityID  int64  `json:"identity_id,omitempty"`
	// Label is the button's words ("Add friend"); State, when set, replaces the button with a
	// label ("Friends", "Request sent").
	Label string `json:"label"`
	State string `json:"state,omitempty"`
	// URL is the profile to open, for open_app.
	URL string `json:"url,omitempty"`
	// Name, Phones and Emails fill the phone's new-contact screen, for phone_contact.
	Name   string   `json:"name,omitempty"`
	Phones []string `json:"phones,omitempty"`
	Emails []string `json:"emails,omitempty"`
	// Confirm is what the confirmation says will happen on the network.
	Confirm string `json:"confirm,omitempty"`
}

// connectLabels are each network's button words, its connected and pending states, and what
// happens there.
var connectLabels = map[string]struct{ label, connected, pending, effect string }{
	"telegram": {"Add to Telegram contacts", "In Telegram contacts", "", "They're added to your Telegram contacts under the name Telegram knows. Your phone number isn't shared."},
	"discord":  {"Add friend", "Friends", "Request sent", "They get a friend request in Discord."},
	"xmpp":     {"Add to roster", "In roster", "Request sent", "They're added to your contacts and asked to share their presence with you."},
	"matrix":   {"Start chat", "", "", "A new private chat is created and they're invited to it."},
	"steam":    {"Add friend", "Friends", "Request sent", "They get a friend request in Steam."},
	"github":   {"Follow", "Following", "", "You follow them on GitHub. GitHub tells them."},
}

// openAppLabels are the networks whose add or follow happens in their own app.
var openAppLabels = map[string]string{"linkedin": "Open in LinkedIn", "messenger": "Open in Facebook", "instagram": "Open in Instagram", "x": "Open in X"}

// connectedRelations are the directory relations that mean the person is already connected.
var connectedRelations = map[string]bool{"contact": true, "friend": true, "connection": true}

var (
	safeProfileHandle = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	cardNetworks      = map[string]bool{"androidcontacts": true, "maccontacts": true, "qrcontacts": true}
)

// connectOptions lists the person's Connect row in the active profile.
func (c *Core) connectOptions(personID int64, profileID string) ([]*ConnectOption, error) {
	d, err := c.people.Person(c.ctx, personID)
	if err != nil {
		return nil, err
	} else if d == nil {
		return nil, errors.New("no such person")
	}
	out := []*ConnectOption{}
	if d.IsSelf {
		return out, nil
	}
	allowed, all, err := c.reads.ProfileAccounts(c.ctx, profileID)
	if err != nil {
		return nil, err
	}
	inProfile := func(accountID string) bool { return all || allowed[accountID] }
	seen := map[string]bool{}
	var hasCard bool
	var phones, emails []string
	for _, ii := range d.Identities {
		if cardNetworks[ii.Network] {
			hasCard = true
		}
		phones = appendNew(phones, ii.Phones...)
		emails = appendNew(emails, ii.Emails...)
	}
	for _, ii := range d.Identities {
		if store.IsInstagramStoryAuthor(ii.Network, ii.NativeID) || store.IsLinkedInArchiveIdentity(ii.Network, ii.NativeID) {
			continue
		}
		if lbl, ok := openAppLabels[ii.Network]; ok && !seen[ii.Network] {
			if u := profileLink(ii); u != "" {
				seen[ii.Network] = true
				opt := &ConnectOption{Kind: ConnectOpenApp, Network: ii.Network, DisplayName: networkDisplayName(ii.Network),
					IdentityID: ii.ID, Label: lbl, URL: u}
				if connectedBySource(ii, "") {
					opt.State = map[string]string{"linkedin": "Connected", "messenger": "Friends"}[ii.Network]
				}
				out = append(out, opt)
			}
			continue
		}
		words, ok := connectLabels[ii.Network]
		if !ok || seen[ii.Network] {
			continue
		}
		if ii.Network == github.Network {
			if opt := c.githubConnectOption(d, ii, inProfile); opt != nil {
				seen[ii.Network] = true
				out = append(out, opt)
			}
			continue
		}
		if ii.Network == steamNetwork {
			if !c.steamEnabled() || !networks.SteamCapabilities.AddContact.Supported {
				continue
			}
			for _, accountID := range c.connectAccounts(ii, inProfile) {
				opt := &ConnectOption{Kind: ConnectAdd, Network: ii.Network, DisplayName: "Steam", AccountID: accountID,
					IdentityID: ii.ID, Label: words.label, Confirm: words.effect}
				if connectedBySource(ii, accountID) {
					opt.State = words.connected
				} else if c.connectSent(d.ID, ii.Network, accountID) {
					opt.State = words.pending
				}
				seen[ii.Network] = true
				out = append(out, opt)
				break
			}
			continue
		}
		for _, accountID := range c.connectAccounts(ii, inProfile) {
			opt := &ConnectOption{Network: ii.Network, DisplayName: networkDisplayName(ii.Network), AccountID: accountID,
				IdentityID: ii.ID, Label: words.label, Confirm: words.effect}
			if ii.Network == "matrix" {
				if c.hasDirectChat(d, ii.ID, accountID) {
					continue
				}
				opt.Kind = ConnectStartChat
			} else {
				_, login, err := c.chatLogin(ii.Network, accountID)
				if err != nil || !networks.CanAddConnection(ii.Network, login) {
					continue
				}
				opt.Kind = ConnectAdd
				switch {
				case connectedBySource(ii, accountID):
					opt.State = words.connected
				default:
					switch networks.ConnectionState(c.ctx, ii.Network, login, networkid.UserID(ii.NativeID)) {
					case networks.ConnectionConnected:
						opt.State = words.connected
					case networks.ConnectionPending:
						opt.State = words.pending
					}
				}
			}
			seen[ii.Network] = true
			out = append(out, opt)
			break
		}
	}
	if len(phones)+len(emails) > 0 {
		opt := &ConnectOption{Kind: ConnectPhoneContact, Network: "androidcontacts", DisplayName: "Phone contacts",
			Label: "Add to phone contacts", Name: d.DisplayName, Phones: phones, Emails: emails}
		if hasCard {
			opt.State = "In your contacts"
		}
		out = append(out, opt)
	}
	return out, nil
}

// connectAccounts are the signed-in accounts in the profile that know the identity, the ones whose
// session can make the call.
func (c *Core) connectAccounts(ii *people.IdentityInfo, inProfile func(string) bool) []string {
	var out []string
	for _, s := range ii.Sources {
		if strings.HasPrefix(s.AccountID, "file-import/") || !inProfile(s.AccountID) || containsString(out, s.AccountID) {
			continue
		}
		if acc, err := c.Store.GetAccount(c.ctx, s.AccountID); err != nil || acc == nil || acc.Network != ii.Network || acc.State != "CONNECTED" {
			continue
		}
		out = append(out, s.AccountID)
	}
	return out
}

// connectedBySource: the account's directory already lists the identity as a contact, friend or
// connection (any account when accountID is "").
func connectedBySource(ii *people.IdentityInfo, accountID string) bool {
	for _, s := range ii.Sources {
		if s.Origin == store.OriginDirectory && connectedRelations[s.Relation] && (accountID == "" || s.AccountID == accountID) {
			return true
		}
	}
	return false
}

// hasDirectChat: the person already has a 1:1 with this identity on the account, so Message is enough.
func (c *Core) hasDirectChat(d *people.PersonDetail, identityID int64, accountID string) bool {
	for _, ch := range d.Channels {
		if ch.AccountID == accountID && ch.Kind == "dm" {
			return true
		}
	}
	return false
}

// profileLink is the person's profile on a network whose add or follow happens in its own app.
func profileLink(ii *people.IdentityInfo) string {
	handle := ii.Username
	if handle != "" && !safeProfileHandle.MatchString(handle) {
		handle = ""
	}
	switch ii.Network {
	case "linkedin":
		if handle != "" {
			return "https://www.linkedin.com/in/" + url.PathEscape(handle) + "/"
		}
	case "messenger":
		if allDigits.MatchString(ii.NativeID) {
			return "https://www.facebook.com/profile.php?id=" + ii.NativeID
		}
	case "instagram":
		if handle != "" {
			return "https://www.instagram.com/" + url.PathEscape(handle) + "/"
		}
	case "x":
		if handle != "" {
			return "https://x.com/" + url.PathEscape(handle)
		}
		if allDigits.MatchString(ii.NativeID) {
			return "https://x.com/i/user/" + ii.NativeID
		}
	}
	return ""
}

// connectPerson runs one Connect action (people.md "Connect and add"): paced, logged, never retried.
func (c *Core) connectPerson(personID int64, profileID, network, accountID string, identityID int64) (any, error) {
	opts, err := c.connectOptions(personID, profileID)
	if err != nil {
		return nil, err
	}
	var opt *ConnectOption
	for _, o := range opts {
		if o.Network == network && o.AccountID == accountID && o.IdentityID == identityID && (o.Kind == ConnectAdd || o.Kind == ConnectStartChat) {
			opt = o
		}
	}
	if opt == nil {
		return nil, errors.New("this connect action is unavailable")
	}
	if opt.State != "" {
		return nil, errors.New("already " + strings.ToLower(opt.State))
	}
	if !c.chatBlockingMu.TryLock() {
		return nil, errors.New("another action on a person is in progress")
	}
	defer c.chatBlockingMu.Unlock()
	if err = c.personActionPace(network, accountID); err != nil {
		return nil, err
	}
	ident, err := c.Store.GetIdentity(c.ctx, identityID)
	if err != nil || ident == nil {
		return nil, errors.New("no such identity")
	}
	if network == steamNetwork {
		// The Android Steam transport makes the request (steam.connect_target, steam.connect_done).
		return nil, errors.New("Steam friend requests run on the phone")
	}
	if network == github.Network {
		acc := c.githubAccountByID(accountID)
		if acc == nil {
			return nil, errors.New("this GitHub account isn't running")
		}
		err := acc.Follow(c.ctx, ident.NativeID)
		c.logConnect(personID, network, accountID, err)
		if err != nil {
			return nil, err
		}
		return map[string]any{}, nil
	}
	if opt.Kind == ConnectStartChat {
		conv, err := c.startChat(identityID, accountID)
		c.logConnect(personID, network, accountID, err)
		if err != nil {
			return nil, err
		}
		return map[string]any{"conversation_id": conv.ID}, nil
	}
	_, login, err := c.chatLogin(network, accountID)
	if err != nil {
		return nil, err
	}
	err = networks.AddConnection(c.ctx, network, login, networkid.UserID(ident.NativeID))
	c.logConnect(personID, network, accountID, err)
	if err != nil {
		return nil, fmt.Errorf("%s did not confirm: %w", networkName(network), err)
	}
	return map[string]any{}, nil
}

func (c *Core) logConnect(personID int64, network, accountID string, result error) {
	keys, err := c.Store.PersonAnchorKeys(c.ctx, personID)
	if err != nil {
		return
	}
	detail := "ok"
	if result != nil {
		detail = "failed: " + firstLine(result.Error())
	}
	if err = c.Store.LogPersonAction(c.ctx, ActionNetworkAdd, network, accountID, keys, detail); err != nil {
		c.log.Warn().Err(err).Msg("Failed to record a person action")
	}
}

func appendNew(list []string, values ...string) []string {
	for _, v := range values {
		if v != "" && !containsString(list, v) {
			list = append(list, v)
		}
	}
	return list
}

func containsString(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// githubConnectOption is Follow on an account in the profile that granted user:follow, else Open
// on GitHub. Opening a profile makes no GitHub call: Following is mux's own last confirmed follow.
func (c *Core) githubConnectOption(d *people.PersonDetail, ii *people.IdentityInfo, inProfile func(string) bool) *ConnectOption {
	if !loginOK(ii.NativeID) {
		return nil
	}
	words := connectLabels[github.Network]
	for _, acc := range c.githubAccounts() {
		if !inProfile(acc.ID()) || strings.EqualFold(acc.Login(), ii.NativeID) || !acc.CanFollow() {
			continue
		}
		opt := &ConnectOption{Kind: ConnectAdd, Network: github.Network, DisplayName: "GitHub", AccountID: acc.ID(),
			IdentityID: ii.ID, Label: words.label, Confirm: words.effect}
		if c.connectSent(d.ID, github.Network, acc.ID()) {
			opt.State = words.connected
		}
		return opt
	}
	return &ConnectOption{Kind: ConnectOpenApp, Network: github.Network, DisplayName: "GitHub", IdentityID: ii.ID,
		Label: "Open on GitHub", URL: "https://github.com/" + url.PathEscape(ii.NativeID)}
}

var githubFollowLogin = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)

func loginOK(login string) bool { return githubFollowLogin.MatchString(login) }

// connectSent reports whether the user's last add on this network and account succeeded.
func (c *Core) connectSent(personID int64, network, accountID string) bool {
	actions, err := c.Store.PersonActions(c.ctx, personID)
	if err != nil {
		return false
	}
	for _, a := range actions {
		if a.Kind == ActionNetworkAdd && a.Network == network && a.AccountID == accountID {
			return a.Detail == "ok"
		}
	}
	return false
}

// steamConnectTarget checks one Steam Add friend against the Connect row and returns the account
// and the peer for the Android transport.
func (c *Core) steamConnectTarget(personID int64, profileID, accountID string, identityID int64) (map[string]string, error) {
	opts, err := c.connectOptions(personID, profileID)
	if err != nil {
		return nil, err
	}
	for _, o := range opts {
		if o.Network == steamNetwork && o.AccountID == accountID && o.IdentityID == identityID && o.Kind == ConnectAdd {
			if o.State != "" {
				return nil, errors.New("already " + strings.ToLower(o.State))
			}
			ident, err := c.Store.GetIdentity(c.ctx, identityID)
			if err != nil || ident == nil || !steamID(ident.NativeID) {
				return nil, errors.New("not a Steam account")
			}
			return map[string]string{"id": accountID, "peer": ident.NativeID}, nil
		}
	}
	return nil, errors.New("this connect action is unavailable")
}
