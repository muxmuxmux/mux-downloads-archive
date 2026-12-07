package github

import (
	"context"
	"testing"
	"time"
)

func TestInboxWeeklyUsesPersistedPollAndIgnoresEarlyWakes(t *testing.T) {
	f := newFixture(t)
	f.poll(t)
	a := f.acc
	a.SetPollCadence(PollWeekly)
	a.SetForeground(true)
	a.Kick()
	if a.wakePoll || !a.NextDue().Equal(f.now.Add(7*24*time.Hour)) {
		t.Fatalf("weekly cadence changed on wake: %v", a.NextDue())
	}
	a = New(Options{Login: f.acc.Login(), Store: f.s, PollCadence: PollWeekly})
	if !a.resume(context.Background()) || !a.NextDue().Equal(time.UnixMilli(f.now.UnixMilli()).Add(7*24*time.Hour)) {
		t.Fatalf("weekly cadence did not resume from stored cursor: %v", a.NextDue())
	}
}

func TestInboxOnDemandAndOffRespectExplicitRequestAndPollFloor(t *testing.T) {
	f := newFixture(t)
	f.poll(t)
	a := f.acc
	a.SetPollCadence(PollOnDemand)
	a.Kick()
	if !a.NextDue().IsZero() || a.wakePoll {
		t.Fatal("on-demand mode scheduled an automatic poll")
	}
	if err := a.SyncNow(); err != nil {
		t.Fatal(err)
	}
	wait, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if a.waitForPoll(wait, false) {
		t.Fatal("explicit request bypassed the provider poll floor")
	}
	a.SetPollCadence(PollOff)
	if a.manualPoll || a.SyncNow() == nil || !a.NextDue().IsZero() {
		t.Fatal("off mode retained or allowed a request")
	}
	a.SetPollCadence(PollOnDemand)
	a.lastPoll = f.now.Add(-2 * time.Minute)
	if err := a.SyncNow(); err != nil {
		t.Fatal(err)
	}
	if err := a.SyncNow(); err != nil {
		t.Fatal(err)
	}
	if !a.waitForPoll(context.Background(), false) || a.manualPoll || !a.pollRunning {
		t.Fatal("explicit requests did not coalesce into one claim")
	}
	if err := a.SyncNow(); err != nil || a.manualPoll {
		t.Fatal("request during a poll should join it")
	}
}
