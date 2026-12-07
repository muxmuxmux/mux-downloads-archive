package otp

import "testing"

func TestConfirmEmailAlternativeUsesExistingExclusions(t *testing.T) {
	const visibleSignIn = "Your verification code: 845201. Use it to sign in within 10 minutes."
	for _, tt := range []struct {
		name    string
		plain   string
		visible string
		read    bool
		found   bool
	}{
		{"confirmed", "Your code:845201Use it to sign in.", visibleSignIn, true, true},
		{"ordinary text", "Your code is 845201", visibleSignIn, false, false},
		{"meeting in plain part", "Your code:845201Use it to join by phone.", visibleSignIn, false, false},
		{"link in plain part", "Verification https://example.com/code:845201Visit the site.", visibleSignIn, false, false},
		{"tracking label", "Order code:845201Track the shipment.", visibleSignIn, false, false},
		{"coupon label", "Coupon code:845201Use on your order.", visibleSignIn, false, false},
		{"money", "Your code:845201Balance", "Your code: $845201.00 is due.", true, false},
		{"URL", "Your code:845201Visit the site.", "Your code: https://example.com/845201", true, false},
		{"tracking number", "Your code:845201Track your shipment.", "Your code. The tracking number is 845201.", true, false},
		{"different digits", "Your code:845202Use it to sign in.", visibleSignIn, true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var read bool
			text, code := ConfirmEmailAlternative(Input{Network: "gmail", Text: tt.plain}, func() string {
				read = true
				return tt.visible
			})
			if tt.read != read || tt.found != (code != nil) || (text != "") != tt.found {
				t.Fatalf("read=%v, found=%v, want read=%v, found=%v", read, code != nil, tt.read, tt.found)
			}
		})
	}
}
