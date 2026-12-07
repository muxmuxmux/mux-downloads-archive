package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"most/core/localmx"
	"most/core/networks"
	"most/core/presence"
	"most/core/secrets"
	"most/core/sources/androidsms"
	"most/core/sources/github"
	"most/core/store"
)

// Message actions (core-api.md, chat-networks.md "Message features"). Each runs only because the
// UI asked for it after a user action.

// Features is what a conversation's connector supports, so the UI offers only those actions.
type Features struct {
	Reply             bool     `json:"reply"`
	React             bool     `json:"react"`
	MaxReactions      int      `json:"max_reactions,omitempty"` // per person; 0 = no limit
	AllowedReactions  []string `json:"allowed_reactions,omitempty"`
	Edit              bool     `json:"edit"`
	EditMaxAgeMS      int64    `json:"edit_max_age_ms,omitempty"` // 0 = no limit
	EditMaxCount      int      `json:"edit_max_count,omitempty"`  // 0 = no limit
	Delete            bool     `json:"delete"`
	DeleteMaxAgeMS    int64    `json:"delete_max_age_ms,omitempty"`
	ReadReceipts      bool     `json:"read_receipts"`
	Typing            bool     `json:"typing"`
	Incognito         bool     `json:"incognito"`
	UnavailableReason string   `json:"unavailable_reason,omitempty"`
	// NetworkName names the network in the reasons the UI shows for an action it greys out.
	NetworkName string `json:"network_name,omitempty"`
	// The chat's exact receipt state and its saved Incognito preference.
	ReceiptMode     string `json:"receipt_mode"`
	ShowInIncognito bool   `json:"show_in_incognito"`
	ReceiptPending  bool   `json:"receipt_pending"`
	SendTyping      bool   `json:"send_typing"`
	ReceiptBanner   bool   `json:"receipt_banner"`
	// FetchLinkPreviews: the app may fetch previews for links without one (chat-networks.md).
	FetchLinkPreviews bool `json:"fetch_link_previews"`
	// UnreadFrom is the message the user marked the chat unread from, while it is unread.
	UnreadFrom string `json:"unread_from,omitempty"`
	// Chat actions: true when the network takes them, false when they stay on this device
	// (chat-networks.md "Chat actions").
	NetworkMute            bool `json:"network_mute"`
	NetworkMarkUnread      bool `json:"network_mark_unread"`
	NetworkDeleteChat      bool `json:"network_delete_chat"`
	NetworkBlock           bool `json:"network_block"`
	NetworkBlocked         bool `json:"network_blocked"`
	NetworkBlockReportSpam bool `json:"network_block_report_spam"`
	// NetworkRemoveConnection names the network's remove action ("Remove friend") when the chat's
	// other person can be removed from the account's contacts or friends (people.md "On the network").
	NetworkRemoveConnection string `json:"network_remove_connection,omitempty"`
	// OpenURL opens the chat in the network's own app: Open in app in the header menu (views.md
	// "Open in app") and cards whose buttons only work there (chat-networks.md "Facebook Marketplace").
	OpenURL string `json:"open_url,omitempty"`
	// Chat is false for email threads and other conversations without chat actions.
	Chat bool `json:"chat"`
	// Send is whether channel.send can deliver typed text in this conversation right now, by the
	// same dispatch the composer's Send uses. SendReason says why not, in words for the user
	// (views.md "Composer"): a suggested reply shows only where Send is true.
	Send          bool   `json:"send"`
	SendReason    string `json:"send_reason,omitempty"`
	MaxTextLength int    `json:"max_text_length,omitempty"`
	// Media is what the network takes for sending (chat-networks.md "Sending media").
	Media *MediaFeatures `json:"media,omitempty"`
	// Customization is the chat's theme, quick reaction and nicknames from its network
	// (chat-networks.md "Chat customizations").
	Customization *ChatCustomization `json:"customization,omitempty"`
}

// chatRoom is a bridge conversation with its running bridge, portal and login.
type chatRoom struct {
	conv   *store.Conversation
	h      *bridgeHandle
	roomID id.RoomID
	portal *bridgev2.Portal
	login  *bridgev2.UserLogin
}

func (c *Core) chatRoom(convID int64) (*chatRoom, error) {
	conv, err := c.Store.GetConversation(c.ctx, convID)
	if err != nil {
		return nil, err
	} else if conv == nil {
		return nil, errors.New("no such conversation")
	}
	return c.chatRoomFor(conv)
}

func (c *Core) chatRoomFor(conv *store.Conversation) (*chatRoom, error) {
	roomID := id.RoomID(conv.NativeID)
	bridgeID, key, ok := localmx.ParseRoomID(roomID)
	if !ok {
		return nil, errors.New("this conversation is not a chat")
	}
	h, err := c.bridge(bridgeID)
	if err != nil {
		return nil, err
	}
	r := &chatRoom{conv: conv, h: h, roomID: roomID}
	if r.portal, err = h.br.GetExistingPortalByKey(c.ctx, key); err != nil {
		return nil, err
	}
	// A room keyed without a receiver (Google Chat's spaces) goes out through its account's login.
	receiver := key.Receiver
	if receiver == "" {
		receiver = localmx.LoginOfAccount(bridgeID, conv.AccountID)
	}
	if receiver != "" {
		r.login = h.br.GetCachedUserLoginByID(receiver)
	}
	return r, nil
}

func (c *Core) features(convID int64) (*Features, error) {
	conv, err := c.Store.GetConversation(c.ctx, convID)
	if err != nil {
		return &Features{}, err
	}
	f, err := c.chatFeatures(conv)
	if err != nil {
		return f, err
	}
	f.Send, f.SendReason = c.textSendState(conv, f)
	return f, nil
}

// textSendState mirrors sendDirectText's dispatch: whether the composer's Send (and so a tapped
// suggested reply) can deliver text in conv, and otherwise a specific reason for the user.
func (c *Core) textSendState(conv *store.Conversation, f *Features) (bool, string) {
	if conv == nil {
		return false, "This conversation no longer exists."
	}
	name := networkDisplayName(conv.Network)
	switch {
	case conv.Kind == store.KindStoryFeed:
		return false, "Stories are answered from the story itself, not from this chat."
	case conv.Kind == "event":
		return false, "A calendar event has no chat to send to."
	case conv.Network == "imessage":
		return false, "Open Messages to send on iMessage."
	case conv.Network == androidsms.Network:
		return false, "Open the SMS app to send a text."
	case conv.Network == "quickshare":
		return false, "Quick Share only receives files here."
	case conv.Network == "androidcalllog":
		return false, "Phone calls are history only. Nothing can be sent here."
	case conv.Network == "tracking":
		return false, "Tracking chats only show what mux finds. Nothing can be sent here."
	case muxAIConversation(conv), kdeconnectConversation(conv), bitchatConversation(conv), localsendConversation(conv),
		conv.Network == steamNetwork, conv.Network == store.GitHubNetwork:
		if f.UnavailableReason != "" {
			return false, sentence(f.UnavailableReason)
		}
		return true, ""
	case isEmailNetwork(conv.Network):
		if c.gmailAccount(conv) == nil {
			return false, "The " + name + " account of this email is not connected."
		}
		return true, ""
	}
	if _, _, ok := localmx.ParseRoomID(id.RoomID(conv.NativeID)); !ok {
		return false, "This chat is read-only on " + name + "."
	}
	if f.UnavailableReason != "" {
		return false, sentence(f.UnavailableReason)
	}
	return true, ""
}

// sentence ends a reason with a full stop.
func sentence(s string) string {
	if s == "" || strings.HasSuffix(s, ".") {
		return s
	}
	return s + "."
}

func (c *Core) chatFeatures(conv *store.Conversation) (*Features, error) {
	f := &Features{}
	if conv == nil {
		return f, nil
	}
	convID := conv.ID
	policy, saved := c.chatPrivacy(conv)
	f.ShowInIncognito = saved
	f.ReceiptMode = string(policy.mode(conv))
	f.Incognito = policy.Incognito || conv.Request
	f.SendTyping = !conv.Request && presence.MayBroadcast(presence.Typing, policy.state(false))
	f.ReceiptBanner = policy.Incognito && policy.SuppressRead && policy.ShowBanner && !c.receiptsDisabled()
	f.FetchLinkPreviews = policy.LinkPreviews && !f.Incognito && !bitchatConversation(conv)
	if store.IncognitoEligible(conv) {
		if f.ReceiptBanner {
			p, _ := c.Store.WithheldReceipt(c.ctx, conv)
			f.ReceiptPending = p.ID != 0
		}
	}
	if conv.UnreadCount > 0 {
		f.UnreadFrom = c.unreadFrom(convID)
	}
	f.Customization = c.chatCustomization(c.ctx, conv)
	// The chat in the network's own app, for Open in app and for cards whose buttons only work
	// there (views.md "Open in app").
	f.OpenURL = c.chatLink(conv)
	if conv.Network == steamNetwork {
		f.NetworkName = "Steam"
		f.SendTyping, f.ReceiptBanner, f.FetchLinkPreviews = false, false, false
		account, err := c.Store.GetAccount(c.ctx, conv.AccountID)
		if err != nil {
			return f, err
		}
		f.Chat = account != nil && account.State == "CONNECTED"
		if !f.Chat {
			f.UnavailableReason = "Steam is disconnected"
		} else if conv.Kind == "dm" && conv.ThreadPersonID != nil {
			// Ignore and Remove friend on the Android transport (people.md "On the network"). Steam
			// sends no ignore state, so the state is mux's own last confirmed tap.
			f.NetworkBlock = networks.SteamCapabilities.Block.Supported
			f.NetworkBlocked = c.steamIgnored(conv)
			if networks.SteamCapabilities.RemoveConnection.Supported {
				f.NetworkRemoveConnection = removeConnectionLabel(steamNetwork)
			}
		}
		return f, nil
	}
	if conv.Network == androidsms.Network {
		f.NetworkName = "Phone SMS"
		f.UnavailableReason = "Open the SMS app to send a text"
		f.SendTyping, f.ReceiptBanner, f.FetchLinkPreviews = false, false, false
		return f, nil
	}
	if c.gmailAccount(conv) != nil {
		f.Reply = false
		return f, nil
	}
	if conv.Network == store.GitHubNetwork {
		// GitHub threads: reply quotes a comment; reactions go through github.react (github.md).
		f.Reply = c.githubAccount(conv) != nil
		f.React = f.Reply
		f.AllowedReactions = github.ReactionKinds
		if !f.Reply {
			f.UnavailableReason = "Not connected to GitHub"
		}
		return f, nil
	}
	if bitchatConversation(conv) {
		c.bitchatFeatures(conv, f)
		return f, nil
	}
	if localsendConversation(conv) {
		c.localsendFeatures(conv, f)
		return f, nil
	}
	if kdeconnectConversation(conv) {
		c.kdeconnectFeatures(conv, f)
		return f, nil
	}
	if muxAIConversation(conv) {
		if _, sel := c.muxAIProviders(); sel.ProviderID == "" {
			f.UnavailableReason = "Add a mux assistant account to chat"
		}
		f.Media = muxAIMedia()
		return f, nil
	}
	r, err := c.chatRoomFor(conv)
	if err != nil {
		// The reason is for the user: a chat with no bridge room was imported read-only; any
		// other failure means its network is not running.
		if _, _, ok := localmx.ParseRoomID(id.RoomID(conv.NativeID)); !ok {
			f.UnavailableReason = "This chat is read-only on " + networkDisplayName(conv.Network)
		} else {
			f.UnavailableReason = "Not connected to " + networkDisplayName(conv.Network)
		}
		return f, nil
	}
	f.Chat = true
	f.NetworkName = r.h.net.DisplayName
	if r.portal == nil || r.login == nil || r.login.Client == nil || !r.login.Client.IsLoggedIn() {
		f.UnavailableReason = "Not connected to " + r.h.net.DisplayName
		// The network's 1:1 media still show, so the composer is not left with emoji alone.
		if h, login, err := c.chatLogin(r.h.net.ID, conv.AccountID); err == nil {
			f.Media = c.dmMediaOf(h, login)
		}
		return f, nil
	}
	caps := r.login.Client.GetCapabilities(c.ctx, r.portal)
	if caps == nil {
		caps = &event.RoomFeatures{}
	}
	_, canReact := r.login.Client.(bridgev2.ReactionHandlingNetworkAPI)
	_, canEdit := r.login.Client.(bridgev2.EditHandlingNetworkAPI)
	_, canDelete := r.login.Client.(bridgev2.RedactionHandlingNetworkAPI)
	_, canRead := r.login.Client.(bridgev2.ReadReceiptHandlingNetworkAPI)
	_, canType := r.login.Client.(bridgev2.TypingHandlingNetworkAPI)
	f.MaxTextLength = caps.MaxTextLength
	f.Reply = caps.Reply.Partial()
	f.React = canReact && caps.Reaction.Partial()
	f.MaxReactions = caps.ReactionCount
	f.AllowedReactions = caps.AllowedReactions
	f.Edit, f.EditMaxAgeMS, f.EditMaxCount = editPolicy(r.h.net.ID, caps, canEdit)
	f.Delete = canDelete && caps.Delete.Partial()
	f.DeleteMaxAgeMS = caps.DeleteMaxAge.Get().Milliseconds()
	f.ReadReceipts = canRead && caps.ReadReceipts
	// Slack, Discord and X send typing but omit the room feature (chat-networks.md "Typing indicators").
	f.Typing = canType && (caps.TypingNotifications || networks.SendsTypingWithoutRoomFeature(r.h.net.ID))
	_, canMute := r.login.Client.(bridgev2.MuteHandlingNetworkAPI)
	_, canUnread := r.login.Client.(bridgev2.MarkedUnreadHandlingNetworkAPI)
	_, canDeleteChat := r.login.Client.(bridgev2.DeleteChatHandlingNetworkAPI)
	f.NetworkMute = canMute
	f.NetworkMarkUnread = canUnread
	f.NetworkDeleteChat = canDeleteChat && caps.DeleteChat || c.canCloseDM(r)
	if c.canBlockChat(r) {
		f.NetworkBlock = true
		f.NetworkBlocked = r.portal.UserBlocked
		_, report, _, _ := networks.PersonCaps(r.conv.Network)
		f.NetworkBlockReportSpam = report.Supported
	}
	if c.canRemoveConnection(r) {
		f.NetworkRemoveConnection = removeConnectionLabel(r.conv.Network)
	}
	f.Media = mediaFeatures(caps)
	if !f.Media.offersAny() {
		// A chat whose own features list nothing gets its network's 1:1 media (chat-networks.md
		// "Sending media"), so the composer is not left with emoji alone.
		if dm := c.dmMediaOf(r.h, r.login); dm != nil {
			f.Media = dm
		}
	}
	if f.Media.Location && r.h.net.LiveLocation != nil {
		live := *f.Media
		live.LiveLocation = true
		live.LiveLocationUntilStopped = r.h.net.LiveLocation.UntilStopped
		f.Media = &live
	}
	return f, nil
}

// queueRelation stores the user's reaction, edit or delete as a related item, then hands its event
// to the connector. A rejected one is kept as failed, which hides it, and its error is returned.
func (c *Core) queueRelation(r *chatRoom, evt *event.Event, relType, target, summary string) (*store.Item, error) {
	raw, err := json.Marshal(&evt.Content)
	if err != nil {
		return nil, err
	}
	it := &store.Item{
		AccountID: r.conv.AccountID, ConversationID: r.conv.ID, Kind: "message", NativeID: string(evt.ID),
		EventType: evt.Type.Type, FromMe: true, TS: evt.Timestamp, Summary: summary, Payload: raw,
		RelatesTo: target, RelationType: relType, SendStatus: "pending",
	}
	if _, err = c.Store.InsertItem(c.ctx, it, false); err != nil {
		return nil, err
	}
	(*sink)(c).ItemChanged(c.ctx, r.conv.ID, target)
	res := r.h.br.QueueMatrixEvent(c.ctx, evt)
	if res.Error != nil {
		_, _ = c.Store.SetItemSendStatus(c.ctx, it.NativeID, "failed", res.Error.Error())
		(*sink)(c).ItemChanged(c.ctx, r.conv.ID, target)
		return nil, res.Error
	}
	return it, nil
}

// ownTarget loads the item an action is about and checks it is in the conversation.
func (c *Core) ownTarget(r *chatRoom, nativeID string, mustBeMine bool) (*store.Item, error) {
	it, err := c.Store.ItemByNativeID(c.ctx, nativeID)
	if err != nil {
		return nil, err
	} else if it == nil || it.ConversationID != r.conv.ID || it.RelationType != "" {
		return nil, errors.New("no such message in this conversation")
	} else if mustBeMine && !it.FromMe {
		return nil, errors.New("only your own messages can be changed")
	} else if it.SendStatus == "pending" || it.SendStatus == "failed" {
		return nil, errors.New("the message has not been sent yet")
	}
	return it, nil
}

// telegramEditMaxAge is how long Telegram lets a user edit a message. Its connector reports no limit
// (chat-networks.md "Message features").
const telegramEditMaxAge = 48 * time.Hour

// editPolicy is whether a chat takes edits of the user's messages, and their maximum age (ms) and
// count (0 = no limit), from the connector's room features and whether it handles edits at all.
func editPolicy(network string, caps *event.RoomFeatures, canEdit bool) (edit bool, maxAgeMS int64, maxCount int) {
	if caps == nil || !canEdit || !caps.Edit.Partial() {
		return false, 0, 0
	}
	maxAge := caps.EditMaxAge.Get()
	if network == "telegram" && maxAge <= 0 {
		maxAge = telegramEditMaxAge
	}
	return true, maxAge.Milliseconds(), caps.EditMaxCount
}

func tooOld(it *store.Item, maxAgeMS int64) bool {
	return maxAgeMS > 0 && time.Since(time.UnixMilli(it.TS)) > time.Duration(maxAgeMS)*time.Millisecond
}

func (c *Core) react(convID int64, target, key string) (*store.Item, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, errors.New("empty reaction")
	}
	f, err := c.features(convID)
	if err != nil {
		return nil, err
	} else if !f.React {
		return nil, errors.New("this chat does not support reactions")
	}
	r, err := c.chatRoom(convID)
	if err != nil {
		return nil, err
	}
	if _, err = c.ownTarget(r, target, false); err != nil {
		return nil, err
	}
	return c.queueRelation(r, localmx.ReactionEvent(r.roomID, id.EventID(target), key), "reaction", target, key)
}

// unreact removes the user's reaction reactionID (Reaction.MyEventID).
func (c *Core) unreact(convID int64, reactionID string) error {
	r, err := c.chatRoom(convID)
	if err != nil {
		return err
	}
	react, err := c.Store.ItemByNativeID(c.ctx, reactionID)
	if err != nil {
		return err
	} else if react == nil || react.ConversationID != convID || react.RelationType != "reaction" || !react.FromMe {
		return errors.New("no such reaction of yours")
	}
	_, err = c.queueRelation(r, localmx.RedactionEvent(r.roomID, id.EventID(reactionID)), "redaction", reactionID, "")
	if err == nil {
		(*sink)(c).ItemChanged(c.ctx, convID, react.RelatesTo)
	}
	return err
}

func (c *Core) editMessage(convID int64, target, text string) (*store.Item, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, errors.New("empty message")
	}
	f, err := c.features(convID)
	if err != nil {
		return nil, err
	} else if !f.Edit {
		return nil, errors.New("this chat does not support editing")
	}
	r, err := c.chatRoom(convID)
	if err != nil {
		return nil, err
	}
	it, err := c.ownTarget(r, target, true)
	if err != nil {
		return nil, err
	} else if tooOld(it, f.EditMaxAgeMS) {
		return nil, fmt.Errorf("messages can only be edited within %s", humanAge(f.EditMaxAgeMS))
	}
	// bridgev2 checks the edit count against the network's limit itself.
	return c.queueRelation(r, localmx.EditEvent(r.roomID, id.EventID(target), text), "edit", target, text)
}

func (c *Core) deleteMessage(convID int64, target string) error {
	f, err := c.features(convID)
	if err != nil {
		return err
	} else if !f.Delete {
		return errors.New("this chat does not support deleting messages")
	}
	r, err := c.chatRoom(convID)
	if err != nil {
		return err
	}
	it, err := c.ownTarget(r, target, true)
	if err != nil {
		return err
	} else if tooOld(it, f.DeleteMaxAgeMS) {
		return fmt.Errorf("messages can only be deleted within %s", humanAge(f.DeleteMaxAgeMS))
	}
	_, err = c.queueRelation(r, localmx.RedactionEvent(r.roomID, id.EventID(target)), "redaction", target, "")
	return err
}

// typing tells the network the user started or stopped typing, when the typing switch is on and the
// chat's mode is not Incognito.
func (c *Core) typing(convID int64, typing bool) error {
	f, err := c.features(convID)
	if err != nil || !f.Typing || !f.SendTyping {
		return err
	}
	r, err := c.chatRoom(convID)
	if err != nil {
		return err
	}
	r.h.br.QueueMatrixEvent(c.ctx, localmx.TypingEvent(r.roomID, typing))
	return nil
}

func (c *Core) setIncognito(on bool) error {
	return c.setPrivacy(privacyParams{Incognito: &on})
}

func (c *Core) settingsView() map[string]any {
	view := c.privacyView()
	view["giphy_key"] = c.giphyKey()
	view["links"] = c.linkSettingsView()
	return view
}

// giphyKeyName names the optional Giphy API key in the secret store (chat-networks.md "GIF search").
const giphyKeyName = "giphy/api_key"

func (c *Core) giphyKey() string {
	if c.secrets == nil {
		return ""
	}
	key, err := c.secrets.Get(giphyKeyName)
	if err != nil {
		return ""
	}
	return key
}

// setGiphyKey stores the user's Giphy key, or removes it when empty.
func (c *Core) setGiphyKey(key string) error {
	if c.secrets == nil {
		return errors.New("no secret store")
	}
	key = strings.TrimSpace(key)
	var err error
	if key == "" {
		err = c.secrets.Delete(giphyKeyName)
		if errors.Is(err, secrets.ErrNotFound) {
			err = nil
		}
	} else {
		err = c.secrets.Put(giphyKeyName, key)
	}
	if err != nil {
		return err
	}
	c.publish(map[string]any{"type": "settings.changed", "settings": c.settingsView()})
	return nil
}

func humanAge(ms int64) string {
	d := time.Duration(ms) * time.Millisecond
	switch {
	case d >= 48*time.Hour:
		return fmt.Sprintf("%d days", int(d.Hours()/24))
	case d >= 2*time.Hour:
		return fmt.Sprintf("%d hours", int(d.Hours()))
	default:
		return fmt.Sprintf("%d minutes", int(d.Minutes()))
	}
}

// handleMessages routes the message-action methods; ok is false for any other method.
func (c *Core) handleMessages(method string, params json.RawMessage) (result any, ok bool, err error) {
	type target struct {
		ConversationID int64  `json:"conversation_id"`
		NativeID       string `json:"native_id"`
		Key            string `json:"key"`
		ReactionID     string `json:"reaction_id"`
		Text           string `json:"text"`
		Typing         bool   `json:"typing"`
		On             bool   `json:"on"`
	}
	p, err := parse[target](params)
	if err != nil {
		return nil, true, err
	}
	switch method {
	case "channel.features":
		res, err := c.features(p.ConversationID)
		return res, true, err
	case "channel.react":
		res, err := c.react(p.ConversationID, p.NativeID, p.Key)
		return res, true, err
	case "channel.unreact":
		return nil, true, c.unreact(p.ConversationID, p.ReactionID)
	case "channel.edit":
		res, err := c.editMessage(p.ConversationID, p.NativeID, p.Text)
		return res, true, err
	case "channel.delete":
		return nil, true, c.deleteMessage(p.ConversationID, p.NativeID)
	case "channel.typing":
		return nil, true, c.typing(p.ConversationID, p.Typing)
	case "settings.get":
		return c.settingsView(), true, nil
	case "settings.set_giphy_key":
		if err = c.setGiphyKey(p.Text); err != nil {
			return nil, true, err
		}
		return c.settingsView(), true, nil
	case "settings.set_incognito":
		if err = c.setIncognito(p.On); err != nil {
			return nil, true, err
		}
		return c.settingsView(), true, nil
	}
	return nil, false, nil
}
