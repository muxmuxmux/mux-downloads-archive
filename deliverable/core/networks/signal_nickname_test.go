//go:build !no_signal

package networks

import (
	"testing"

	signal "go.mau.fi/mautrix-signal/pkg/connector"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/types"
)

func TestSignalNicknameNamesTheContact(t *testing.T) {
	cfg := signal.SignalConfig{DisplaynameTemplate: signalDisplaynameTemplate}
	if err := cfg.PostProcess(); err != nil {
		t.Fatal(err)
	}
	r := &types.Recipient{Nickname: "Al", ContactName: "Alice Example", E164: "+16135550101"}
	r.Profile.Name = "Alice"
	if got := cfg.FormatDisplayname(r, ""); got != "Al" {
		t.Fatalf("nickname first: %q", got)
	}
	r.Nickname = ""
	if got := cfg.FormatDisplayname(r, ""); got != "Alice Example" {
		t.Fatalf("then the contact name: %q", got)
	}
	r.ContactName = ""
	if got := cfg.FormatDisplayname(r, ""); got != "Alice" {
		t.Fatalf("then the profile: %q", got)
	}
}
