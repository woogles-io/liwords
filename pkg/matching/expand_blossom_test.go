package matching

import (
	"testing"

	"github.com/matryer/is"
)

// With these weights, expanding a blossom reaches vertex 0 from outside it.
// Overlooking that left the labels inconsistent, and the matching failed.
func TestExpandBlossomReachesVertexZero(t *testing.T) {
	is := is.New(t)

	// weights[i] are those of the edges from i to i+1, i+2, and so on.
	weights := [][]int64{
		{3, 14, 10, 15, 12, 3, 0},
		{4, 16, 4, 13, 2, 17},
		{18, 11, 5, 6, 16},
		{14, 9, 18, 5},
		{12, 8, 6},
		{16, 0},
		{19},
	}
	n := len(weights) + 1
	weight := func(i, j int) int64 {
		return weights[min(i, j)][max(i, j)-min(i, j)-1]
	}
	edges := []*Edge{}
	for i := range n {
		for j := i + 1; j < n; j++ {
			edges = append(edges, NewEdge(i, j, weight(i, j)))
		}
	}

	// The least total weight, by trying every matching.
	var least func(matched []bool) int64
	least = func(matched []bool) int64 {
		i := 0
		for i < n && matched[i] {
			i++
		}
		if i == n {
			return 0
		}
		best := int64(-1)
		matched[i] = true
		for j := i + 1; j < n; j++ {
			if matched[j] {
				continue
			}
			matched[j] = true
			if w := weight(i, j) + least(matched); best < 0 || w < best {
				best = w
			}
			matched[j] = false
		}
		matched[i] = false
		return best
	}

	mates, _, err := MinWeightMatching(edges, true)
	is.NoErr(err)
	is.Equal(len(mates), n)
	total := int64(0)
	for i, j := range mates {
		is.True(j >= 0)
		is.Equal(mates[j], i)
		if i < j {
			total += weight(i, j)
		}
	}
	is.Equal(total, least(make([]bool, n)))
}
