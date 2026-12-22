package omgnums

import (
	"os"
	"strings"
	"testing"

	"github.com/domino14/word-golib/tilemapping"
)

// faces reads a line written with * / - for × ÷ −, and [n] for a 10–20
// tile.
func faces(t *testing.T, s string) []Face {
	t.Helper()
	s = strings.NewReplacer("*", "×", "/", "÷", "-", "−").Replace(s)
	var out []Face
	for len(s) > 0 {
		n := len(string([]rune(s)[0]))
		if s[0] == '[' {
			n = strings.IndexByte(s, ']') + 1
		}
		f, ok := FaceOf(s[:n])
		if !ok {
			t.Fatalf("no face %q", s[:n])
		}
		out = append(out, f)
		s = s[n:]
	}
	return out
}

// The engine's cases (zigcore/src/omgnums/equation.zig).
func TestValidEquations(t *testing.T) {
	for _, s := range []string{
		"6=6", "6=6=6", "2+2=4=8/2", "7*2=5+9", "9/3+5=4*2", "3+4=7",
		"9-3+4=7+3", "7-7=6*0", "8*3/6=1+1+2", "7-4+5=3+5", "4*3+4=16",
		"4*9/2+5=23", "0/5=0", "3+2*1=[10]*1-5", "12/3+2*1=[10]*1-5+1",
		"[12]/3+2*1=[10]*1-5+1", "4+5=3*3/1=81/9", "2/3=4/6", "6/4=3/2",
		"1/3*3=1", "-6=4-[10]", "-5=-5", "-[13]=-[13]", "[15]*0=0",
		"120=[12]*[10]", "999=999", "0=0",
	} {
		if v := Check(faces(t, s)); v != Valid {
			t.Errorf("%s: %v", s, v)
		}
	}
}

func TestInvalidEquations(t *testing.T) {
	for _, c := range []struct {
		s    string
		want Verdict
	}{
		{"34", NoEquals}, {"3+4", NoEquals}, {"=", Syntax}, {"6=", Syntax},
		{"=6", Syntax}, {"6==6", Syntax}, {"-7=6+-[13]", Syntax},
		{"2*-4=-8", Syntax}, {"+5=5", Syntax}, {"-0=0", Syntax},
		{"0=-0", Syntax}, {"05=5", Syntax}, {"00=0", Syntax},
		{"012=[12]", Syntax}, {"1000=1000", Syntax}, {"1[10]=110", Syntax},
		{"[10]0=100", Syntax}, {"3+*4=7", Syntax}, {"3+4+=7", Syntax},
		{"--5=5", Syntax}, {"5/0=1", DivideByZero}, {"0/0=0", DivideByZero},
		{"3+4=8", Unequal}, {"6=6=7", Unequal}, {"4*3+4=28", Unequal},
		{"-6=4+[10]", Unequal},
	} {
		if v := Check(faces(t, c.s)); v != c.want {
			t.Errorf("%s: %v, want %v", c.s, v, c.want)
		}
	}
}

func TestLexicon(t *testing.T) {
	f, err := os.Open("../../memento/letterdistributions/omgnums")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	ld, err := tilemapping.ScanLetterDistribution(f)
	if err != nil {
		t.Fatal(err)
	}
	lex := &Lexicon{Alph: ld.TileMapping()}
	for _, c := range []struct {
		line string
		want bool
	}{
		{"1+2=3", true},
		{"1+2=4", false},
		// A designated blank, and choice tiles played as + and ×.
		{"1+?2=3", true},
		{"1⊕2=3", true},
		{"[10]⊗2=[20]", true},
		// A choice tile not played as one of its choices.
		{"1±2=3", false},
	} {
		mw, err := tilemapping.ToMachineLetters(c.line, ld.TileMapping())
		if err != nil {
			t.Fatal(err)
		}
		if got := lex.HasWord(mw); got != c.want {
			t.Errorf("%s: %v, want %v", c.line, got, c.want)
		}
	}
}
