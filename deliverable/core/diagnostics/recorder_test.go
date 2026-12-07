package diagnostics

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time          { return c.t }
func (c *clock) advance(d time.Duration) { c.t = c.t.Add(d) }
func newClock() *clock                   { return &clock{t: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)} }

func TestSlowCallsAreCountedAndRecordedAtMostEveryTenMinutes(t *testing.T) {
	c := newClock()
	r := New(t.TempDir(), c.now)
	r.Call("hub.threads", 20*time.Millisecond)
	r.Call("hub.threads", 900*time.Millisecond)
	c.advance(time.Minute)
	r.Call("hub.threads", 700*time.Millisecond)
	if got := r.Issues(0); len(got) != 1 || got[0].Kind != KindSlowCall || got[0].Source != "hub.threads" || got[0].DurationMS != 900 {
		t.Fatalf("issues = %+v", got)
	}
	c.advance(10 * time.Minute)
	r.Call("hub.threads", 600*time.Millisecond)
	if got := r.Issues(0); len(got) != 2 || got[0].Count != 3 {
		t.Fatalf("issues = %+v", got)
	}
	m := r.Summary().Methods[0]
	if m.Method != "hub.threads" || m.Calls != 4 || m.Slow != 3 || m.MaxMS != 900 {
		t.Fatalf("method stat = %+v", m)
	}
}

func TestEventBurstIsRecordedOncePerWindow(t *testing.T) {
	c := newClock()
	r := New("", c.now)
	for range BurstEvents * 2 {
		r.Event("item.added")
	}
	c.advance(BurstWindow)
	for range BurstEvents {
		r.Event("item.added")
	}
	got := r.Issues(0)
	if len(got) != 1 || got[0].Kind != KindEventBurst || got[0].Source != "item.added" {
		t.Fatalf("issues = %+v", got)
	}
	if ev := r.Summary().Events[0]; ev.Count != BurstEvents*3 {
		t.Fatalf("event count = %+v", ev)
	}
}

func TestBatteryDrainWithTheScreenOff(t *testing.T) {
	c := newClock()
	r := New("", c.now)
	r.Battery(80, false, false)
	c.advance(time.Hour)
	r.Battery(74, false, false) // the same stretch continues
	c.advance(time.Hour)
	r.Battery(70, false, true) // the screen turns on: 10 % over 2 h
	d := r.Summary().DrainOff
	if d == nil || d.Used != 10 || d.Minutes != 120 || d.PerHour != 5 {
		t.Fatalf("drain = %+v", d)
	}
	if got := r.Issues(0); len(got) != 1 || got[0].Kind != KindBatteryDrain {
		t.Fatalf("issues = %+v", got)
	}
	// Charging and short stretches record nothing.
	r.Battery(70, true, false)
	c.advance(10 * time.Minute)
	r.Battery(69, false, false)
	c.advance(10 * time.Minute)
	r.Battery(68, false, true)
	if got := r.Issues(0); len(got) != 1 {
		t.Fatalf("issues = %+v", got)
	}
	c.advance(40 * time.Minute)
	r.Battery(64, false, false)
	if d := r.Summary().DrainOn; d == nil || !d.ScreenOn || d.Used != 4 {
		t.Fatalf("drain on = %+v", d)
	}
}

func TestPlatformKindsOnlyAndClipping(t *testing.T) {
	r := New("", nil)
	if err := r.Record(Issue{Kind: KindSlowCall}); err == nil {
		t.Fatal("a core kind from the platform was accepted")
	}
	if err := r.Record(Issue{Kind: KindFrames, Count: -1}); err == nil {
		t.Fatal("a negative count was accepted")
	}
	if err := r.Record(Issue{Kind: KindCrash, Source: "app", Detail: strings.Repeat("é", 400)}); err != nil {
		t.Fatal(err)
	}
	got := r.Issues(1)[0]
	if len(got.Detail) > maxDetail+len("…") || !strings.HasSuffix(got.Detail, "…") || got.TS == 0 {
		t.Fatalf("issue = %+v", got)
	}
}

func TestIssuesSurviveARestartRollAndClear(t *testing.T) {
	dir := t.TempDir()
	r := New(dir, nil)
	big := strings.Repeat("x", maxDetail)
	for i := range 1200 {
		if err := r.Record(Issue{Kind: KindFrames, Source: "hub", Detail: big, Count: i}); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{fileName, rolledFileName} {
		fi, err := os.Stat(filepath.Join(dir, name))
		if err != nil || fi.Size() > RollBytes {
			t.Fatalf("%s: %v %v", name, fi, err)
		}
	}
	again := New(dir, nil)
	got := again.Issues(MaxIssues + 10)
	if len(got) != MaxIssues || got[0].Count != 1199 {
		t.Fatalf("read back %d issues, newest %+v", len(got), got[0])
	}
	if err := again.Clear(); err != nil {
		t.Fatal(err)
	}
	if len(New(dir, nil).Issues(0)) != 0 {
		t.Fatal("issues remain after Clear")
	}
}

func TestNilRecorderRecordsNothing(t *testing.T) {
	var r *Recorder
	r.Call("x", time.Second)
	r.Event("x")
	r.Reconnect("telegram", "x")
	r.Battery(50, false, false)
	if r.Issues(0) == nil || r.Record(Issue{Kind: KindCrash}) != nil || r.Clear() != nil {
		t.Fatal("nil recorder")
	}
	_ = r.Summary()
}

func TestClosedRecorderWritesNoFile(t *testing.T) {
	dir := t.TempDir()
	r := New(dir, nil)
	r.Close()
	if err := r.Record(Issue{Kind: KindCrash}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, fileName)); !os.IsNotExist(err) {
		t.Fatalf("file after Close: %v", err)
	}
	if len(r.Issues(0)) != 1 {
		t.Fatal("the issue is not kept in memory")
	}
}

func TestTransfersAreCountedBySource(t *testing.T) {
	r := New("", nil)
	r.Transfer("google_photos", 1000)
	r.Transfer("google_photos", 500)
	r.Transfer("google_photos", -3)
	if got := r.Summary().Transfers["google_photos"]; got != 1500 {
		t.Fatalf("transfers = %d", got)
	}
}
