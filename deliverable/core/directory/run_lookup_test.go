package directory

import (
	"context"
	"errors"
	"testing"
)

// An extra request a lookup needs runs under the account's lookup budget and backoff, and is
// recorded like a lookup.
func TestRunLookupSpendsTheLookupBudget(t *testing.T) {
	ctx := context.Background()
	l := &Live{Store: openStore(t), Now: newClock().now}
	ft := &fakeTarget{network: "linkedin", account: "linkedin:fixture"}
	calls := 0
	call := func(context.Context) error { calls++; return nil }
	budget := PolicyOf("linkedin").LookupDay
	for i := 0; i < budget; i++ {
		if err := l.RunLookup(ctx, ft, call); err != nil {
			t.Fatalf("lookup %d: %v", i, err)
		}
	}
	if err := l.RunLookup(ctx, ft, call); !errors.Is(err, ErrLookupLimited) || calls != budget {
		t.Fatalf("over budget: err %v after %d calls", err, calls)
	}
	st, err := LoadState(ctx, l.Store, ft.account, ft.network)
	if err != nil || st.UsedToday(l.now(), "lookup") != budget {
		t.Fatalf("recorded lookups = %d, %v", st.UsedToday(l.now(), "lookup"), err)
	}
}

func TestCandidateSearchSharesTypeaheadBudget(t *testing.T) {
	ctx := context.Background()
	l := &Live{Store: openStore(t), Now: newClock().now}
	target := &fakeTarget{network: "linkedin", account: "linkedin:fixture", search: true}
	calls := 0
	for range PolicyOf("linkedin").SearchMin {
		if err := l.RunCandidateSearch(ctx, target, func(context.Context) error {
			calls++
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if result := l.run(ctx, "fixture", target, "Alice Fixture", false, false, nil); result.State != "limited" {
		t.Fatalf("normal typeahead after candidate searches: %+v", result)
	}
	st, err := LoadState(ctx, l.Store, target.account, target.network)
	if err != nil || st.UsedToday(l.now(), "search") != calls || st.UsedToday(l.now(), "lookup") != 0 {
		t.Fatalf("candidate search accounting: %+v, %v", st, err)
	}
}
