// Package omgnums checks the equations of OMGNums, the crossword game of
// equations. A line on its board is valid when it is a true equation, so this
// stands in for a word list. It is a port of macondo's omgnums package, which
// has the full rules (omgnums/RULES.md); the two must agree.
package omgnums

import (
	"math/big"
	"strings"
)

// Verdict says whether a line is an equation, and if not, why.
type Verdict int

const (
	Valid Verdict = iota
	// NoEquals: the line has no `=`.
	NoEquals
	// Syntax: not in the grammar, such as an empty side, two operators
	// together, a side ending in an operator, a 4-digit number, a leading
	// zero, `-0`, or a 10–20 tile beside another number.
	Syntax
	DivideByZero
	// Unequal: grammatical, but the sides differ.
	Unequal
)

func (v Verdict) String() string {
	return [...]string{"valid", "no equals sign", "not an equation", "division by zero", "sides differ"}[v]
}

// A Face is what a square shows: a number 0–20, or a symbol.
type Face struct {
	// Number is the number shown, or -1 for a symbol.
	Number int
	// Digit: a 0–9 tile, which can be part of a longer number.
	Digit  bool
	Symbol rune
}

const (
	plus   = '+'
	minus  = '−'
	times  = '×'
	divide = '÷'
	equals = '='
)

// FaceOf is the face of a tile's letter, as the omgnums letter
// distribution writes it: 0 to 9, [10] to [20], + − × ÷ =, and ⊕ ⊖ ⊗ ⊘,
// the choice tiles ± and [×÷] played as + − × ÷. False for a letter that
// can't be on the board, such as a choice tile not played as one of its
// choices.
func FaceOf(letter string) (Face, bool) {
	switch letter {
	case "+", "⊕":
		return Face{Number: -1, Symbol: plus}, true
	case "−", "⊖":
		return Face{Number: -1, Symbol: minus}, true
	case "×", "⊗":
		return Face{Number: -1, Symbol: times}, true
	case "÷", "⊘":
		return Face{Number: -1, Symbol: divide}, true
	case "=":
		return Face{Number: -1, Symbol: equals}, true
	}
	digits := letter
	if strings.HasPrefix(letter, "[") && strings.HasSuffix(letter, "]") {
		digits = letter[1 : len(letter)-1]
	}
	n := 0
	for _, c := range digits {
		if c < '0' || c > '9' {
			return Face{}, false
		}
		n = n*10 + int(c-'0')
	}
	if len(digits) == 0 || n > 20 || (n >= 10) != (len(digits) == 2) {
		return Face{}, false
	}
	return Face{Number: n, Digit: n < 10}, true
}

type sideError int

const (
	errSyntax sideError = iota + 1
	errDivideByZero
)

// readNumber reads the number at f[*i:]: one tile 0–20, or 1 to 3 digit
// tiles with no leading zero.
func readNumber(f []Face, i *int) (int64, sideError) {
	j := *i
	for j < len(f) && f[j].Number >= 0 {
		j++
	}
	run := f[*i:j]
	*i = j
	switch {
	case len(run) == 0:
		return 0, errSyntax
	case len(run) == 1:
		return int64(run[0].Number), 0
	case len(run) > 3:
		return 0, errSyntax
	}
	var v int64
	for _, t := range run {
		if !t.Digit {
			return 0, errSyntax
		}
		v = v*10 + int64(t.Number)
	}
	if run[0].Number == 0 {
		return 0, errSyntax
	}
	return v, 0
}

// evalSide reads side := [ "-" ] number ( op number )*, with no `-`
// before a lone 0; × and ÷ before + and -, each left to right.
func evalSide(f []Face) (*big.Rat, sideError) {
	i := 0
	var sign int64 = 1
	if len(f) > 0 && f[0].Number < 0 && f[0].Symbol == minus {
		sign = -1
		i = 1
	}
	first, err := readNumber(f, &i)
	if err != 0 {
		return nil, err
	}
	if sign < 0 && first == 0 {
		return nil, errSyntax
	}
	sum := new(big.Rat)
	term := new(big.Rat).SetInt64(sign * first)
	for i < len(f) {
		op := f[i].Symbol
		i++
		n, err := readNumber(f, &i)
		if err != 0 {
			return nil, err
		}
		x := new(big.Rat).SetInt64(n)
		switch op {
		case plus, minus:
			sum.Add(sum, term)
			if op == minus {
				x.Neg(x)
			}
			term = x
		case times:
			term.Mul(term, x)
		case divide:
			if n == 0 {
				return nil, errDivideByZero
			}
			term.Quo(term, x)
		default:
			return nil, errSyntax
		}
	}
	return sum.Add(sum, term), 0
}

// Check says whether a line of faces is a valid equation.
func Check(f []Face) Verdict {
	var sides [][]Face
	start := 0
	for i, x := range f {
		if x.Number < 0 && x.Symbol == equals {
			sides = append(sides, f[start:i])
			start = i + 1
		}
	}
	if len(sides) == 0 {
		return NoEquals
	}
	sides = append(sides, f[start:])
	var first *big.Rat
	unequal, div0 := false, false
	for _, side := range sides {
		if len(side) == 0 {
			return Syntax
		}
		v, err := evalSide(side)
		switch err {
		case errSyntax:
			return Syntax
		case errDivideByZero:
			div0 = true
			continue
		}
		if first == nil {
			first = v
		} else if first.Cmp(v) != 0 {
			unequal = true
		}
	}
	if div0 {
		return DivideByZero
	}
	if unequal {
		return Unequal
	}
	return Valid
}
