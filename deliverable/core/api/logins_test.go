package api

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"most/core/loginbundle"
	"most/core/networks"
	"most/core/sources/github/githubtest"
	"most/core/sources/gmail"
	"most/core/sources/gmail/gmailtest"
	"most/core/store"
)

// Fictional accounts only.
const (
	lbGmailAddr  = "alice.example@gmail.com"
	lbGmailPass  = "qwertyuiopasdfgh"
	lbGitHubTok  = "ghp_fake1111111111111111111111111111111"
	lbIMAPPass   = "imap-fixture-password-0001"
	lbSMTPPass   = "smtp-fixture-password-0002"
	lbTrackKey   = "tracking-fixture-key-0003"
	lbGiphyKey   = "giphy-fixture-key-0004"
	lbTGHash     = "0123456789abcdef0123456789abcdef"
	lbOutlookCID = "00000000-0000-0000-0000-00000000c1d0"
	lbPassphrase = "a long fictional passphrase"
	lbDigest     = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

var lbSecrets = []string{lbGmailPass, lbGitHubTok, lbIMAPPass, lbSMTPPass, lbTrackKey, lbGiphyKey, lbTGHash}

func lbCall(t *testing.T, c *Core, method string, params any) Response {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"method": method, "params": params})
	var resp Response
	if err := json.Unmarshal(c.Call(raw), &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

func lbDecode[T any](t *testing.T, resp Response) T {
	t.Helper()
	if !resp.OK {
		t.Fatalf("call failed: %s", resp.Error)
	}
	raw, _ := json.Marshal(resp.Result)
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func lbNoSecrets(t *testing.T, where string, data []byte) {
	t.Helper()
	for _, s := range lbSecrets {
		if strings.Contains(string(data), s) {
			t.Fatalf("%s contains a secret value", where)
		}
	}
}

func lbLogs(t *testing.T, c *Core) []byte {
	t.Helper()
	var all []byte
	_ = filepath.Walk(c.cfg.DataDir, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && strings.HasSuffix(path, ".log") {
			b, _ := os.ReadFile(path)
			all = append(all, b...)
		}
		return nil
	})
	return all
}

// TestLoginsRoundTrip exports a phone's sign-ins and restores them on a second core: copied
// sign-ins are verified against fake servers, an unverifiable one is reported, the rest become a
// checklist, and no secret reaches the file's plaintext, the API answers or either log.
func TestLoginsRoundTrip(t *testing.T) {
	fake := gmailtest.New(t, lbGmailAddr, lbGmailPass)
	testGmailServers = gmailServers{imap: fake.Addr(), smtp: "127.0.0.1:1", plain: true}
	t.Cleanup(func() { testGmailServers = gmailServers{} })
	gh := githubtest.New(lbGitHubTok)
	gh.Login = "alice"
	defer gh.Close()
	testGitHub.api, testGitHub.login = gh.URL, gh.URL
	t.Cleanup(func() { testGitHub.api, testGitHub.login = "", "" })

	phone, _ := newBareCore(t)
	ctx := phone.ctx
	put := func(k, v string) {
		if err := phone.secrets.Put(k, v); err != nil {
			t.Fatal(err)
		}
	}
	account := func(a store.Account) {
		if err := phone.Store.UpsertAccount(ctx, &a); err != nil {
			t.Fatal(err)
		}
	}
	gmailID := gmail.AccountID(lbGmailAddr)
	put(gmailSecretKey(gmailID), lbGmailPass)
	account(store.Account{ID: gmailID, Kind: "email", Network: gmail.Network, LoginID: lbGmailAddr, RemoteName: lbGmailAddr})
	const ghLogin = "alice"
	put(githubTokenKey(ghLogin), lbGitHubTok)
	account(store.Account{ID: "github:" + strings.ToLower(ghLogin), Kind: "code", Network: "github", LoginID: strings.ToLower(ghLogin), RemoteName: ghLogin})
	imap, _ := json.Marshal(incomingMailCredential{Server: "127.0.0.1:1", Username: "bob", Password: lbIMAPPass,
		SMTP: &gmail.SMTPSettings{Addr: "127.0.0.1:2", StartTLS: true, Auth: gmail.AppPassword{Username: "bob", Password: lbSMTPPass}}})
	put(genericMailSecretKey("imap:fixture"), string(imap))
	account(store.Account{ID: "imap:fixture", Kind: "email", Network: gmail.IMAPNetwork, LoginID: "bob@example.com", RemoteName: "bob@example.com"})
	for _, a := range []store.Account{
		{ID: "telegram:1", Kind: "chat", Network: "telegram", RemoteName: "Alice"},
		{ID: "whatsapp:1", Kind: "chat", Network: "whatsapp", RemoteName: "+1 613 555 0101"},
		{ID: "outlook:1", Kind: "email", Network: "outlook", RemoteName: "alice@example.com"},
		{ID: "gmessages:1", Kind: "chat", Network: "gmessages", RemoteName: "Alice"},
		{ID: "kdeconnect:1", Kind: "device", Network: "kdeconnect", RemoteName: "Alice's laptop"},
	} {
		account(a)
	}
	put(outlookClientKey, lbOutlookCID)
	put(giphyKeyName, lbGiphyKey)
	if err := phone.tracking.SetKey(ctx, "aftership", lbTrackKey); err != nil {
		t.Fatal(err)
	}
	phone.mu.Lock()
	phone.settings.Telegram.APIID, phone.settings.Telegram.APIHash = 12345, lbTGHash
	phone.mu.Unlock()
	phoneSecretsBefore := lbSnapshot(t, phone)

	// Export.
	if resp := lbCall(t, phone, "logins.export", map[string]string{"passphrase": "short", "archive_digest": lbDigest}); resp.OK {
		t.Fatal("a short passphrase was accepted")
	}
	exportResp := lbCall(t, phone, "logins.export", map[string]string{"passphrase": lbPassphrase, "archive_digest": lbDigest})
	rawExport, _ := json.Marshal(exportResp)
	lbNoSecrets(t, "the export answer", rawExport)
	exp := lbDecode[loginsExportResult](t, exportResp)
	if exp.Copied != 7 {
		t.Fatalf("copied %d entries, want 7", exp.Copied)
	}
	if exp.Others["link"] != 2 || exp.Others["reauth"] != 1 || exp.Others["phone_only"] != 1 || exp.Others["never"] != 0 {
		t.Fatalf("others %v", exp.Others)
	}
	lbNoSecrets(t, "the sign-in file", exp.File)
	if s := lbSnapshot(t, phone); s != phoneSecretsBefore {
		t.Fatal("exporting changed the phone's secrets or accounts")
	}

	// Import on the desktop.
	desk, _ := newBareCore(t)
	file := base64.StdEncoding.EncodeToString(exp.File)
	open := func(method, pass, digest string) Response {
		return lbCall(t, desk, method, map[string]string{"file": file, "passphrase": pass, "archive_digest": digest})
	}
	if r := open("logins.preview", lbPassphrase+"x", lbDigest); r.OK || r.Error != loginbundle.ErrPassphrase.Error() {
		t.Fatalf("wrong passphrase: %+v", r)
	}
	if r := open("logins.restore", lbPassphrase, strings.Repeat("b", 64)); r.OK || r.Error != loginbundle.ErrArchive.Error() {
		t.Fatalf("wrong archive: %+v", r)
	}
	previewResp := open("logins.preview", lbPassphrase, lbDigest)
	raw, _ := json.Marshal(previewResp)
	lbNoSecrets(t, "the preview", raw)
	preview := lbDecode[loginsPreview](t, previewResp)
	if preview.ExportID != exp.ExportID || len(preview.Items) != 11 {
		t.Fatalf("preview %+v", preview)
	}
	restoreResp := open("logins.restore", lbPassphrase, lbDigest)
	raw, _ = json.Marshal(restoreResp)
	lbNoSecrets(t, "the restore answer", raw)
	res := lbDecode[loginsRestoreResult](t, restoreResp)
	status := map[loginbundle.Kind][]string{}
	for _, r := range res.Results {
		status[r.Kind] = append(status[r.Kind], r.Status)
	}
	for kind, want := range map[loginbundle.Kind]string{
		loginbundle.KindGmail: "connected", loginbundle.KindGitHubToken: "connected", loginbundle.KindIncomingMail: "failed",
		loginbundle.KindOutlookClient: "connected", loginbundle.KindGiphy: "connected", loginbundle.KindTrackingKey: "connected",
		loginbundle.KindTelegramApp: "connected",
	} {
		if len(status[kind]) != 1 || status[kind][0] != want {
			t.Errorf("%s: %v, want %s", kind, status[kind], want)
		}
	}
	if !res.Consumed {
		t.Fatal("a restore that connected accounts did not use up the file")
	}
	if pass, _ := desk.secrets.Get(gmailSecretKey(gmailID)); pass != lbGmailPass {
		t.Fatal("the Gmail app password was not restored")
	}
	if _, err := desk.secrets.Get(genericMailSecretKey("imap:fixture")); err == nil {
		t.Fatal("an unverified IMAP login was saved")
	}
	if desk.tracking.Key("aftership") != lbTrackKey {
		t.Fatal("tracking key not restored")
	}
	nets := map[string]string{}
	for _, it := range res.Checklist {
		nets[it.Network] = string(it.Treatment)
	}
	// The refused IMAP login is listed to sign in again.
	want := map[string]string{"telegram": "link", "whatsapp": "link", "outlook": "reauth", "gmessages": "phone_only", "imap": "reauth"}
	if len(nets) != len(want) {
		t.Fatalf("checklist %v", nets)
	}
	for n, tr := range want {
		if nets[n] != tr {
			t.Fatalf("checklist %v", nets)
		}
	}

	// Single use.
	if r := open("logins.restore", lbPassphrase, lbDigest); r.OK || !strings.Contains(r.Error, "already imported") {
		t.Fatalf("second restore: %+v", r)
	}
	// Dismissing a checklist row.
	after := lbDecode[[]LoginItem](t, lbCall(t, desk, "logins.checklist_dismiss", map[string]string{"network": "gmessages", "account": "gmessages:1"}))
	if len(after) != 4 {
		t.Fatalf("after dismiss %+v", after)
	}

	lbNoSecrets(t, "the phone log", lbLogs(t, phone))
	lbNoSecrets(t, "the desktop log", lbLogs(t, desk))
	if s := lbSnapshot(t, phone); s != phoneSecretsBefore {
		t.Fatal("the phone changed during the import")
	}
}

// TestLoginsOfflineRestoreKeepsFile: when nothing can be verified, the file stays usable.
func TestLoginsOfflineRestoreKeepsFile(t *testing.T) {
	phone, _ := newBareCore(t)
	imap, _ := json.Marshal(incomingMailCredential{Server: "127.0.0.1:1", Username: "bob", Password: lbIMAPPass})
	_ = phone.secrets.Put(genericMailSecretKey("imap:fixture"), string(imap))
	_ = phone.Store.UpsertAccount(phone.ctx, &store.Account{ID: "imap:fixture", Kind: "email", Network: gmail.IMAPNetwork, LoginID: "bob@example.com"})
	exp := lbDecode[loginsExportResult](t, lbCall(t, phone, "logins.export", map[string]string{"passphrase": lbPassphrase, "archive_digest": lbDigest}))
	desk, _ := newBareCore(t)
	params := map[string]any{"file": exp.File, "passphrase": lbPassphrase, "archive_digest": lbDigest}
	res := lbDecode[loginsRestoreResult](t, lbCall(t, desk, "logins.restore", params))
	if res.Consumed || len(res.Results) != 1 || res.Results[0].Status != "failed" || res.Results[0].Reason == "" {
		t.Fatalf("offline restore %+v", res)
	}
	lbNoSecrets(t, "the failure reason", []byte(res.Results[0].Reason))
	if r := lbCall(t, desk, "logins.preview", params); !r.OK {
		t.Fatalf("the file was used up by a restore that verified nothing: %s", r.Error)
	}
}

func lbSnapshot(t *testing.T, c *Core) string {
	t.Helper()
	accounts, err := c.Store.ListAccounts(c.ctx)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, a := range accounts {
		b.WriteString(a.ID + "|" + a.State + "\n")
		for _, k := range []string{gmailSecretKey(a.ID), genericMailSecretKey(a.ID), githubTokenKey(a.LoginID)} {
			v, _ := c.secrets.Get(k)
			b.WriteString(k + "=" + v + "\n")
		}
	}
	return b.String()
}

// TestEveryNetworkHasLoginTreatment: a new network must be classified before its sign-in can be
// listed in a sign-in file, so it is never copied by default.
func TestEveryNetworkHasLoginTreatment(t *testing.T) {
	ids := append(networks.IDs(), gmail.Network, gmail.IMAPNetwork, gmail.POP3Network, "github", "outlook")
	for _, id := range ids {
		if _, known := loginbundle.TreatmentOf(id); !known {
			t.Errorf("network %q has no sign-in transfer treatment in loginbundle", id)
		}
	}
}
