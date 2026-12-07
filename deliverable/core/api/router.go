package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime/debug"
	"strings"
	"time"

	"github.com/rs/zerolog"

	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"most/core/localmx"
	"most/core/networks"
	"most/core/sources/github"
	"most/core/store"
)

// Request is one call from the UI.
type Request struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

// Response is the answer to one Request.
type Response struct {
	OK        bool   `json:"ok"`
	Result    any    `json:"result,omitempty"`
	Error     string `json:"error,omitempty"`
	ErrorCode string `json:"error_code,omitempty"`
}

// logCallPanic records a recovered API panic with the method and the goroutine stack, so the log
// says where it happened. Neither holds request parameters or message text.
func logCallPanic(log zerolog.Logger, method string, r any, stack []byte) {
	log.Error().Str("method", method).Any("panic", r).Str("stack", string(stack)).Msg("Panic in API call")
}

// Call performs one JSON request and returns the JSON response. It never panics into the caller.
func (c *Core) Call(reqJSON []byte) (out []byte) {
	c.callMu.Lock()
	if c.callsClosed {
		c.callMu.Unlock()
		return []byte(`{"ok":false,"error":"Core is shutting down"}`)
	}
	c.callWG.Add(1)
	c.callMu.Unlock()
	defer c.callWG.Done()
	var req Request
	defer func() {
		if r := recover(); r != nil {
			if req.Method == "messenger_history.restore" {
				r = "Messenger history restore failed"
			}
			logCallPanic(c.log, req.Method, r, debug.Stack())
			out, _ = json.Marshal(Response{Error: fmt.Sprintf("internal error: %v", r)})
		}
	}()
	if err := json.Unmarshal(reqJSON, &req); err != nil {
		out, _ = json.Marshal(Response{Error: "invalid request: " + err.Error()})
		return out
	}
	if req.Method == "messenger_history.restore" || req.Method == "archive.import_key.set" || req.Method == "archive.current.preview" {
		defer clear(req.Params)
		defer clear(reqJSON)
	}
	started := time.Now()
	result, err := c.handle(req.Method, req.Params)
	// Slow calls go to the health recorder (diagnostics.md); their parameters never do.
	c.diag.Call(req.Method, time.Since(started))
	resp := Response{OK: err == nil, Result: result}
	if err != nil {
		resp.Error = err.Error()
		resp.ErrorCode = archiveErrorCode(req.Method, err)
		if strings.HasPrefix(req.Method, "messenger_history.") {
			resp.ErrorCode = messengerHistoryErrorCode(err)
		}
		c.log.Debug().Err(err).Str("method", req.Method).Msg("API call failed")
	}
	out, err = json.Marshal(resp)
	if err != nil {
		out, _ = json.Marshal(Response{Error: "marshal response: " + err.Error()})
	}
	return out
}

func parse[T any](raw json.RawMessage) (T, error) {
	var v T
	if len(raw) == 0 {
		return v, nil
	}
	err := json.Unmarshal(raw, &v)
	if err != nil {
		err = fmt.Errorf("invalid params: %w", err)
	}
	return v, err
}

// NetworkInfo describes one linked network for the accounts screen.
type NetworkInfo struct {
	ID          string      `json:"id"`
	DisplayName string      `json:"display_name"`
	Running     bool        `json:"running"`
	NeedsConfig string      `json:"needs_config,omitempty"`
	StartError  string      `json:"start_error,omitempty"`
	State       string      `json:"state,omitempty"`
	Flows       []LoginFlow `json:"flows"`
	// Capabilities is the network's row in the core's capabilities table (networks.md
	// "Capabilities"); nil for the email and GitHub sources.
	Capabilities *networks.Capabilities `json:"capabilities,omitempty"`
}

type LoginFlow struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	// Recommended marks the flow most suggests, with a one-line reason (login-and-health.md
	// "Sign-in methods").
	Recommended bool   `json:"recommended,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

func (c *Core) networkInfo(networkID string) *NetworkInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	h := c.bridges[networkID]
	if h == nil {
		return nil
	}
	info := &NetworkInfo{ID: networkID, DisplayName: h.net.DisplayName, Running: h.running, StartError: h.startErr,
		State: h.state, NeedsConfig: h.net.NeedsConfig(&c.settings), Flows: []LoginFlow{}}
	caps := h.net.Caps
	info.Capabilities = &caps
	if h.running {
		for _, f := range h.net.Flows(h.br.Network) {
			lf := LoginFlow{ID: f.ID, Name: f.Name, Description: f.Description}
			if f.ID == h.net.Recommended {
				lf.Recommended, lf.Reason = true, h.net.RecommendReason
			}
			info.Flows = append(info.Flows, lf)
		}
	}
	return info
}

func (c *Core) handle(method string, params json.RawMessage) (any, error) {
	ctx := c.ctx
	if strings.HasPrefix(method, "phonetools.") {
		return c.phoneHost(method, params)
	}
	switch method {
	case "archive.key.status", "archive.key.reveal", "archive.key.rotate", "archive.import_key.status", "archive.import_key.set":
		return c.handleArchiveKey(method, params)
	case "archive.current.preview", "archive.current.apply", "archive.current.export", "archive.current.verify_export", "archive.current.discard":
		return c.handleArchiveTransfer(method, params)
	case "settings.exchange.export":
		return c.Store.ExportSettingsExchange(ctx)
	case "archive.current.contacts", "archive.current.conversations", "archive.current.items", "archive.current.members",
		"archive.current.graph", "archive.current.graph.facts":
		return c.currentArchiveRead(method, params)
	case "settings.exchange.import":
		file, err := parse[store.SettingsExchangeFile](params)
		if err != nil {
			return nil, err
		}
		result, err := c.Store.ImportSettingsExchange(ctx, file)
		if err != nil {
			return nil, err
		}
		for key, value := range result.Values {
			c.publish(map[string]any{
				"type": "prefs.changed", "conversation_id": 0, "key": key, "value": value, "origin": "settings_exchange",
			})
		}
		return result, nil

	case "core.info":
		c.mu.Lock()
		ready := c.ready
		c.mu.Unlock()
		return map[string]any{"version": Version, "ready": ready, "linked_networks": networks.IDs()}, nil

	case "logs.tail":
		q, err := parse[logsQuery](params)
		if err != nil {
			return nil, err
		}
		entries, err := c.logsTail(q)
		if err != nil {
			return nil, err
		}
		return map[string]any{"entries": entries, "debug": c.debugLogging()}, nil

	case "logs.set_debug":
		p, err := parse[struct {
			On bool `json:"on"`
		}](params)
		if err != nil {
			return nil, err
		}
		c.setDebugLogging(p.On)
		return map[string]any{"debug": c.debugLogging()}, nil

	case "steam.playing", "steam.accounts", "steam.credentials", "steam.register", "steam.roster", "steam.avatar", "steam.state", "steam.ingest", "steam.sent", "steam.target", "steam.friend_target", "steam.typing", "steam.reaction", "steam.read", "steam.person_action", "steam.connect_target", "steam.connect_done":
		return c.handleSteam(method, params)

	case "data.source_coverage", "data.source_records", "data.account_people":
		return handleProviderData(ctx, c.reads, method, params)

	case "logins.export", "logins.preview", "logins.restore", "logins.checklist", "logins.checklist_dismiss":
		return c.handleLogins(method, params)

	case "muxai.resolve_link":
		return c.resolveMuxAILink(ctx, params)

	case "muxai.open", "muxai.providers", "muxai.add_endpoint", "muxai.new_chatgpt", "muxai.remove", "muxai.select", "muxai.decide", "muxai.cancel",
		"muxai.models", "muxai.discover_models", "muxai.set_model", "muxai.usage":
		return c.handleMuxAI(method, params)

	case "muxai.rules.list", "muxai.rules.pause", "muxai.rules.resume", "muxai.rules.delete", "muxai.rules.pause_all",
		"muxai.rules.paused", "muxai.rules.edit", "muxai.rules.preview", "muxai.rules.approve", "muxai.rules.log", "muxai.rules.clear_log",
		"muxai.rules.auto_send":
		return c.handleMuxAIRules(method, params)

	case "muxai.followups.list", "muxai.followups.edit", "muxai.followups.cancel":
		return c.handleMuxAIFollowups(method, params)

	case "muxai.background.get", "muxai.background.set":
		return c.handleMuxAIBackground(method, params)

	case "networks.list":
		return c.networkList(), nil

	case "telegram.configure":
		p, err := parse[struct {
			APIID   int    `json:"api_id"`
			APIHash string `json:"api_hash"`
		}](params)
		if err != nil {
			return nil, err
		}
		if p.APIID == 0 || len(p.APIHash) < 16 {
			return nil, errors.New("api_id and api_hash from my.telegram.org are required")
		}
		c.mu.Lock()
		err = c.setTelegramKeys(p.APIID, p.APIHash)
		c.mu.Unlock()
		if err != nil {
			return nil, err
		}
		if err = c.startBridge("telegram"); err != nil {
			return nil, err
		}
		return c.networkInfo("telegram"), nil

	case "accounts.list":
		return c.listAccountViews(ctx)

	case "login.start":
		p, err := parse[struct {
			Network   string `json:"network"`
			FlowID    string `json:"flow_id"`
			AccountID string `json:"account_id"`
		}](params)
		if err != nil {
			return nil, err
		}
		return c.loginStartForAccount(p.Network, p.FlowID, p.AccountID)

	case "login.submit":
		p, err := parse[struct {
			LoginID string            `json:"login_id"`
			StepID  string            `json:"step_id"`
			Input   map[string]string `json:"input"`
		}](params)
		if err != nil {
			return nil, err
		}
		return c.loginSubmit(p.LoginID, p.StepID, p.Input)

	case "login.wait":
		p, err := parse[struct {
			LoginID string `json:"login_id"`
			StepID  string `json:"step_id"`
		}](params)
		if err != nil {
			return nil, err
		}
		return c.loginWait(p.LoginID, p.StepID)

	case "login.cancel_step":
		p, err := parse[struct {
			LoginID string `json:"login_id"`
			StepID  string `json:"step_id"`
		}](params)
		if err != nil {
			return nil, err
		}
		return c.loginCancelStep(p.LoginID, p.StepID)

	case "login.cancel":
		p, err := parse[struct {
			LoginID string `json:"login_id"`
		}](params)
		if err != nil {
			return nil, err
		}
		return nil, c.loginCancel(p.LoginID)

	case "hub.list":
		p, err := parse[struct {
			Limit           int  `json:"limit"`
			IncludeArchived bool `json:"include_archived"`
		}](params)
		if err != nil {
			return nil, err
		}
		return c.reads.ListHub(ctx, p.Limit, p.IncludeArchived)

	case "nearby.contact_profile", "nearby.contact_profiles", "nearby.contact_self", "nearby.contact_unpair":
		return c.handleNearbyContactProfile(ctx, method, params)

	case "conversation.participants":
		p, err := parse[struct {
			ConversationID int64  `json:"conversation_id"`
			ProfileID      string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, err
		}
		conv, err := c.reads.GetConversation(ctx, p.ConversationID)
		if err != nil || conv == nil {
			return []store.AvatarMember{}, err
		}
		if p.ProfileID != "" && p.ProfileID != store.EverythingProfile {
			membership, err := c.reads.LoadMembership(ctx)
			if err != nil || !membership.In(conv, p.ProfileID) {
				return []store.AvatarMember{}, err
			}
		}
		members, err := c.reads.ThreadParticipants(ctx, conv.ID, p.ProfileID)
		if members == nil {
			members = []store.AvatarMember{}
		}
		return members, err

	case "conversation.opened_look":
		// The user opened a DM: read its theme where the network offers that (chat-networks.md "Telegram").
		p, err := parse[struct {
			ConversationID int64 `json:"conversation_id"`
		}](params)
		if err != nil {
			return nil, err
		}
		changed, err := c.openedChatLook(ctx, p.ConversationID)
		return map[string]any{"changed": changed}, err

	case "conversation.get":
		p, err := parse[struct {
			ConversationID int64  `json:"conversation_id"`
			ProfileID      string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, err
		}
		conv, err := c.Store.GetConversation(ctx, p.ConversationID)
		if err != nil || conv == nil {
			return conv, err
		}
		if conv.Kind == store.KindStoryFeed || (conv.ArchiveReadOnly && !c.archiveProfileAllows(ctx, p.ProfileID, conv.ArchiveProfile)) {
			return nil, nil
		}
		if conv.Kind == "email_thread" || (conv.Kind == "thread" && conv.Network == store.GitHubNetwork) {
			if p.ProfileID != "" && p.ProfileID != store.EverythingProfile {
				membership, err := c.reads.LoadMembership(ctx)
				if err != nil {
					return nil, err
				}
				if !membership.In(conv, p.ProfileID) {
					return conv, nil
				}
			}
			members, err := c.reads.ThreadAvatarMembers(ctx, []int64{conv.ID}, p.ProfileID)
			if err != nil {
				return nil, err
			}
			conv.AvatarMembers = members[conv.ID]
		}
		if _, err = c.fillScopedMessengerGroupTitles(ctx, []*store.Conversation{conv}, p.ProfileID, store.TimelineQuery{}); err != nil {
			return nil, err
		}
		// The same picture as the chat's hub row: a chosen photo wins (data-model.md "Chosen photo").
		conv.Avatar = c.Store.ChatPicture(ctx, conv)
		return conv, nil

	case "story.feed_ids":
		return c.reads.StoryFeedIDs(ctx)

	case "channel.timeline":
		p, err := parse[struct {
			ConversationID int64  `json:"conversation_id"`
			ProfileID      string `json:"profile_id"`
			store.TimelineQuery
		}](params)
		if err != nil {
			return nil, err
		}
		p.ArchiveProfile = c.archiveReadProfile(ctx, p.ProfileID)
		return c.reads.ChannelTimeline(ctx, p.ConversationID, p.TimelineQuery)

	case "channel.items":
		p, err := parse[struct {
			ConversationID int64  `json:"conversation_id"`
			BeforeTS       int64  `json:"before_ts"`
			Limit          int    `json:"limit"`
			ProfileID      string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, err
		}
		conversation, err := c.reads.ConversationLite(ctx, p.ConversationID)
		if err != nil {
			return nil, err
		}
		if conversation != nil && conversation.ArchiveReadOnly && !c.archiveProfileAllows(ctx, p.ProfileID, conversation.ArchiveProfile) {
			return []*store.Item{}, nil
		}
		// A tracking chat or trip gathers its sources from their own threads (tracking.md).
		if c.tracking != nil {
			if items, handled, err := c.tracking.Items(ctx, p.ConversationID, p.BeforeTS, p.Limit); handled {
				return items, err
			}
		}
		return c.Store.ListItems(ctx, p.ConversationID, p.BeforeTS, p.Limit)

	case "channel.reveal_deleted":
		p, err := parse[struct {
			ConversationID int64 `json:"conversation_id"`
			ItemID         int64 `json:"item_id"`
		}](params)
		if err != nil {
			return nil, err
		}
		content, err := c.Store.RevealDeletedContent(ctx, p.ConversationID, p.ItemID)
		if err != nil || content == nil {
			return nil, err
		}
		path := ""
		if content.BlobRef != "" && c.blobs != nil {
			path, _ = c.blobs.PathFor(c.blobs.URI(content.BlobRef))
		}
		if content.Body == "" && path == "" {
			return nil, nil
		}
		return map[string]string{"body": content.Body, "mime": content.MIME, "path": path}, nil

	case "channel.mention_candidates":
		p, err := parse[struct {
			ConversationID int64  `json:"conversation_id"`
			ProfileID      string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, err
		}
		return c.mentionCandidates(p.ConversationID, p.ProfileID)

	case "channel.send":
		p, err := parse[struct {
			ConversationID int64         `json:"conversation_id"`
			Text           string        `json:"text"`
			ReplyTo        string        `json:"reply_to"`
			ProfileID      string        `json:"profile_id"`
			Mentions       []mentionSpan `json:"mentions"`
		}](params)
		if err != nil {
			return nil, err
		}
		if len(p.Mentions) > 0 {
			return c.sendMentionText(p.ConversationID, p.ProfileID, p.Text, p.ReplyTo, p.Mentions)
		}
		return c.sendDirectText(p.ConversationID, p.ProfileID, p.Text, p.ReplyTo)

	case "channel.retry_send":
		p, err := parse[struct {
			ConversationID int64  `json:"conversation_id"`
			ItemID         int64  `json:"item_id"`
			ProfileID      string `json:"profile_id"`
			NativeAttempt  int64  `json:"native_send_attempt"`
		}](params)
		if err != nil {
			return nil, err
		}
		return c.retryChatSend(p.ConversationID, p.ItemID, p.ProfileID, p.NativeAttempt)

	case "channel.mark_read":
		p, err := parse[struct {
			ConversationID int64 `json:"conversation_id"`
			// Auto is true when the chat was only opened, false for the user's Mark as read.
			Auto                   bool `json:"auto"`
			AfterNotificationReply bool `json:"after_notification_reply"`
		}](params)
		if err != nil {
			return nil, err
		}
		if p.AfterNotificationReply {
			// The reply's confirmed post owns chat receipts. The notification can clear locally
			// while the bridge is still waiting for the provider.
			conv, getErr := c.Store.GetConversation(ctx, p.ConversationID)
			if getErr != nil || conv == nil || conv.Kind == store.KindStoryFeed {
				return nil, getErr
			}
			err = c.markReadLocally(conv)
		} else {
			err = c.markRead(p.ConversationID, p.Auto)
		}
		// A trip is read with the item chats it gathers (tracking.md "Trips").
		if c.tracking != nil {
			c.tracking.MarkRead(ctx, p.ConversationID)
		}
		return nil, err

	case "search":
		p, err := parse[struct {
			Query string `json:"query"`
			Limit int    `json:"limit"`
			// ProfileID scopes message hits to a profile (views.md "Search and filters").
			ProfileID string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, err
		}
		res, err := c.search(p.Query, p.Limit)
		if err != nil || p.ProfileID == "" || p.ProfileID == store.EverythingProfile {
			return res, err
		}
		convs, _, err := c.Store.ProfileScope(c.ctx, p.ProfileID)
		if err != nil {
			return nil, err
		}
		kept := res[:0]
		for _, r := range res {
			if r.Kind != "item" || r.Item != nil && convs[r.Item.ConversationID] {
				kept = append(kept, r)
			}
		}
		return kept, nil

	case "scheduled.add":
		p, err := parse[struct {
			ConversationID int64  `json:"conversation_id"`
			Text           string `json:"text"`
			ReplyTo        string `json:"reply_to"`
			Original       string `json:"original"`
			DueTS          int64  `json:"due_ts"`
		}](params)
		if err != nil {
			return nil, err
		}
		return c.scheduleAdd(p.ConversationID, p.Text, p.ReplyTo, p.Original, p.DueTS)

	case "scheduled.list":
		p, err := parse[struct {
			ConversationIDs []int64 `json:"conversation_ids"`
			ProfileID       string  `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, err
		}
		return c.scopedScheduledList(p.ProfileID, p.ConversationIDs...)

	case "scheduled.entry":
		p, err := parse[struct {
			ConversationID int64 `json:"conversation_id"`
			ID             int64 `json:"id"`
		}](params)
		if err != nil {
			return nil, err
		}
		return c.scheduledEntry(ctx, p.ConversationID, p.ID)

	case "scheduled.update":
		p, err := parse[struct {
			ID    int64  `json:"id"`
			Text  string `json:"text"`
			DueTS int64  `json:"due_ts"`
		}](params)
		if err != nil {
			return nil, err
		}
		return c.scheduleUpdate(p.ID, p.Text, p.DueTS)

	case "scheduled.cancel", "scheduled.send_now":
		p, err := parse[struct {
			ID int64 `json:"id"`
		}](params)
		if err != nil {
			return nil, err
		}
		if method == "scheduled.cancel" {
			return nil, c.scheduleCancel(p.ID)
		}
		return c.scheduleSendNow(p.ID)

	case "device.state":
		p, err := parse[deviceParams](params)
		if err != nil {
			return nil, err
		}
		return c.deviceState(p), nil

	case "hub.refresh":
		return c.hubRefresh(), nil

	case "media.path":
		p, err := parse[struct {
			URI string `json:"uri"`
		}](params)
		if err != nil {
			return nil, err
		}
		path, err := c.blobs.PathFor(id.ContentURIString(p.URI))
		if err != nil {
			return nil, err
		}
		return map[string]string{"path": path}, nil

	default:
		if result, ok, err := c.handleMCP(method, params); ok {
			return result, err
		}
		if result, ok, err := c.handleApprovalPolicy(method, params); ok {
			return result, err
		}
		if result, ok, err := c.handleMessages(method, params); ok {
			return result, err
		}
		if result, ok, err := c.handleChatGPT(method, params); ok {
			return result, err
		}
		if result, ok, err := c.handleChatActions(method, params); ok {
			return result, err
		}
		if result, ok, err := c.handlePersonActions(method, params); ok {
			return result, err
		}
		if result, ok, err := c.handleChatState(method, params); ok {
			return result, err
		}
		if result, ok, err := c.handleMedia(method, params); ok {
			return result, err
		}
		if result, ok, err := c.handleLive(method, params); ok {
			return result, err
		}
		if result, ok, err := c.handleTracking(method, params); ok {
			return result, err
		}
		if result, ok, err := c.handleArrivals(method, params); ok {
			return result, err
		}
		if result, ok, err := c.handleGPhotos(method, params); ok {
			return result, err
		}
		if method == "macphotos.ingest" || method == "macphotos.list" {
			return c.handleMacPhotos(method, params)
		}
		if result, ok, err := c.handleReceipts(method, params); ok {
			return result, err
		}
		if result, ok, err := c.handleOTP(method, params); ok {
			return result, err
		}
		if (method == "imessage.cursor" || method == "imessage.ingest") && c.cfg.MacHost {
			c.macMessagesMu.Lock()
			defer c.macMessagesMu.Unlock()
			return c.handleMacMessages(method, params)
		}
		if strings.HasPrefix(method, "sms.") {
			return c.handleAndroidSMS(method, params)
		}
		if result, ok, err := c.handleCallLog(method, params); ok {
			return result, err
		}
		if result, ok, err := c.handleCalls(method, params); ok {
			return result, err
		}
		if result, ok, err := c.handleAccounts(method, params); ok {
			return result, err
		}
		if result, ok, err := c.handleSpaces(method, params); ok {
			return result, err
		}
		if result, ok, err := c.handleMatrix(method, params); ok {
			return result, err
		}
		if result, ok, err := c.handlePeople(method, params); ok {
			return result, err
		}
		if strings.HasPrefix(method, "signatures.") {
			if result, ok, err := c.handleSignatures(method, params); ok {
				return result, err
			}
		}
		if result, ok, err := c.handleLogos(method, params); ok {
			return result, err
		}
		if strings.HasPrefix(method, "search.") || strings.HasPrefix(method, "directory.") || method == "people.directory" {
			if result, ok, err := c.handlePeopleSearch(method, params); ok {
				return result, err
			}
			if result, ok, err := c.handleDirectory(method, params); ok {
				return result, err
			}
		}
		if strings.HasPrefix(method, "history.") {
			if result, ok, err := c.handleHistory(method, params); ok {
				return result, err
			}
		}
		if result, ok, err := c.handleEmail(method, params); ok {
			return result, err
		}
		if strings.HasPrefix(method, "email.unsubscribe") {
			if result, ok, err := c.handleUnsubscribe(method, params); ok {
				return result, err
			}
		}
		if strings.HasPrefix(method, "link.") || method == "settings.set_links" {
			if result, ok, err := c.handleLinks(method, params); ok {
				return result, err
			}
		}
		if result, ok, err := c.handleCurated(method, params); ok {
			return result, err
		}
		if strings.HasPrefix(method, "blast.") {
			return c.handleBlasts(method, params)
		}
		if strings.HasPrefix(method, "notifications.") {
			return c.handleNotificationCategories(method, params)
		}
		if strings.HasPrefix(method, "broadcast.") {
			if result, ok, err := c.handleBroadcasts(method, params); ok {
				return result, err
			}
		}
		if strings.HasPrefix(method, "item.text") || strings.HasPrefix(method, "prefs.") {
			if result, ok, err := c.handleItemTexts(method, params); ok {
				return result, err
			}
		}
		if result, ok, err := c.handleRequests(method, params); ok {
			return result, err
		}
		if result, ok, err := c.handleGraph(method, params); ok {
			return result, err
		}
		if result, ok, err := c.handleDeviceContacts(method, params); ok {
			return result, err
		}
		if strings.HasPrefix(method, "calendar.") {
			if result, ok, err := c.handleCalendar(method, params); ok {
				return result, err
			}
		}
		if strings.HasPrefix(method, "group") {
			if result, ok, err := c.handleGroups(method, params); ok {
				return result, err
			}
		}
		if strings.HasPrefix(method, "github.") || method == "app.visible" || method == "profiles.set_repo_member" {
			if result, ok, err := c.handleGitHub(method, params); ok {
				return result, err
			}
		}
		if strings.HasPrefix(method, "bitchat.") {
			if result, ok, err := c.handleBitchat(method, params); ok {
				return result, err
			}
		}
		if strings.HasPrefix(method, "localsend.") {
			if result, ok, err := c.handleLocalSend(method, params); ok {
				return result, err
			}
		}
		if strings.HasPrefix(method, "kdeconnect.") {
			if result, ok, err := c.handleKDEConnect(method, params); ok {
				return result, err
			}
		}
		if strings.HasPrefix(method, "messenger_history.") {
			return c.handleMessengerHistory(method, params)
		}
		if strings.HasPrefix(method, "account_history.") {
			return c.handleAccountHistory(method, params)
		}
		if strings.HasPrefix(method, "replies.") {
			if result, ok, err := c.handleReplies(method, params); ok {
				return result, err
			}
		}
		if strings.HasPrefix(method, "diagnostics.") {
			if result, ok, err := c.handleDiagnostics(method, params); ok {
				return result, err
			}
		}
		if strings.HasPrefix(method, "battery.") {
			if result, ok, err := c.handleBattery(method, params); ok {
				return result, err
			}
		}
		if strings.HasPrefix(method, "lan.") {
			if result, ok, err := c.handleLAN(method, params); ok {
				return result, err
			}
		}
		if method == "outbound.in_flight" {
			return c.handleOutboundInFlight()
		}
		if method == "presence.online" {
			return c.handlePresence(params)
		}
		if method == "nearby.endpoints" || method == "nearby.endpoint.open" {
			return c.handleNearbyEndpoints(method, params)
		}
		if strings.HasPrefix(method, "connect.") {
			if result, ok, err := c.handleConnect(method, params); ok {
				return result, err
			}
		}
		if strings.HasPrefix(method, "profiles.") || method == "device.timezone" {
			if result, ok, err := c.handleProfiles(method, params); ok {
				return result, err
			}
		}
		return nil, fmt.Errorf("unknown method %q", method)
	}
}

// sendText sends a text message the user typed, through the conversation's connector.
func (c *Core) sendText(convID int64, text, replyTo string) (*store.Item, error) {
	return c.sendMessage(convID, text, replyTo, true)
}

// sendMessage sends text; clearDraft deletes the conversation's draft (a composer's send, not a
// broadcast's).
func (c *Core) sendMessage(convID int64, text, replyTo string, clearDraft bool) (*store.Item, error) {
	if text == "" {
		return nil, errors.New("empty message")
	}
	conv, err := c.Store.GetConversation(c.ctx, convID)
	if err != nil {
		return nil, err
	} else if conv == nil || conv.Kind == store.KindStoryFeed {
		return nil, errors.New("no such conversation")
	}
	if conv.ArchiveReadOnly {
		return nil, errors.New("Imported conversation is read-only")
	}
	if conv.Network == "imessage" {
		return nil, errors.New("Open Messages to send on iMessage")
	}
	if acc := c.gmailAccount(conv); acc != nil {
		it, err := c.sendEmail(acc, conv, text)
		if err == nil && clearDraft {
			c.clearConversationDraft(convID)
		}
		return it, err
	}
	if conv.Network == github.Network {
		// A GitHub comment, only ever on the user's Send (github.md "Actions").
		it, err := c.sendGitHub(c.ctx, conv, text, replyTo)
		if err == nil && clearDraft {
			c.clearConversationDraft(convID)
		}
		return it, err
	}
	if localsendConversation(conv) || bitchatConversation(conv) || kdeconnectConversation(conv) || muxAIConversation(conv) {
		return c.sendDirectText(convID, store.EverythingProfile, text, replyTo)
	}
	it, err := c.sendChatEvent(conv, localmx.TextEvent(id.RoomID(conv.NativeID), text, id.EventID(replyTo)))
	if err == nil && clearDraft {
		c.clearConversationDraft(convID)
	}
	return it, err
}

// sendChatEvent stores the user's new message as pending, then hands it to the connector. A message
// the connector rejects stays, marked failed with its error, so the user can see it.
func (c *Core) sendChatEvent(conv *store.Conversation, evt *event.Event) (*store.Item, error) {
	return c.sendChatEventContext(c.ctx, conv, evt)
}

func (c *Core) sendChatEventContext(ctx context.Context, conv *store.Conversation, evt *event.Event) (*store.Item, error) {
	if conv.ArchiveReadOnly {
		return nil, errors.New("Imported conversation is read-only")
	}
	bridgeID, _, ok := localmx.ParseRoomID(id.RoomID(conv.NativeID))
	if !ok {
		return nil, errors.New("this conversation cannot be sent to")
	}
	h, err := c.bridge(bridgeID)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(&evt.Content)
	if err != nil {
		return nil, err
	}
	mapped, _ := localmx.MapEvent(evt.Type.Type, raw, "")
	it := &store.Item{
		AccountID: conv.AccountID, ConversationID: conv.ID, Kind: "message", NativeID: string(evt.ID),
		EventType: evt.Type.Type, FromMe: true, TS: evt.Timestamp, Summary: mapped.Summary, Payload: raw,
		BlobRef: localmx.BlobHash(mapped.MediaURL), SendStatus: "pending",
	}
	inserted, err := c.Store.InsertItem(ctx, it, false)
	if err != nil {
		return nil, err
	}
	if !inserted && store.BlastRecipientInContext(ctx) != 0 {
		return nil, errors.New("the Blast source item already exists")
	}
	(*sink)(c).ItemAdded(c.ctx, it, false)
	res := h.br.QueueMatrixEvent(c.ctx, evt)
	if res.Error != nil {
		sendStatus := "failed"
		if store.BlastRecipientInContext(ctx) != 0 {
			// The connector's own status may contain a definite failure or acknowledgement.
			// An error from queue handling by itself cannot make an uncertain send retryable.
			sendStatus = "uncertain"
		}
		_, _ = c.Store.SetItemSendStatus(ctx, it.NativeID, sendStatus, res.Error.Error())
		it.SendStatus, it.SendError = sendStatus, res.Error.Error()
		(*sink)(c).ItemChanged(ctx, conv.ID, it.NativeID)
	}
	return it, nil
}

// markRead clears local unread state and applies the independently scoped receipt policy.
func (c *Core) markRead(convID int64, auto bool) error {
	conv, err := c.Store.GetConversation(c.ctx, convID)
	if err != nil || conv == nil || conv.Kind == store.KindStoryFeed {
		return err
	}
	if !store.IncognitoEligible(conv) {
		return c.markReadLocally(conv)
	}
	withhold := c.chatMode(conv) == ModeNever
	p, err := c.Store.ReadChatLocally(c.ctx, conv, auto, withhold)
	if err != nil {
		return err
	}
	c.clearFiredReminder(convID)
	(*sink)(c).ConversationChanged(c.ctx, convID)
	if !withhold && !c.receiptsDisabled() {
		if p.ID != 0 {
			if err := c.dispatchReadReceipt(conv, p, false); err != nil {
				c.readReceiptFailed(conv, p, err)
				return nil
			}
		}
		// A receipt owed from an earlier read goes out now, or is dropped when this read covers it.
		if err := c.sendOwedReceipt(conv); err != nil {
			c.log.Debug().Err(err).Int64("conversation_id", convID).Msg("Could not send an owed read receipt")
		}
	}
	return nil
}

// markReadLocally clears the unread count and marks email and GitHub threads read at their source.
func (c *Core) markReadLocally(conv *store.Conversation) error {
	convID := conv.ID
	if acc := c.gmailAccount(conv); acc != nil {
		// Email read state syncs through IMAP \Seen (email.md).
		if err := acc.MarkThreadSeen(c.ctx, convID); err != nil {
			return err
		}
	} else if err := c.Store.ReadConversation(c.ctx, convID); err != nil {
		return err
	}
	c.clearFiredReminder(convID)
	if acc := c.githubAccount(conv); acc != nil {
		// GitHub read state syncs through the notification (github.md "Sync"); a failure leaves
		// it unread on GitHub, which the next poll shows.
		c.sourcesWG.Add(1)
		go func() {
			defer c.sourcesWG.Done()
			if err := acc.MarkRead(c.ctx, conv); err != nil {
				c.log.Warn().Err(err).Msg("Failed to mark a GitHub notification read")
			}
		}()
	}
	(*sink)(c).ConversationChanged(c.ctx, convID)
	return nil
}

type searchResult struct {
	*store.SearchHit
	Item *store.Item `json:"item,omitempty"`
}

func (c *Core) search(q string, limit int) ([]*searchResult, error) {
	return c.searchIn(c.Store, q, limit)
}

// searchIn runs the full-text search over st (the read pool for hub search).
func (c *Core) searchIn(st *store.Store, q string, limit int) ([]*searchResult, error) {
	hits, err := st.Search(c.ctx, q, limit)
	if err != nil {
		return nil, err
	}
	out := make([]*searchResult, 0, len(hits))
	for _, h := range hits {
		r := &searchResult{SearchHit: h}
		if h.Kind == "item" {
			r.Item, _ = st.GetItem(c.ctx, h.Ref)
		}
		out = append(out, r)
	}
	return out, nil
}
