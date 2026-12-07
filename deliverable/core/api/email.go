package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/people"
	"most/core/secrets"
	"most/core/sources"
	"most/core/sources/github"
	"most/core/sources/gmail"
	"most/core/sources/outlook"
	"most/core/store"
)

// The native email source (email.md): each Gmail account runs its own IMAP connection under the
// core's context. Credentials live in the secret store, never in the database or settings.

type gmailHandle struct {
	acc    *gmail.Account
	cancel context.CancelFunc
	done   chan struct{}
}

// gmailServers lets tests point the Gmail source at local fake servers.
type gmailServers struct {
	imap, smtp string
	plain      bool
}

// testGmailServers, when set by a test before New, replaces Gmail's servers.
var testGmailServers gmailServers

func gmailSecretKey(accountID string) string { return accountID + "/app_password" }

func (c *Core) openSecrets() error {
	c.gmailServers = testGmailServers
	key, err := c.cfg.secretsKey()
	if err != nil {
		return err
	}
	store, err := secrets.Open(c.cfg.DataDir, key, func(msg string) { c.log.Warn().Msg(msg) })
	if err != nil {
		return err
	}
	c.secrets = store
	return c.moveTelegramHash()
}

// resummarizeEmails cleans, once, stored email summaries that still hold markup (email.md, Rendering).
func (c *Core) resummarizeEmails() {
	// v2 also unwraps <https://…> links and <name@host> addresses in plain-text summaries.
	const key = "migrated:email_summaries_v2"
	if done, err := c.Store.Meta(c.ctx, key); err != nil || done != "" {
		return
	}
	readRaw := func(ref string) ([]byte, error) {
		path, err := c.blobs.PathFor(c.blobs.URI(ref))
		if err != nil {
			return nil, err
		}
		return os.ReadFile(path)
	}
	n, err := gmail.Resummarize(c.ctx, c.Store, readRaw)
	if err != nil {
		c.log.Warn().Err(err).Msg("Failed to clean email summaries")
		return
	}
	if n > 0 {
		c.log.Info().Int("emails", n).Msg("Cleaned email summaries")
	}
	_ = c.Store.SetMeta(c.ctx, key, "1")
}

// inboxOnlyUnread applies, once, the rule that only Inbox threads count as unread (email.md, Unread
// count) to threads stored before it.
func (c *Core) inboxOnlyUnread() {
	const key = "migrated:email_inbox_unread_v1"
	if done, err := c.Store.Meta(c.ctx, key); err != nil || done != "" {
		return
	}
	res, err := c.Store.DB.ExecContext(c.ctx, `UPDATE most_conversation SET unread_count = 0
		WHERE kind = 'email_thread' AND archived = 1 AND unread_count > 0`)
	if err != nil {
		c.log.Warn().Err(err).Msg("Failed to clear unread counts of archived email threads")
		return
	}
	if n, _ := res.RowsAffected(); n > 0 {
		c.log.Info().Int64("threads", n).Msg("Archived email threads no longer count as unread")
	}
	_ = c.Store.SetMeta(c.ctx, key, "1")
}

// gmailAuth is how a stored Gmail account logs in: its app password (email.md, Login).
func (c *Core) gmailAuth(acc *store.Account) (gmail.Auth, error) {
	pass, err := c.secrets.Get(gmailSecretKey(acc.ID))
	if err != nil {
		if errors.Is(err, secrets.ErrNotFound) {
			return nil, errors.New("no saved app password; log in again with an app password")
		}
		return nil, err
	}
	return gmail.AppPassword{Username: acc.LoginID, Password: pass}, nil
}

// removeGoogleOAuth clears, once, what the removed Google sign-in and Google Contacts left on the
// device (contacts.md): gcontacts accounts with their cards and sync state, the stored OAuth client
// and refresh tokens. It is local only and never calls Google.
func (c *Core) removeGoogleOAuth() {
	const key = "migrated:google_oauth_removed_v1"
	if done, err := c.Store.Meta(c.ctx, key); err != nil || done != "" {
		return
	}
	ctx := c.ctx
	accounts, err := c.Store.ListAccounts(ctx)
	if err != nil {
		return
	}
	removed := 0
	for _, a := range accounts {
		switch a.Network {
		case "gcontacts":
			cards, _ := c.Store.IdentitiesWithPrefix(ctx, "gcontacts", a.ID+"/")
			for _, card := range cards {
				_ = c.Store.DeleteIdentity(ctx, card.ID)
			}
			if err = c.Store.DeleteAccountData(ctx, a.ID); err != nil {
				c.log.Warn().Err(err).Msg("Failed to remove a Google Contacts account")
				return
			}
			removed++
		case gmail.Network:
			if method, _ := c.Store.SourceState(ctx, a.ID, "auth"); method == "oauth" {
				_ = c.Store.SetSourceState(ctx, a.ID, "auth", "")
			}
		}
		if a.LoginID != "" {
			_ = c.secrets.Delete("google/" + a.LoginID + "/refresh_token")
		}
	}
	_ = c.secrets.Delete("google/oauth_client")
	if removed > 0 {
		c.log.Info().Int("accounts", removed).Msg("Removed Google Contacts accounts")
		c.markPeopleDirty()
	}
	_ = c.Store.SetMeta(ctx, key, "1")
}

// startSources starts every native-source account found in the store.
func (c *Core) startSources() {
	c.removeGoogleOAuth()
	c.removeGitHubSystemIdentities()
	c.resummarizeEmails()
	c.inboxOnlyUnread()
	accounts, err := c.Store.ListAccountsByNetwork(c.ctx, gmail.Network)
	if err != nil {
		c.log.Err(err).Msg("Failed to list Gmail accounts")
		return
	}
	for _, acc := range accounts {
		auth, err := c.gmailAuth(acc)
		if err != nil {
			c.log.Warn().Err(err).Str("account", acc.ID).Msg("Gmail account has no usable credential")
			(*sink)(c).AccountState(c.ctx, acc.ID, sources.StateBadCreds, err.Error())
			continue
		}
		c.startGmail(acc.ID, acc.LoginID, auth)
	}
	c.startOutlookAccounts()
	c.startGenericMailAccounts()
	c.startGitHubAccounts()
	c.startBitchat()
	c.startLocalSend()
	c.startKDEConnect()
	c.startTracking()
	c.recoverGPhotos()
}

func (c *Core) gmailOptions(accountID, address string, auth gmail.Auth) gmail.Options {
	return gmail.Options{
		AccountID: accountID, Address: address, Auth: auth, Store: c.Store, Blobs: c.blobs, Sink: (*sink)(c),
		Log: c.log, IMAPAddr: c.gmailServers.imap, SMTPAddr: c.gmailServers.smtp, Plain: c.gmailServers.plain,
		Provider: gmail.GmailProvider,
	}
}

// isEmailNetwork reports whether the native email source handles this network (email.md).
func isEmailNetwork(network string) bool {
	return network == gmail.Network || network == outlook.Network || gmail.IsGenericMailNetwork(network)
}

// startGmail (re)starts one Gmail account's connection.
func (c *Core) startGmail(accountID, address string, auth gmail.Auth) {
	c.startEmail(c.gmailOptions(accountID, address, auth))
}

// startEmail (re)starts one native email account.
func (c *Core) startEmail(opts gmail.Options) {
	accountID := opts.AccountID
	c.mu.Lock()
	old := c.gmail[accountID]
	delete(c.gmail, accountID)
	c.mu.Unlock()
	if old != nil {
		old.cancel()
		<-old.done
	}
	if opts.PollInterval == nil {
		opts.PollInterval = c.mailPollInterval
	}
	ctx, cancel := context.WithCancel(c.ctx)
	h := &gmailHandle{acc: gmail.New(opts), cancel: cancel, done: make(chan struct{})}
	c.mu.Lock()
	c.gmail[accountID] = h
	c.mu.Unlock()
	c.sourcesWG.Add(1)
	go func() {
		defer c.sourcesWG.Done()
		defer close(h.done)
		h.acc.Run(ctx)
	}()
	if !h.acc.SyncsDrafts() {
		return // drafts stay on the device (email.md, Outlook)
	}
	c.sourcesWG.Add(1)
	go func() {
		defer c.sourcesWG.Done()
		c.runDraftImport(ctx, accountID)
	}()
}

// gmailAccount returns the running email account (Gmail or Outlook) a conversation belongs to, or nil.
func (c *Core) gmailAccount(conv *store.Conversation) *gmail.Account {
	if conv == nil || !isEmailNetwork(conv.Network) {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if h := c.gmail[conv.AccountID]; h != nil {
		return h.acc
	}
	return nil
}

// AccountState updates a native source account's health badge.
func (s *sink) AccountState(ctx context.Context, accountID, state, msg string) {
	c := s.core()
	if _, err := c.Store.SetAccountState(ctx, accountID, state, "", msg, ""); err != nil {
		c.log.Err(err).Msg("Failed to save account state")
		return
	}
	c.publishAccount(accountID)
	// The history pass waits for the chat-first rule (directory.md "History pass").
	c.noteConnected(accountID, state == sources.StateConnected)
	if state == sources.StateConnected {
		c.accountConnected(accountID)
	}
}

// gmailNetworkInfo is the Gmail entry of the accounts screen's network list: the app password is
// the only sign-in method (email.md, Login).
func (c *Core) gmailNetworkInfo() *NetworkInfo {
	return &NetworkInfo{
		ID: gmail.Network, DisplayName: "Gmail", Running: true, State: "RUNNING",
		Flows: []LoginFlow{{
			ID: "app_password", Name: "Sign in with an app password",
			Description: "Uses IMAP and SMTP with a Google app password. Your account needs 2-Step Verification.",
			Recommended: true, Reason: "The only way to add Gmail",
		}},
	}
}

const gmailAppPasswordInstructions = `To let mux read and send your Gmail, create an app password:
1. Open myaccount.google.com/security and make sure 2-Step Verification is on.
2. Open myaccount.google.com/apppasswords, enter a name such as "mux" and choose Create.
3. Copy the 16-letter password Google shows, and enter it below with your Gmail address.
The password stays on this device. You can revoke it at the same page any time.`

// gmailLogin is the app-password login (email.md, Login) as a generic user-input step, so the
// accounts screen and the login screen need nothing Gmail-specific (login-and-health.md).
type gmailLogin struct {
	c *Core
}

func (l *gmailLogin) step(problem string) *bridgev2.LoginStep {
	instructions := gmailAppPasswordInstructions
	if problem != "" {
		instructions = problem + "\n\n" + instructions
	}
	return &bridgev2.LoginStep{
		Type: bridgev2.LoginStepTypeUserInput, StepID: "most.gmail.app_password", Instructions: instructions,
		UserInputParams: &bridgev2.LoginUserInputParams{Fields: []bridgev2.LoginInputDataField{
			{Type: bridgev2.LoginInputFieldTypeEmail, ID: "email", Name: "Gmail address"},
			{Type: bridgev2.LoginInputFieldTypePassword, ID: "app_password", Name: "App password",
				Description: "16 letters; the spaces Google shows do not matter"},
		}},
	}
}

func (l *gmailLogin) Start(context.Context) (*bridgev2.LoginStep, error) { return l.step(""), nil }

func (l *gmailLogin) Cancel() {}

func (l *gmailLogin) SubmitUserInput(ctx context.Context, input map[string]string) (*bridgev2.LoginStep, error) {
	c := l.c
	address := people.NormalizeEmail(input["email"])
	pass := gmail.CleanAppPassword(input["app_password"])
	if address == "" {
		return l.step("Enter your full Gmail address."), nil
	}
	if len(pass) != 16 {
		return l.step("An app password has 16 letters. Check that you copied all of it."), nil
	}
	auth := gmail.AppPassword{Username: address, Password: pass}
	if err := gmail.Verify(c.gmailOptions("", address, auth)); err != nil {
		if errors.Is(err, gmail.ErrBadCredentials) {
			return l.step("Gmail did not accept that address and app password. Check both and try again."), nil
		}
		return l.step(fmt.Sprintf("Could not reach Gmail (%v). Check the connection and try again.", err)), nil
	}
	accountID := gmail.AccountID(address)
	if err := c.secrets.Put(gmailSecretKey(accountID), pass); err != nil {
		return nil, fmt.Errorf("save the app password: %w", err)
	}
	if err := c.Store.SetSourceState(c.ctx, accountID, "auth", "app_password"); err != nil {
		return nil, err
	}
	if err := c.Store.UpsertAccount(c.ctx, &store.Account{
		ID: accountID, Kind: "email", Network: gmail.Network, LoginID: address, RemoteName: address,
	}); err != nil {
		return nil, err
	}
	c.publishAccount(accountID)
	c.startGmail(accountID, address, auth)
	c.log.Info().Str("account", accountID).Msg("Gmail account added")
	return &bridgev2.LoginStep{
		Type: bridgev2.LoginStepTypeComplete, StepID: "most.gmail.complete",
		Instructions:   "Gmail is connected. Recent threads appear in the hub as they sync.",
		CompleteParams: &bridgev2.LoginCompleteParams{UserLoginID: networkid.UserLoginID(address)},
	}, nil
}

// nativeLogin returns the login process of a native source's flow, if networkID is one.
func (c *Core) nativeLogin(networkID, flowID string) (bridgev2.LoginProcess, bool, error) {
	switch networkID {
	case gmail.Network:
		if flowID != "" && flowID != "app_password" {
			return nil, true, fmt.Errorf("unknown Gmail login %q", flowID)
		}
		return &gmailLogin{c: c}, true, nil
	case outlook.Network:
		if flowID != "" && flowID != "oauth" {
			return nil, true, fmt.Errorf("unknown Outlook login %q", flowID)
		}
		return &outlookLogin{c: c}, true, nil
	case gmail.IMAPNetwork, gmail.POP3Network:
		if flowID != "" && flowID != incomingMailFlow {
			return nil, true, errors.New("unknown incoming mail login")
		}
		return &genericMailLogin{c: c, network: networkID}, true, nil
	case github.Network:
		switch flowID {
		case "", "token", "device":
			return &githubLogin{c: c, flow: flowID}, true, nil
		}
		return nil, true, fmt.Errorf("unknown GitHub login %q", flowID)
	}
	return nil, false, nil
}

// sendEmail sends a reply typed in an email thread (only ever on the user's Send).
func (c *Core) sendEmail(acc *gmail.Account, conv *store.Conversation, text string) (*store.Item, error) {
	return acc.Reply(c.ctx, conv.ID, text)
}

// handleEmail answers the email methods: email.html renders an email's full HTML for the sandboxed
// view (email.md, Rendering).
func (c *Core) handleEmail(method string, params json.RawMessage) (any, bool, error) {
	switch method {
	case "email.get_smtp", "email.set_smtp":
		out, err := c.handleGenericSMTP(method, params)
		return out, true, err
	case "email.html":
		p, err := parse[struct {
			ItemID      int64 `json:"item_id"`
			AllowRemote bool  `json:"allow_remote"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		it, err := c.Store.GetItem(c.ctx, p.ItemID)
		if err != nil {
			return nil, true, err
		} else if it == nil || it.Kind != "email" {
			return nil, true, errors.New("no such email")
		}
		payload, decodeErr := gmail.DecodePayload(it.Payload)
		var sender *store.Identity
		if decodeErr == nil {
			sender, err = c.remoteImageSender(it, payload)
			if err != nil {
				return nil, true, err
			}
		}
		approved, err := c.remoteImagesApproved(it, sender)
		if err != nil {
			return nil, true, err
		}
		allow := p.AllowRemote || approved
		var r *gmail.Rendered
		if it.BlobRef != "" {
			if path, perr := c.blobs.PathFor(c.blobs.URI(it.BlobRef)); perr == nil {
				if raw, rerr := os.ReadFile(path); rerr == nil {
					r, err = gmail.Render(raw, allow)
					if err != nil {
						return nil, true, err
					}
				}
			}
		}
		if r == nil {
			// The raw MIME is only a cache (data-model.md): fall back to the stored text.
			r = &gmail.Rendered{Plain: true, Text: payload.Text, QuotedText: payload.Quoted, CSP: gmail.CSP(allow)}
		}
		out := map[string]any{"rendered": r, "remote_allowed": allow, "always_remote": approved}
		if sender != nil {
			out["remote_image_sender_id"] = sender.ID
		}
		return out, true, nil

	case "email.view_height":
		// The app reports a rendered email's settled height (email.md, Rendering).
		p, err := parse[struct {
			ItemID int64  `json:"item_id"`
			Key    string `json:"key"`
			Width  int    `json:"width"`
			Height int    `json:"height"`
			Zoom   int    `json:"zoom"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		if p.Key == "" || len(p.Key) > 32 || p.Height <= 0 || p.Width <= 0 {
			return nil, true, errors.New("invalid height")
		}
		it, err := c.Store.GetItem(c.ctx, p.ItemID)
		if err != nil {
			return nil, true, err
		} else if it == nil || it.Kind != "email" {
			return nil, true, errors.New("no such email")
		}
		payload, err := gmail.DecodePayload(it.Payload)
		if err != nil {
			return nil, true, err
		}
		if p.Zoom < 0 || p.Zoom > 100 {
			p.Zoom = 0
		}
		if cur, ok := payload.ViewHeights[p.Key]; ok && cur.Width == p.Width && cur.Height == p.Height && cur.Zoom == p.Zoom {
			return nil, true, nil
		}
		if payload.ViewHeights == nil {
			payload.ViewHeights = map[string]gmail.ViewHeight{}
		}
		payload.ViewHeights[p.Key] = gmail.ViewHeight{Width: p.Width, Height: p.Height, Zoom: p.Zoom}
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, true, err
		}
		// No change event: the height only matters the next time the thread opens.
		return nil, true, c.Store.SetItemPayload(c.ctx, it.ID, raw)

	case "email.drafts":
		p, err := parse[struct {
			ProfileID *string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		var allowed map[string]bool
		if p.ProfileID != nil {
			accounts, err := c.emailComposeAccounts(*p.ProfileID)
			if err != nil {
				return nil, true, err
			}
			allowed = make(map[string]bool, len(accounts))
			for _, account := range accounts {
				allowed[account.ID] = true
			}
		}
		list, err := c.emailDraftsList(allowed)
		return list, true, err

	case "email.draft.set":
		p, err := parse[struct {
			StandaloneDraft
			ProfileID *string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		if p.ProfileID != nil {
			if err := c.checkEmailComposeAccount(*p.ProfileID, p.AccountID); err != nil {
				return nil, true, err
			}
			if p.ID != "" {
				current, err := c.findStandalone(p.ID)
				if err != nil {
					return nil, true, err
				}
				if current.AccountID != p.AccountID {
					return nil, true, errors.New("the draft belongs to another email account")
				}
			}
		}
		d, err := c.setStandalone(&StandaloneDraft{ID: p.ID, AccountID: p.AccountID, To: p.To, Cc: p.Cc, Subject: p.Subject, Body: p.Body})
		return d, true, err

	case "email.draft.delete":
		p, err := parse[struct {
			ID        string  `json:"id"`
			ProfileID *string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		d, err := c.findStandalone(p.ID)
		if err != nil {
			return nil, true, err
		}
		if p.ProfileID != nil {
			if err := c.checkEmailComposeAccount(*p.ProfileID, d.AccountID); err != nil {
				return nil, true, err
			}
		}
		return nil, true, c.deleteStandalone(d)

	case "email.attachments":
		p, err := parse[struct {
			ItemID int64 `json:"item_id"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		list, err := c.emailAttachments(p.ItemID)
		return list, true, err

	case "email.attachment":
		// A preview uses local bytes. The Android cache can adopt a completed, recoverable part.
		p, err := parse[emailAttachmentRequest](params)
		if err != nil {
			return nil, true, err
		}
		out, err := c.emailAttachment(p)
		return out, true, err

	case "email.compose":
		// Sent only on the user's tap (safety.md): a new email, or a Reply / Reply all to one email.
		p, err := parse[struct {
			AccountID     string   `json:"account_id"`
			To            []string `json:"to"`
			Cc            []string `json:"cc"`
			Bcc           []string `json:"bcc"`
			Subject       string   `json:"subject"`
			Body          string   `json:"body"`
			ReplyToItemID int64    `json:"reply_to_item_id"`
			ReplyAll      bool     `json:"reply_all"`
			DraftID       string   `json:"draft_id"`
			ProfileID     *string  `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		profileID := store.EverythingProfile
		if p.ProfileID != nil {
			profileID = chatSendProfile(*p.ProfileID)
		}
		sendCtx := store.WithNativeSendProfile(c.ctx, profileID)
		if p.ReplyToItemID != 0 {
			orig, err := c.Store.GetItem(c.ctx, p.ReplyToItemID)
			if err != nil {
				return nil, true, err
			} else if orig == nil || orig.Kind != "email" {
				return nil, true, errors.New("no such email")
			}
			if p.ProfileID != nil {
				conv, err := c.Store.GetConversation(c.ctx, orig.ConversationID)
				if err != nil {
					return nil, true, err
				}
				if err := c.chatSendAccess(conv, profileID); err != nil {
					if accountErr := c.checkEmailComposeAccount(profileID, orig.AccountID); accountErr != nil {
						return nil, true, accountErr
					}
					return nil, true, err
				}
			}
			acc := c.gmailByID(orig.AccountID)
			if acc == nil {
				return nil, true, errors.New("the account of that email is not connected")
			}
			it, err := acc.ReplyTo(sendCtx, p.ReplyToItemID, p.ReplyAll, p.Body)
			return it, true, err
		}
		if len(p.To) == 0 {
			return nil, true, errors.New("add a recipient")
		}
		accountID := p.AccountID
		if p.ProfileID != nil {
			if err := c.checkEmailComposeAccount(*p.ProfileID, accountID); err != nil {
				return nil, true, err
			}
		} else if accountID == "" {
			accountID = c.defaultEmailAccount(p.To[0])
		}
		acc := c.gmailByID(accountID)
		if acc == nil {
			return nil, true, errors.New("no connected email account to send from")
		}
		addrs := func(list []string) []gmail.Address {
			out := make([]gmail.Address, 0, len(list))
			for _, a := range list {
				out = append(out, gmail.Address{Addr: strings.TrimSpace(a)})
			}
			return out
		}
		it, err := acc.SendNewWithBCC(sendCtx, addrs(p.To), addrs(p.Cc), addrs(p.Bcc), p.Subject, p.Body)
		if err == nil && p.DraftID != "" {
			// Sending removes the draft (email.md, Drafts).
			if d, ferr := c.findStandalone(p.DraftID); ferr == nil {
				if p.ProfileID == nil || c.checkEmailComposeAccount(*p.ProfileID, d.AccountID) == nil {
					_ = c.deleteStandalone(d)
				}
			}
		}
		return it, true, err

	case "email.address_details", "email.address_timeline":
		p, err := parse[addressConversationParams](params)
		if err != nil {
			return nil, true, err
		}
		if method == "email.address_details" {
			out, err := c.emailAddressDetails(p.Address, p.ProfileID)
			return out, true, err
		}
		out, err := c.emailAddressTimeline(p)
		return out, true, err

	case "email.compose_options":
		p, err := parse[struct {
			Address   string `json:"address"`
			ProfileID string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		out, err := c.emailComposeOptions(p.Address, p.ProfileID)
		return out, true, err

	case "email.addresses":
		p, err := parse[struct {
			PersonID  int64  `json:"person_id"`
			ProfileID string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		person, err := c.people.Person(c.ctx, p.PersonID)
		if err != nil || person == nil {
			return []emailAddress{}, true, err
		}
		out, err := c.scopedPersonEmailAddresses(c.ctx, person, p.ProfileID)
		return out, true, err

	case "email.remote_images":
		// Validate the entire selection before changing the one sender's preference.
		p, err := parse[struct {
			ItemID           int64   `json:"item_id"`
			ItemIDs          []int64 `json:"item_ids"`
			SenderIdentityID int64   `json:"sender_identity_id"`
			Always           bool    `json:"always"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		ids := p.ItemIDs
		if p.ItemID != 0 {
			ids = append(ids, p.ItemID)
		}
		var sender *store.Identity
		for _, id := range ids {
			it, err := c.Store.GetItem(c.ctx, id)
			if err != nil {
				return nil, true, err
			}
			if it == nil || it.Kind != "email" {
				return nil, true, errors.New("select emails from one verified sender")
			}
			payload, err := gmail.DecodePayload(it.Payload)
			if err != nil {
				return nil, true, errors.New("select emails from one verified sender")
			}
			candidate, err := c.remoteImageSender(it, payload)
			if err != nil {
				return nil, true, err
			}
			if candidate == nil || (sender != nil && candidate.ID != sender.ID) ||
				(p.SenderIdentityID != 0 && candidate.ID != p.SenderIdentityID) {
				return nil, true, errors.New("select emails from one verified sender")
			}
			sender = candidate
		}
		if sender == nil {
			return nil, true, errors.New("select emails from one verified sender")
		}
		value := ""
		if p.Always {
			value = "1"
		}
		if err = c.Store.SetMeta(c.ctx, remoteImagesMetaKey(sender.Network, sender.NativeID), value); err != nil {
			return nil, true, err
		}
		if p.Always {
			c.kickTrackingPictures()
		}
		return map[string]any{"always_remote": p.Always, "approved": len(ids)}, true, nil

	case "email.remote_images_once":
		// "Load once" (email.md, Rendering), sent only on the user's tap: the view loads the remote
		// images itself; the core remembers each email, so its product pictures may be fetched for
		// its order's chat (shopping.md "Chat pictures"). Nothing else changes.
		p, err := parse[struct {
			ItemIDs []int64 `json:"item_ids"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		marked := 0
		for _, id := range p.ItemIDs {
			it, err := c.Store.GetItem(c.ctx, id)
			if err != nil {
				return nil, true, err
			}
			if it == nil || it.Kind != "email" || it.NativeID == "" {
				continue
			}
			if err = c.Store.SetMeta(c.ctx, remoteImagesOnceKey(it.NativeID), "1"); err != nil {
				return nil, true, err
			}
			marked++
		}
		if marked > 0 {
			c.kickTrackingPictures()
		}
		return map[string]any{"marked": marked}, true, nil

	case "email.remote_images_person":
		// The contact profile's "Remote images: always load" and its Revoke (email.md, Rendering).
		p, err := parse[struct {
			PersonID int64 `json:"person_id"`
			Revoke   bool  `json:"revoke"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		refs, err := c.personIdentityRefs(p.PersonID)
		if err != nil {
			return nil, true, err
		}
		always := false
		for _, r := range refs {
			key := remoteImagesMetaKey(r[0], r[1])
			v, err := c.Store.Meta(c.ctx, key)
			if err != nil {
				return nil, true, err
			}
			if v == "" {
				continue
			}
			if p.Revoke {
				if err = c.Store.SetMeta(c.ctx, key, ""); err != nil {
					return nil, true, err
				}
			} else {
				always = true
			}
		}
		if p.Revoke {
			// Approvals from before per-person approvals were per account and sender address.
			for _, r := range refs {
				if r[0] != gmail.Network {
					continue
				}
				for _, acc := range c.connectedGmail() {
					_ = c.Store.SetSourceState(c.ctx, acc.ID, remoteImagesKey(r[1]), "")
				}
			}
		}
		return map[string]any{"always_remote": always}, true, nil

	case "email.display":
		p, err := parse[struct {
			ItemID    int64  `json:"item_id"`
			ProfileID string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		display, err := c.emailDisplayFor(p.ItemID, p.ProfileID)
		return display, true, err

	case "email.thread_participants":
		p, err := parse[struct {
			ConversationID int64  `json:"conversation_id"`
			ProfileID      string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		result, err := c.emailThreadParticipants(c.ctx, p.ConversationID, p.ProfileID)
		return result, true, err

	case "email.report.options", "email.report.apply", "email.report.not_spam":
		result, err := c.handleEmailReport(method, params)
		return result, true, err

	case "email.action":
		// Sent only on the user's tap (email.md, Actions).
		p, err := parse[struct {
			ConversationID int64  `json:"conversation_id"`
			ItemID         int64  `json:"item_id"`
			Action         string `json:"action"`
			Label          string `json:"label"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		convID := p.ConversationID
		if p.ItemID != 0 {
			it, err := c.Store.GetItem(c.ctx, p.ItemID)
			if err != nil {
				return nil, true, err
			} else if it == nil {
				return nil, true, errors.New("no such email")
			}
			convID = it.ConversationID
		}
		conv, err := c.Store.GetConversation(c.ctx, convID)
		if err != nil {
			return nil, true, err
		}
		acc := c.gmailAccount(conv)
		if acc == nil {
			return nil, true, errors.New("this is not a connected email thread")
		}
		if err = acc.Action(c.ctx, convID, p.ItemID, p.Action, p.Label); err != nil {
			return nil, true, err
		}
		if p.Action == gmail.ActionUnread {
			res, err := c.unreadView(convID)
			return res, true, err
		}
		return map[string]any{"ok": true}, true, nil

	case "email.labels":
		p, err := parse[struct {
			AccountID      string `json:"account_id"`
			ConversationID int64  `json:"conversation_id"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		accountID := p.AccountID
		if accountID == "" && p.ConversationID != 0 {
			if conv, err := c.Store.GetConversation(c.ctx, p.ConversationID); err == nil && conv != nil {
				accountID = conv.AccountID
			}
		}
		c.mu.Lock()
		h := c.gmail[accountID]
		c.mu.Unlock()
		if h == nil {
			return nil, true, errors.New("no such email account")
		}
		return map[string]any{"labels": h.acc.Labels(), "actions": h.acc.Actions()}, true, nil
	}
	return nil, false, nil
}

func (c *Core) gmailByID(accountID string) *gmail.Account {
	c.mu.Lock()
	defer c.mu.Unlock()
	if h := c.gmail[accountID]; h != nil {
		return h.acc
	}
	return nil
}

// emailAccountInfo identifies a sender available to Compose.
type emailAccountInfo struct {
	ID      string `json:"id"`
	Address string `json:"address"`
}

// emailAccounts lists accounts by provider, each in the order added.
func (c *Core) emailAccounts() ([]*store.Account, error) {
	var out []*store.Account
	for _, n := range []string{gmail.Network, outlook.Network, gmail.IMAPNetwork, gmail.POP3Network} {
		accounts, err := c.Store.ListAccountsByNetwork(c.ctx, n)
		if err != nil {
			return nil, err
		}
		out = append(out, accounts...)
	}
	return out, nil
}

// connectedGmail lists running send-capable email accounts, in provider and creation order.
func (c *Core) connectedGmail() []emailAccountInfo {
	accounts, err := c.emailAccounts()
	if err != nil {
		return nil
	}
	out := []emailAccountInfo{}
	for _, a := range accounts {
		if running := c.gmailByID(a.ID); running != nil && running.CanSend() {
			out = append(out, emailAccountInfo{ID: a.ID, Address: a.LoginID})
		}
	}
	return out
}

// defaultEmailAccount picks the sending account for an address (email.md, Sending account): the one
// the user last sent to it from, else the primary account.
func (c *Core) defaultEmailAccount(address string) string {
	return c.defaultEmailAccountFrom(address, c.connectedGmail())
}

func (c *Core) defaultEmailAccountFrom(address string, connected []emailAccountInfo) string {
	if len(connected) == 0 {
		return ""
	}
	args := []any{people.NormalizeEmail(address)}
	for _, a := range connected {
		args = append(args, a.ID)
	}
	var id string
	err := c.reads.DB.QueryRowContext(c.ctx, `
		SELECT it.account_id FROM most_item it
		JOIN most_item_identity ii ON ii.item_id = it.id AND ii.role IN ('to', 'cc')
		JOIN most_identity_key k ON k.identity_id = ii.identity_id AND k.type = 'email'
		WHERE it.kind = 'email' AND it.from_me = 1 AND k.value = ?
		AND it.account_id IN (?`+strings.Repeat(",?", len(connected)-1)+`)
		ORDER BY it.ts DESC, it.id DESC LIMIT 1`, args...).Scan(&id)
	if err == nil {
		return id
	}
	return connected[0].ID
}

// emailAddress is one address of a person with the account a new email to it goes from by default.
type emailAddress struct {
	Address          string             `json:"address"`
	DefaultAccountID string             `json:"default_account_id"`
	DefaultAccount   string             `json:"default_account"`
	Accounts         []emailAccountInfo `json:"accounts"`
}

func remoteImagesMetaKey(network, nativeID string) string {
	return "remote_images:" + network + "/" + nativeID
}

// personIdentityRefs lists the network and native ID of each identity in a contact.
func (c *Core) personIdentityRefs(personID int64) ([][2]string, error) {
	rows, err := c.Store.DB.QueryContext(c.ctx, `SELECT i.network, i.native_id
		FROM most_person_identity pi JOIN most_identity i ON i.id = pi.identity_id WHERE pi.person_id = ?`, personID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][2]string
	for rows.Next() {
		var r [2]string
		if err = rows.Scan(&r[0], &r[1]); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// remoteImageSender verifies a stored sender against the message's exact From address and source.
func (c *Core) remoteImageSender(it *store.Item, payload *gmail.Payload) (*store.Identity, error) {
	address := people.NormalizeEmail(payload.From.Addr)
	if it.SenderIdentityID == nil || address == "" || people.IsGitHubSystemAddress(address) {
		return nil, nil
	}
	sender, err := c.Store.GetIdentity(c.ctx, *it.SenderIdentityID)
	if err != nil || sender == nil {
		return nil, err
	}
	if !isEmailNetwork(sender.Network) || people.NormalizeEmail(sender.NativeID) != address {
		return nil, nil
	}
	account, err := c.Store.GetAccount(c.ctx, it.AccountID)
	if err != nil || account == nil || account.Network != sender.Network {
		return nil, err
	}
	return sender, nil
}

// remoteImagesApproved honors the exact sender's approval, including legacy per-account approvals.
func (c *Core) remoteImagesApproved(it *store.Item, sender *store.Identity) (bool, error) {
	if sender == nil {
		return false, nil
	}
	value, err := c.Store.Meta(c.ctx, remoteImagesMetaKey(sender.Network, sender.NativeID))
	if err != nil || value != "" {
		return value != "", err
	}
	legacy, err := c.Store.SourceState(c.ctx, it.AccountID, remoteImagesKey(sender.NativeID))
	return legacy != "", err
}

func remoteImagesKey(sender string) string {
	return "remote_images/" + people.NormalizeEmail(sender)
}

// wakeGmail checks every Gmail connection after the device woke (email.md, Waking).
func (c *Core) wakeGmail(ctx context.Context) (checked, reset int) {
	c.mu.Lock()
	accs := make([]*gmail.Account, 0, len(c.gmail))
	for _, h := range c.gmail {
		accs = append(accs, h.acc)
	}
	c.mu.Unlock()
	var wg sync.WaitGroup
	var mu sync.Mutex
	for _, a := range accs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ch, rs := a.Wake(ctx)
			mu.Lock()
			if ch {
				checked++
			}
			if rs {
				reset++
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	return checked, reset
}

// ConversationRemoved tells the UI a conversation is gone (an email thread whose messages were all
// deleted).
func (s *sink) ConversationRemoved(ctx context.Context, conversationID int64) {
	c := s.core()
	c.publish(map[string]any{"type": "conversation.removed", "conversation_id": conversationID})
	c.publishHubChanged()
}

// Attachment limits (email.md, Attachments).
const (
	attachmentLimit = 50 << 20
	previewLimit    = 10 << 20
)

type emailAttachmentRequest struct {
	ItemID      int64  `json:"item_id"`
	Part        string `json:"part"`
	Preview     bool   `json:"preview"`
	StageCache  bool   `json:"stage_cache"`
	CacheHitKey string `json:"cache_hit_key"`
}

// attachmentInfo is one attachment of an email for the app's cards.
type attachmentInfo struct {
	gmail.AttachmentPart
	// Cached means the bytes can be extracted from the verified retained raw MIME.
	Cached   bool   `json:"cached"`
	Deferred bool   `json:"deferred,omitempty"`
	WireSize int64  `json:"wire_size,omitempty"`
	CacheKey string `json:"cache_key,omitempty"`
	// Path is an existing retained file or, with Staged, a handoff the app may adopt.
	Path   string `json:"path,omitempty"`
	Staged bool   `json:"staged,omitempty"`
}

func (c *Core) emailItem(itemID int64) (*store.Item, *gmail.Payload, error) {
	it, err := c.Store.GetItem(c.ctx, itemID)
	if err != nil {
		return nil, nil, err
	} else if it == nil || it.Kind != "email" {
		return nil, nil, errors.New("no such email")
	}
	p, err := gmail.DecodePayload(it.Payload)
	return it, p, err
}

func (c *Core) cachedRaw(it *store.Item) []byte {
	if it.BlobRef == "" {
		return nil
	}
	path, err := c.blobs.PathFor(c.blobs.URI(it.BlobRef))
	if err != nil {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return raw
}

func (c *Core) verifiedAttachmentRaw(it *store.Item, p *gmail.Payload) []byte {
	// Compact render MIME does not preserve the attachment part numbers or their bytes.
	if p.CompactMIME {
		return nil
	}
	raw := c.cachedRaw(it)
	if raw == nil {
		return nil
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != it.BlobRef {
		return nil
	}
	return raw
}

func attachmentCacheKey(fields ...string) string {
	identity, _ := json.Marshal(fields)
	sum := sha256.Sum256(identity)
	return hex.EncodeToString(sum[:])
}

func deferredAttachmentCacheKey(it *store.Item, source *gmail.AttachmentSource, part string) string {
	if it.AccountID == "" || it.NativeID == "" || source == nil || source.Mailbox == "" ||
		len(source.Mailbox) > 1024 || strings.ContainsAny(source.Mailbox, "\r\n\x00") ||
		source.UID == 0 || source.UIDValidity == 0 || !validAttachmentPart(part) {
		return ""
	}
	return attachmentCacheKey("imap-v1", it.AccountID, it.NativeID, source.Mailbox,
		strconv.FormatUint(uint64(source.UIDValidity), 10), strconv.FormatUint(uint64(source.UID), 10), part)
}

func validAttachmentPart(part string) bool {
	if len(part) > 120 {
		return false
	}
	for _, token := range strings.Split(part, ".") {
		n, err := strconv.ParseUint(token, 10, 31)
		if err != nil || n == 0 || strconv.FormatUint(n, 10) != token {
			return false
		}
	}
	return true
}

func (c *Core) emailAttachmentList(it *store.Item, p *gmail.Payload, raw []byte) []attachmentInfo {
	out := make([]attachmentInfo, 0, len(p.Attachments))
	if raw != nil {
		parsed, _ := gmail.Parse(raw)
		html := ""
		if parsed != nil {
			html = parsed.HTML
		}
		for _, a := range gmail.ListAttachments(raw, html) {
			out = append(out, attachmentInfo{AttachmentPart: a, Cached: true})
		}
	} else {
		for _, a := range p.Attachments {
			if !validAttachmentPart(a.Part) {
				continue
			}
			out = append(out, attachmentInfo{
				AttachmentPart: gmail.AttachmentPart{Part: a.Part, Name: a.Name, Type: a.Type, Size: a.Size, ContentID: a.ContentID},
				Deferred:       a.Deferred, WireSize: a.WireSize,
			})
		}
	}
	for i := range out {
		a := &out[i]
		if path := c.attachmentPath(it.ID, a.AttachmentPart); fileExists(path) {
			a.Path = path
		} else if a.Cached && !p.Truncated {
			a.CacheKey = attachmentCacheKey("mime-v1", it.AccountID, it.NativeID, it.BlobRef, a.Part)
		} else if a.Deferred && p.CompactMIME {
			a.CacheKey = deferredAttachmentCacheKey(it, p.AttachmentSource, a.Part)
		}
	}
	return out
}

func (c *Core) emailAttachments(itemID int64) ([]attachmentInfo, error) {
	it, p, err := c.emailItem(itemID)
	if err != nil {
		return nil, err
	}
	return c.emailAttachmentList(it, p, c.verifiedAttachmentRaw(it, p)), nil
}

func fileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

// attachmentPath is where an attachment is saved: under the blob directory, which the app's
// FileProvider shares with viewers, named after the attachment so viewers show its name.
func (c *Core) attachmentPath(itemID int64, a gmail.AttachmentPart) string {
	name := safeFileName(a.Name)
	if name == "" {
		name = "attachment" + extensionFor(a.Type)
	}
	return filepath.Join(c.cfg.DataDir, "blobs", "files", strconv.FormatInt(itemID, 10), strings.ReplaceAll(a.Part, ".", "_"), name)
}

func safeFileName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`/:*?"<>|`, r) {
			return '_'
		}
		return r
	}, name)
	if name == "." || name == ".." || name == "/" {
		return ""
	}
	if len(name) > 120 {
		ext := filepath.Ext(name)
		if len(ext) >= 120 {
			ext = ""
		}
		name = name[:120-len(ext)] + ext
	}
	return strings.TrimSpace(name)
}

func extensionFor(mimeType string) string {
	if exts, _ := mime.ExtensionsByType(mimeType); len(exts) > 0 {
		return exts[0]
	}
	return ""
}

// progressWriter publishes download progress as events, at most every 256 KiB.
type progressWriter struct {
	w            io.Writer
	c            *Core
	itemID       int64
	part         string
	total, done  int64
	lastReported int64
	report       bool
}

func (pw *progressWriter) Write(b []byte) (int, error) {
	n, err := pw.w.Write(b)
	pw.done += int64(n)
	if pw.report && pw.done-pw.lastReported >= 256<<10 {
		pw.lastReported = pw.done
		pw.c.publish(map[string]any{"type": "email.attachment.progress", "item_id": pw.itemID, "part": pw.part, "bytes": pw.done, "total": pw.total})
	}
	return n, err
}

func (c *Core) emailAttachment(req emailAttachmentRequest) (*attachmentInfo, error) {
	itemID, part := req.ItemID, req.Part
	if !validAttachmentPart(part) {
		return nil, errors.New("no such attachment")
	}
	it, p, err := c.emailItem(itemID)
	if err != nil {
		return nil, err
	}
	raw := c.verifiedAttachmentRaw(it, p)
	list := c.emailAttachmentList(it, p, raw)
	var att *attachmentInfo
	for i := range list {
		if list[i].Part == part {
			att = &list[i]
			break
		}
	}
	if att == nil {
		return nil, errors.New("no such attachment")
	}
	if att.Path != "" || att.CacheKey != "" && att.CacheKey == req.CacheHitKey {
		return att, nil
	}
	limit := int64(attachmentLimit)
	if req.Preview {
		if !att.Cached {
			return nil, errors.New("not cached: a preview never downloads")
		}
		limit = previewLimit
	}
	if att.Size > limit {
		return nil, gmail.ErrTooLarge
	}
	path := c.attachmentPath(itemID, att.AttachmentPart)
	directory, pattern := filepath.Dir(path), ".part-*"
	staged := req.StageCache && att.CacheKey != ""
	if staged {
		directory = filepath.Join(c.cfg.DataDir, "email-attachment-stage")
		pattern = "part-" + att.CacheKey + "-*.tmp"
	}
	if err = os.MkdirAll(directory, 0o700); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(directory, pattern)
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(tmp.Name())
		}
	}()
	pw := &progressWriter{w: tmp, c: c, itemID: itemID, part: part, total: att.Size, report: !req.Preview}
	if pw.report {
		c.publish(map[string]any{"type": "email.attachment.progress", "item_id": itemID, "part": part, "bytes": 0, "total": att.Size})
	}
	if att.Cached {
		err = gmail.ExtractPart(raw, part, pw, limit)
	} else if acc := c.gmailByID(it.AccountID); acc != nil {
		err = acc.FetchStoredPart(c.ctx, p, part, pw, limit)
	} else {
		err = errors.New("the source account of this attachment isn’t connected")
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, err
	}
	if staged {
		path = tmp.Name()
		keep = true
	} else if err = os.Rename(tmp.Name(), path); err != nil {
		return nil, err
	}
	att.Path = path
	att.Size = pw.done
	att.Staged = staged
	if pw.report {
		c.publish(map[string]any{"type": "email.attachment.progress", "item_id": itemID, "part": part, "bytes": pw.done, "total": pw.done, "done": true})
	}
	return att, nil
}

// mailPollMax is the longest a server without IMAP IDLE waits between checks, so mail is never
// more than 5 minutes late (email.md "Receiving").
const mailPollMax = 5 * time.Minute

// mailPollInterval is the wait between checks of a server without IMAP IDLE: every minute while the
// app is open or the screen is on, or while the wake policy keeps 60 s (Instant, charging); otherwise
// the policy's connection interval, or 5 minutes when no connection needs one, at most 5 minutes.
func (c *Core) mailPollInterval() time.Duration {
	if c.appVisible() {
		return gmail.DefaultPollInterval
	}
	if d := c.lastDeviceState(); d == nil || d.ScreenOn {
		return gmail.DefaultPollInterval
	}
	d := c.wakeDecision()
	switch {
	case !d.Stretched: // Instant or charging keep 60 s
		return gmail.DefaultPollInterval
	case d.ConnectionSec == 0: // no chat connection to follow: the longest allowed wait
		return mailPollMax
	}
	return min(mailPollMax, max(gmail.DefaultPollInterval, d.Connection()))
}
