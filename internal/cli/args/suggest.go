package args

// MaxSuggestDistance is the largest edit distance still worth suggesting.
const MaxSuggestDistance = 2

// Closest is the name in names nearest typo, when within MaxSuggestDistance edits. On a tie the
// first wins, so the answer is stable.
func Closest(typo string, names []string) (string, bool) {
	best, bestD, found := "", MaxSuggestDistance+1, false
	for _, n := range names {
		if d := EditDistance(typo, n); d < bestD {
			best, bestD, found = n, d, true
		}
	}
	return best, found
}

// EditDistance counts single-character insertions, deletions, substitutions and swaps of two
// adjacent characters (optimal string alignment), so "stauts" is one edit from "status".
func EditDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	d := make([][]int, len(ra)+1)
	for i := range d {
		d[i] = make([]int, len(rb)+1)
		d[i][0] = i
	}
	for j := range d[0] {
		d[0][j] = j
	}
	for i := 1; i <= len(ra); i++ {
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			best := min(d[i-1][j-1]+cost, d[i-1][j]+1, d[i][j-1]+1)
			if i > 1 && j > 1 && ra[i-1] == rb[j-2] && ra[i-2] == rb[j-1] {
				best = min(best, d[i-2][j-2]+1)
			}
			d[i][j] = best
		}
	}
	return d[len(ra)][len(rb)]
}
