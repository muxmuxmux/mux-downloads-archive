package geo

import (
	"math/rand"
	"testing"
)

// The grid finds the same nearest and largest place as reading every place, also near the poles
// and across the antimeridian.
func TestGridMatchesFullScan(t *testing.T) {
	ensure()
	r := rand.New(rand.NewSource(1))
	points := [][2]float64{{48.15, 17.11}, {64.1, -21.9}, {-36.85, 174.76}, {51.5, -179.9}, {-16.5, 179.95}, {89.5, 0}, {-89.5, 0}}
	for i := 0; i < 200; i++ {
		points = append(points, [2]float64{r.Float64()*170 - 85, r.Float64()*360 - 180})
	}
	for _, p := range points {
		for _, km := range []float64{50, 150, 500} {
			want, wantD := -1, km
			largest := -1
			for i := range places {
				d := Distance(p[0], p[1], places[i].Lat, places[i].Lon)
				if d < wantD || d == wantD && (want < 0 || i < want) {
					want, wantD = i, d
				}
				if d <= km && (largest < 0 || places[i].Population > places[largest].Population ||
					places[i].Population == places[largest].Population && i < largest) {
					largest = i
				}
			}
			got, ok := Nearest(p[0], p[1], km)
			if ok != (want >= 0) || ok && got.ID != want {
				t.Fatalf("Nearest(%v, %v) = %v %v, want %d", p, km, got.ID, ok, want)
			}
			gl, ok := Largest(p[0], p[1], km)
			if ok != (largest >= 0) || ok && gl.ID != largest {
				t.Fatalf("Largest(%v, %v) = %v %v, want %d", p, km, gl.ID, ok, largest)
			}
		}
	}
}
