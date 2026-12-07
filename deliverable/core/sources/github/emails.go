package github

import (
	"context"
	"slices"
	"sort"
)

// Email keys from GitHub (github.md "Matching"): a public profile email, or a commit email GitHub
// linked to the login, becomes an email key of the login's identity, so people.md's rule 1 merges
// it with the person's other addresses. An email GitHub linked to two different logins is shared and
// is a key of neither.

const emailsKey = "gh/people/emails"

// addEmailKey records that GitHub linked email to login and makes it the identity's key unless
// another login has it too. It reports whether the email is the identity's key now.
func (a *Account) addEmailKey(ctx context.Context, id int64, login, email string) (bool, error) {
	st := a.opts.Store
	seen := map[string][]string{}
	if _, err := st.SourceStateJSON(ctx, a.opts.AccountID, emailsKey, &seen); err != nil {
		return false, err
	}
	logins := seen[email]
	if !slices.Contains(logins, login) {
		logins = append(logins, login)
		sort.Strings(logins)
		seen[email] = logins
		if err := st.SetSourceStateJSON(ctx, a.opts.AccountID, emailsKey, seen); err != nil {
			return false, err
		}
	}
	if len(logins) > 1 {
		// Shared: a key of none of them.
		for _, l := range logins {
			other, _, err := st.EnsureIdentity(ctx, Network, l, "")
			if err != nil {
				return false, err
			}
			if err = st.RemoveIdentityKey(ctx, other, "email", email); err != nil {
				return false, err
			}
		}
		if len(logins) == 2 && logins[0] != logins[1] {
			a.log.Info().Msg("A GitHub email is linked to two logins; it links neither")
		}
		return false, nil
	}
	return true, st.AddIdentityKey(ctx, id, "email", email)
}
