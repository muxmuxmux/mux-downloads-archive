//go:build goolm

package matrix

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/status"
	"maunium.net/go/mautrix/id"
)

// Login step and field IDs.
const (
	LoginStepIDPassword   = "io.most.matrix.password"
	LoginStepIDServer     = "io.most.matrix.server"
	LoginStepIDSSO        = "io.most.matrix.sso"
	LoginStepIDRecovery   = "io.most.matrix.recovery"
	LoginStepIDDone       = "io.most.matrix.complete"
	FieldHomeserver       = "homeserver"
	FieldUsername         = "username"
	FieldPassword         = "password"
	FieldLoginToken       = "login_token"
	FieldRecoveryKey      = "recovery_key"
	ssoMarker             = "io.most.sso"
	loginTokenSpecialName = "io.most.matrix.login_token"
)

// SSOExtractJS reads the loginToken the homeserver adds to the SSO redirect, on the server's own
// versions page the redirect lands on (matrix.md "Login"). It does nothing on other pages.
const SSOExtractJS = `
new Promise(resolve => {
	try {
		const q = new URLSearchParams(window.location.search || "")
		const token = q.get("loginToken")
		if (q.get("` + ssoMarker + `") === "1" && token) {
			resolve({ login_token: token })
		}
	} catch (e) {
		// Not the redirect page.
	}
})
`

func (mc *MatrixConnector) GetLoginFlows() []bridgev2.LoginFlow {
	return []bridgev2.LoginFlow{{
		ID:          LoginFlowIDPassword,
		Name:        "Password",
		Description: "Sign in with your Matrix username or email and password",
	}, {
		ID:          LoginFlowIDSSO,
		Name:        "Single sign-on",
		Description: "Sign in on your homeserver's own page in the web view",
	}}
}

func (mc *MatrixConnector) CreateLogin(ctx context.Context, user *bridgev2.User, flowID string) (bridgev2.LoginProcess, error) {
	switch flowID {
	case LoginFlowIDPassword, LoginFlowIDSSO:
		return &matrixLogin{mc: mc, user: user, flow: flowID}, nil
	}
	return nil, bridgev2.ErrInvalidLoginFlowID
}

// matrixLogin is both flows: the password step, or the server step and the SSO cookie step, then
// the optional recovery key step.
type matrixLogin struct {
	mc   *MatrixConnector
	user *bridgev2.User
	flow string

	homeserver string
	done       *bridgev2.UserLogin
}

var (
	_ bridgev2.LoginProcessUserInput = (*matrixLogin)(nil)
	_ bridgev2.LoginProcessCookies   = (*matrixLogin)(nil)
)

func serverField() bridgev2.LoginInputDataField {
	return bridgev2.LoginInputDataField{
		Type: bridgev2.LoginInputFieldTypeDomain, ID: FieldHomeserver, Name: "Homeserver",
		Description:  "Your Matrix server, such as matrix.org. Not needed when you type a full Matrix ID.",
		DefaultValue: DefaultServer, Optional: true,
	}
}

func (ml *matrixLogin) Start(ctx context.Context) (*bridgev2.LoginStep, error) {
	if ml.flow == LoginFlowIDSSO {
		return &bridgev2.LoginStep{
			Type: bridgev2.LoginStepTypeUserInput, StepID: LoginStepIDServer,
			Instructions:    "Which Matrix server do you sign in to?",
			UserInputParams: &bridgev2.LoginUserInputParams{Fields: []bridgev2.LoginInputDataField{serverField()}},
		}, nil
	}
	return &bridgev2.LoginStep{
		Type: bridgev2.LoginStepTypeUserInput, StepID: LoginStepIDPassword,
		Instructions: "Sign in to your Matrix account. An email or phone number signs in on the homeserver above. " +
			"mux sends the password to your homeserver once and never stores it.",
		UserInputParams: &bridgev2.LoginUserInputParams{Fields: []bridgev2.LoginInputDataField{
			serverField(),
			{Type: bridgev2.LoginInputFieldTypeUsername, ID: FieldUsername, Name: "Username or email", Description: usernameHint},
			{Type: bridgev2.LoginInputFieldTypePassword, ID: FieldPassword, Name: "Password"},
		}},
	}, nil
}

func (ml *matrixLogin) Cancel() {}

func (ml *matrixLogin) SubmitUserInput(ctx context.Context, input map[string]string) (*bridgev2.LoginStep, error) {
	if ml.done != nil {
		return ml.submitRecovery(ctx, input[FieldRecoveryKey])
	}
	if ml.flow == LoginFlowIDSSO {
		return ml.startSSO(ctx, input[FieldHomeserver])
	}
	username := strings.TrimSpace(input[FieldUsername])
	if username == "" || input[FieldPassword] == "" {
		return nil, errors.New("enter your username or email, and your password")
	}
	ident, medium := loginIdentifier(username)
	hs, err := ml.mc.resolveHomeserver(ctx, input[FieldHomeserver], username)
	if err != nil {
		return nil, err
	}
	device := ml.existingDevice(guessUserID(username, hs, input[FieldHomeserver]))
	if medium != "" {
		// An email or phone number names its account only after signing in.
		device = ml.deviceOnServer(hs)
	}
	cli, err := ml.mc.newMatrixClient(hs, "", "")
	if err != nil {
		return nil, err
	}
	if err = requireFlow(ctx, cli, mautrix.AuthTypePassword, "This server doesn't offer password sign-in; use Single sign-on"); err != nil {
		return nil, err
	}
	resp, err := cli.Login(ctx, &mautrix.ReqLogin{
		Type:                     mautrix.AuthTypePassword,
		Identifier:               ident,
		Password:                 input[FieldPassword],
		DeviceID:                 device,
		InitialDeviceDisplayName: ml.mc.deviceDisplayName(),
	})
	if err != nil {
		return nil, passwordLoginError(err, medium, serverLabel(input[FieldHomeserver], hs))
	}
	return ml.finish(ctx, hs, resp)
}

// usernameHint is the username field's hint (matrix.md "Login").
const usernameHint = "Your username (alice), Matrix ID (@alice:example.org), or the email or phone number on your account. " +
	"Forgot your username? Sign in with your email, or find it in Element under Settings → Account."

var (
	emailPattern = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
	phonePattern = regexp.MustCompile(`^\+[0-9][0-9 ().-]*$`)
)

// loginIdentifier is the identifier of a password login (matrix.md "Login"): an email address or an
// international phone number as a third-party identifier, anything else as a username or Matrix ID.
// medium names the third-party kind for errors ("email", "phone number"), or is empty.
func loginIdentifier(typed string) (ident mautrix.UserIdentifier, medium string) {
	switch {
	case emailPattern.MatchString(typed):
		return mautrix.UserIdentifier{Type: mautrix.IdentifierTypeThirdParty, Medium: "email", Address: typed}, "email"
	case phonePattern.MatchString(typed):
		digits := strings.Map(func(r rune) rune {
			if r >= '0' && r <= '9' {
				return r
			}
			return -1
		}, typed)
		if len(digits) >= 7 && len(digits) <= 15 {
			return mautrix.UserIdentifier{Type: mautrix.IdentifierTypeThirdParty, Medium: "msisdn", Address: digits}, "phone number"
		}
	}
	return mautrix.UserIdentifier{Type: mautrix.IdentifierTypeUser, User: typed}, ""
}

// passwordLoginError says why the homeserver refused a password login, naming the server an email or
// phone number was tried on.
func passwordLoginError(err error, medium, server string) error {
	if errors.Is(err, mautrix.MForbidden) {
		if medium == "" {
			return errors.New("wrong username or password")
		}
		return fmt.Errorf("wrong %s or password, or the %s isn't linked to an account on %s", medium, medium, server)
	}
	var he mautrix.HTTPError
	if medium != "" && errors.As(err, &he) && he.Response != nil && he.Response.StatusCode >= 400 && he.Response.StatusCode < 500 &&
		!errors.Is(err, mautrix.MLimitExceeded) {
		article := "a"
		if medium == "email" {
			article = "an"
		}
		return fmt.Errorf("%s doesn't accept sign-in with %s %s; use your username (Element shows it under Settings → Account)", server, article, medium)
	}
	return fmt.Errorf("couldn't sign in: %w", err)
}

// serverLabel names the homeserver in messages: the server as typed, else the client API's host.
func serverLabel(typed, hs string) string {
	name := strings.TrimRight(strings.TrimSpace(typed), "/")
	if strings.Contains(name, "://") {
		name = ""
	}
	if name == "" {
		if u, err := url.Parse(hs); err == nil && u.Host != "" {
			name = u.Host
		}
	}
	if name == "" {
		name = DefaultServer
	}
	return name
}

// startSSO resolves the server and opens its SSO page in the web view.
func (ml *matrixLogin) startSSO(ctx context.Context, server string) (*bridgev2.LoginStep, error) {
	hs, err := ml.mc.resolveHomeserver(ctx, server, "")
	if err != nil {
		return nil, err
	}
	cli, err := ml.mc.newMatrixClient(hs, "", "")
	if err != nil {
		return nil, err
	}
	if err = requireFlow(ctx, cli, mautrix.AuthTypeSSO, "This server doesn't offer single sign-on; use Password"); err != nil {
		return nil, err
	}
	ml.homeserver = hs
	return &bridgev2.LoginStep{
		Type: bridgev2.LoginStepTypeCookies, StepID: LoginStepIDSSO,
		Instructions: "Sign in on your homeserver's page. mux continues once the server sends you back.",
		CookiesParams: &bridgev2.LoginCookiesParams{
			URL: SSORedirectURL(hs),
			Fields: []bridgev2.LoginCookieField{{
				ID: FieldLoginToken, Required: true,
				Sources: []bridgev2.LoginCookieFieldSource{{Type: bridgev2.LoginCookieTypeSpecial, Name: loginTokenSpecialName}},
			}},
			ExtractJS:         SSOExtractJS,
			WaitForURLPattern: `[?&]loginToken=`,
		},
	}, nil
}

// SSORedirectURL is the server's SSO page, sending the user back to the server's own versions
// address with a marker.
func SSORedirectURL(hs string) string {
	back := strings.TrimRight(hs, "/") + "/_matrix/client/versions?" + ssoMarker + "=1"
	return strings.TrimRight(hs, "/") + "/_matrix/client/v3/login/sso/redirect?redirectUrl=" + url.QueryEscape(back)
}

func (ml *matrixLogin) SubmitCookies(ctx context.Context, cookies map[string]string) (*bridgev2.LoginStep, error) {
	token := strings.TrimSpace(cookies[FieldLoginToken])
	if token == "" || ml.homeserver == "" {
		return nil, errors.New("the homeserver didn't send a login token; sign in on the page first")
	}
	cli, err := ml.mc.newMatrixClient(ml.homeserver, "", "")
	if err != nil {
		return nil, err
	}
	resp, err := cli.Login(ctx, &mautrix.ReqLogin{
		Type: mautrix.AuthTypeToken, Token: token, InitialDeviceDisplayName: ml.mc.deviceDisplayName(),
		DeviceID: ml.deviceOnServer(ml.homeserver),
	})
	if err != nil {
		return nil, fmt.Errorf("couldn't sign in with the server's token: %w", err)
	}
	return ml.finish(ctx, ml.homeserver, resp)
}

// finish saves the login, connects it and offers the recovery key step when the account has secure
// backup.
func (ml *matrixLogin) finish(ctx context.Context, hs string, resp *mautrix.RespLogin) (*bridgev2.LoginStep, error) {
	if resp.WellKnown != nil && resp.WellKnown.Homeserver.BaseURL != "" {
		if u, err := url.Parse(resp.WellKnown.Homeserver.BaseURL); err == nil && (u.Scheme == "https" || ml.mc.AllowHTTP) {
			hs = strings.TrimRight(resp.WellKnown.Homeserver.BaseURL, "/")
		}
	}
	meta := &UserLoginMetadata{HomeserverURL: hs, AccessToken: resp.AccessToken, UserID: resp.UserID, DeviceID: resp.DeviceID}
	cli, err := ml.mc.newMatrixClient(hs, resp.UserID, resp.AccessToken)
	if err != nil {
		return nil, err
	}
	name := ""
	if p, err := cli.GetProfile(ctx, resp.UserID); err == nil {
		name = strings.TrimSpace(p.DisplayName)
	}
	loginID := LoginID(resp.UserID)
	if old, _ := ml.mc.br.GetExistingUserLoginByID(ctx, loginID); old != nil {
		if om, ok := old.Metadata.(*UserLoginMetadata); ok && om.DeviceID == resp.DeviceID {
			// The same device: keep its place in the sync and its verification.
			meta.NextBatch, meta.Direct = om.NextBatch, om.Direct
			meta.Verified, meta.BackupVersion, meta.BackupKeys = om.Verified, om.BackupVersion, om.BackupKeys
		}
		if old.Client != nil {
			old.Client.Disconnect()
		}
	}
	ul, err := ml.user.NewLogin(ctx, &database.UserLogin{
		ID:            loginID,
		RemoteName:    string(resp.UserID),
		RemoteProfile: status.RemoteProfile{Name: name, Username: string(resp.UserID)},
		Metadata:      meta,
	}, &bridgev2.NewLoginParams{DeleteOnConflict: true})
	if err != nil {
		return nil, fmt.Errorf("couldn't save the login: %w", err)
	}
	ml.done = ul
	mcli, _ := ul.Client.(*MatrixClient)
	if mcli != nil {
		if err = mcli.ensureCrypto(ctx); err != nil {
			ul.Log.Warn().Err(err).Msg("Encryption isn't set up yet; it is tried again when the account connects")
		}
	}
	go ul.Client.Connect(ul.Log.WithContext(context.Background()))
	if mcli != nil && !meta.Verified && mcli.HasSecretStorage(ctx) {
		return &bridgev2.LoginStep{
			Type: bridgev2.LoginStepTypeUserInput, StepID: LoginStepIDRecovery,
			Instructions: "Verify this device with your recovery key (Element calls it the Security Key) or security phrase, " +
				"so others trust it and older encrypted messages become readable. It is used once and never stored. " +
				"Leave it empty to do it later in the account's settings.",
			UserInputParams: &bridgev2.LoginUserInputParams{Fields: []bridgev2.LoginInputDataField{{
				Type: bridgev2.LoginInputFieldTypePassword, ID: FieldRecoveryKey, Name: "Recovery key or security phrase", Optional: true,
			}}},
		}, nil
	}
	return ml.complete("Signed in to Matrix as " + string(resp.UserID)), nil
}

func (ml *matrixLogin) submitRecovery(ctx context.Context, key string) (*bridgev2.LoginStep, error) {
	if strings.TrimSpace(key) == "" {
		return ml.complete("Signed in to Matrix as " + string(ml.done.ID) + ". You can verify this device later in the account's settings."), nil
	}
	mcli, ok := ml.done.Client.(*MatrixClient)
	if !ok {
		return nil, errors.New("the account isn't loaded")
	}
	res, err := mcli.VerifyRecoveryKey(ctx, key)
	if err != nil {
		return nil, err
	}
	msg := "Signed in and verified as " + string(ml.done.ID)
	if res.BackupKeys > 0 {
		msg += fmt.Sprintf("; restored %d keys from the backup", res.BackupKeys)
	}
	return ml.complete(msg), nil
}

func (ml *matrixLogin) complete(instructions string) *bridgev2.LoginStep {
	return &bridgev2.LoginStep{
		Type: bridgev2.LoginStepTypeComplete, StepID: LoginStepIDDone, Instructions: instructions,
		CompleteParams: &bridgev2.LoginCompleteParams{UserLoginID: ml.done.ID, UserLogin: ml.done},
	}
}

// existingDevice is the device of an earlier login of the same account, so logging in again keeps
// this device's ID and keys.
func (ml *matrixLogin) existingDevice(userID id.UserID) id.DeviceID {
	if userID == "" {
		return ""
	}
	for _, ul := range ml.user.GetUserLogins() {
		if m, ok := ul.Metadata.(*UserLoginMetadata); ok && m.UserID == userID && m.DeviceID != "" {
			return m.DeviceID
		}
	}
	return ""
}

// deviceOnServer is the device of the one earlier login on a homeserver, for an SSO login whose
// account is known only after it: logging in to that account again keeps its device. With several
// accounts on the server, a new device is added.
func (ml *matrixLogin) deviceOnServer(hs string) id.DeviceID {
	var found id.DeviceID
	for _, ul := range ml.user.GetUserLogins() {
		if m, ok := ul.Metadata.(*UserLoginMetadata); ok && strings.TrimRight(m.HomeserverURL, "/") == strings.TrimRight(hs, "/") && m.DeviceID != "" {
			if found != "" {
				return ""
			}
			found = m.DeviceID
		}
	}
	return found
}

// guessUserID is the Matrix ID a password login is for, when it can be told before signing in.
func guessUserID(username, hs, server string) id.UserID {
	if strings.HasPrefix(username, "@") && strings.Contains(username, ":") {
		return id.UserID(username)
	}
	name := strings.TrimSpace(server)
	if name == "" {
		name = DefaultServer
	}
	if strings.Contains(name, "://") {
		if u, err := url.Parse(name); err == nil {
			name = u.Host
		}
	}
	return id.NewUserID(strings.ToLower(username), name)
}

// requireFlow checks the server answers and offers a login type.
func requireFlow(ctx context.Context, cli *mautrix.Client, typ mautrix.AuthType, missing string) error {
	if _, err := cli.Versions(ctx); err != nil {
		var he mautrix.HTTPError
		if errors.As(err, &he) && he.IsStatus(http.StatusNotFound) {
			return fmt.Errorf("%s isn't a Matrix homeserver. Most accounts are on %s; Element shows yours under Settings → Help & About",
				cli.HomeserverURL.Host, DefaultServer)
		}
		return fmt.Errorf("couldn't reach the Matrix server at %s: %w", cli.HomeserverURL, err)
	}
	flows, err := cli.GetLoginFlows(ctx)
	if err != nil {
		return fmt.Errorf("couldn't read the server's sign-in methods: %w", err)
	}
	if !flows.HasFlow(typ) {
		return errors.New(missing)
	}
	return nil
}

// resolveHomeserver finds the client API address (matrix.md "Login"): a full address as typed, else
// the server name from the field or the Matrix ID, through its .well-known, else https://<name>.
func (mc *MatrixConnector) resolveHomeserver(ctx context.Context, server, username string) (string, error) {
	server = strings.TrimRight(strings.TrimSpace(server), "/")
	if strings.HasPrefix(username, "@") {
		if _, name, err := id.UserID(strings.TrimSpace(username)).Parse(); err == nil && name != "" &&
			(server == "" || server == DefaultServer) {
			server = name
		}
	}
	if server == "" {
		server = DefaultServer
	}
	if strings.Contains(server, "://") {
		u, err := url.Parse(server)
		if err != nil || u.Host == "" || (u.Scheme != "https" && !(u.Scheme == "http" && mc.AllowHTTP)) {
			return "", errors.New("the homeserver address must start with https://")
		}
		return server, nil
	}
	hc := &http.Client{Transport: mc.transport(), Timeout: 15 * time.Second}
	if wk, err := mautrix.DiscoverClientAPIWithClient(ctx, hc, server); err == nil && wk != nil && wk.Homeserver.BaseURL != "" {
		if u, err := url.Parse(wk.Homeserver.BaseURL); err == nil && u.Scheme == "https" && u.Host != "" {
			return strings.TrimRight(wk.Homeserver.BaseURL, "/"), nil
		}
	}
	return "https://" + server, nil
}

// deviceDisplayName names this device in the account's session list.
func (mc *MatrixConnector) deviceDisplayName() string {
	if n := strings.TrimSpace(mc.DeviceName); n != "" {
		return "mux (" + n + ")"
	}
	return "mux"
}
