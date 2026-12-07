package api

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"maunium.net/go/mautrix/id"

	"most/core/localmx"
	"most/core/sources/androidsms"
	"most/core/sources/gmail"
	"most/core/store"
)

// Open in app (requests.md "Open in app"): a link to the exact thread or person, from the IDs most
// already holds. An empty link means the network has none to build.

var (
	allDigits    = regexp.MustCompile(`^[0-9]+$`)
	safeHandle   = regexp.MustCompile(`^[A-Za-z0-9._]+$`)
	linkedInConv = regexp.MustCompile(`^urn:li:msg_conversation:\(urn:li:fsd_profile:[^,]+,([^)]+)\)$`)
)

// requestLink builds the Open in app link of a chat request from its portal ID and its other
// participant.
func requestLink(network, portalID string, peer store.Peer) string {
	switch network {
	case "messenger":
		if allDigits.MatchString(portalID) {
			return "https://www.messenger.com/t/" + portalID
		}
		// An end-to-end encrypted thread's portal is a WhatsApp-style JID; m.me takes the person.
		if allDigits.MatchString(peer.NativeID) {
			return "https://m.me/" + peer.NativeID
		}
	case "instagram":
		if peer.Handle != "" && safeHandle.MatchString(peer.Handle) {
			return "https://ig.me/m/" + peer.Handle
		}
		if allDigits.MatchString(portalID) {
			return "https://www.instagram.com/direct/t/" + portalID + "/"
		}
	case "linkedin":
		if m := linkedInConv.FindStringSubmatch(portalID); m != nil {
			return "https://www.linkedin.com/messaging/thread/" + url.PathEscape(m[1]) + "/"
		}
		if peer.NativeID != "" {
			return "https://www.linkedin.com/in/" + url.PathEscape(peer.NativeID) + "/"
		}
	case "x":
		if portalID != "" && !strings.ContainsAny(portalID, "/?#") {
			return "https://x.com/messages/" + url.PathEscape(portalID)
		}
	case "reddit":
		// The portal ID is the room's Matrix ID on Reddit's chat server, the same link the polled
		// chat request carries (networks/reddit.go), so it outlives the request.
		if strings.HasPrefix(portalID, "!") {
			return "https://chat.reddit.com/room/" + url.PathEscape(portalID)
		}
	case "discord":
		if allDigits.MatchString(portalID) {
			return "https://discord.com/channels/@me/" + portalID
		}
	case "whatsapp":
		phone := strings.TrimPrefix(peer.Phone, "+")
		if phone == "" {
			// A phone-number JID's user part is the number; a LID is not.
			if user, server, ok := strings.Cut(peer.NativeID, "@"); ok && server == "s.whatsapp.net" {
				phone = user
			} else if !ok {
				phone = peer.NativeID
			}
		}
		if allDigits.MatchString(phone) {
			return "https://wa.me/" + phone
		}
	case "telegram":
		if peer.Handle != "" && safeHandle.MatchString(peer.Handle) {
			return "https://t.me/" + peer.Handle
		}
		if allDigits.MatchString(peer.NativeID) {
			return "tg://user?id=" + peer.NativeID
		}
	}
	return ""
}

// conversationRequestLink is requestLink for a stored chat.
func (c *Core) conversationRequestLink(conv *store.Conversation) string {
	bridgeID, key, ok := localmx.ParseRoomID(id.RoomID(conv.NativeID))
	if !ok {
		return ""
	}
	self := key.Receiver
	if self == "" {
		self = localmx.LoginOfAccount(bridgeID, conv.AccountID)
	}
	peers, err := c.Store.ConversationPeers(c.ctx, conv.ID, string(self))
	if err != nil {
		return ""
	}
	var peer store.Peer
	if len(peers) > 0 {
		peer = peers[0]
	}
	return requestLink(conv.Network, string(key.ID), peer)
}

// groupLinkNetworks are the networks whose group thread has a link of its own, built from the
// portal ID alone (views.md "Open in app"). WhatsApp, Telegram and Discord servers have no public
// link to a group by its ID.
var groupLinkNetworks = map[string]bool{"messenger": true, "instagram": true, "linkedin": true, "x": true, "reddit": true}

// chatLink is a conversation's Open in app link (views.md "Open in app"): a 1:1 chat's is its
// request link, a group's only where the portal ID names the thread, an email thread's the Gmail
// thread. "" when there is none.
func (c *Core) chatLink(conv *store.Conversation) string {
	if conv == nil {
		return ""
	}
	if conv.Network == androidsms.Network {
		if n := androidsms.ComposeNumber(conv); n != "" {
			return "smsto:" + n
		}
		return ""
	}
	if isEmailNetwork(conv.Network) {
		if acc := c.gmailAccount(conv); acc != nil && conv.Network == gmail.Network {
			return gmailThreadLink(acc.Address(), conv.NativeID)
		}
		return ""
	}
	if conv.Kind == "dm" {
		return c.conversationRequestLink(conv)
	}
	if !groupLinkNetworks[conv.Network] {
		return ""
	}
	_, key, ok := localmx.ParseRoomID(id.RoomID(conv.NativeID))
	if !ok {
		return ""
	}
	return requestLink(conv.Network, string(key.ID), store.Peer{})
}

// gmailThreadLink opens a Gmail thread on the web, which the Gmail app also claims: the thread's
// X-GM-THRID in hex under the account's address. nativeID is "<account>/thread/<id>"; a thread
// keyed by its References instead of an X-GM-THRID has no link.
func gmailThreadLink(address, nativeID string) string {
	i := strings.LastIndex(nativeID, "/thread/")
	if i < 0 || address == "" {
		return ""
	}
	thrid, err := strconv.ParseUint(nativeID[i+len("/thread/"):], 10, 64)
	if err != nil {
		return ""
	}
	return "https://mail.google.com/mail/u/" + url.PathEscape(address) + "/#all/" + strconv.FormatUint(thrid, 16)
}
