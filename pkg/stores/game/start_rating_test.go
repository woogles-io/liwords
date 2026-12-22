package game

import (
	"testing"

	"github.com/matryer/is"
)

// A rating as a game shows it is kept as its number and whether it was
// provisional, and shown again as it was.
func TestStartRatingRoundTrip(t *testing.T) {
	is := is.New(t)
	for _, c := range []struct {
		shown string
		n     int16
		ok    bool
		prov  bool
	}{
		{"1650", 1650, true, false},
		{"1650?", 1650, true, true},
		{"-40?", -40, true, true},
		{"UnratedAnon", 0, false, false},
		{"", 0, false, false},
	} {
		r, p := startRating(c.shown), provisional(c.shown)
		is.Equal(r.Valid, c.ok)
		is.Equal(r.Int16, c.n)
		is.Equal(p.Valid, c.ok)
		is.Equal(p.Bool, c.prov)
	}
}
