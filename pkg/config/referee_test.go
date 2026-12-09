package config

import "testing"

func TestRefereeServes(t *testing.T) {
	for _, c := range []struct {
		flag             string
		realtime, corres bool
	}{
		{"off", false, false},
		{"", false, false},
		{"bogus", false, false},
		{"realtime", true, false},
		{"all", true, true},
	} {
		cfg := &Config{XwordgameReferee: c.flag}
		if got := cfg.RefereeServes(false); got != c.realtime {
			t.Errorf("%q, real-time game: got %v", c.flag, got)
		}
		if got := cfg.RefereeServes(true); got != c.corres {
			t.Errorf("%q, correspondence game: got %v", c.flag, got)
		}
	}
}
