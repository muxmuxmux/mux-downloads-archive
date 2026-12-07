//go:build !no_line

package networks

import (
	"context"
	"errors"
	"strings"
	"time"

	line "github.com/beeper/line/pkg/connector"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
)

// LINE step IDs of the connector, matched by AdjustLoginStep (chat-networks.md "LINE").
const (
	lineStepQR    = "dev.highest.matrix.line.qr"
	lineStepCreds = "dev.highest.matrix.line.enter_creds"
)

// LineAllowLoginHint is added once to the QR step: LINE refuses a new sub-device login unless
// "Allow login" is on in the phone app, and the code must be scanned with the phone's LINE app.
const LineAllowLoginHint = "In LINE on your phone, turn on Settings > Account > Allow login first. " +
	"Signing in here signs out LINE's Chrome extension (and maybe LINE for PC or Mac)."

// LinePasswordHint is added once to the email-and-password step (safety.md): the connector keeps
// the password in the login's record on this device so it can sign in to LINE again.
const LinePasswordHint = "LINE's connector keeps this password on this device to sign in again when LINE asks. " +
	"Use the email from LINE > Settings > Account > Email address. Signing in here signs out LINE's Chrome extension."

func init() {
	register(&Network{
		ID:          "line",
		DisplayName: "LINE",
		New:         newLine,
		// QR first: no password passes through most. Email and password second, as Beeper offers
		// it, for when LINE signs a QR login out at once (login-and-health.md).
		LoginFlows: []string{line.LoginFlowIDQR, line.LoginFlowIDEmail},
		FlowLabels: map[string]bridgev2.LoginFlow{
			line.LoginFlowIDQR:    {Name: "QR code", Description: "Scan a code with LINE on your phone, then enter the PIN it shows."},
			line.LoginFlowIDEmail: {Name: "Email and password", Description: "Your LINE email and password, then a PIN on your phone."},
		},
		Recommended:       line.LoginFlowIDQR,
		RecommendReason:   "No password typed here; you approve it in the LINE app",
		AdjustLoginStep:   adjustLineStep,
		FetchProfileAbout: lineFetchStatus,
	})
}

func addLineHint(step *bridgev2.LoginStep, hint string) {
	if strings.Contains(step.Instructions, hint) {
		return
	}
	if step.Instructions == "" {
		step.Instructions = hint
	} else {
		step.Instructions += "\n\n" + hint
	}
}

func adjustLineStep(step *bridgev2.LoginStep) {
	switch step.StepID {
	case lineStepQR:
		addLineHint(step, LineAllowLoginHint)
	case lineStepCreds:
		addLineHint(step, LinePasswordHint)
	}
}

func newLine(s *Settings) (bridgev2.NetworkConnector, error) {
	connector := &line.LineConnector{}
	cfg, err := loadDefaults[line.Config](connector)
	if err != nil {
		return nil, err
	}
	// The connector offers its QR flow only with qr_login on (chat-networks.md "LINE").
	cfg.QRLogin = true
	if s.ProfileAbout != nil {
		connector.OnContactStatus = func(login *bridgev2.UserLogin, peer networkid.UserID, text string, updated time.Time) {
			s.ProfileAbout(ProfileAboutEvent{
				Network: "line", Login: login, NativeIDs: []string{string(peer)}, Text: text, Updated: updated,
			})
		}
	}
	return connector, nil
}

func lineFetchStatus(ctx context.Context, login *bridgev2.UserLogin, portal networkid.PortalID) (ProfileAboutSnapshot, error) {
	client, ok := login.Client.(*line.LineClient)
	if !ok {
		return ProfileAboutSnapshot{}, errors.New("LINE is not connected")
	}
	text, err := client.FetchContactStatus(ctx, networkid.UserID(portal))
	return ProfileAboutSnapshot{NativeID: string(portal), Text: text}, err
}
