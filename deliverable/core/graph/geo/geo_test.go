package geo

import "testing"

func TestCityAndLocate(t *testing.T) {
	for _, c := range []struct{ city, country, want, cc string }{
		{"Lisbon", "", "Lisbon", "PT"},
		{"lisboa", "Portugal", "Lisbon", "PT"},
		{"Wien", "AT", "Vienna", "AT"},
		{"  bratislava ", "Slovensko", "Bratislava", "SK"},
		{"London", "", "London", "GB"},
		{"London", "Canada", "London", "CA"},
		{"São Paulo", "", "São Paulo", "BR"},
		{"sao paulo", "BRA", "São Paulo", "BR"},
	} {
		p, ok := City(c.city, c.country)
		if !ok || p.Name != c.want || p.Country != c.cc {
			t.Errorf("%q/%q: %+v %v", c.city, c.country, p, ok)
		}
	}
	if _, ok := City("Nowhereville Xyz", ""); ok {
		t.Error("unknown city matched")
	}
	for text, want := range map[string]string{
		"Café Nicola, Praça Dom Pedro IV 24, 1100-200 Lisboa, Portugal": "Lisbon",
		"Hlavné námestie 1, 811 01 Bratislava":                          "Bratislava",
		"Toronto":                                                       "Toronto",
		"Web Summit, Lisbon":                                            "Lisbon",
	} {
		if p, ok := Locate(text); !ok || p.Name != want {
			t.Errorf("%q: %+v %v", text, p, ok)
		}
	}
	if p, ok := Nearest(48.15, 17.11, 50); !ok || p.Name != "Bratislava" {
		t.Errorf("nearest %+v", p)
	}
	if _, ok := Nearest(0, -30, 50); ok {
		t.Error("ocean matched a city")
	}
	if d := Distance(48.1482, 17.1067, 48.2085, 16.3721); d < 50 || d > 60 {
		t.Errorf("Bratislava–Vienna %v km", d)
	}
}
