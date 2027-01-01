package analysis

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// A worker's reason is kept whole when it fits, and otherwise cut between
// characters: Postgres refuses invalid UTF-8.
func TestFailJobReason(t *testing.T) {
	short := "Turn 26 (Chris): the engine could not analyze this turn."
	if got := failJobReason(short); got != short {
		t.Fatalf("short reason changed: %q", got)
	}
	// "é" is two bytes: the cap falls inside the last one that fits.
	long := strings.Repeat("a", maxFailJobErrorLen-1) + "é" + "tail"
	got := failJobReason(long)
	if got != strings.Repeat("a", maxFailJobErrorLen-1) {
		t.Fatalf("cut at %d bytes, ends %q", len(got), got[len(got)-3:])
	}
	if !utf8.ValidString(failJobReason("bad \xff byte")) {
		t.Fatal("invalid UTF-8 kept")
	}
}
