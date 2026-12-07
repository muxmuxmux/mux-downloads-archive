package exports

import (
	"context"
	"errors"
	"testing"

	"most/core/sources/gmail"
)

func TestReadyOnlyStartsAuthenticatedAccount(t *testing.T) {
	safe := Ready{ID: "example", Time: 10, Mail: ReadyMail{
		MailboxNetwork: "gmail", MailboxAddress: "alice@example.com", From: "notices@example.net",
		To:   []gmail.Address{{Addr: "alice@example.com"}},
		Auth: &gmail.AuthResult{Server: "mx.google.com", DMARC: "pass", Domain: "example.net"},
	}}
	for _, tc := range []struct {
		name, account, mailbox string
		noProof, stageFails    bool
		prev                   ReadyState
		want                   ReadyState
	}{
		{name: "matched", account: "Alice@example.com", mailbox: "gmail", want: ReadyStarted},
		{name: "another account", account: "bob@example.com", mailbox: "gmail"},
		{name: "missing authentication", account: "alice@example.com", mailbox: "gmail", noProof: true},
		{name: "untrusted mailbox", account: "alice@example.com", mailbox: "imap"},
		{name: "already started", account: "alice@example.com", mailbox: "gmail", prev: ReadyStarted},
		{name: "failed staging keeps retryable", account: "alice@example.com", mailbox: "gmail", stageFails: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			notice := safe
			notice.Mail.MailboxNetwork = tc.mailbox
			if tc.noProof {
				notice.Mail.Auth = nil
			}
			staged := false
			got, n := StartReady(context.Background(), notice, tc.account, 0, tc.prev, true, ReadyProvider[string]{
				Resolve: func(context.Context) ([]string, error) { return []string{"part-1", "part-2"}, nil },
				Stage: func(_ context.Context, parts []string) error {
					if tc.stageFails {
						return errors.New("disk busy")
					}
					staged = len(parts) == 2
					return nil
				},
				Start: func(parts []string) int {
					if !staged {
						t.Fatal("workers started before the full archive was staged")
					}
					return len(parts)
				},
			})
			if got != tc.want || (got == ReadyStarted && n != 2) || (got != ReadyStarted && n != 0) {
				t.Errorf("state %q, queued %d", got, n)
			}
		})
	}
}
