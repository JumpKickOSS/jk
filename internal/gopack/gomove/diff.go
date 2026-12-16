package gomove

// hunk replaces lines [a0, a1) of the old text with lines [b0, b1) of the new.
type hunk struct{ a0, a1, b0, b1 int }

// diffLines is the hunks turning a into b: Myers' O(ND) shortest edit script over the lines
// between the common prefix and suffix, adjacent changes joined.
func diffLines(a, b []string) []hunk {
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	x, y := a[pre:len(a)-suf], b[pre:len(b)-suf]
	n, m := len(x), len(y)
	if n == 0 && m == 0 {
		return nil
	}
	if n == 0 || m == 0 {
		return []hunk{{pre, pre + n, pre, pre + m}}
	}
	maxD := n + m
	off := maxD
	v := make([]int, 2*maxD+2)
	var trace [][]int
	found := false
	for d := 0; d <= maxD && !found; d++ {
		trace = append(trace, append([]int(nil), v...))
		for k := -d; k <= d; k += 2 {
			var i int
			if k == -d || k != d && v[off+k-1] < v[off+k+1] {
				i = v[off+k+1]
			} else {
				i = v[off+k-1] + 1
			}
			jj := i - k
			for i < n && jj < m && x[i] == y[jj] {
				i++
				jj++
			}
			v[off+k] = i
			if i >= n && jj >= m {
				found = true
				break
			}
		}
	}
	// Walk back: each step is a run of equal lines after one insertion or deletion.
	type step struct{ i, j int } // a line kept: x[i] == y[j]
	var keep []step
	i, jj := n, m
	for d := len(trace) - 1; d > 0; d-- {
		vv := trace[d]
		k := i - jj
		var pk int
		if k == -d || k != d && vv[off+k-1] < vv[off+k+1] {
			pk = k + 1
		} else {
			pk = k - 1
		}
		pi := vv[off+pk]
		pj := pi - pk
		for i > pi && jj > pj && i > 0 && jj > 0 && (i-1)-(jj-1) == k && x[i-1] == y[jj-1] {
			i--
			jj--
			keep = append(keep, step{i, jj})
		}
		i, jj = pi, pj
	}
	for i > 0 && jj > 0 {
		i--
		jj--
		keep = append(keep, step{i, jj})
	}
	// keep is in reverse order; build the hunks between kept lines.
	var out []hunk
	ai, bj := 0, 0
	for k := len(keep) - 1; k >= -1; k-- {
		ni, nj := n, m
		if k >= 0 {
			ni, nj = keep[k].i, keep[k].j
		}
		if ni > ai || nj > bj {
			out = append(out, hunk{pre + ai, pre + ni, pre + bj, pre + nj})
		}
		ai, bj = ni+1, nj+1
	}
	return out
}
