package gmail

import "testing"

func TestBlastSingleEmailAddress(t *testing.T) {
	own := Address{Addr: "owner@example.com"}
	alice := Address{Addr: "alice@example.com"}
	bob := Address{Addr: "bob@example.com"}
	for _, c := range []struct {
		name   string
		p      Payload
		fromMe bool
		want   string
	}{
		{"received", Payload{From: alice, To: []Address{own}}, false, alice.Addr},
		{"sent", Payload{From: own, To: []Address{alice}}, true, alice.Addr},
		{"copy", Payload{From: alice, To: []Address{own}, Cc: []Address{bob}}, false, ""},
		{"two destinations", Payload{From: own, To: []Address{alice, bob}}, true, ""},
		{"alternate reply-to", Payload{From: alice, To: []Address{own}, ReplyTo: []Address{bob}}, false, ""},
		{"sender does not match account", Payload{From: bob, To: []Address{alice}}, true, ""},
		{"recipient not named", Payload{From: alice, To: []Address{bob}}, false, ""},
		{"duplicate header", Payload{From: own, To: []Address{alice}, Cc: []Address{alice}}, true, alice.Addr},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := BlastReplyAddress(&c.p, c.fromMe, own.Addr); got != c.want {
				t.Fatalf("address = %q, want %q", got, c.want)
			}
		})
	}
}
