package gmail

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap"

	"most/core/store"
)

type smtpOutcomeTrace struct {
	mail       string
	recipients []string
	data       string
	quit       bool
}

// One transaction over loopback with distinguishable command and DATA reply boundaries.
func newOutcomeSMTP(t *testing.T, outcomes ...string) (string, <-chan smtpOutcomeTrace) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	result := make(chan smtpOutcomeTrace, len(outcomes))
	go func() {
		for _, outcome := range outcomes {
			result <- traceOutcomeSMTP(listener, outcome)
		}
	}()
	return listener.Addr().String(), result
}

func traceOutcomeSMTP(listener net.Listener, outcome string) (trace smtpOutcomeTrace) {
	conn, err := listener.Accept()
	if err != nil {
		return
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	input := bufio.NewScanner(conn)
	respond := func(line string) { _, _ = fmt.Fprint(conn, line+"\r\n") }
	respond("220 fixture.example ESMTP")
	for input.Scan() {
		line := input.Text()
		switch {
		case strings.HasPrefix(line, "EHLO "):
			respond("250-fixture.example\r\n250-AUTH PLAIN XOAUTH2\r\n250 SMTPUTF8")
		case strings.HasPrefix(line, "AUTH "):
			if outcome == "auth-refusal" {
				respond("535 authentication refused")
				return
			}
			respond("235 authenticated")
		case strings.HasPrefix(line, "MAIL FROM:"):
			trace.mail = line
			if outcome == "drop-envelope" {
				return
			}
			respond("250 sender accepted")
		case strings.HasPrefix(line, "RCPT TO:"):
			trace.recipients = append(trace.recipients, line)
			if outcome == "second-recipient-refusal" && len(trace.recipients) == 2 {
				respond("550 recipient refused")
			} else {
				respond("250 recipient accepted")
			}
		case line == "DATA":
			if outcome == "drop-before-data" {
				return
			}
			respond("354 enter mail")
			var data strings.Builder
			for input.Scan() && input.Text() != "." {
				data.WriteString(input.Text() + "\r\n")
			}
			trace.data = data.String()
			switch outcome {
			case "drop-acceptance":
				return
			case "negative-acceptance":
				respond("451 message not accepted")
				return
			case "unexpected-acceptance":
				respond("354 unexpected final reply")
				return
			default:
				respond("250 message accepted")
			}
		case line == "QUIT":
			trace.quit = true
			if outcome == "quit-refusal" {
				respond("500 cleanup failed")
			} else {
				respond("221 goodbye")
			}
			return
		default:
			respond("500 unrecognized command")
		}
	}
	return
}

func smtpTrace(t *testing.T, result <-chan smtpOutcomeTrace) smtpOutcomeTrace {
	t.Helper()
	select {
	case trace := <-result:
		return trace
	case <-time.After(6 * time.Second):
		t.Fatal("loopback SMTP did not finish")
		return smtpOutcomeTrace{}
	}
}

func TestNativeEmailKeepsSMTPOutcomeOnTheSubmittedItem(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		scenario, status string
		reachesDATA      bool
	}{
		{"auth-refusal", "failed", false},
		{"drop-envelope", "failed", false},
		{"second-recipient-refusal", "failed", false},
		{"drop-before-data", "failed", false},
		{"negative-acceptance", "failed", true},
		{"drop-acceptance", "uncertain", true},
		{"unexpected-acceptance", "uncertain", true},
		{"quit-refusal", "sent", true},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			addr, transcript := newOutcomeSMTP(t, tc.scenario)
			h := newHarness(t, addr)
			to := []Address{{Addr: "alice@example.test"}}
			cc := []Address{{Addr: "bob@example.test"}}
			item, err := h.acc.SendNew(ctx, to, cc, "A fixture subject", "A fixture body")
			if err != nil {
				t.Fatal(err)
			}
			trace := smtpTrace(t, transcript)
			if tc.reachesDATA != strings.Contains(trace.data, "A fixture body") {
				t.Fatalf("body reached wrong boundary for %s", tc.scenario)
			}
			if tc.scenario == "quit-refusal" && !trace.quit {
				t.Fatal("fixture did not cover cleanup after acceptance")
			}
			waitFor(t, "saved SMTP outcome", func() bool {
				got, _ := h.st.GetItem(ctx, item.ID)
				return got != nil && got.SendStatus != "pending"
			})
			got, err := h.st.GetItem(ctx, item.ID)
			if err != nil || got == nil || got.SendStatus != tc.status || got.NativeID != item.NativeID ||
				got.ConversationID != item.ConversationID || string(got.Payload) != string(item.Payload) {
				t.Fatalf("SMTP changed the submitted item or saved the wrong outcome: %+v, %v", got, err)
			}
		})
	}
}

func TestOutlookAcceptedDataSurvivesQuitFailure(t *testing.T) {
	addr, transcript := newOutcomeSMTP(t, "quit-refusal")
	h := newOutlookHarness(t, addr, nil)
	item, err := h.acc.SendNew(t.Context(), []Address{{Addr: "alice@example.test"}}, nil, "Test", "An Outlook fixture")
	if err != nil {
		t.Fatal(err)
	}
	if trace := smtpTrace(t, transcript); !trace.quit || !strings.Contains(trace.data, "An Outlook fixture") {
		t.Fatal("Outlook did not reach acceptance and cleanup")
	}
	waitFor(t, "saved Outlook acceptance", func() bool {
		got, _ := h.st.GetItem(t.Context(), item.ID)
		return got != nil && got.SendStatus == "sent"
	})
}

func TestSMTPEnvelopeBlindRecipientStaysOutOfMIME(t *testing.T) {
	addr, transcript := newOutcomeSMTP(t, "accepted")
	c, err := openSMTP(addr, false, true, AppPassword{Username: me, Password: appPass}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	recipients := []string{"alice@example.test", "bob@example.test", "blínd@example.test"}
	raw := mkMail(me, recipients[0], recipients[1], "Private envelope", "message@example.test", "", "A fixture body")
	if err := submitSMTP(c, me, recipients, raw); err != nil {
		t.Fatal(err)
	}
	if err := c.Quit(); err != nil {
		t.Fatal(err)
	}
	trace := smtpTrace(t, transcript)
	if !strings.Contains(trace.mail, " SMTPUTF8") || !slices.Equal(trace.recipients, []string{
		"RCPT TO:<alice@example.test>", "RCPT TO:<bob@example.test>", "RCPT TO:<blínd@example.test>",
	}) || strings.Contains(trace.data, recipients[2]) || strings.Contains(strings.ToLower(trace.data), "\r\nbcc:") {
		t.Fatal("the blind envelope recipient was lost or disclosed in MIME")
	}
}

func TestExactSentCopyConfirmsUncertainEmailAndWinsOverLateFailure(t *testing.T) {
	ctx := context.Background()
	for _, provider := range []Provider{GmailProvider, OutlookProvider, IMAPProvider} {
		t.Run(provider.Network, func(t *testing.T) {
			st := openStore(t)
			account := provider.Network + ":fixture@example.test"
			if err := st.UpsertAccount(ctx, &store.Account{ID: account, Network: provider.Network, Kind: "email"}); err != nil {
				t.Fatal(err)
			}
			a := New(Options{AccountID: account, Address: "fixture@example.test", Store: st, Provider: provider})
			const messageID = "fixture@example.test"
			conv, _, err := st.EnsureConversation(ctx, account+"/out/"+messageID, account, "email_thread")
			if err != nil {
				t.Fatal(err)
			}
			startedAt := time.Now().UnixMilli()
			it := &store.Item{NativeID: a.itemNativeID(messageID, ""), AccountID: account, ConversationID: conv,
				Kind: "email", FromMe: true, SendStatus: "pending", TS: startedAt - 1,
				Payload: []byte(`{"message_id":"fixture@example.test","text":"Body retained"}`)}
			if _, err = st.InsertItem(ctx, it, false); err != nil {
				t.Fatal(err)
			}
			active := &store.Item{NativeID: a.itemNativeID("active@example.test", ""), AccountID: account, ConversationID: conv,
				Kind: "email", FromMe: true, SendStatus: "pending", TS: startedAt,
				Payload: []byte(`{"message_id":"active@example.test","text":"Active attempt"}`)}
			definite := &store.Item{NativeID: a.itemNativeID("failed@example.test", ""), AccountID: account, ConversationID: conv,
				Kind: "email", FromMe: true, SendStatus: "failed", TS: startedAt - 2,
				Payload: []byte(`{"message_id":"failed@example.test","text":"Rejected attempt"}`)}
			for _, other := range []*store.Item{active, definite} {
				if _, err = st.InsertItem(ctx, other, false); err != nil {
					t.Fatal(err)
				}
			}
			changes, err := st.RecoverInterruptedEmailSends(ctx, startedAt)
			if err != nil || len(changes) != 1 || changes[0].NativeID != it.NativeID || changes[0].ConversationID != conv {
				t.Fatalf("startup touched the wrong email: %+v, %v", changes, err)
			}
			for _, other := range []*store.Item{active, definite} {
				got, err := st.GetItem(ctx, other.ID)
				if err != nil || got == nil || got.SendStatus != other.SendStatus {
					t.Fatalf("recovery changed a live or settled email: %+v, %v", got, err)
				}
			}
			if changes, err = st.RecoverInterruptedEmailSends(ctx, startedAt); err != nil || len(changes) != 0 {
				t.Fatalf("recovery changed the same email twice: %+v, %v", changes, err)
			}

			check := func(status string) {
				t.Helper()
				got, err := st.GetItem(ctx, it.ID)
				if err != nil || got == nil || got.ID != it.ID || got.NativeID != it.NativeID || got.SendStatus != status ||
					(status == "sent" && got.SendError != "") {
					t.Fatalf("wrong persisted email outcome: %+v, %v", got, err)
				}
				p, _ := DecodePayload(got.Payload)
				if p.MessageID != messageID || p.Text != "Body retained" {
					t.Fatal("reconciliation replaced the submitted body or identity")
				}
			}
			// Another folder, a different Message-ID, and a draft in a sent-labelled view give no proof.
			for _, evidence := range []*meta{
				{messageID: messageID},
				{messageID: "different@example.test", sentCopy: true},
				{messageID: messageID, sentCopy: true, flags: []string{imap.DraftFlag}},
			} {
				if err = a.applyKnown(ctx, []*meta{evidence}, 1, map[int64]bool{}); err != nil {
					t.Fatal(err)
				}
				check("uncertain")
			}
			evidence := &meta{messageID: messageID, sentCopy: !provider.GmailExtensions}
			if provider.GmailExtensions {
				evidence.labels, evidence.thrid = []string{sentLabel}, "fixture-thread"
			}
			if err = a.applyKnown(ctx, []*meta{evidence}, 1, map[int64]bool{}); err != nil {
				t.Fatal(err)
			}
			check("sent")
			if n, err := st.SetItemSendStatus(ctx, it.NativeID, "failed", "stale failure"); err != nil || n != 0 {
				t.Fatalf("late failure rewrote confirmation: %d, %v", n, err)
			}
			check("sent")
		})
	}
}

func TestNativeEmailRetryPreservesEnvelopeAndMIMEAfterDATARejection(t *testing.T) {
	addr, transcript := newOutcomeSMTP(t, "negative-acceptance", "drop-acceptance")
	h := newHarness(t, addr)
	ctx := t.Context()
	profile := store.EverythingProfile
	sendCtx := store.WithNativeSendProfile(ctx, profile)
	to := []Address{{Addr: "alice@example.test"}}
	cc := []Address{{Addr: "bob@example.test"}}
	bcc := []Address{{Addr: "blind@example.test"}}
	attachment := []byte("fixture attachment")
	item, err := h.acc.sendNew(sendCtx, to, cc, bcc, "Exact retry", "Keep this payload", 0,
		&store.PersonMultiSendAttachment{Mime: "text/plain", Name: "fixture.txt", Size: int64(len(attachment))}, attachment)
	if err != nil {
		t.Fatal(err)
	}
	itemID := item.ID
	first := smtpTrace(t, transcript)
	waitFor(t, "failed email is retryable", func() bool {
		item, _ = h.st.GetItem(ctx, itemID)
		return item != nil && item.SendStatus == "failed" && item.CanRetrySend
	})
	if _, err := h.acc.RetrySend(ctx, item, "another-profile"); err == nil {
		t.Fatal("retry was authorized in another profile")
	}
	h.acc.opts.SMTPAddr = "localhost:1"
	if _, err := h.acc.RetrySend(ctx, item, profile); err == nil {
		t.Fatal("retry accepted changed SMTP endpoint")
	}
	h.acc.opts.SMTPAddr = addr
	if got, err := h.acc.RetrySend(ctx, item, profile); err != nil || got.ID != item.ID {
		t.Fatalf("retry did not use the same item: %v", err)
	}
	second := smtpTrace(t, transcript)
	if first.mail != second.mail || first.data != second.data || !slices.Equal(first.recipients, second.recipients) ||
		!strings.Contains(second.data, "fixture.txt") || !strings.Contains(strings.ToLower(second.data), "\r\nmessage-id:") ||
		len(second.recipients) != 3 || !strings.Contains(second.recipients[2], bcc[0].Addr) ||
		strings.Contains(second.data, bcc[0].Addr) || strings.Contains(strings.ToLower(second.data), "\r\nbcc:") {
		t.Fatal("retry changed the SMTP transaction or leaked the blind recipient")
	}
	waitFor(t, "ambiguous retry settles", func() bool {
		item, _ = h.st.GetItem(ctx, itemID)
		return item != nil && item.SendStatus == "uncertain"
	})
	if got, err := h.acc.RetrySend(ctx, item, profile); err != nil || got.SendStatus != "uncertain" || got.CanRetrySend {
		t.Fatalf("an unconfirmed submission became retryable: %v", err)
	}
}
