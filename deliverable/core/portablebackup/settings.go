package portablebackup

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
)

const maxSettingsBytes = 64 << 10

var ErrArchiveSettingsTooLarge = errors.New("settings exceed the portable archive size limit")

// Only explicitly selected app preferences transfer. Connector configuration,
// the old device label, provider credentials, and network-specific values
// require fresh setup on the target device.
type portableSettings struct {
	Incognito                bool   `json:"incognito,omitempty"`
	StoryIncognito           bool   `json:"story_incognito,omitempty"`
	SuppressReadReceipts     *bool  `json:"suppress_read_receipts,omitempty"`
	SuppressTypingIndicators *bool  `json:"suppress_typing_indicators,omitempty"`
	ReceiptMode              string `json:"receipt_mode,omitempty"`
	TypingOff                bool   `json:"typing_off,omitempty"`
	HideReceiptBanner        bool   `json:"hide_receipt_banner,omitempty"`
	FetchLinkPreviews        bool   `json:"fetch_link_previews,omitempty"`
	OTPOff                   bool   `json:"otp_off,omitempty"`
	OTPAutoCopy              bool   `json:"otp_auto_copy,omitempty"`
	LinkWarnOff              bool   `json:"link_warn_off,omitempty"`
	LinkOpenBrowser          bool   `json:"link_open_browser,omitempty"`
	LinkUnwrapOff            bool   `json:"link_unwrap_off,omitempty"`
}

func readSettings(filename string) ([]byte, error) {
	info, err := os.Lstat(filename)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errInvalid
	}
	if info.Size() > maxSettingsBytes {
		return nil, ErrArchiveSettingsTooLarge
	}
	f, err := os.Open(filename)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxSettingsBytes+1))
	if len(data) > maxSettingsBytes {
		return nil, ErrArchiveSettingsTooLarge
	}
	return data, err
}

func projectSettings(raw []byte) ([]byte, error) {
	var settings portableSettings
	if err := json.Unmarshal(raw, &settings); err != nil {
		return nil, errInvalid
	}
	// receipt_mode is a legacy field. Archives from builds with the Normal, Incognito
	// ("never") and Manual receipt modes still validate, so the value passes through.
	// The core no longer reads it: Incognito with suppress_read_receipts decides
	// whether a receipt is sent (api/receipts.go, normal or never), so every legacy
	// value, "manual" included, maps to the current default and turns on nothing.
	switch settings.ReceiptMode {
	case "", "normal", "never", "manual":
	default:
		return nil, errInvalid
	}
	return json.Marshal(settings)
}

func snapshotSettings(source, dest string) (bool, error) {
	raw, err := readSettings(source)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	safe, err := projectSettings(raw)
	if err != nil {
		return false, err
	}
	return true, os.WriteFile(dest, safe, 0o600)
}

func validateSettings(filename string) error {
	raw, err := readSettings(filename)
	if err != nil {
		return err
	}
	canonical, err := projectSettings(raw)
	if err != nil || !bytes.Equal(canonical, raw) {
		return errInvalid
	}
	return nil
}
