package api

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"most/core/secrets"
)

// TestTelegramHashMovesToSecrets starts a core on a settings.json written by an older build, with
// the api_hash in the clear, as on an install that is already logged in.
func TestTelegramHashMovesToSecrets(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	const hash = "0123456789abcdef0123456789abcdef"
	old := `{"telegram":{"api_id":12345,"api_hash":"` + hash + `"},"device_name":"most (test)"}`
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	key[0] = 7
	cfg := Config{DataDir: dir, LogLevel: "warn", Networks: []string{"whatsapp"}, SecretsKey: base64.StdEncoding.EncodeToString(key)}
	core, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if core.settings.Telegram.APIHash != hash || core.settings.Telegram.APIID != 12345 {
		t.Fatalf("in memory: %+v", core.settings.Telegram)
	}
	core.Shutdown()

	data, _ := os.ReadFile(filepath.Join(dir, "settings.json"))
	if strings.Contains(string(data), hash) || strings.Contains(string(data), "api_hash") {
		t.Fatalf("settings.json still has the hash: %s", data)
	}
	var onDisk map[string]any
	if err = json.Unmarshal(data, &onDisk); err != nil || onDisk["device_name"] != "most (test)" {
		t.Fatalf("settings.json lost other settings: %s", data)
	}
	store, err := secrets.Open(dir, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	if v, err := store.Get(telegramHashKey); err != nil || v != hash {
		t.Fatalf("secret store: %q, %v", v, err)
	}

	// A second start reads the hash back from the secret store.
	core, err = New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer core.Shutdown()
	if core.settings.Telegram.APIHash != hash {
		t.Fatalf("after restart: %+v", core.settings.Telegram)
	}
}
