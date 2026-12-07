package api

import (
	"encoding/json"
	"testing"
)

// One parse of a device sync carries both the card fields and Graph's: events, the address label,
// company and title, and the photo bytes.
func TestDeviceContactParsesCardAndGraphFields(t *testing.T) {
	raw := `{"key":"k1","name":"Alice Example","phones":["+16135550101"],"emails":["alice@example.com"],
		"photo":"AQID","addresses":[{"formatted":"12 Example Street, Ottawa","city":"Ottawa","label":"Home"}],
		"events":[{"type":"birthday","date":"1990-05-01"}],"company":"Example Co","title":"Engineer"}`
	var ct deviceContact
	if err := json.Unmarshal([]byte(raw), &ct); err != nil {
		t.Fatal(err)
	}
	if ct.Key != "k1" || ct.Name != "Alice Example" || len(ct.Phones) != 1 || len(ct.Photo) != 3 {
		t.Fatalf("card fields %+v", ct.Contact)
	}
	if len(ct.Addresses) != 1 || ct.Addresses[0].Label != "Home" || ct.Addresses[0].City != "Ottawa" {
		t.Fatalf("addresses %+v", ct.Addresses)
	}
	if len(ct.Events) != 1 || ct.Events[0].Date != "1990-05-01" || ct.Company != "Example Co" || ct.Title != "Engineer" {
		t.Fatalf("graph fields %+v", ct)
	}
}
