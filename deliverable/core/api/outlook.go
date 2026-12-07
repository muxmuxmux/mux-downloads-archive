package api

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/people"
	"most/core/secrets"
	"most/core/sources"
	"most/core/sources/gmail"
	"most/core/sources/outlook"
	"most/core/store"
)

// Outlook (email.md, Outlook): the gmail source with its Outlook provider, signed in with OAuth
// through the user's own Entra app registration (outlook-setup.md). Refresh tokens live in the
// secret store, never in the database, the settings file or the log.

// testOutlook, when set by a test before New, points Outlook at fake servers: the identity
// platform (login), IMAP and SMTP.
var testOutlook struct {
	login, imap, smtp string
	plain             bool
}

const outlookClientKey = "outlook/oauth_client_id"

func outlookRefreshKey(accountID string) string { return accountID + "/refresh_token" }

func outlookLoginBase() string {
	if testOutlook.login != "" {
		return testOutlook.login
	}
	return outlook.LoginBase
}

// outlookOptions are an Outlook account's source options, with the servers of its tenant.
func (c *Core) outlookOptions(accountID, address, tenant string, auth gmail.Auth) gmail.Options {
	opts := gmail.Options{
		AccountID: accountID, Address: address, Auth: auth, Store: c.Store, Blobs: c.blobs, Sink: (*sink)(c),
		Log: c.log, Provider: gmail.OutlookProvider, IMAPAddr: outlook.IMAPAddr, SMTPAddr: outlook.SMTPAddr(tenant),
	}
	if testOutlook.imap != "" {
		opts.IMAPAddr, opts.SMTPAddr, opts.Plain = testOutlook.imap, testOutlook.smtp, testOutlook.plain
	}
	return opts
}

// outlookSource is the token source of a stored account; renewed refresh tokens replace the stored one.
func (c *Core) outlookSource(accountID, clientID, refresh string, current *outlook.Token) *outlook.Source {
	return outlook.NewSource(outlookLoginBase(), clientID, refresh, current, func(r string) error {
		return c.secrets.Put(outlookRefreshKey(accountID), r)
	})
}

// startOutlookAccounts starts every Outlook account found in the store.
func (c *Core) startOutlookAccounts() {
	accounts, err := c.Store.ListAccountsByNetwork(c.ctx, outlook.Network)
	if err != nil {
		c.log.Err(err).Msg("Failed to list Outlook accounts")
		return
	}
	for _, acc := range accounts {
		refresh, err := c.secrets.Get(outlookRefreshKey(acc.ID))
		clientID, _ := c.Store.SourceState(c.ctx, acc.ID, "client_id")
		if err != nil || clientID == "" {
			msg := "no saved Microsoft sign-in; log in again"
			if err != nil && !errors.Is(err, secrets.ErrNotFound) {
				msg = err.Error()
			}
			c.log.Warn().Str("account", acc.ID).Msg("Outlook account has no usable sign-in")
			(*sink)(c).AccountState(c.ctx, acc.ID, sources.StateBadCreds, msg)
			continue
		}
		tenant, _ := c.Store.SourceState(c.ctx, acc.ID, "tenant")
		auth := gmail.OAuth{Username: acc.LoginID, Tokens: c.outlookSource(acc.ID, clientID, refresh, nil)}
		c.startEmail(c.outlookOptions(acc.ID, acc.LoginID, tenant, auth))
	}
}

// outlookNetworkInfo is the Outlook entry of the accounts screen's network list (login-and-health.md).
func (c *Core) outlookNetworkInfo() *NetworkInfo {
	return &NetworkInfo{
		ID: outlook.Network, DisplayName: "Outlook", Running: true, State: "RUNNING",
		Flows: []LoginFlow{{
			ID: "oauth", Name: "Sign in with Microsoft",
			Description: "Uses IMAP and SMTP with OAuth, through a Microsoft Entra app you register yourself (outlook-setup.md).",
			Recommended: true, Reason: "Microsoft no longer accepts app passwords for IMAP",
		}},
	}
}

const outlookInstructions = `Outlook needs a Microsoft Entra app registration of your own; mux never creates one. Once, on entra.microsoft.com:
1. App registrations → New registration, name "mux".
2. Supported account types: any organizational directory and personal Microsoft accounts.
3. Redirect URI: Public client/native, ` + outlook.RedirectURI + `
4. API permissions → Microsoft Graph → Delegated: IMAP.AccessAsUser.All, SMTP.Send, offline_access.
5. Copy the Application (client) ID into the field below. No client secret is needed.
outlook-setup.md has every step, including the directory a personal account needs first.`

// outlookLogin is Outlook's sign-in as generic login steps (email.md, Outlook, Login): the address
// and client ID, then Microsoft's page in the webview.
type outlookLogin struct {
	c        *Core
	address  string
	clientID string
	pkce     outlook.PKCE
}

func (l *outlookLogin) inputStep(problem string) *bridgev2.LoginStep {
	ins := outlookInstructions
	if problem != "" {
		ins = "⚠ " + problem + "\n\n" + ins
	}
	saved, _ := l.c.secrets.Get(outlookClientKey)
	return &bridgev2.LoginStep{
		Type: bridgev2.LoginStepTypeUserInput, StepID: "most.outlook.client", Instructions: ins,
		UserInputParams: &bridgev2.LoginUserInputParams{Fields: []bridgev2.LoginInputDataField{
			{Type: bridgev2.LoginInputFieldTypeEmail, ID: "email", Name: "Outlook address", DefaultValue: l.address},
			{Type: bridgev2.LoginInputFieldTypeToken, ID: "client_id", Name: "Client ID", DefaultValue: saved,
				Description: "The Application (client) ID of your own app registration"},
		}},
	}
}

func (l *outlookLogin) Start(context.Context) (*bridgev2.LoginStep, error) {
	return l.inputStep(""), nil
}

func (l *outlookLogin) Cancel() {}

func (l *outlookLogin) SubmitUserInput(_ context.Context, input map[string]string) (*bridgev2.LoginStep, error) {
	l.address = people.NormalizeEmail(input["email"])
	id := strings.TrimSpace(input["client_id"])
	if l.address == "" {
		return l.inputStep("Enter your full Outlook address."), nil
	}
	if !outlook.ValidClientID(id) {
		return l.inputStep("The client ID is a GUID such as 00000000-0000-0000-0000-000000000000, from your app registration's Overview."), nil
	}
	if err := l.c.secrets.Put(outlookClientKey, id); err != nil {
		return nil, fmt.Errorf("save the client ID: %w", err)
	}
	l.clientID, l.pkce = id, outlook.NewPKCE()
	special := func(id string, required bool) bridgev2.LoginCookieField {
		return bridgev2.LoginCookieField{ID: id, Required: required,
			Sources: []bridgev2.LoginCookieFieldSource{{Type: bridgev2.LoginCookieTypeSpecial, Name: id}}}
	}
	return &bridgev2.LoginStep{
		Type: bridgev2.LoginStepTypeCookies, StepID: "most.outlook.signin",
		Instructions: "Sign in on Microsoft's page and accept access for your mux app. mux reads only the sign-in code Microsoft returns.",
		CookiesParams: &bridgev2.LoginCookiesParams{
			URL:       outlook.AuthorizeURL(outlookLoginBase(), id, l.address, l.pkce),
			Fields:    []bridgev2.LoginCookieField{special("code", true), special("state", false), special("error", false), special("error_description", false)},
			ExtractJS: outlook.ExtractJS, WaitForURLPattern: outlook.RedirectPattern, JSRequired: true,
		},
	}, nil
}

func (l *outlookLogin) SubmitCookies(ctx context.Context, input map[string]string) (*bridgev2.LoginStep, error) {
	c := l.c
	if e := input["error"]; e != "" {
		// The user declined, or the registration is set up differently from outlook-setup.md.
		c.log.Warn().Str("error", e).Msg("Microsoft sign-in returned an error")
		desc := input["error_description"]
		if i := strings.IndexAny(desc, "\r\n"); i >= 0 {
			desc = desc[:i]
		}
		return l.inputStep(fmt.Sprintf("Microsoft did not sign you in (%s). %s", e, desc)), nil
	}
	if l.pkce.State == "" || input["state"] != l.pkce.State {
		return l.inputStep("The sign-in did not come back from the page mux opened. Try again."), nil
	}
	tok, err := outlook.Redeem(ctx, outlookLoginBase(), l.clientID, input["code"], l.pkce.Verifier)
	l.pkce = outlook.PKCE{} // a code is redeemed once
	if err != nil {
		c.log.Warn().Err(err).Msg("Outlook sign-in code was not redeemed")
		return l.inputStep(err.Error()), nil
	}
	if tok.Refresh == "" {
		return l.inputStep("Microsoft gave no refresh token; check that the registration has the offline_access permission."), nil
	}
	if tok.Username != "" && people.MatchEmail(tok.Username) != people.MatchEmail(l.address) {
		// A different account was picked on Microsoft's page; its mailbox is the one signed in.
		c.log.Info().Msg("Outlook sign-in used another address than the one entered")
		if addr := people.NormalizeEmail(tok.Username); addr != "" {
			l.address = addr
		}
	}
	address := l.address
	accountID := outlook.AccountID(address)
	src := c.outlookSource(accountID, l.clientID, tok.Refresh, tok)
	auth := gmail.OAuth{Username: address, Tokens: src}
	opts := c.outlookOptions(accountID, address, tok.TenantID, auth)
	if err = gmail.Verify(opts); err != nil {
		if errors.Is(err, gmail.ErrBadCredentials) {
			return l.inputStep("Outlook did not accept the sign-in over IMAP. A work account may have IMAP turned off. " + err.Error()), nil
		}
		return l.inputStep(fmt.Sprintf("Could not reach Outlook (%v). Check the connection and try again.", err)), nil
	}
	if err = c.secrets.Put(outlookRefreshKey(accountID), tok.Refresh); err != nil {
		return nil, fmt.Errorf("save the sign-in: %w", err)
	}
	for k, v := range map[string]string{"auth": "oauth", "client_id": l.clientID, "tenant": tok.TenantID} {
		if err = c.Store.SetSourceState(c.ctx, accountID, k, v); err != nil {
			return nil, err
		}
	}
	if err = c.Store.UpsertAccount(c.ctx, &store.Account{
		ID: accountID, Kind: "email", Network: outlook.Network, LoginID: address, RemoteName: address,
	}); err != nil {
		return nil, err
	}
	c.publishAccount(accountID)
	c.startEmail(opts)
	c.log.Info().Str("account", accountID).Bool("work", tok.TenantID != "" && tok.TenantID != outlook.PersonalTenant).Msg("Outlook account added")
	return &bridgev2.LoginStep{
		Type: bridgev2.LoginStepTypeComplete, StepID: "most.outlook.complete",
		Instructions:   "Outlook is connected. Recent Inbox threads appear in the hub as they sync.",
		CompleteParams: &bridgev2.LoginCompleteParams{UserLoginID: networkid.UserLoginID(address)},
	}, nil
}
