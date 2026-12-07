// Package toolbroker is the shared in-process tool broker (mcp-server.md "Broker"). One broker
// serves the network-facing Mux MCP server, the mux assistant and the private Phone and Mac tools.
//
// A trusted host issues an opaque Principal for each client or agent session. Wire JSON never sets
// the principal or an approval. List filters the catalog by the principal's live grant. Invoke
// rechecks the grant, the profile and the approval on every call and records a metadata-only audit
// entry.
package toolbroker

import (
	"crypto/rand"
	"encoding/hex"
	"slices"
	"time"
)

// Source is who a principal acts for. It fixes which registries the principal can ever reach.
type Source string

const (
	// SourceMCPClient is a named external MCP client. It can only reach the mux registry.
	SourceMCPClient Source = "mcp_client"
	// SourceMuxAI is an interactive mux assistant turn started by a verified composer submit.
	SourceMuxAI Source = "mux_ai"
	// SourceMuxAIBackground is a background AI turn run by a rule. It can only read Mux tools.
	SourceMuxAIBackground Source = "mux_ai_background"
)

// Registry names one tool catalog.
type Registry string

const (
	RegistryMux   Registry = "mux"
	RegistryPhone Registry = "phone"
)

// registriesFor is the hard upper bound per source, independent of any grant.
func registriesFor(s Source) []Registry {
	switch s {
	case SourceMuxAI:
		return []Registry{RegistryMux, RegistryPhone}
	case SourceMCPClient, SourceMuxAIBackground:
		return []Registry{RegistryMux}
	}
	return nil
}

// Scope is one grant: a read domain ("chats"), an action ("chat.send") or a device tool
// ("phone.battery").
type Scope string

// Read domains for the mux registry.
const (
	ScopeDiscovery   Scope = "discovery"
	ScopeAccounts    Scope = "accounts"
	ScopeChats       Scope = "chats"
	ScopeMessages    Scope = "messages"
	ScopePeople      Scope = "people"
	ScopeStories     Scope = "stories"
	ScopeCalendar    Scope = "calendar"
	ScopeEmail       Scope = "email"
	ScopeAttachments Scope = "attachments"
	ScopeGraph       Scope = "graph"
	ScopeDrafts      Scope = "drafts"
	ScopeBlasts      Scope = "blasts"
)

// Action grants for the mux registry.
const (
	ScopeDraftsWrite    Scope = "drafts.write"
	ScopeBlastsWrite    Scope = "blasts.write"
	ScopeBlastsSend     Scope = "blasts.send"
	ScopeChatSend       Scope = "chat.send"
	ScopeEmailSend      Scope = "email.send"
	ScopeChatsStart     Scope = "chats.start"
	ScopeChatReact      Scope = "chat.react"
	ScopeChatEdit       Scope = "chat.edit"
	ScopeChatDelete     Scope = "chat.delete"
	ScopeChatArchive    Scope = "chat.archive"
	ScopeChatReminder   Scope = "chat.reminder"
	ScopeCalendarCreate Scope = "calendar.create"
)

// ReadScopes lists the mux read domains in display order.
var ReadScopes = []Scope{ScopeAccounts, ScopeChats, ScopeMessages, ScopePeople, ScopeStories,
	ScopeCalendar, ScopeEmail, ScopeAttachments, ScopeGraph, ScopeDrafts, ScopeBlasts}

// ActionScopes lists the mux action grants in display order.
var ActionScopes = []Scope{ScopeDraftsWrite, ScopeChatSend, ScopeEmailSend, ScopeChatsStart,
	ScopeChatReact, ScopeChatEdit, ScopeChatDelete, ScopeChatArchive, ScopeChatReminder,
	ScopeCalendarCreate, ScopeBlastsWrite, ScopeBlastsSend}

// Grant is what a principal may touch. Empty Profiles, Accounts or Scopes grant nothing; there is
// no implicit access to future profiles or accounts.
type Grant struct {
	Profiles []string `json:"profiles"`
	// Networks and Accounts are explicit allowlists. AllAccounts must be set to grant every account
	// that exists now and later; a nil Accounts list otherwise grants none.
	Networks    []string `json:"networks,omitempty"`
	Accounts    []string `json:"accounts,omitempty"`
	AllAccounts bool     `json:"all_accounts,omitempty"`
	// Conversations, when set, binds every change to these exact conversations: a change whose
	// review names any other conversation, or none, is refused before it runs or is proposed. A
	// reply rule's run is bound to the chat of the item that started it (mux-ai.md "Sending from
	// background turns").
	Conversations []string `json:"conversations,omitempty"`
	Scopes        []Scope  `json:"scopes"`
	// Tools optionally narrows the catalog further to these exact tool names.
	Tools []string `json:"tools,omitempty"`
	// Expires is when the grant stops working; zero means no expiry.
	Expires time.Time `json:"expires,omitzero"`
	// Policy is the user's approval settings per action group; nil takes the defaults (read
	// allowed, every change asks).
	Policy Policy `json:"policy,omitempty"`
}

// HasScope reports whether s is granted. Discovery is implicit for every live principal.
func (g *Grant) HasScope(s Scope) bool {
	return s == ScopeDiscovery || slices.Contains(g.Scopes, s)
}

// ConversationsAllowed reports whether a change reaching convs stays inside the grant's
// conversation binding. Without a binding every conversation the other grants allow is in.
func (g *Grant) ConversationsAllowed(convs []string) bool {
	if len(g.Conversations) == 0 {
		return true
	}
	if len(convs) == 0 {
		return false
	}
	for _, c := range convs {
		if !slices.Contains(g.Conversations, c) {
			return false
		}
	}
	return true
}

// HasProfile reports whether profile is granted.
func (g *Grant) HasProfile(profile string) bool {
	return profile != "" && slices.Contains(g.Profiles, profile)
}

// AccountAllowed reports whether an account on network is inside the allowlists.
func (g *Grant) AccountAllowed(network, account string) bool {
	if len(g.Networks) > 0 && !slices.Contains(g.Networks, network) {
		return false
	}
	return g.AllAccounts || slices.Contains(g.Accounts, account)
}

func (g Grant) clone() Grant {
	g.Profiles = slices.Clone(g.Profiles)
	g.Networks = slices.Clone(g.Networks)
	g.Accounts = slices.Clone(g.Accounts)
	g.Conversations = slices.Clone(g.Conversations)
	g.Scopes = slices.Clone(g.Scopes)
	g.Tools = slices.Clone(g.Tools)
	g.Policy = g.Policy.Clone()
	return g
}

// Session is the host's description of a client or agent session when it issues a principal.
type Session struct {
	Source Source
	// ID is the stable client ID (MCP) or session/turn ID (the mux assistant). It is host-chosen and never
	// taken from wire input.
	ID    string
	Grant Grant
	// Limits overrides the default per-session rate limits; zero fields keep the defaults.
	Limits Limits
}

// Principal is an opaque handle to a live session at one grant epoch. Only the broker can
// create one; a stale epoch or a revoked session makes every call fail.
type Principal struct {
	key   string
	epoch uint64
}

// Valid reports whether p was issued by a broker.
func (p Principal) Valid() bool { return p.key != "" }

// SessionKey is the opaque session key (for host correlation, never shown to clients).
func (p Principal) SessionKey() string { return p.key }

func randomID(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
