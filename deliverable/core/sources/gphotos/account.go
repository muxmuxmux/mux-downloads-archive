package gphotos

import (
	"context"
	"fmt"
	"strings"

	"most/core/store"
)

// The Accounts page entry (google-photos.md "On the Accounts page"): one account, gphotos:takeout,
// whose status line is the index in numbers.

// AccountState is the account's state while it holds an index or waits for one.
const AccountState = "CONNECTED"

// SignInState is the account's state while an export waits for the user to sign in to Google
// again (login-and-health.md): the Accounts badge offers Sign in again.
const SignInState = "BAD_CREDENTIALS"

// SignInError is the account's error text in that state.
const SignInError = "Sign in to download the new Google Photos export"

// AutoPrefix keys an export's automatic start in the gphotos preferences: "started", "sign_in"
// (Google wants a new sign-in), "browser" (the parts are opened in the browser) or "expired".
const AutoPrefix = "auto:"

// SignInNeeded reports whether an export waits for a new sign-in: one whose automatic start Google
// refused, or a downloaded part that Google refused, while its links still work.
func SignInNeeded(ctx context.Context, st *store.Store) bool {
	var n int
	if err := st.DB.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM most_pref WHERE scope = 'gphotos' AND key LIKE 'auto:%' AND value = 'sign_in') +
		(SELECT COUNT(*) FROM most_gphotos_part WHERE state = ? AND origin = ? AND export_id <> '' AND error <> ?)`,
		StateSignIn, OriginDownload, RestartHandoverError).Scan(&n); err != nil {
		return false
	}
	return n > 0
}

// ClearSignIn settles an export whose download is making progress, so its session works: its
// automatic start is "started", and its parts still marked as waiting for a sign-in (left from a
// restart or an earlier refusal) wait as stopped instead, to be resumed. The account is then no
// longer in trouble for it.
func ClearSignIn(ctx context.Context, st *store.Store, exportID string, now int64) (bool, error) {
	if exportID == "" {
		return false, nil
	}
	r1, err := st.DB.ExecContext(ctx, `UPDATE most_pref SET value = 'started' WHERE scope = 'gphotos' AND key = ? AND value IN ('sign_in', 'browser')`,
		AutoPrefix+exportID)
	if err != nil {
		return false, err
	}
	r2, err := st.DB.ExecContext(ctx, `UPDATE most_gphotos_part SET state = ?, error = 'Stopped', updated_ts = ? WHERE export_id = ? AND state = ?`,
		StateQueued, now, exportID, StateSignIn)
	if err != nil {
		return false, err
	}
	n1, _ := r1.RowsAffected()
	n2, _ := r2.RowsAffected()
	return n1+n2 > 0, nil
}

// ExpireSignIn settles an export whose links expired while it waited for a sign-in: its automatic
// start is "expired" and its refused parts fail, so the account is no longer in trouble for it.
func ExpireSignIn(ctx context.Context, st *store.Store, exportID string, now int64) error {
	if _, err := st.DB.ExecContext(ctx, `UPDATE most_pref SET value = 'expired' WHERE scope = 'gphotos' AND key = ? AND value IN ('sign_in', 'browser')`,
		AutoPrefix+exportID); err != nil {
		return err
	}
	_, err := st.DB.ExecContext(ctx, `UPDATE most_gphotos_part SET state = ?, error = ?, updated_ts = ? WHERE export_id = ? AND state = ?`,
		StateFailed, "The export's links expired before it could be downloaded; the next export will try again", now, exportID, StateSignIn)
	return err
}

// EnsureAccount creates the Google Photos account if there is none, and refreshes its status.
func EnsureAccount(ctx context.Context, st *store.Store) error {
	if err := st.UpsertAccount(ctx, &store.Account{ID: AccountID, Kind: "photos", Network: Network, LoginID: "takeout",
		RemoteName: "Google Photos", State: AccountState}); err != nil {
		return err
	}
	return RefreshAccount(ctx, st)
}

// RefreshAccount sets the account's status line: "934 photos · 11 people · 32 places", and the
// parts being read. It does nothing without the account.
func RefreshAccount(ctx context.Context, st *store.Store) error {
	s, err := IndexStats(ctx, st)
	if err != nil {
		return err
	}
	ps, err := Parts(ctx, st)
	if err != nil {
		return err
	}
	state, msg := AccountState, ""
	if SignInNeeded(ctx, st) {
		state, msg = SignInState, SignInError
	}
	_, err = st.SetAccountState(ctx, AccountID, state, msg, StatusLine(s, ps), "")
	return err
}

// StatusLine is the account's status in words.
func StatusLine(s Stats, parts []*Part) string {
	if s.Photos == 0 && len(parts) == 0 {
		return "No export read yet"
	}
	line := plural(s.Photos, "photo", "photos") + " · " + plural(s.People, "person", "people") + " · " + plural(s.Places, "place", "places")
	var reading, waiting, paused, failed, done int
	for _, p := range parts {
		switch p.State {
		case StateReading:
			reading++
		case StateWaiting, StateQueued:
			waiting++
		case StateSignIn:
			if p.ResumeInBrowser {
				paused++
			} else {
				failed++
			}
		case StateFailed:
			failed++
		case StateDone:
			done++
		}
	}
	var extra []string
	if reading+waiting > 0 {
		extra = append(extra, fmt.Sprintf("reading %d of %d parts", done+1, done+reading+waiting))
	}
	if paused > 0 {
		extra = append(extra, fmt.Sprintf("%d to resume", paused))
	}
	if failed > 0 {
		extra = append(extra, fmt.Sprintf("%d need attention", failed))
	}
	if len(extra) > 0 {
		line += " · " + strings.Join(extra, " · ")
	}
	return line
}

// RemoveAccount deletes the account; Forget calls it.
func RemoveAccount(ctx context.Context, st *store.Store) error {
	return st.DeleteAccountData(ctx, AccountID)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
