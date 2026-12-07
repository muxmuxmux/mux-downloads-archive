package localmx

import "testing"

func TestLocationSummary(t *testing.T) {
	cases := map[string]string{
		`{"msgtype":"m.location","body":"Hlavné námestie 1, Bratislava","geo_uri":"geo:48.14,17.10"}`:                                                           "Location: Hlavné námestie 1, Bratislava",
		`{"msgtype":"m.location","body":"Location","geo_uri":"geo:48.14,17.10"}`:                                                                                "Location",
		`{"msgtype":"m.location","body":"geo:48.14,17.10","geo_uri":"geo:48.14,17.10"}`:                                                                         "Location",
		`{"msgtype":"m.location","body":"Live location: 48.14000, 17.10000\n\nLive updates are only visible in the WhatsApp app.","geo_uri":"geo:48.14,17.10"}`: "Live location",
	}
	for payload, want := range cases {
		if m, ok := MapEvent("m.room.message", []byte(payload), ""); !ok || m.Summary != want {
			t.Errorf("%s: summary %q, want %q", payload, m.Summary, want)
		}
	}
}
