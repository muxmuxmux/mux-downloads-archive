package graph

import (
	"strings"
	"testing"
	"time"
)

// TestProfileSections: life events carry a text fact, and Keep in touch says the rhythm and when
// someone is due.
func TestProfileSections(t *testing.T) {
	f := newFixture(t)
	ana := f.person("Ana Novak", "engaged", "whatsapp/ana")
	f.msg("dm-ana", []string{"whatsapp/ana"}, "whatsapp/ana", "I just moved to Lisbon!", f.now.Add(-48*time.Hour))
	f.on()
	f.scan()
	ev, err := f.g.PersonLifeEvents(f.ctx, ana)
	if err != nil || len(ev) != 1 || ev[0].Line != "Moved to Lisbon" {
		t.Fatalf("life events %+v %v", ev, err)
	}
	old := f.person("Old Friend", "engaged", "whatsapp/old")
	f.talk(old, weekly(f.now.AddDate(-1, -4, 0), 52), func(i int) bool { return i%2 == 0 })
	f.g.dropRhythm()
	k, err := f.g.PersonKeepInfo(f.ctx, old)
	if err != nil || !strings.HasPrefix(k.Rhythm, "You usually talk every week") || !k.Due || k.Key == "" {
		t.Fatalf("keep %+v %v", k, err)
	}
	if err = f.g.Act(f.ctx, k.Key, ActSnooze, 0); err != nil {
		t.Fatal(err)
	}
	if k, _ = f.g.PersonKeepInfo(f.ctx, old); k.Due {
		t.Fatal("snoozed but still due")
	}
}
