package api

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/provisionutil"
	"maunium.net/go/mautrix/event"

	"most/core/localmx"
	"most/core/networks"
	"most/core/people"
	"most/core/store"
)

// Starting 1:1 chats and creating groups (chat-networks.md "Starting chats and groups",
// views.md "New conversation" and "Reply channel"). Nothing here runs unless the UI asks, and the
// UI asks only after an explicit tap.

// NetworkChatCaps is what one network can do for new conversations.
type NetworkChatCaps struct {
	Network     string `json:"network"`
	DisplayName string `json:"display_name"`
	// AccountID is the logged-in account new chats go through ("" when there is none).
	AccountID string `json:"account_id,omitempty"`
	// StartChat reports whether a 1:1 can be started; StartReason says why not.
	StartChat   bool   `json:"start_chat"`
	StartReason string `json:"start_reason,omitempty"`
	// CreateGroup reports whether groups can be created; GroupReason says why not.
	CreateGroup bool   `json:"create_group"`
	GroupReason string `json:"group_reason,omitempty"`
	// Group limits: other members besides the user (0 = no limit), and whether a name is required.
	GroupType         string `json:"group_type,omitempty"`
	GroupMinMembers   int    `json:"group_min_members,omitempty"`
	GroupMaxMembers   int    `json:"group_max_members,omitempty"`
	GroupNameAllowed  bool   `json:"group_name_allowed"`
	GroupNameRequired bool   `json:"group_name_required,omitempty"`
	GroupNameMaxLen   int    `json:"group_name_max_len,omitempty"`
	// Accounts is what each logged-in account can do, so the user can pick which one starts a chat.
	Accounts []AccountChatCaps `json:"accounts,omitempty"`
}

func networkDisplayName(network string) string {
	if n, err := networks.Get(network); err == nil {
		return n.DisplayName
	}
	// The sources that are not bridge networks, named as the app names them (NetworkSpecs.kt).
	switch network {
	case "gmail":
		return "Gmail"
	case "outlook":
		return "Outlook"
	case "imap":
		return "IMAP"
	case "pop3":
		return "POP3"
	case "github":
		return "GitHub"
	case "bitchat":
		return "Bitchat"
	case "localsend":
		return "LocalSend"
	case "kdeconnect":
		return "KDE Connect"
	case "quickshare":
		return "Quick Share"
	case "androidcalllog":
		return "Phone"
	case "androidsms":
		return "Phone SMS"
	case "matrix":
		return "Matrix"
	case "imessage":
		return "iMessage"
	}
	return network
}

// chatLogin returns a logged-in bridgev2 login of a network: the one of accountID when given and
// logged in, otherwise the first logged-in one by login ID.
func (c *Core) chatLogin(network, accountID string) (*bridgeHandle, *bridgev2.UserLogin, error) {
	h, logins, err := c.chatLogins(network)
	if err != nil {
		return h, nil, err
	}
	for _, l := range logins {
		if accountID != "" && localmx.AccountID(network, l.ID) == accountID {
			return h, l, nil
		}
	}
	return h, logins[0], nil
}

// selectedChatLogin refuses to create a conversation through a different account after an
// explicit choice. The empty legacy choice still uses the first account.
func (c *Core) selectedChatLogin(network, accountID string) (*bridgev2.UserLogin, error) {
	_, login, err := c.chatLogin(network, accountID)
	if err == nil && accountID != "" && localmx.AccountID(network, login.ID) != accountID {
		return nil, errors.New("the selected account is no longer connected")
	}
	return login, err
}

// chatLogins returns a network's running bridge and every logged-in login, by login ID, or why
// there is none.
func (c *Core) chatLogins(network string) (*bridgeHandle, []*bridgev2.UserLogin, error) {
	name := networkDisplayName(network)
	h, err := c.bridge(network)
	if err != nil {
		c.mu.Lock()
		known := c.bridges[network] != nil
		c.mu.Unlock()
		if !known {
			return nil, nil, fmt.Errorf("%s isn't available in mux", name)
		}
		return nil, nil, fmt.Errorf("%s isn't running right now", name)
	}
	user, err := h.br.GetUserByMXID(c.ctx, localmx.OwnerMXID)
	if err != nil {
		return nil, nil, err
	}
	all := user.GetUserLogins()
	sort.Slice(all, func(i, j int) bool { return all[i].ID < all[j].ID })
	var logins []*bridgev2.UserLogin
	for _, l := range all {
		if l.Client != nil && l.Client.IsLoggedIn() {
			logins = append(logins, l)
		}
	}
	if len(logins) == 0 {
		return h, nil, fmt.Errorf("Not logged in to %s", name)
	}
	return h, logins, nil
}

// AccountChatCaps is what one logged-in account of a network can do for new conversations.
type AccountChatCaps struct {
	AccountID   string `json:"account_id"`
	StartChat   bool   `json:"start_chat"`
	CreateGroup bool   `json:"create_group"`
}

// chatCaps answers what a network can do for new conversations, merged across every logged-in
// account (views.md "New conversation"): it can start a chat or create a group when any account
// can, and AccountID is the first account that can start chats.
func (c *Core) chatCaps(network string) *NetworkChatCaps {
	caps := &NetworkChatCaps{Network: network, DisplayName: networkDisplayName(network)}
	h, logins, err := c.chatLogins(network)
	if err != nil {
		caps.StartReason, caps.GroupReason = err.Error(), err.Error()
		return caps
	}
	prov := h.br.Network.GetCapabilities().Provisioning
	groupType := providerGroupType(network)
	group, hasGroup := prov.GroupCreation[groupType]
	var accounts []AccountChatCaps
	for _, l := range logins {
		ac := AccountChatCaps{AccountID: localmx.AccountID(network, l.ID)}
		if _, ok := l.Client.(bridgev2.IdentifierResolvingNetworkAPI); ok && prov.ResolveIdentifier.CreateDM {
			ac.StartChat = true
		}
		if _, ok := l.Client.(bridgev2.GroupCreatingNetworkAPI); ok && hasGroup {
			ac.CreateGroup = true
		}
		accounts = append(accounts, ac)
	}
	mergeChatCaps(caps, accounts)
	if caps.CreateGroup {
		caps.GroupType = groupType
		caps.GroupMinMembers = max(group.Participants.MinLength, 1)
		caps.GroupMaxMembers = group.Participants.MaxLength
		caps.GroupNameAllowed, caps.GroupNameRequired = group.Name.Allowed, group.Name.Required
		if group.Name.Allowed {
			caps.GroupNameMaxLen = group.Name.MaxLength
		}
	} else {
		caps.GroupReason = fmt.Sprintf("%s can't create groups from mux", caps.DisplayName)
	}
	return caps
}

func providerGroupType(network string) string {
	if network == "googlechat" {
		return "space"
	}
	return "group"
}

// mergeChatCaps sets a network's capabilities from its accounts' (in login ID order): any account
// that can start a chat or create a group makes the network able to, and AccountID is the first
// account that can start chats, else the first account.
func mergeChatCaps(caps *NetworkChatCaps, accounts []AccountChatCaps) {
	caps.Accounts = accounts
	for _, ac := range accounts {
		if ac.StartChat && !caps.StartChat {
			caps.StartChat, caps.AccountID = true, ac.AccountID
		}
		caps.CreateGroup = caps.CreateGroup || ac.CreateGroup
	}
	if caps.AccountID == "" && len(accounts) > 0 {
		caps.AccountID = accounts[0].AccountID
	}
	if !caps.StartChat {
		caps.StartReason = fmt.Sprintf("%s can't start new chats from mux", caps.DisplayName)
	}
}

// startAccounts lists the accounts of caps that can start a chat, those that already know the
// identity first (directory.md "Provenance"), then by account ID.
func startAccounts(caps *NetworkChatCaps, ii *people.IdentityInfo) []string {
	knows := map[string]bool{}
	for _, s := range ii.Sources {
		knows[s.AccountID] = true
	}
	var out []string
	for _, ac := range caps.Accounts {
		if ac.StartChat {
			out = append(out, ac.AccountID)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return knows[out[i]] && !knows[out[j]] })
	return out
}

// allChatCaps lists the capabilities of every chat network linked into the core.
func (c *Core) allChatCaps() []*NetworkChatCaps {
	out := []*NetworkChatCaps{}
	for _, id := range networks.IDs() {
		out = append(out, c.chatCaps(id))
	}
	return out
}

// NewChatOption is a network a 1:1 with a person can be started on (views.md "Reply channel").
type NewChatOption struct {
	Network           string `json:"network"`
	DisplayName       string `json:"display_name"`
	AccountID         string `json:"account_id,omitempty"`
	IdentityID        int64  `json:"identity_id"`
	Handle            string `json:"handle"`
	Address           string `json:"address,omitempty"`
	ProfileURL        string `json:"profile_url,omitempty"`
	SteamStatus       string `json:"steam_status,omitempty"`
	SteamGame         string `json:"steam_game,omitempty"`
	SteamInGame       bool   `json:"steam_in_game,omitempty"`
	SteamRichPresence string `json:"steam_rich_presence,omitempty"`
	SteamLastOnline   int64  `json:"steam_last_online,omitempty"`
	Available         bool   `json:"available"`
	Reason            string `json:"reason,omitempty"`
	// Known says how the identity is known when there is no conversation yet ("In your LinkedIn
	// connections", directory.md "Provenance").
	Known string `json:"known,omitempty"`
	// Media is what the network takes in a 1:1, so the composer offers it before the chat exists
	// (chat-networks.md "Sending media"); nil when unknown.
	Media *MediaFeatures `json:"media,omitempty"`
}

// isChatNetwork reports whether network is a bridge network linked into this build.
func isChatNetwork(network string) bool {
	_, err := networks.Get(network)
	return err == nil
}

// bestIdentity orders a person's identities on one network for starting a chat: phone JIDs before
// LIDs on WhatsApp, identities with a phone before those without, then by row ID.
func identityRank(ii *people.IdentityInfo) int {
	r := 0
	if strings.HasPrefix(ii.NativeID, "lid-") || strings.HasPrefix(ii.NativeID, "bot-") {
		r += 2
	}
	if len(ii.Phones) == 0 {
		r++
	}
	return r
}

// newChatOptions lists, for a person, every chat network they have an identity on but no 1:1 with,
// with whether a chat can be started there and why not.
func (c *Core) newChatOptions(d *people.PersonDetail) []*NewChatOption {
	have := map[string]bool{}
	for _, ch := range d.Channels {
		have[ch.Network] = true
	}
	byNetwork := map[string]*people.IdentityInfo{}
	for _, ii := range d.Identities {
		if !isChatNetwork(ii.Network) || have[ii.Network] || store.IsInstagramStoryAuthor(ii.Network, ii.NativeID) || store.IsLinkedInArchiveIdentity(ii.Network, ii.NativeID) {
			continue
		}
		if d.IsSelf {
			accountID := localmx.AccountID(ii.Network, networkid.UserLoginID(ii.NativeID))
			account, err := c.Store.GetAccount(c.ctx, accountID)
			if err != nil || account == nil || account.LoginID != ii.NativeID {
				continue
			}
		}
		if cur := byNetwork[ii.Network]; cur == nil || identityRank(ii) < identityRank(cur) {
			byNetwork[ii.Network] = ii
		}
	}
	out := []*NewChatOption{}
	for _, network := range networks.IDs() {
		ii := byNetwork[network]
		if ii == nil {
			continue
		}
		opt := &NewChatOption{Network: network, DisplayName: networkDisplayName(network), IdentityID: ii.ID, Handle: identityHandle(ii)}
		bestRank := 99
		for _, s := range ii.Sources {
			if r, ok := originRank[s.Origin]; ok && r < bestRank {
				bestRank, opt.Known = r, SourceText(s, network)
			}
		}
		caps := c.chatCaps(network)
		opt.AccountID, opt.Available, opt.Reason = caps.AccountID, caps.StartChat, caps.StartReason
		if opt.Available && network == "gmessages" && len(ii.Phones) == 0 {
			opt.Available, opt.Reason = false, "No phone number for this contact on Messages"
		}
		if !opt.Available {
			out = append(out, opt)
			continue
		}
		// One option per account that can start the chat, so the user picks which one does.
		for _, accountID := range startAccounts(caps, ii) {
			if d.IsSelf && accountID != localmx.AccountID(ii.Network, networkid.UserLoginID(ii.NativeID)) {
				continue
			}
			o := *opt
			o.AccountID = accountID
			if h, login, err := c.chatLogin(network, accountID); err == nil {
				o.Media = c.dmMediaOf(h, login)
			}
			out = append(out, &o)
		}
	}
	return out
}

func identityHandle(ii *people.IdentityInfo) string {
	if len(ii.Phones) > 0 {
		return ii.Phones[0]
	}
	if len(ii.Emails) > 0 {
		return ii.Emails[0]
	}
	if ii.DisplayName != "" {
		return ii.DisplayName
	}
	return ii.NativeID
}

// startChat starts (or finds) the 1:1 with an identity through its network's connector and returns
// its conversation.
func (c *Core) startChat(identityID int64, accountID string) (*store.Conversation, error) {
	ident, err := c.Store.GetIdentity(c.ctx, identityID)
	if err != nil {
		return nil, err
	} else if ident == nil {
		return nil, errors.New("no such identity")
	}
	if store.IsInstagramStoryAuthor(ident.Network, ident.NativeID) {
		return nil, errors.New("This Instagram profile is only available for stories")
	}
	if store.IsLinkedInArchiveIdentity(ident.Network, ident.NativeID) {
		return nil, errors.New("This LinkedIn contact is only in the archive")
	}
	var self bool
	if err = c.Store.DB.QueryRowContext(c.ctx, `SELECT EXISTS(
		SELECT 1 FROM most_person_identity pi JOIN most_person p ON p.id = pi.person_id
		WHERE pi.identity_id = ? AND p.is_self = 1
	)`, identityID).Scan(&self); err != nil {
		return nil, err
	}
	if self && accountID != localmx.AccountID(ident.Network, networkid.UserLoginID(ident.NativeID)) {
		return nil, errors.New("choose the account that owns this self chat")
	}
	login, err := c.selectedChatLogin(ident.Network, accountID)
	if err != nil {
		return nil, err
	}
	identifier := string(localmx.GhostMXID(ident.Network, networkid.UserID(ident.NativeID)))
	if ident.Network == "gmessages" {
		// Google Messages user IDs are per-login participant IDs; the phone number is the identifier.
		keys, err := c.Store.IdentityKeys(c.ctx, identityID)
		if err != nil {
			return nil, err
		}
		identifier = ""
		for _, k := range keys {
			if k[0] == "phone" {
				identifier = k[1]
				break
			}
		}
		if identifier == "" {
			return nil, errors.New("no phone number for this contact on Messages")
		}
	}
	c.log.Info().Str("network", ident.Network).Int64("identity_id", identityID).Msg("Starting a chat the user asked for")
	return c.openDM(ident.Network, login, identifier)
}

// startChatByEmail starts (or finds) the 1:1 with an email address on a network whose connector
// opens a DM from one (Capabilities.StartByEmail, views.md "Connect"). It runs only on the user's
// tap; the connector's create call is its only lookup.
func (c *Core) startChatByEmail(network, accountID, email string) (*store.Conversation, error) {
	login, err := c.selectedChatLogin(network, accountID)
	if err != nil {
		return nil, err
	}
	c.log.Info().Str("network", network).Msg("Starting a chat by email the user asked for")
	return c.openDM(network, login, email)
}

// openDM resolves identifier through the login's connector with createChat and returns the DM's
// conversation.
func (c *Core) openDM(network string, login *bridgev2.UserLogin, identifier string) (*store.Conversation, error) {
	return c.openDMContext(c.ctx, network, login, identifier)
}

func (c *Core) openDMContext(ctx context.Context, network string, login *bridgev2.UserLogin, identifier string) (*store.Conversation, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	resp, err := provisionutil.ResolveIdentifier(ctx, login, identifier, true)
	if err != nil {
		return nil, fmt.Errorf("couldn't start the chat: %w", err)
	} else if resp == nil || resp.DMRoomID == "" {
		return nil, errors.New("the network didn't return a chat for this contact")
	}
	return c.conversationForRoom(string(resp.DMRoomID), localmx.AccountID(network, login.ID), "dm")
}

// createGroup creates a group with identities on one network and returns its conversation.
func (c *Core) createGroup(network, accountID, name string, identityIDs []int64, phones []string) (*store.Conversation, error) {
	if len(identityIDs)+len(phones) == 0 {
		return nil, errors.New("pick at least one contact")
	}
	login, err := c.selectedChatLogin(network, accountID)
	if err != nil {
		return nil, err
	}
	params := &bridgev2.GroupCreateParams{Type: providerGroupType(network)}
	for _, phone := range phones {
		if network != "gmessages" || phone == "" || people.NormalizePhone(phone, "") != phone {
			return nil, errors.New("the reviewed group phone number is unavailable")
		}
		params.Participants = append(params.Participants, networkid.UserID(phone))
	}
	for _, idn := range identityIDs {
		ident, err := c.Store.GetIdentity(c.ctx, idn)
		if err != nil {
			return nil, err
		} else if ident == nil {
			return nil, fmt.Errorf("no identity %d", idn)
		} else if ident.Network != network {
			return nil, fmt.Errorf("%s is not on %s", ident.DisplayName, networkDisplayName(network))
		}
		if store.IsInstagramStoryAuthor(ident.Network, ident.NativeID) {
			return nil, errors.New("This Instagram profile is only available for stories")
		}
		params.Participants = append(params.Participants, networkid.UserID(ident.NativeID))
	}
	if name = strings.TrimSpace(name); name != "" {
		params.Name = &event.RoomNameEventContent{Name: name}
	}
	ctx, cancel := context.WithTimeout(c.ctx, 90*time.Second)
	defer cancel()
	c.log.Info().Str("network", network).Int("members", len(params.Participants)).Msg("Creating a group the user asked for")
	resp, err := provisionutil.CreateGroup(ctx, login, params)
	if err != nil {
		return nil, fmt.Errorf("couldn't create the group: %w", err)
	} else if resp == nil || resp.MXID == "" {
		return nil, errors.New("the network didn't return the new group")
	}
	return c.conversationForRoom(string(resp.MXID), localmx.AccountID(network, login.ID), "group")
}

// conversationForRoom returns the conversation of a room localmx created (or creates its row).
func (c *Core) conversationForRoom(roomID, accountID, kind string) (*store.Conversation, error) {
	convID, _, err := c.Store.ConversationIDByNativeID(c.ctx, roomID)
	if err != nil {
		return nil, err
	}
	if convID == 0 {
		if convID, _, err = c.Store.EnsureConversation(c.ctx, roomID, accountID, kind); err != nil {
			return nil, err
		}
	}
	c.markPeopleDirty()
	return c.Store.GetConversation(c.ctx, convID)
}
