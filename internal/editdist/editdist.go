// Package editdist finds the names a mistyped one may stand for.
package editdist

// Distance is the Levenshtein distance between a and b in runes.
func Distance(a, b string) int {
	ar, br := []rune(a), []rune(b)
	prev := make([]int, len(br)+1)
	cur := make([]int, len(br)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ar); i++ {
		cur[0] = i
		for j := 1; j <= len(br); j++ {
			cost := 1
			if ar[i-1] == br[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(br)]
}

// Closest returns the name with the smallest distance to typed, at most limit,
// or "". Of several the first wins.
func Closest(typed string, names []string, limit int) string {
	best, bestDist := "", limit+1
	for _, n := range names {
		if d := Distance(typed, n); d < bestDist {
			best, bestDist = n, d
		}
	}
	return best
}
