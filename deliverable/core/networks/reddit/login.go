package reddit

import (
	"context"
	"errors"
	"fmt"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/status"
	"maunium.net/go/mautrix/id"
)

// Login step and field IDs.
const (
	LoginStepIDBrowser = "io.most.reddit.browser"
	LoginStepIDDone    = "io.most.reddit.complete"

	FieldSession   = "reddit_session"
	FieldLoid      = "loid"
	FieldChatToken = "chat_token"
)

// ChatTokenExtractJS reads the chat token from the <rs-app> element of Reddit's chat page once it
// is there. Every DOM access is null-safe, so it never fails on a page that is still loading, and
// it does nothing on other pages (the sign-in page included).
const ChatTokenExtractJS = `
new Promise(resolve => {
	const timer = window.setInterval(() => {
		try {
			const el = document?.querySelector?.("rs-app[token]")
			const raw = el?.getAttribute?.("token") || ""
			if (!raw) {
				return
			}
			let token = null
			try {
				token = JSON.parse(raw)?.token
			} catch (e) {
				token = null
			}
			if (typeof token === "string" && token.split(".").length === 3) {
				window.clearInterval(timer)
				resolve({ chat_token: raw })
			}
		} catch (e) {
			// A page still loading; try again on the next tick.
		}
	}, 1000)
})
`

// chatPagePattern matches Reddit's chat page, where the step is submitted.
const chatPagePattern = `^https://(www\.reddit\.com/chat|chat\.reddit\.com)`

func (rc *RedditConnector) GetLoginFlows() []bridgev2.LoginFlow {
	return []bridgev2.LoginFlow{{
		ID:          LoginFlowIDBrowser,
		Name:        "Browser",
		Description: "Sign in on Reddit's own page in the web view",
	}}
}

func (rc *RedditConnector) CreateLogin(ctx context.Context, user *bridgev2.User, flowID string) (bridgev2.LoginProcess, error) {
	if flowID != LoginFlowIDBrowser {
		return nil, bridgev2.ErrInvalidLoginFlowID
	}
	return &browserLogin{rc: rc, user: user}, nil
}

type browserLogin struct {
	rc   *RedditConnector
	user *bridgev2.User
}

var _ bridgev2.LoginProcessCookies = (*browserLogin)(nil)

func (bl *browserLogin) Start(ctx context.Context) (*bridgev2.LoginStep, error) {
	return &bridgev2.LoginStep{
		Type:         bridgev2.LoginStepTypeCookies,
		StepID:       LoginStepIDBrowser,
		Instructions: "Sign in to Reddit. The chat page opens once you are signed in.",
		CookiesParams: &bridgev2.LoginCookiesParams{
			URL:       bl.rc.WebURL + "/chat/",
			UserAgent: bl.rc.UserAgent,
			Fields: []bridgev2.LoginCookieField{{
				ID:       FieldSession,
				Required: true,
				Sources: []bridgev2.LoginCookieFieldSource{{
					Type: bridgev2.LoginCookieTypeCookie, Name: "reddit_session", CookieDomain: "www.reddit.com",
				}},
			}, {
				ID: FieldLoid,
				Sources: []bridgev2.LoginCookieFieldSource{{
					Type: bridgev2.LoginCookieTypeCookie, Name: "loid", CookieDomain: "www.reddit.com",
				}},
			}, {
				ID: FieldChatToken,
				Sources: []bridgev2.LoginCookieFieldSource{{
					Type: bridgev2.LoginCookieTypeSpecial, Name: "io.most.reddit.chat_token",
				}},
			}},
			ExtractJS:         ChatTokenExtractJS,
			WaitForURLPattern: chatPagePattern,
		},
	}, nil
}

func (bl *browserLogin) Cancel() {}

func (bl *browserLogin) SubmitCookies(ctx context.Context, cookies map[string]string) (*bridgev2.LoginStep, error) {
	if cookies[FieldSession] == "" {
		return nil, errors.New("Reddit's session cookie is missing; sign in on the page first")
	}
	jar := map[string]string{"reddit_session": cookies[FieldSession]}
	if cookies[FieldLoid] != "" {
		jar["loid"] = cookies[FieldLoid]
	}
	tok := tokenFromPage(cookies[FieldChatToken])
	if !tok.usable(time.Now()) {
		var err error
		if tok, err = bl.rc.mintToken(ctx, jar); err != nil {
			return nil, err
		}
	}
	existing := bl.existingDevice(ctx, tok)
	resp, err := bl.rc.matrixLogin(ctx, tok, existing)
	if err != nil {
		return nil, err
	}
	meta := &UserLoginMetadata{
		Cookies:      jar,
		AccessToken:  resp.AccessToken,
		TokenExpires: tok.Expires.UnixMilli(),
		UserID:       resp.UserID,
		DeviceID:     resp.DeviceID,
	}
	cli, err := bl.rc.newMatrixClient(resp.UserID, resp.AccessToken)
	if err != nil {
		return nil, err
	}
	meta.Username = usernameOf(ctx, cli, resp.UserID)
	loginID := networkid.UserLoginID(GhostID(resp.UserID))
	if old, _ := bl.rc.br.GetExistingUserLoginByID(ctx, loginID); old != nil {
		// Logging in to the same account again keeps its place in the sync.
		if om, ok := old.Metadata.(*UserLoginMetadata); ok {
			meta.NextBatch = om.NextBatch
		}
		if old.Client != nil {
			old.Client.Disconnect()
		}
	}
	ul, err := bl.user.NewLogin(ctx, &database.UserLogin{
		ID:            loginID,
		RemoteName:    "u/" + meta.Username,
		RemoteProfile: status.RemoteProfile{Name: meta.Username, Username: meta.Username},
		Metadata:      meta,
	}, &bridgev2.NewLoginParams{DeleteOnConflict: true})
	if err != nil {
		return nil, fmt.Errorf("couldn't save the login: %w", err)
	}
	go ul.Client.Connect(ul.Log.WithContext(context.Background()))
	return &bridgev2.LoginStep{
		Type:         bridgev2.LoginStepTypeComplete,
		StepID:       LoginStepIDDone,
		Instructions: "Signed in to Reddit as u/" + meta.Username,
		CompleteParams: &bridgev2.LoginCompleteParams{
			UserLoginID: ul.ID,
			UserLogin:   ul,
		},
	}, nil
}

// existingDevice is the device of an earlier login of the same account, so logging in again does
// not add a device on Reddit's chat server.
// The token's subject names the account ("t2_<id>") [unverified]; without one, a new device is
// added.
func (bl *browserLogin) existingDevice(ctx context.Context, tok chatToken) id.DeviceID {
	sub := jwtSubject(tok.Token)
	if sub == "" {
		return ""
	}
	for _, ul := range bl.user.GetUserLogins() {
		if m, ok := ul.Metadata.(*UserLoginMetadata); ok && m.DeviceID != "" && string(GhostID(m.UserID)) == sub {
			return m.DeviceID
		}
	}
	return ""
}
