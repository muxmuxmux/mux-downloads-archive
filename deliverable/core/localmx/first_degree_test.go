package localmx

import "testing"

// LinkedIn and Messenger each mark a first-degree connection with their own identifier; other
// networks have none.
func TestFirstDegreeIdentifier(t *testing.T) {
	for network, want := range map[string]string{"linkedin": "linkedin-degree:1", "messenger": "facebook-degree:1", "instagram": "", "whatsapp": ""} {
		if got := firstDegreeIdentifier[network]; got != want {
			t.Errorf("%s: %q, want %q", network, got, want)
		}
	}
}
