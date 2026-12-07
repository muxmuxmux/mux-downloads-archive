package fileimport

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	_ "github.com/mattn/go-sqlite3"

	"most/core/people"
	"most/core/store"
)

const connections = "\xef\xbb\xbfNotes:\n\"When exporting your connection data, you may notice that some of the email addresses are missing.\"\n\n" +
	"First Name,Last Name,URL,Email Address,Company,Position,Connected On\n" +
	"Alice,Example,https://www.linkedin.com/in/aliceexample,alice@example.com,Acme,CTO,01 Jan 2024\n" +
	"Eve,Roe,https://www.linkedin.com/in/everoe/,,Beta,Dev,02 Feb 2025\n"

func TestParseLinkedIn(t *testing.T) {
	cs, err := ParseLinkedIn([]byte(connections))
	if err != nil || len(cs) != 2 {
		t.Fatalf("%+v %v", cs, err)
	}
	if cs[0].Name != "Alice Example" || cs[0].Key != "aliceexample" || len(cs[0].Emails) != 1 || cs[0].Company != "Acme" || cs[0].Position != "CTO" || cs[0].Date != "2024-01-01" || cs[1].Key != "everoe" || len(cs[1].Emails) != 0 {
		t.Errorf("%+v", cs)
	}
	if _, err = ParseLinkedIn([]byte("a,b\n1,2")); err == nil {
		t.Error("a random CSV parsed")
	}
}

func TestParseFacebook(t *testing.T) {
	// Facebook escapes UTF-8 bytes: "Ň" is Å\u0087.
	cs, err := ParseFacebook([]byte(`{"friends_v2":[{"name":"Å\u0087adja Bell","timestamp":1},{"name":"Eve Roe"}]}`))
	if err != nil || len(cs) != 2 || cs[0].Name != "Ňadja Bell" {
		t.Fatalf("%+v %v", cs, err)
	}
}

func TestImportedConnectionsLinkByEmailOnly(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "most.db")+"?_foreign_keys=on&_txlock=immediate&_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	st := store.New(db)
	if err = st.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	li, _, _ := st.EnsureIdentity(ctx, "linkedin", "ACoAA1", "")
	_ = st.SetIdentityName(ctx, li, "Alice Example")
	mail, _, _ := st.EnsureIdentity(ctx, "gmail", "alice@example.com", "")
	_ = st.AddIdentityKey(ctx, mail, "email", "alice@example.com")
	if err = st.UpsertAccount(ctx, &store.Account{ID: "linkedin:example", Network: "linkedin", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	records, _ := ParseLinkedIn([]byte(connections))
	res, err := Import(ctx, st, LinkedIn, "linkedin:example", records)
	if err != nil || res.People != 2 {
		t.Fatalf("import: %+v %v", res, err)
	}
	e := people.NewEngine(st)
	if _, err = e.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	var a, b int64
	_ = db.QueryRow(`SELECT person_id FROM most_person_identity WHERE identity_id = ?`, li).Scan(&a)
	_ = db.QueryRow(`SELECT person_id FROM most_person_identity WHERE identity_id = ?`, mail).Scan(&b)
	if a == 0 || b == 0 || a == b {
		t.Errorf("LinkedIn name alone linked %d and %d", a, b)
	}
	var imported int64
	_ = db.QueryRow(`SELECT pi.person_id FROM most_person_identity pi JOIN most_identity i ON i.id = pi.identity_id
		WHERE i.network = ? AND i.native_id LIKE 'owner/%' AND i.display_name = 'Alice Example'`, LinkedInNetwork).Scan(&imported)
	if imported != b {
		t.Errorf("shared email did not link import %d and email %d", imported, b)
	}
	if res, err = st.ReplaceFileImport(ctx, "linkedin:example", nil); err != nil || res.At != 0 {
		t.Fatalf("forget: %+v %v", res, err)
	}
	var remaining int
	if err = db.QueryRow(`SELECT COUNT(*) FROM most_identity WHERE network = ? AND native_id LIKE 'owner/%'`, LinkedInNetwork).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("import rows after forgetting = %d: %v", remaining, err)
	}
}

func TestArchiveReadsOnlyWantedEntry(t *testing.T) {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	f, err := w.Create("exports/Connections.csv")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Write([]byte(connections)); err != nil {
		t.Fatal(err)
	}
	f, err = w.CreateRaw(&zip.FileHeader{Name: "media/unused", Method: 99})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Write([]byte("unsupported method fails if opened")); err != nil {
		t.Fatal(err)
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	rows, err := Read(bytes.NewReader(buf.Bytes()), LinkedIn)
	if err != nil || len(rows) != 2 || rows[0].Date != "2024-01-01" {
		t.Fatalf("archive: %d rows, %v", len(rows), err)
	}
}

func TestFacebookSharedNamesStaySeparate(t *testing.T) {
	rows, err := Read(strings.NewReader(`{"friends_v2":[{"name":"Alice Example","timestamp":1704067200},{"name":"Alice Example","timestamp":1704067200}]}`), Facebook)
	if err != nil || len(rows) != 2 || rows[0].Key == rows[1].Key || rows[1].Date != "2024-01-01" {
		t.Fatalf("rows: %+v, %v", rows, err)
	}
}

func TestLinkedInConnectionsWithoutEmailCompanyOrPosition(t *testing.T) {
	rows, err := ParseLinkedIn([]byte("First Name,Last Name,URL,Connected On\nAlice,Example,https://www.linkedin.com/in/alice-example,12 Jan 2024\n"))
	if err != nil || len(rows) != 1 {
		t.Fatalf("expected one connection, got %v, %v", rows, err)
	}
	row := rows[0]
	if row.Name != "Alice Example" || row.URL != "https://www.linkedin.com/in/alice-example" || row.Date != "2024-01-12" ||
		len(row.Emails) != 0 || row.Company != "" || row.Position != "" {
		t.Fatalf("unexpected connection: %+v", row)
	}
}
