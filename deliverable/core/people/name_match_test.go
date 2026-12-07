package people

import "testing"

func TestEditDistance(t *testing.T) {
	for _, c := range []struct {
		a, b string
		max  int
		want int
	}{
		{"kitten", "sitting", 3, 3},
		{"kitten", "sitting", 1, 2},
		{"abcd", "abdc", 2, 1},
		{"žena", "zena", 1, 1},
		{"same", "same", 0, 0},
	} {
		if got := editDistance(c.a, c.b, c.max); got != c.want {
			t.Errorf("editDistance(%q, %q, %d) = %d, want %d", c.a, c.b, c.max, got, c.want)
		}
	}
}

func TestFoldedNameMatcherKeepsTyposOutOfIdentifiers(t *testing.T) {
	for _, test := range []struct {
		name, query string
		want        NameMatch
	}{
		{"Nádja Ford", "Nadja Ford", NameExact},
		{"Nádja Ford", "Nad", NamePrefix},
		{"Nádja Ford", "Ford Nad", NameWordPrefix},
		{"Nádja Ford", "Ford Ndaja", NameTypo},
		{"Nádja Ford", "Nadja Smth", NameNoMatch},
		{"nadja@example.com", "ndaja", NameNoMatch},
		{"Nadja", "@ndaja", NameNoMatch},
		{"nadja8234", "ndaja", NameNoMatch},
		{"nadja@example.com", "nadja@", NamePrefix},
	} {
		if got := MatchFoldedName(Fold(test.name), Fold(test.query)); got != test.want {
			t.Errorf("match %q against %q: got %d, want %d", test.name, test.query, got, test.want)
		}
	}
}

func TestMatchFoldedTitle(t *testing.T) {
	for _, test := range []struct {
		title, query string
		want         NameMatch
	}{
		{"Cedar-Ridge 4 Alumni", "Cedar-Ridge 4 Alumni", NameExact},
		{"Cedar-Ridge 4 Alumni", "Cedar-R", NamePrefix},
		{"Cedar-Ridge 4 Alumni", "cedarridge", NameWordPrefix},
		{"Cedar-Ridge 4 Alumni", "cedarridge alumni", NameWordPrefix},
		{"Cedar-Ridge 4 Alumni", "cedarridge4", NameWordPrefix},
		{"Cedar-Ridge 4 Alumni", "cedarirdge", NameTypo},
		{"Cedar-Ridge 4 Alumni", "cxdarxidge", NameTypo},
		{"Cedar-Ridge 4 Alumni", "cedarridge7", NameNoMatch},
		{"Forest 2", "fxxest", NameNoMatch},
		{"Cedar-Ridge 4 Alumni", "@cedarridge", NameNoMatch},
		{"Cedar-Ridge 4 Alumni", "cedarridge*", NameNoMatch},
		{"Cedar-Ridge 4 Alumni", "provider:cedarridge", NameNoMatch},
		{"555-1234", "555-1324", NameNoMatch},
		{"someone@example.com", "smoeone", NameNoMatch},
	} {
		if got := MatchFoldedTitle(Fold(test.title), Fold(test.query)); got != test.want {
			t.Errorf("title %q query %q: got %d, want %d", test.title, test.query, got, test.want)
		}
	}
}
