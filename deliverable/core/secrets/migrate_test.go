package secrets

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Synthetic secrets only.
var (
	alicePass = "alice-app-password-0101"
	bobToken  = "bob-refresh-token-0102"
	carolKey  = "carol-api-key-0103"
)

func writeJSON(t *testing.T, path string, m map[string]string) {
	t.Helper()
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func readAll(t *testing.T, s Store, want map[string]string) {
	t.Helper()
	for k, v := range want {
		if got, err := s.Get(k); err != nil || got != v {
			t.Fatalf("%s: got %q, %v; want %q", k, got, err, v)
		}
	}
}

// noPlaintextLeft fails if any file in dir holds one of the values in the clear.
func noPlaintextLeft(t *testing.T, dir string, values ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "secrets.json") {
			t.Fatalf("plaintext file left behind: %s", e.Name())
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range values {
			if bytes.Contains(raw, []byte(v)) {
				t.Fatalf("%s holds a secret in the clear", e.Name())
			}
		}
	}
}

func TestMigrationMergesVerifiesAndRemovesPlaintext(t *testing.T) {
	dir := t.TempDir()
	// An existing encrypted store with an older value for Alice and a value only it holds.
	s, err := Open(dir, key(5), nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Put("alice@example.com/app_password", "older")
	_ = s.Put("tracking/ship24/key", carolKey)

	writeJSON(t, filepath.Join(dir, "secrets.json"), map[string]string{
		"alice@example.com/app_password": alicePass,
		"bob@example.com/refresh_token":  bobToken,
	})
	// A leftover from an unfinished plaintext write: its new entry is kept, its stale Bob is not.
	writeJSON(t, filepath.Join(dir, "secrets.json.tmp"), map[string]string{
		"bob@example.com/refresh_token": "stale",
		"telegram/api_hash":             "0123456789abcdef",
	})

	var notes []string
	s, err = Open(dir, key(5), func(m string) { notes = append(notes, m) })
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"alice@example.com/app_password": alicePass,
		"bob@example.com/refresh_token":  bobToken,
		"telegram/api_hash":              "0123456789abcdef",
		"tracking/ship24/key":            carolKey,
	}
	readAll(t, s, want)
	// A fresh open with the same key reads the same values from disk.
	again, err := NewEncryptedFileStore(filepath.Join(dir, "secrets.enc"), key(5))
	if err != nil {
		t.Fatal(err)
	}
	readAll(t, again, want)
	noPlaintextLeft(t, dir, alicePass, bobToken, carolKey, "0123456789abcdef")
	if len(notes) != 0 {
		t.Fatalf("unexpected notes: %v", notes)
	}
}

func TestMigrationRepeatChangesNothing(t *testing.T) {
	dir := t.TempDir()
	writeJSON(t, filepath.Join(dir, "secrets.json"), map[string]string{"alice@example.com/app_password": alicePass})
	if _, err := Open(dir, key(6), nil); err != nil {
		t.Fatal(err)
	}
	encPath := filepath.Join(dir, "secrets.enc")
	before, _ := os.ReadFile(encPath)
	s, err := Open(dir, key(6), nil)
	if err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(encPath)
	if !bytes.Equal(before, after) {
		t.Fatal("a repeated start rewrote the encrypted store")
	}
	readAll(t, s, map[string]string{"alice@example.com/app_password": alicePass})
	noPlaintextLeft(t, dir, alicePass)
}

func TestFailedMigrationKeepsPlaintextAndStore(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir, key(7), nil)
	_ = s.Put("tracking/ship24/key", carolKey)
	encPath := filepath.Join(dir, "secrets.enc")
	before, _ := os.ReadFile(encPath)
	plainPath := filepath.Join(dir, "secrets.json")
	writeJSON(t, plainPath, map[string]string{"bob@example.com/refresh_token": bobToken})
	plainBefore, _ := os.ReadFile(plainPath)

	// The encrypted write cannot land: its temporary path is taken by a directory.
	if err := os.Mkdir(encPath+".tmp", 0o700); err != nil {
		t.Fatal(err)
	}
	var notes []string
	if _, err := Open(dir, key(7), func(m string) { notes = append(notes, m) }); err == nil {
		t.Fatal("migration should fail")
	}
	if after, _ := os.ReadFile(encPath); !bytes.Equal(before, after) {
		t.Fatal("encrypted store changed by a failed migration")
	}
	if after, _ := os.ReadFile(plainPath); !bytes.Equal(plainBefore, after) {
		t.Fatal("plaintext file changed by a failed migration")
	}
	if len(notes) != 1 || strings.Contains(notes[0], bobToken) {
		t.Fatalf("notes: %v", notes)
	}

	// The next start, once the obstacle is gone, completes the move.
	_ = os.Remove(encPath + ".tmp")
	s, err := Open(dir, key(7), nil)
	if err != nil {
		t.Fatal(err)
	}
	readAll(t, s, map[string]string{"bob@example.com/refresh_token": bobToken, "tracking/ship24/key": carolKey})
	noPlaintextLeft(t, dir, bobToken, carolKey)
}

func TestInvalidPlaintextIsKept(t *testing.T) {
	dir := t.TempDir()
	plainPath := filepath.Join(dir, "secrets.json")
	if err := os.WriteFile(plainPath, []byte(`{"alice@example.com/app_password": "`+alicePass), 0o600); err != nil {
		t.Fatal(err)
	}
	var notes []string
	if _, err := Open(dir, key(8), func(m string) { notes = append(notes, m) }); err == nil {
		t.Fatal("a truncated plaintext file should stop the move")
	}
	if _, err := os.Stat(plainPath); err != nil {
		t.Fatalf("plaintext file should stay for recovery: %v", err)
	}
	for _, n := range notes {
		if strings.Contains(n, alicePass) {
			t.Fatal("a note carries a secret")
		}
	}
}

func TestInterruptedWipeIsFinished(t *testing.T) {
	dir := t.TempDir()
	plainPath := filepath.Join(dir, "secrets.json")
	if err := os.WriteFile(plainPath, make([]byte, 64), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir, key(9), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(plainPath); !os.IsNotExist(err) {
		t.Fatalf("zeroed plaintext file should be removed: %v", err)
	}
}

func TestVerifyOnDiskCatchesDifferences(t *testing.T) {
	dir := t.TempDir()
	enc, err := NewEncryptedFileStore(filepath.Join(dir, "secrets.enc"), key(10))
	if err != nil {
		t.Fatal(err)
	}
	_ = enc.Put("alice@example.com/app_password", alicePass)
	if err = verifyOnDisk(enc, map[string]string{"alice@example.com/app_password": alicePass}); err != nil {
		t.Fatal(err)
	}
	err = verifyOnDisk(enc, map[string]string{"alice@example.com/app_password": "other"})
	if err == nil || strings.Contains(err.Error(), alicePass) {
		t.Fatalf("differing value: %v", err)
	}
	if err = verifyOnDisk(enc, map[string]string{"bob@example.com/refresh_token": bobToken}); err == nil {
		t.Fatal("missing value accepted")
	}
}

func TestWithoutKeyEncryptedStoreIsUntouched(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir, key(11), nil)
	_ = s.Put("tracking/ship24/key", carolKey)
	encPath := filepath.Join(dir, "secrets.enc")
	before, _ := os.ReadFile(encPath)

	// A keyless start (for example a failed Keystore) keeps new secrets in plaintext.
	plain, err := Open(dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = plain.Put("bob@example.com/refresh_token", bobToken)
	if after, _ := os.ReadFile(encPath); !bytes.Equal(before, after) {
		t.Fatal("a keyless start changed the encrypted store")
	}

	// The next start with the key moves them in and keeps the older encrypted ones.
	s, err = Open(dir, key(11), nil)
	if err != nil {
		t.Fatal(err)
	}
	readAll(t, s, map[string]string{"tracking/ship24/key": carolKey, "bob@example.com/refresh_token": bobToken})
	noPlaintextLeft(t, dir, carolKey, bobToken)
}

func TestNewKeyKeepsUnreadableStoreAndMovesPlaintext(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir, key(12), nil)
	_ = s.Put("tracking/ship24/key", carolKey)
	original, _ := os.ReadFile(filepath.Join(dir, "secrets.enc"))
	writeJSON(t, filepath.Join(dir, "secrets.json"), map[string]string{"bob@example.com/refresh_token": bobToken})

	// The old key is gone (a missing Keychain item or Keystore key) and a new one arrives.
	var notes []string
	s, err := Open(dir, key(13), func(m string) { notes = append(notes, m) })
	if err != nil {
		t.Fatal(err)
	}
	readAll(t, s, map[string]string{"bob@example.com/refresh_token": bobToken})
	if _, err = s.Get("tracking/ship24/key"); err != ErrNotFound {
		t.Fatalf("the new store should not hold the old values: %v", err)
	}
	entries, _ := os.ReadDir(dir)
	var aside string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "secrets.enc.unreadable-") {
			aside = e.Name()
		}
	}
	if aside == "" || len(notes) != 1 {
		t.Fatalf("unreadable store not kept aside: %v %v", entries, notes)
	}
	kept, _ := os.ReadFile(filepath.Join(dir, aside))
	if !bytes.Equal(kept, original) {
		t.Fatal("the kept store differs from the original")
	}
	noPlaintextLeft(t, dir, bobToken, carolKey)

	// Recovery: with the old key restored and the file renamed back, the old values read again.
	encPath := filepath.Join(dir, "secrets.enc")
	if err = os.Rename(encPath, encPath+".current"); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(filepath.Join(dir, aside), encPath); err != nil {
		t.Fatal(err)
	}
	restored, err := Open(dir, key(12), nil)
	if err != nil {
		t.Fatal(err)
	}
	readAll(t, restored, map[string]string{"tracking/ship24/key": carolKey})
}

func TestPlaintextIsOverwrittenBeforeRemoval(t *testing.T) {
	dir := t.TempDir()
	plainPath := filepath.Join(dir, "secrets.json")
	writeJSON(t, plainPath, map[string]string{"alice@example.com/app_password": alicePass})
	// A second name for the same file shows what its blocks hold after the move.
	witness := filepath.Join(t.TempDir(), "witness")
	if err := os.Link(plainPath, witness); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	if _, err := Open(dir, key(14), nil); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(witness)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) == 0 || bytes.ContainsFunc(raw, func(r rune) bool { return r != 0 }) {
		t.Fatal("plaintext file was not overwritten with zeros before removal")
	}
}

// After the Mac helper's confirmed Start fresh has kept the old store aside, the core starts empty
// with the new key and leaves the kept file alone.
func TestStartFreshAfterStoreKeptAside(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir, key(15), nil)
	_ = s.Put("alice@example.com/app_password", alicePass)
	encPath := filepath.Join(dir, "secrets.enc")
	original, _ := os.ReadFile(encPath)
	kept := encPath + ".unreadable-20270115T080000"
	if err := os.Rename(encPath, kept); err != nil {
		t.Fatal(err)
	}

	var notes []string
	fresh, err := Open(dir, key(16), func(m string) { notes = append(notes, m) })
	if err != nil {
		t.Fatal(err)
	}
	if _, err = fresh.Get("alice@example.com/app_password"); err != ErrNotFound {
		t.Fatalf("a fresh store should start empty: %v", err)
	}
	_ = fresh.Put("bob@example.com/refresh_token", bobToken)
	if again, _ := os.ReadFile(kept); !bytes.Equal(again, original) {
		t.Fatal("the kept store changed")
	}
	if len(notes) != 0 {
		t.Fatalf("unexpected notes: %v", notes)
	}
	// A repeat start with the new key reads the new store and still leaves the kept file alone.
	again, err := Open(dir, key(16), nil)
	if err != nil {
		t.Fatal(err)
	}
	readAll(t, again, map[string]string{"bob@example.com/refresh_token": bobToken})
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Fatalf("unexpected files: %v", entries)
	}
}
