package tracking

import "testing"

// A notice about a delivery still to come is never Delivered (tracking.md "Stage words").
func TestStageWordsTellAScheduledDeliveryFromADoneOne(t *testing.T) {
	for text, want := range map[string]string{
		"Your order will be delivered today between 9 AM and 1 PM.":               StageOutForDelivery,
		"Arriving today: your oak side table":                                     StageOutForDelivery,
		"Your package is out for delivery":                                        StageOutForDelivery,
		"Your delivery is scheduled. It will be delivered to your address on Fri": StageInTransit,
		"Your package was delivered to your front door":                           StageDelivered,
		"Delivered: Wool socks":                                                   StageDelivered,
		"Your parcel has been delivered":                                          StageDelivered,
		"Package delivered to the mailroom":                                       StageDelivered,
	} {
		got := stageOfText(text)
		if text == "Your delivery is scheduled. It will be delivered to your address on Fri" {
			if got == StageDelivered {
				t.Fatalf("%q read as delivered", text)
			}
			continue
		}
		if got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
}
