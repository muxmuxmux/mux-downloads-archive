package api

import (
	"testing"
	"time"
)

// A share sends at most every 30 s and only after moving 25 m, with a heartbeat every 5 minutes
// while still (battery.md "Live location").
func TestLiveDue(t *testing.T) {
	last := time.Unix(1000, 0)
	cases := []struct {
		after time.Duration
		moved float64
		due   bool
	}{
		{10 * time.Second, 500, false},
		{31 * time.Second, 10, false},
		{31 * time.Second, 30, true},
		{4 * time.Minute, 0, false},
		{5 * time.Minute, 0, true},
	}
	for _, c := range cases {
		if got := liveDue(last.Add(c.after), last, c.moved); got != c.due {
			t.Errorf("after %v, moved %.0f m: due %v, want %v", c.after, c.moved, got, c.due)
		}
	}
}

func TestGeoDistance(t *testing.T) {
	// 0.001° of latitude is about 111 m.
	if d := geoDistanceM(48.144, 17.1078, 48.145, 17.1078); d < 105 || d > 117 {
		t.Fatalf("distance %.1f m", d)
	}
	if !validLivePoint(48.144, 17.1078) || validLivePoint(0, 0) || validLivePoint(91, 0) {
		t.Fatal("point validation")
	}
}

// A share longer than 8 hours never starts, and a share that is not running takes no updates.
func TestLiveShareRefusals(t *testing.T) {
	c := &Core{}
	if _, err := c.startLiveShare(1, 48.144, 17.1078, 9*time.Hour); err == nil {
		t.Fatal("a share longer than 8 hours started")
	}
	if _, err := c.updateLiveShare("live-1", 48.144, 17.1078); err == nil {
		t.Fatal("an update for no share was accepted")
	}
	if err := c.stopLiveShare("live-1"); err != nil {
		t.Fatalf("stopping no share: %v", err)
	}
	if got := c.listLiveShares(); len(got) != 0 {
		t.Fatalf("shares %v", got)
	}
}
