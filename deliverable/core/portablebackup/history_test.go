package portablebackup

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"most/core/store"
)

func TestHistoryProjectionCopiesOnlyReferencedLocalMedia(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "most.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.New(db).Upgrade(t.Context()); err != nil {
		t.Fatal(err)
	}
	blob := []byte("synthetic attachment")
	sum := sha256.Sum256(blob)
	hash := hex.EncodeToString(sum[:])
	blobs := t.TempDir()
	if err := os.Mkdir(filepath.Join(blobs, hash[:2]), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blobs, hash[:2], hash), blob, 0o600); err != nil {
		t.Fatal(err)
	}
	emptySum := sha256.Sum256(nil)
	emptyHash := hex.EncodeToString(emptySum[:])
	if err = os.MkdirAll(filepath.Join(blobs, emptyHash[:2]), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(blobs, emptyHash[:2], emptyHash), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(blobs)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	_, err = db.Exec(`
		INSERT INTO most_account (id,kind,network,created_ts,updated_ts)
			VALUES ('fixture','chat','localsend',1,1);
		INSERT INTO most_conversation (id,account_id,native_id,title)
			VALUES (1,'fixture','fixture-thread','Synthetic thread');
		INSERT INTO most_item (id,account_id,conversation_id,kind,native_id,ts,summary,blob_ref,send_status)
			VALUES (1,'fixture',1,'message','fixture-1',1,'Attachment',?,'delivered'),
				(2,'fixture',1,'message','fixture-2',2,'Attachment again',?,''),
				(3,'fixture',1,'message','fixture-3',3,'Shared document','content://example/old-device',''),
				(4,'fixture',1,'message','fixture-4',4,'Queued outgoing',?,'pending'),
				(5,'fixture',1,'email','fixture-5',5,'Mail summary',?,''),
				(6,'fixture',1,'message','fixture-6',6,'','',''),
				(7,'fixture',1,'message','fixture-7',7,'Empty attachment',?,'');
		INSERT INTO most_deleted_content (item_id,body,blob_ref,mime) VALUES (6,'Explicitly retained text',?,'image/png');
	`, hash, localBlobPrefix+hash, hash, hash, emptyHash, hash)
	if err != nil {
		t.Fatal(err)
	}
	stage := t.TempDir()
	out, err := projectHistory(t.Context(), db, root, stage)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.items) != 6 || len(out.attachments) != 1 || out.unavailable != 2 {
		t.Fatalf("projection counts: %d items, %d attachments, %d unavailable", len(out.items), len(out.attachments), out.unavailable)
	}
	if out.items[0].Network != "localsend" || out.items[0].Attachment != hash || out.items[1].Attachment != hash ||
		out.items[2].Attachment != "" || out.items[3].Kind != "email" || out.items[3].Attachment != "" ||
		!out.items[4].Retained || out.items[4].Attachment != hash ||
		!out.items[5].AttachmentUnavailable || out.items[5].Attachment != "" {
		t.Fatal("projection retained incorrect ownership, URI or media references")
	}
	data, err := os.ReadFile(filepath.Join(stage, out.attachments[0].Name))
	if err != nil || string(data) != string(blob) {
		t.Fatalf("staged attachment unavailable: %v", err)
	}
	code, err := GenerateRecoveryCode()
	if err != nil {
		t.Fatal(err)
	}
	var document bytes.Buffer
	stats, err := WriteHistoryDocument(t.Context(), &document, db, root, t.TempDir(), code)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(document.Bytes(), []byte("Explicitly retained text")) {
		t.Fatal("plaintext escaped the encrypted document")
	}
	parent := t.TempDir()
	if _, _, err := StagePhotoDocument(t.Context(), bytes.NewReader(document.Bytes()), parent, code, 64<<20); !errors.Is(err, errInvalid) {
		t.Fatalf("Photos restore accepted history: %v", err)
	}
	restore, err := OpenHistoryDocument(t.Context(), bytes.NewReader(document.Bytes()), parent, code, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer restore.Close()
	if restore.Stats != stats || len(restore.Items) != 6 {
		t.Fatalf("incorrect restored history stats: %+v", restore.Stats)
	}
	if _, err = os.Stat(filepath.Join(parent, liveName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("offline open touched live store")
	}
	attachment, err := restore.OpenAttachment(hash)
	if err != nil {
		t.Fatal(err)
	}
	copied, err := io.ReadAll(attachment)
	attachment.Close()
	if err != nil || !bytes.Equal(copied, blob) {
		t.Fatalf("offline attachment mismatch: %v", err)
	}
	if _, err = restore.OpenAttachment("../most.db"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("offline open accepted a non-attachment path")
	}
	if _, err = restore.OpenAttachment(emptyHash); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("zero-byte attachment was offered for save")
	}
	if _, err = projectHistoryBlob(t.Context(), root, t.TempDir(), hash, 1); !errors.Is(err, errSpace) {
		t.Fatalf("attachment copy exceeded private stage cap: %v", err)
	}
	if err = restore.Close(); err != nil {
		t.Fatal(err)
	}
	if children, err := os.ReadDir(parent); err != nil || len(children) != 0 {
		t.Fatalf("offline stage was not removed: %v", err)
	}

}
