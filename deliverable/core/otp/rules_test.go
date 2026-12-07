package otp

import (
	"strings"
	"testing"
)

// TestTable: the true and false cases of views.md "One-time codes", all fictional: calendar mail,
// meeting invitations, orders and deliveries find nothing; real codes are found above the threshold.
func TestTable(t *testing.T) {
	cases := []struct {
		name string
		in   Input
		want string // "" for no code
	}{
		{"calendar update, google template", Input{Network: "gmail", Sender: "alice@example.com", SenderName: "Alice",
			Subject: "Updated invitation: Weekly sync @ Wed 25 Nov 2026 10:00 - 10:30 (CET) (bob@example.com)",
			Text:    "This event has been updated\nChanged: time\n\nJoin with Google Meet\nmeet.google.com/abc-defg-hij\n\nJoin by phone\n(US) +1 613-555-0123 PIN: 482 913 207#\n\nView all guest info\nReply for bob@example.com"}, ""},
		{"calendar update, subject only", Input{Network: "gmail", Sender: "alice@example.com",
			Subject: "Updated invitation: Review", Text: "Passcode: 482913\nSee you there."}, ""},
		{"calendar part", Input{Network: "gmail", Sender: "alice@example.com", Subject: "Planning",
			Text: "Your access code: 482913", Calendar: true}, ""},
		{"ics attachment", Input{Network: "outlook", Sender: "alice@example.com", Subject: "Planning",
			Text: "Conference code: 482913", Attachments: []string{"invite.ics"}}, ""},
		{"accepted reply", Input{Network: "gmail", Sender: "bob@example.com", Subject: "Accepted: Weekly sync",
			Text: "Bob has accepted this invitation. Code 4821"}, ""},
		{"zoom invite email", Input{Network: "gmail", Sender: "alice@example.com", Subject: "Design review",
			Text: "Alice is inviting you to a scheduled Zoom meeting.\n\nJoin Zoom Meeting\nhttps://us02web.zoom.us/j/81234567890?pwd=abc\n\nMeeting ID: 812 3456 7890\nPasscode: 482913"}, ""},
		{"zoom invite chat", Input{Network: "whatsapp", Title: "Alice", Sender: "16135550101",
			Text: "Meeting ID: 812 3456 7890\nPasscode: 482913"}, ""},
		{"teams invite", Input{Network: "outlook", Sender: "alice@example.com", Subject: "Quarterly plan",
			Text: "Microsoft Teams meeting\nJoin on your computer, mobile app or room device\nMeeting ID: 123 456 789 012\nPasscode: Xy7Pq2"}, ""},
		{"bank code", Input{Network: "gmessages", Title: "ExampleBank", Sender: "ExampleBank",
			Text: "ExampleBank: 739154 is your code to confirm the payment of 49.90 EUR to Shop. Do not share it."}, "739154"},
		{"2fa sms", Input{Network: "gmessages", Title: "22395", Sender: "22395",
			Text: "Your Example login code: 120934. Valid for 5 minutes."}, "120934"},
		{"your code is 123-456", Input{Network: "gmessages", Title: "Example", Sender: "Example",
			Text: "Your code is 123-456"}, "123456"},
		{"order confirmation", Input{Network: "gmail", Sender: "orders@shop.example.com", SenderName: "Shop",
			Subject: "Your order is confirmed",
			Text:    "Thanks for your order!\nOrder number: 4471234\nConfirmation code: 880123\nEstimated delivery: 27 Nov"}, ""},
		{"delivery notice", Input{Network: "gmessages", Title: "Parcels", Sender: "Parcels",
			Text: "Your parcel is on its way and arrives today. Tracking number 1Z999AA10123456784. Pickup code at the box: 4417"}, ""},
		{"slovak code sms", Input{Network: "gmessages", Title: "Banka", Sender: "Banka",
			Text: "Váš overovací kód je 583920. Platnosť 5 minút. Kód nikomu neposkytujte."}, "583920"},
		{"card pin notice", Input{Network: "gmessages", Title: "Bank", Sender: "Bank",
			Text: "Your card PIN was changed. If this was not you, call 0800 123 456."}, ""},
		{"code deep in a long email", Input{Network: "gmail", Sender: "news@example.com", Subject: "Newsletter",
			Text: strings.Repeat("Lots of news about our products and services this month. ", 30) + "Your code: 482913"}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Detect(c.in)
			if c.want == "" {
				if got != nil {
					t.Fatalf("want no code, got %q (score %d, %s)", got.Value, got.Score, got.Why(""))
				}
				return
			}
			if got == nil {
				sc := Score(c.in)
				t.Fatalf("want %q, got none (best %+v)", c.want, sc)
			}
			if got.Value != c.want || got.Score < Threshold || got.Keyword == "" || got.Match == "" {
				t.Fatalf("got %+v", got)
			}
		})
	}
}

func TestWhy(t *testing.T) {
	c := Detect(Input{Network: "gmail", Sender: "no-reply@example.com", Subject: "Your verification code",
		Text: "Your verification code is 482913. It expires in 10 minutes."})
	if c == nil {
		t.Fatal("no code")
	}
	why := c.Why("no-reply@example.com")
	if !strings.Contains(why, "“verification code”") || !strings.Contains(why, "from no-reply@example.com") || !strings.Contains(why, "score ") {
		t.Fatalf("why = %q", why)
	}
	if c.Match != "482913" {
		t.Fatalf("match = %q", c.Match)
	}
}

func TestSubjectPattern(t *testing.T) {
	for in, want := range map[string]string{
		"Updated invitation: Weekly sync @ Wed 25 Nov": "updated invitation",
		"Re: Fwd: Invitation: Lunch":                   "invitation",
		"Your Example code is 123456":                  "your example code is",
		"[Team] Build 42 failed":                       "build",
		"Pozvánka: Porada":                             "pozvanka",
	} {
		if got := SubjectPattern(in); got != want {
			t.Errorf("SubjectPattern(%q) = %q, want %q", in, got, want)
		}
	}
	if SenderDomain("No-Reply@Accounts.Example.co.uk") != "example.co.uk" || SenderDomain("+16135550101") != "" {
		t.Error("SenderDomain")
	}
	if Mask("482913") != "•••• 13" {
		t.Errorf("Mask = %q", Mask("482913"))
	}
}
