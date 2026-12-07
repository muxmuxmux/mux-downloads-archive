package portablebackup

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"most/core/store"
)

func TestCoreExportRetainedAttachment(t *testing.T) {
	live := t.TempDir()
	db, err := sql.Open("sqlite3", filepath.Join(live, "most.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = store.New(db).Upgrade(t.Context()); err != nil {
		t.Fatal(err)
	}
	archive := strings.Repeat("a", 64)
	payload := []byte("synthetic")
	sum := sha256.Sum256(payload)
	hash := hex.EncodeToString(sum[:])
	bucket := filepath.Join(live, "blobs", hash[:2])
	if err = os.MkdirAll(bucket, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(bucket, hash), payload, 0600); err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct {
		query string
		args  []any
	}{
		{`INSERT INTO most_current_archive(id,profile_id,imported_ts) VALUES (?,'global',1)`, []any{archive}},
		{`INSERT INTO most_current_archive_conversation(id,archive_id,source_id,network,account_id,provider_id,native_id,kind,title) VALUES (1,?,1,'telegram','fixture','fixture','chat','group','Fixture')`, []any{archive}},
		{`INSERT INTO most_current_archive_item(id,archive_id,source_id,conversation_id,native_id,kind,sender_name,timestamp,summary,outgoing,retained,relation_type,relates_to,attachment,attachment_unavailable) VALUES(1,?,1,1,'m','message','',1,'',0,0,'','',?,0)`, []any{archive, hash}},
	} {
		if _, err = db.Exec(row.query, row.args...); err != nil {
			t.Fatal(err)
		}
	}
	key := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	origin := ed25519.NewKeyFromSeed(make([]byte, 32))
	scratch := t.TempDir()
	var out bytes.Buffer
	if err = WriteTransfer(t.Context(), &out, live, scratch, key, origin); err != nil {
		t.Fatal(err)
	}
	stage, _, err := verifyUnified(t.Context(), bytes.NewReader(out.Bytes()), scratch, key)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(stage, "blobs", hash[:2], hash))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("verified attachment mismatch: %v", err)
	}

	t.Run("retained recovery wins over wrong live hash", func(t *testing.T) {
		recovery := t.TempDir()
		recoveryBucket := filepath.Join(recovery, "blobs", hash[:2])
		if err := os.MkdirAll(recoveryBucket, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(recoveryBucket, hash), payload, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bucket, hash), bytes.Repeat([]byte{'x'}, len(payload)), 0o600); err != nil {
			t.Fatal(err)
		}
		projected := t.TempDir()
		if err := projectUnified(t.Context(), projected, live, true); err != nil {
			t.Fatal(err)
		}
		files, err := projectUnifiedBlobs(t.Context(), projected, filepath.Join(live, "blobs"), filepath.Join(recovery, "blobs"))
		if err != nil || len(files) != 1 || files[0].SHA256 != hash {
			t.Fatalf("expected one hash-verified recovery blob: files=%d error=%v", len(files), err)
		}
	})

	for _, tc := range []struct {
		name   string
		change func() error
	}{
		{"wrong hash", func() error {
			return os.WriteFile(filepath.Join(bucket, hash), bytes.Repeat([]byte{'x'}, len(payload)), 0o600)
		}},
		{"missing", func() error { return os.Remove(filepath.Join(bucket, hash)) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.change(); err != nil {
				t.Fatal(err)
			}
			out.Reset()
			err := WriteTransfer(t.Context(), &out, live, scratch, key, origin)
			if !errors.Is(err, ErrArchiveIntegrity) || out.Len() != 0 {
				t.Fatalf("invalid attachment: error=%v bytes=%d", err, out.Len())
			}
		})
	}
}

func TestUnifiedExportOptionalAttachmentAndLimits(t *testing.T) {
	ctx := t.Context()
	live, scratch := t.TempDir(), t.TempDir()
	db, err := sql.Open("sqlite3", filepath.Join(live, "most.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = store.New(db).Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("good"))
	hash := hex.EncodeToString(sum[:])
	bucket := filepath.Join(live, "blobs", hash[:2])
	if err = os.MkdirAll(bucket, 0o700); err != nil {
		t.Fatal(err)
	}
	blob := filepath.Join(bucket, hash)
	if err = os.WriteFile(blob, []byte("fake"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`
		INSERT INTO most_conversation(id,account_id,native_id) VALUES(1,'fixture','synthetic-chat');
		INSERT INTO most_item(id,account_id,conversation_id,kind,native_id,ts,blob_ref)
			VALUES(1,'fixture',1,'message','synthetic-message',1,?);`, localBlobPrefix+hash); err != nil {
		t.Fatal(err)
	}
	key := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	origin := ed25519.NewKeyFromSeed(make([]byte, 32))
	var out bytes.Buffer
	if err = WriteTransfer(ctx, &out, live, scratch, key, origin); err != nil {
		t.Fatal(err)
	}
	stage, _, err := verifyUnified(ctx, bytes.NewReader(out.Bytes()), scratch, key)
	if err != nil {
		t.Fatal(err)
	}
	projected, err := openUnified(filepath.Join(stage, unifiedDB), true)
	if err != nil {
		t.Fatal(err)
	}
	defer projected.Close()
	var ref string
	var unavailable bool
	if err = projected.QueryRow(`SELECT attachment,attachment_unavailable FROM messages`).Scan(&ref, &unavailable); err != nil || ref != "" || !unavailable {
		t.Fatalf("expected unavailable attachment: present=%t unavailable=%t err=%v", ref != "", unavailable, err)
	}
	if _, err = os.Lstat(filepath.Join(stage, "blobs", hash[:2], hash)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("corrupt bytes escaped into the verified archive: %v", err)
	}
	if got, err := os.ReadFile(blob); err != nil || string(got) != "fake" {
		t.Fatalf("live cache changed: %v", err)
	}

	if err = os.Truncate(blob, MaxPortableEntryBytes+1); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err = WriteTransfer(ctx, &out, live, scratch, key, origin); !errors.Is(err, ErrUnifiedTooLarge) || out.Len() != 0 {
		t.Fatalf("payload limit: bytes=%d err=%v", out.Len(), err)
	}
	settings := `{"padding":"` + strings.Repeat("x", maxSettingsBytes) + `"}`
	if err = os.WriteFile(filepath.Join(live, "settings.json"), []byte(settings), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = WriteTransfer(ctx, &out, live, scratch, key, origin); !errors.Is(err, ErrArchiveSettingsTooLarge) || out.Len() != 0 {
		t.Fatalf("settings limit: bytes=%d err=%v", out.Len(), err)
	}
}
