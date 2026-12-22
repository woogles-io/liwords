package gamestats

import (
	"github.com/domino14/word-golib/tilemapping"
)

// Combinations is the number of ways to draw word's tiles from a full bag,
// blanks standing in for any of them: Zyzzyva's "combinations", the measure
// of how likely a word is (the rarest bingo is the one with the fewest). It
// depends only on the letter distribution, so it works for every alphabet,
// multi-letter tiles included, and doesn't change with the lexicon. It is
// comparable only between words of the same length.
//
// For each letter needing k tiles of the n in the bag, r of them may be
// blanks: C(n, k-r) ways for the rest. Summing over how the blanks are spread,
// with C(blanks, j) ways to pick the j blanks used in all.
func Combinations(word tilemapping.MachineWord, dist *tilemapping.LetterDistribution) uint64 {
	// A letter only seen on the board is drawn as the tile it's played from.
	tiles := make(tilemapping.MachineWord, len(word))
	for i, ml := range word {
		tiles[i] = dist.TileMapping().RackLetter(ml.Unblank())
	}
	return combinations(tiles, dist.Distribution())
}

// combinations is Combinations for a bag of counts[ml] tiles of each letter,
// counts[0] blanks.
func combinations(word tilemapping.MachineWord, counts []uint8) uint64 {
	need := map[tilemapping.MachineLetter]int{}
	for _, ml := range word {
		need[ml.Unblank()]++
	}
	blanks := 0
	if len(counts) > 0 {
		blanks = int(counts[0])
	}
	// ways[j]: ways to draw the letters seen so far using j blanks.
	ways := []uint64{1}
	for ml, k := range need {
		n := 0
		if int(ml) < len(counts) {
			n = int(counts[ml])
		}
		next := make([]uint64, len(ways)+k)
		for j, w := range ways {
			if w == 0 {
				continue
			}
			for r := 0; r <= k; r++ {
				next[j+r] += w * choose(n, k-r)
			}
		}
		ways = next
	}
	var total uint64
	for j, w := range ways {
		total += w * choose(blanks, j)
	}
	return total
}

// choose is C(n, k), 0 when k is out of range.
func choose(n, k int) uint64 {
	if k < 0 || k > n {
		return 0
	}
	if k > n-k {
		k = n - k
	}
	c := uint64(1)
	for i := 1; i <= k; i++ {
		c = c * uint64(n-k+i) / uint64(i)
	}
	return c
}
