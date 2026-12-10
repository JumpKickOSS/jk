package proc

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// treeRSSReference is TreeRSS as plainly written: every process's parent from its stat, then the
// statm resident pages of pid and its descendants.
func treeRSSReference(t *testing.T, pid int) int64 {
	t.Helper()
	entries, err := os.ReadDir("/proc")
	if err != nil {
		t.Fatal(err)
	}
	children := map[int][]int{}
	for _, e := range entries {
		child, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		if f, _, ok := statFields(child); ok && len(f) > 1 {
			ppid, _ := strconv.Atoi(f[1])
			children[ppid] = append(children[ppid], child)
		}
	}
	var total int64
	for stack := []int{pid}; len(stack) > 0; {
		p := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if b, err := os.ReadFile("/proc/" + strconv.Itoa(p) + "/statm"); err == nil {
			n, _ := strconv.ParseInt(strings.Fields(string(b))[1], 10, 64)
			total += n * int64(os.Getpagesize())
		}
		stack = append(stack, children[p]...)
	}
	return total
}

// TreeRSS counts a process and its descendants as reading every stat plainly does (within what
// the tree's pages move between the two reads), reports a missing pid, and allocates almost
// nothing per process on the host: the lease sampler calls it every two seconds per lease, and
// its garbage faulted back the heap an idle daemon had returned.
func TestTreeRSSReadsTheTreeWithoutGarbage(t *testing.T) {
	var kids []*exec.Cmd
	for range 2 {
		c := exec.Command("sleep", "30")
		if err := c.Start(); err != nil {
			t.Skip(err)
		}
		kids = append(kids, c)
	}
	defer func() {
		for _, c := range kids {
			_ = c.Process.Kill()
			_ = c.Wait()
		}
	}()
	// A child just started is still loading its program: wait until each one's set holds still.
	for _, c := range kids {
		last := int64(-1)
		for range 200 {
			now := treeRSSReference(t, c.Process.Pid)
			if now > 0 && now == last {
				break
			}
			last = now
			time.Sleep(10 * time.Millisecond)
		}
	}
	// The children's sets now hold still; this process's moves with what the test allocates, so
	// it is held to its children's and its own reading at least.
	var kidsRSS int64
	for i, c := range kids {
		t.Run("child "+strconv.Itoa(i), func(t *testing.T) {
			got, err := LiveRSS{}.TreeRSS(c.Process.Pid)
			want := treeRSSReference(t, c.Process.Pid)
			if err != nil || got <= 0 || got < want*95/100 || got > want*105/100 {
				t.Errorf("TreeRSS %d (err %v), reference %d", got, err, want)
			}
			kidsRSS += got
		})
	}
	// This process's own set moves between two readings (the collector gives pages back, other
	// tests allocate), so the tree is judged on a reading taken while its own set held still:
	// read before and after, and count the attempt only when the two agree within a megabyte.
	judged := false
	for range 200 {
		before, _ := rssOfSelf()
		all, err := (LiveRSS{}).TreeRSS(os.Getpid())
		after, _ := rssOfSelf()
		if d := after - before; d > 1<<20 || d < -(1<<20) {
			time.Sleep(5 * time.Millisecond)
			continue
		}
		judged = true
		if own := min(before, after); err != nil || all < own+kidsRSS*9/10 {
			t.Errorf("the tree %d (err %v) holds less than this process %d and its children %d", all, err, own, kidsRSS)
		}
		break
	}
	if !judged {
		t.Error("this process's resident set never held still for a reading")
	}
	if _, err := (LiveRSS{}).TreeRSS(1 << 30); err == nil {
		t.Error("a missing pid read")
	}
	entries, _ := os.ReadDir("/proc")
	allocs := testing.AllocsPerRun(5, func() { _, _ = LiveRSS{}.TreeRSS(os.Getpid()) })
	if allocs > 10 {
		t.Errorf("%.0f allocations per call with %d entries in /proc, want a handful", allocs, len(entries))
	}
}

// rssOfSelf is this process's own resident bytes.
func rssOfSelf() (int64, bool) {
	b, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return 0, false
	}
	f := strings.Fields(string(b))
	n, err := strconv.ParseInt(f[1], 10, 64)
	return n * int64(os.Getpagesize()), err == nil
}
