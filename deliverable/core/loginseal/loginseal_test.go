package loginseal_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"go.mau.fi/util/dbutil"
	_ "go.mau.fi/util/dbutil/litestream" // registers the sqlite3-fk-wal drivers
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/loginseal"
)

// fakeSealer keeps the metadata's "secret" field to itself.
type fakeSealer struct {
	mu      sync.Mutex
	kept    map[string]string
	forgot  []string
	failing bool
}

func (f *fakeSealer) Seal(loginID string, metadata []byte) ([]byte, error) {
	if f.failing {
		return nil, errors.New("secret store unavailable")
	}
	var m map[string]any
	if err := json.Unmarshal(metadata, &m); err != nil {
		return nil, err
	}
	if s, ok := m["secret"].(string); ok {
		f.mu.Lock()
		f.kept[loginID] = s
		f.mu.Unlock()
	}
	delete(m, "secret")
	return json.Marshal(m)
}

func (f *fakeSealer) Forget(loginID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.forgot = append(f.forgot, loginID)
	delete(f.kept, loginID)
	return nil
}

type meta struct {
	Secret   string `json:"secret,omitempty"`
	Revision int    `json:"revision"`
}

func open(t *testing.T, reg *loginseal.Registry) *dbutil.Database {
	t.Helper()
	raw, err := loginseal.Open("sqlite3-fk-wal", "file:"+filepath.Join(t.TempDir(), "most.db")+"?_txlock=immediate", reg)
	if err != nil {
		t.Fatal(err)
	}
	db, err := dbutil.NewWithDB(raw, "sqlite3-fk-wal")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func bridgeDB(t *testing.T, db *dbutil.Database, bridgeID string) *database.Database {
	t.Helper()
	bdb := database.New(networkid.BridgeID(bridgeID), database.MetaTypes{UserLogin: func() any { return &meta{} }}, db)
	if err := bdb.Upgrade(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := bdb.User.Insert(context.Background(), &database.User{MXID: "@owner:most.local"}); err != nil {
		t.Fatal(err)
	}
	return bdb
}

func storedMetadata(t *testing.T, db *dbutil.Database, bridgeID, loginID string) string {
	t.Helper()
	var m string
	if err := db.RawDB.QueryRow(`SELECT metadata FROM user_login WHERE bridge_id = ? AND id = ?`, bridgeID, loginID).Scan(&m); err != nil {
		t.Fatal(err)
	}
	return m
}

// TestSealedLoginWrites runs bridgev2's own user_login queries through a sealing pool: the sealed
// bridge's secret never reaches the database, deleting the login forgets it, and other bridges are
// written unchanged.
func TestSealedLoginWrites(t *testing.T) {
	ctx := context.Background()
	reg := loginseal.NewRegistry()
	sealer := &fakeSealer{kept: map[string]string{}}
	reg.Set("sealed", sealer)
	db := open(t, reg)
	sealed := bridgeDB(t, db, "sealed")
	plain := bridgeDB(t, db, "plain")

	login := &database.UserLogin{ID: "1", UserMXID: "@owner:most.local", RemoteName: "Alice", Metadata: &meta{Secret: "s3cret-1", Revision: 1}}
	if err := sealed.UserLogin.Insert(ctx, login); err != nil {
		t.Fatal(err)
	}
	if m := storedMetadata(t, db, "sealed", "1"); strings.Contains(m, "s3cret") || !strings.Contains(m, `"revision":1`) {
		t.Fatalf("inserted metadata = %s", m)
	}
	if sealer.kept["1"] != "s3cret-1" {
		t.Fatalf("sealer kept %v", sealer.kept)
	}
	// The caller's metadata is untouched: only the written copy loses the secret.
	if login.Metadata.(*meta).Secret != "s3cret-1" {
		t.Error("the in-memory metadata lost its secret")
	}

	login.Metadata.(*meta).Secret, login.Metadata.(*meta).Revision = "s3cret-2", 2
	// An update inside a transaction goes through the same connection.
	if err := db.DoTxn(ctx, nil, func(ctx context.Context) error { return sealed.UserLogin.Update(ctx, login) }); err != nil {
		t.Fatal(err)
	}
	if m := storedMetadata(t, db, "sealed", "1"); strings.Contains(m, "s3cret") || !strings.Contains(m, `"revision":2`) {
		t.Fatalf("updated metadata = %s", m)
	}
	if sealer.kept["1"] != "s3cret-2" {
		t.Fatalf("sealer kept %v after update", sealer.kept)
	}
	loaded, err := sealed.UserLogin.GetByID(ctx, "1")
	if err != nil || loaded == nil || loaded.Metadata.(*meta).Secret != "" || loaded.Metadata.(*meta).Revision != 2 {
		t.Fatalf("loaded %+v, %v", loaded, err)
	}

	// Another bridge is not sealed.
	other := &database.UserLogin{ID: "1", UserMXID: "@owner:most.local", Metadata: &meta{Secret: "plain-secret"}}
	if err = plain.UserLogin.Insert(ctx, other); err != nil {
		t.Fatal(err)
	}
	if m := storedMetadata(t, db, "plain", "1"); !strings.Contains(m, "plain-secret") {
		t.Errorf("unsealed bridge's metadata = %s", m)
	}

	// A prepared statement is sealed too.
	stmt, err := db.RawDB.PrepareContext(ctx, `UPDATE user_login SET remote_name=$4, remote_profile=$5, space_room=$6, metadata=$7
		WHERE bridge_id=$1 AND user_mxid=$2 AND id=$3`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = stmt.ExecContext(ctx, "sealed", "@owner:most.local", "1", "Alice", "{}", nil, `{"secret":"s3cret-3","revision":3}`); err != nil {
		t.Fatal(err)
	}
	_ = stmt.Close()
	if m := storedMetadata(t, db, "sealed", "1"); strings.Contains(m, "s3cret") || sealer.kept["1"] != "s3cret-3" {
		t.Errorf("prepared update = %s, kept %v", m, sealer.kept)
	}

	// A write of a shape the package does not know is refused for a sealed bridge only.
	if _, err = db.RawDB.ExecContext(ctx, `UPDATE user_login SET metadata = ? WHERE bridge_id = ?`, `{"secret":"x"}`, "sealed"); !errors.Is(err, loginseal.ErrUnknownWrite) {
		t.Errorf("unknown sealed write: %v", err)
	}
	if _, err = db.RawDB.ExecContext(ctx, `UPDATE user_login SET metadata = ? WHERE bridge_id = ?`, `{"revision":9}`, "plain"); err != nil {
		t.Errorf("unknown plain write: %v", err)
	}

	// A sealer error stops the write.
	sealer.failing = true
	login.Metadata.(*meta).Secret = "s3cret-4"
	if err = sealed.UserLogin.Update(ctx, login); err == nil {
		t.Error("a failed seal still wrote")
	}
	sealer.failing = false

	if err = sealed.UserLogin.Delete(ctx, "1"); err != nil {
		t.Fatal(err)
	}
	if len(sealer.forgot) != 1 || sealer.forgot[0] != "1" || sealer.kept["1"] != "" {
		t.Errorf("forgot %v, kept %v", sealer.forgot, sealer.kept)
	}
	if err = plain.UserLogin.Delete(ctx, "1"); err != nil || len(sealer.forgot) != 1 {
		t.Errorf("deleting the plain login: %v, forgot %v", err, sealer.forgot)
	}

	// Other tables, and queries that only mention user_login, are not touched.
	if _, err = db.RawDB.ExecContext(ctx, `CREATE TABLE note (body TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err = db.RawDB.ExecContext(ctx, `INSERT INTO note (body) VALUES (?)`, `{"secret":"in a note","user_login_id":"sealed"}`); err != nil {
		t.Fatal(err)
	}
	var body string
	_ = db.RawDB.QueryRow(`SELECT body FROM note`).Scan(&body)
	if !strings.Contains(body, "in a note") {
		t.Errorf("note = %q", body)
	}
}
