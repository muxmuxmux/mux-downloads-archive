//go:build !no_line

package networks

import (
	"strings"
	"testing"
	"time"

	line "github.com/beeper/line/pkg/connector"
	"maunium.net/go/mautrix/bridgev2"
)

// TestLineRegistered checks the connector, its config and the flows most offers (chat-networks.md
// "LINE"). Nothing here talks to LINE.
func TestLineRegistered(t *testing.T) {
	n, err := Get("line")
	if err != nil {
		t.Fatal(err)
	}
	if n.DisplayName != "LINE" || n.NeedsConfig(&Settings{}) != "" || n.Wake != nil || n.Reset != nil {
		t.Errorf("unexpected network: %+v", n)
	}
	connector, err := n.New(&Settings{})
	if err != nil {
		t.Fatal(err)
	}
	lc, ok := connector.(*line.LineConnector)
	if !ok {
		t.Fatalf("connector is %T", connector)
	}
	if !lc.Config.QRLogin {
		t.Error("qr_login is off, so the connector would hide its QR flow")
	}
	if got := lc.GetName().NetworkID; got != "line" {
		t.Errorf("network ID = %q", got)
	}

	// QR code first and recommended, then email and password.
	flows := n.Flows(connector)
	if len(flows) != 2 || flows[0].ID != line.LoginFlowIDQR || flows[0].Name != "QR code" ||
		flows[1].ID != line.LoginFlowIDEmail || flows[1].Name != "Email and password" {
		t.Fatalf("flows = %+v", flows)
	}
	if n.Recommended != line.LoginFlowIDQR || n.RecommendReason == "" {
		t.Errorf("recommended = %q %q", n.Recommended, n.RecommendReason)
	}
	if pos := indexOf(IDs(), "line"); pos < 0 {
		t.Errorf("line not in IDs %v", IDs())
	}
}

// TestLineStepHints checks that most's hints are added once and keep the connector's text and
// fields.
func TestLineStepHints(t *testing.T) {
	n, _ := Get("line")
	qr := &bridgev2.LoginStep{StepID: lineStepQR, Instructions: "Scan this QR code with the LINE mobile app."}
	n.AdjustLoginStep(qr)
	n.AdjustLoginStep(qr)
	if !strings.HasPrefix(qr.Instructions, "Scan this QR code") || strings.Count(qr.Instructions, LineAllowLoginHint) != 1 {
		t.Errorf("QR instructions = %q", qr.Instructions)
	}
	creds := &bridgev2.LoginStep{StepID: lineStepCreds, Instructions: "Please enter your LINE email and password.",
		UserInputParams: &bridgev2.LoginUserInputParams{Fields: []bridgev2.LoginInputDataField{{ID: "email"}, {ID: "password"}}}}
	n.AdjustLoginStep(creds)
	n.AdjustLoginStep(creds)
	if strings.Count(creds.Instructions, LinePasswordHint) != 1 || len(creds.UserInputParams.Fields) != 2 {
		t.Errorf("credentials step = %+v", creds)
	}
	other := &bridgev2.LoginStep{StepID: "dev.highest.matrix.line.qr_pin", Instructions: "Enter the displayed PIN in the LINE mobile app."}
	n.AdjustLoginStep(other)
	if other.Instructions != "Enter the displayed PIN in the LINE mobile app." {
		t.Errorf("PIN step changed: %q", other.Instructions)
	}
}

func TestLineContactStatusKeepsReceivingLogin(t *testing.T) {
	var got ProfileAboutEvent
	connector, err := newLine(&Settings{ProfileAbout: func(e ProfileAboutEvent) { got = e }})
	if err != nil {
		t.Fatal(err)
	}
	login := &bridgev2.UserLogin{}
	updated := time.Unix(123, 0)
	connector.(*line.LineConnector).OnContactStatus(login, "u-example", "", updated)
	if got.Login != login || got.Network != "line" || len(got.NativeIDs) != 1 ||
		got.NativeIDs[0] != "u-example" || got.Text != "" || !got.Updated.Equal(updated) {
		t.Fatalf("LINE profile event = %+v", got)
	}
}
