package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"most/core/diagnostics"
	"most/core/feedback"
	"most/core/muxai"
	"most/core/store"
	tb "most/core/toolbroker"
)

type feedbackSend struct {
	accountID, subject string
	rep                *feedbackReport
}

// newFeedbackFixture has a Gmail account that can send, a POP account that cannot, and a core
// log with secrets and personal data in it.
func newFeedbackFixture(t *testing.T) (*mcpFixture, *[]feedbackSend) {
	t.Helper()
	f := newMCPFixture(t)
	ctx := context.Background()
	f.c.cfg.DataDir = t.TempDir()
	f.c.diag = diagnostics.New(filepath.Join(f.c.cfg.DataDir, "logs"), f.c.now)
	_ = f.s.UpsertAccount(ctx, &store.Account{ID: "gmail:me", Kind: "email", Network: "gmail", State: "connected"})
	_ = f.s.UpsertAccount(ctx, &store.Account{ID: "pop:me", Kind: "email", Network: "pop3", State: "connected"})
	f.c.mcp.emailSenders = func(string) ([]emailAccountInfo, error) {
		return []emailAccountInfo{{ID: "gmail:me", Address: "alice@example.com"}}, nil
	}
	sent := &[]feedbackSend{}
	f.c.mcp.sendFeedback = func(_ context.Context, accountID, subject string, rep *feedbackReport) (*store.Item, error) {
		*sent = append(*sent, feedbackSend{accountID, subject, rep})
		return &store.Item{ID: 91, SendStatus: "pending"}, nil
	}
	logs := filepath.Join(f.c.cfg.DataDir, "logs")
	if err := os.MkdirAll(logs, 0o700); err != nil {
		t.Fatal(err)
	}
	lines := []string{
		`{"level":"info","time":"2026-12-02T09:00:00Z","message":"Connected","access_token":"ya29.secretvalue"}`,
		`{"level":"warn","time":"2026-12-02T09:05:00Z","network":"signal","body":"Lunch at noon?","sender":"+16135550142","message":"Send failed"}`,
	}
	if err := os.WriteFile(filepath.Join(logs, "most.log"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return f, sent
}

// assistant opens a foreground mux assistant turn whose user asked to send feedback.
func (f *mcpFixture) assistant(t *testing.T, id string, pol tb.Policy, intent bool) tb.Principal {
	t.Helper()
	p, err := f.c.broker.Open(tb.Session{Source: tb.SourceMuxAI, ID: id, Grant: tb.Grant{Profiles: []string{store.GlobalProfile},
		AllAccounts: true, Scopes: append(slices.Clone(tb.ReadScopes), muxai.ScopeFeedbackSend), Policy: pol}})
	if err != nil {
		t.Fatal(err)
	}
	if intent {
		if err := f.c.broker.SetIntent(p, muxai.DeriveIntent("report a bug: search is slow").FeedbackScopes()); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func feedbackArgsMap(extra map[string]any) map[string]any {
	m := map[string]any{"profile_id": store.GlobalProfile, "message": "Search is slow; mail to bob@example.com failed with token=abc123secret",
		"from_account": "gmail:me"}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

func cardOf(t *testing.T, f *mcpFixture, r *tb.Result) (feedbackCard, string) {
	t.Helper()
	if r.Proposal == nil {
		t.Fatalf("no card: %+v", r.Error)
	}
	p, ok := f.c.broker.Proposal(r.Proposal.ID)
	if !ok {
		t.Fatal("proposal gone")
	}
	var card feedbackCard
	if err := json.Unmarshal(p.Review.Detail, &card); err != nil {
		t.Fatal(err)
	}
	return card, p.Review.Summary
}

func TestSendFeedbackNeedsAnEligibleFromAccount(t *testing.T) {
	f, sent := newFeedbackFixture(t)
	p := f.assistant(t, "turn-fb1", nil, true)
	for _, args := range []map[string]any{
		feedbackArgsMap(map[string]any{"from_account": ""}),
		feedbackArgsMap(map[string]any{"from_account": "pop:me"}),
		feedbackArgsMap(map[string]any{"from_account": "signal:me"}),
	} {
		r := f.call(t, p, "mux.send_feedback", args)
		if r.Error == nil || r.Error.Class != tb.ErrInvalidArgument || !strings.Contains(r.Error.Message, "gmail:me (alice@example.com)") ||
			strings.Contains(r.Error.Message, "pop:me") || r.Proposal != nil {
			t.Fatalf("%v = %+v", args["from_account"], r)
		}
	}
	f.c.mcp.emailSenders = func(string) ([]emailAccountInfo, error) { return nil, nil }
	if r := f.call(t, p, "mux.send_feedback", feedbackArgsMap(nil)); r.Error == nil || !strings.Contains(r.Error.Message, "no email account can send") {
		t.Fatalf("no senders = %+v", r)
	}
	if len(*sent) != 0 {
		t.Fatal("sent without an eligible account")
	}
}

func TestSendFeedbackCardAndRedaction(t *testing.T) {
	f, sent := newFeedbackFixture(t)
	p := f.assistant(t, "turn-fb2", nil, true)
	r := f.call(t, p, "mux.send_feedback", feedbackArgsMap(nil))
	card, summary := cardOf(t, f, r)
	if !strings.HasPrefix(summary, "Send feedback to mux.feedback@smotana.com from alice@example.com · logs, diagnostics, device, account health · ") ||
		!strings.HasSuffix(summary, card.SizeLabel) || !strings.HasSuffix(card.SizeLabel, " B") && !strings.HasSuffix(card.SizeLabel, " KB") {
		t.Fatalf("summary = %q", summary)
	}
	if card.To != feedback.Address || card.From != "alice@example.com" || card.Subject != feedback.Subject || card.LogLines != 2 ||
		card.LogFrom != "2026-12-02T09:00:00Z" || card.LogTo != "2026-12-02T09:05:00Z" || card.PersonalData != "masked" ||
		!slices.Equal(card.Unavailable, []string{"app log", "screenshot"}) || card.ReportSHA256 == "" {
		t.Fatalf("card = %+v", card)
	}
	if strings.Contains(card.Message, "bob@example.com") || strings.Contains(card.Message, "abc123secret") || !strings.Contains(card.Message, "Search is slow") {
		t.Fatalf("card message = %q", card.Message)
	}
	var names []string
	for _, fi := range card.Files {
		names = append(names, fi.Name)
	}
	if !slices.Equal(names, []string{"report.txt", "app.json", "device.json", "health.json", "diagnostics.json", "logs/core.log"}) {
		t.Fatalf("files = %v", names)
	}
	// The same call reuses the same report, so the card and the tap agree.
	r2 := f.call(t, p, "mux.send_feedback", feedbackArgsMap(map[string]any{"request_id": "again"}))
	if c2, _ := cardOf(t, f, r2); c2.ReportSHA256 != card.ReportSHA256 {
		t.Fatal("the report changed between calls")
	}
	if len(*sent) != 0 {
		t.Fatal("sent before approval")
	}
	ref, err := f.c.broker.Approve(r.Proposal.ID)
	if err != nil {
		t.Fatal(err)
	}
	out := f.c.broker.ExecuteApproved(context.Background(), ref)
	if out.Error != nil || len(*sent) != 1 {
		t.Fatalf("execute = %+v sent=%d", out.Error, len(*sent))
	}
	var res map[string]any
	_ = json.Unmarshal(out.Data, &res)
	if res["status"] != "pending" || res["message_id"] != "91" || res["note"] != "Queued is not delivered." {
		t.Fatalf("result = %v", res)
	}
	got := (*sent)[0]
	if got.accountID != "gmail:me" || got.subject != feedback.Subject || got.rep.digest != card.ReportSHA256 || got.rep.zipName != card.Attachment {
		t.Fatalf("sent = %+v", got)
	}
	files := unzipFeedback(t, got.rep.zip)
	all := ""
	for name, body := range files {
		if !strings.HasPrefix(name, feedback.Folder) {
			t.Fatalf("entry %s", name)
		}
		all += body
	}
	for _, leak := range []string{"ya29.secretvalue", "abc123secret", "bob@example.com", "Lunch at noon?", "6135550142"} {
		if strings.Contains(all, leak) || strings.Contains(got.rep.body, leak) {
			t.Errorf("leaked %q", leak)
		}
	}
	report := files[feedback.Folder+"report.txt"]
	for _, want := range []string{"Personal data: masked", "App log: not included", "Screenshot: unavailable", "Search is slow"} {
		if !strings.Contains(report, want) {
			t.Errorf("report.txt lacks %q:\n%s", want, report)
		}
	}
	if !strings.Contains(files[feedback.Folder+"app.json"], `"version": "`+Version+`"`) {
		t.Errorf("app.json = %s", files[feedback.Folder+"app.json"])
	}
}

func unzipFeedback(t *testing.T, b []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, zf := range zr.File {
		rc, _ := zf.Open()
		body, _ := io.ReadAll(rc)
		_ = rc.Close()
		out[zf.Name] = string(body)
	}
	return out
}

func TestSendFeedbackIncludeFlagsSelectFiles(t *testing.T) {
	f, _ := newFeedbackFixture(t)
	p := f.assistant(t, "turn-fb3", nil, true)
	r := f.call(t, p, "mux.send_feedback", feedbackArgsMap(map[string]any{"recent_logs": false, "diagnostics_snapshot": false,
		"device_os": false, "account_health": false, "screenshot": false, "app_version": false}))
	card, summary := cardOf(t, f, r)
	var names []string
	for _, fi := range card.Files {
		names = append(names, fi.Name)
	}
	if !slices.Equal(names, []string{"report.txt", "app.json"}) || card.LogLines != 0 || len(card.Unavailable) != 0 ||
		!slices.Equal(card.Included, []string{"app version"}) {
		t.Fatalf("card = %+v", card)
	}
	if summary != "Send feedback to mux.feedback@smotana.com from alice@example.com · "+card.SizeLabel {
		t.Fatalf("summary = %q", summary)
	}
	r = f.call(t, p, "mux.send_feedback", feedbackArgsMap(map[string]any{"include_personal_data": true, "subject": "Search bug"}))
	card, summary = cardOf(t, f, r)
	if card.PersonalData != "included" || card.Subject != "Search bug" || !strings.Contains(card.Message, "bob@example.com") ||
		strings.Contains(card.Message, "abc123secret") || !strings.Contains(summary, "personal data") {
		t.Fatalf("personal card = %+v %q", card, summary)
	}
}

func TestSendFeedbackFollowsPolicyAndNeedsIntent(t *testing.T) {
	f, sent := newFeedbackFixture(t)
	ctx := context.Background()
	allow := tb.Policy{tb.GroupSend: tb.DecisionAllow}
	p := f.assistant(t, "turn-fb4", allow, true)
	if r := f.call(t, p, "mux.send_feedback", feedbackArgsMap(nil)); r.Error != nil || r.Proposal != nil || len(*sent) != 1 {
		t.Fatalf("under Allow = %+v", r)
	}
	personal := feedbackArgsMap(map[string]any{"include_personal_data": true})
	if r := f.call(t, p, "mux.send_feedback", personal); r.Error == nil || r.Error.Class != tb.ErrDenied || len(*sent) != 1 {
		t.Fatalf("personal data under Allow = %+v", r)
	}
	q := f.assistant(t, "turn-fb5", allow, false)
	if r := f.call(t, q, "mux.send_feedback", feedbackArgsMap(nil)); r.Error == nil || r.Error.Class != tb.ErrApprovalRequired || r.Proposal != nil {
		t.Fatalf("without intent = %+v", r)
	}
	if err := f.c.broker.SetPolicy(p, tb.Policy{tb.GroupSend: tb.DecisionNever}); err != nil {
		t.Fatal(err)
	}
	if r := f.call(t, p, "mux.send_feedback", feedbackArgsMap(nil)); r.Error == nil || r.Error.Class != tb.ErrNotFound || r.Proposal != nil {
		t.Fatalf("under Never = %+v", r)
	}
	if err := f.c.broker.SetPolicy(p, tb.Policy{tb.GroupSend: tb.DecisionAsk}); err != nil {
		t.Fatal(err)
	}
	r := f.call(t, p, "mux.send_feedback", personal)
	if r.Proposal == nil || r.Proposal.Group != tb.GroupSend {
		t.Fatalf("under Ask = %+v", r)
	}
	if err := f.c.broker.Decline(r.Proposal.ID); err != nil {
		t.Fatal(err)
	}
	if len(*sent) != 1 {
		t.Fatal("sent after decline")
	}
	r = f.call(t, p, "mux.send_feedback", personal)
	ref, err := f.c.broker.Approve(r.Proposal.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r := f.c.broker.ExecuteApproved(ctx, ref); r.Error != nil || len(*sent) != 2 {
		t.Fatalf("explicitly approved personal data = %+v", r)
	}
}

func TestSendFeedbackIsHiddenFromMCPAndBackgroundTurns(t *testing.T) {
	f, sent := newFeedbackFixture(t)
	ctx := context.Background()
	allow := tb.Policy{tb.GroupSend: tb.DecisionAllow}
	scopes := append(append(slices.Clone(tb.ReadScopes), tb.ActionScopes...), muxai.ScopeFeedbackSend)
	for _, src := range []tb.Source{tb.SourceMCPClient, tb.SourceMuxAIBackground} {
		p, err := f.c.broker.Open(tb.Session{Source: src, ID: "s-" + string(src), Grant: tb.Grant{Profiles: []string{store.GlobalProfile},
			AllAccounts: true, Scopes: scopes, Policy: allow}, Limits: tb.Limits{ReadsPerMinute: 1000, ReadBurst: 1000}})
		if err != nil {
			t.Fatal(err)
		}
		_ = f.c.broker.SetIntent(p, []tb.Scope{muxai.ScopeFeedbackSend})
		ds, err := f.c.broker.List(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range ds {
			if d.Name == "mux.send_feedback" {
				t.Fatalf("%s lists mux.send_feedback", src)
			}
		}
		if r := f.call(t, p, "mux.send_feedback", feedbackArgsMap(nil)); r.Error == nil || r.Error.Class != tb.ErrNotFound || r.Proposal != nil {
			t.Fatalf("%s call = %+v", src, r)
		}
	}
	if len(*sent) != 0 {
		t.Fatal("sent")
	}
	for _, d := range []tb.Decision{tb.DecisionAllow, tb.DecisionAsk} {
		p := f.assistant(t, "turn-fb6-"+string(d), tb.Policy{tb.GroupSend: d}, true)
		ds, err := f.c.broker.List(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, desc := range ds {
			if desc.Name == "mux.send_feedback" {
				found = desc.NeedsApproval == (d == tb.DecisionAsk) && desc.Group == tb.GroupSend
			}
		}
		if !found {
			t.Fatalf("the mux assistant sees the wrong approval policy under %s", d)
		}
	}
}
