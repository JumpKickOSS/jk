package proc

import (
	"slices"
	"testing"
	"time"
)

// A process tree from a snapshot never takes in a process older than the parent its row names:
// that row's parent has exited and its pid went to the newer process.
func TestTreeOf(t *testing.T) {
	t0 := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }
	for _, tc := range []struct {
		name  string
		root  int
		ps    []Entry
		taken time.Time
		want  []int
	}{
		{"children and grandchildren", 10, []Entry{
			{PID: 10, PPID: 1, Created: at(0)},
			{PID: 11, PPID: 10, Created: at(1)},
			{PID: 12, PPID: 10, Created: at(2)},
			{PID: 13, PPID: 11, Created: at(3)},
			{PID: 99, PPID: 1, Created: at(4)},
		}, time.Time{}, []int{10, 11, 12, 13}},
		{"a child created in the same instant as its parent", 10, []Entry{
			{PID: 10, PPID: 1, Created: at(0)},
			{PID: 11, PPID: 10, Created: at(0)},
		}, time.Time{}, []int{10, 11}},
		// The OneDrive case: 8672 was started by an earlier process 12324, which exited; the
		// daemon was later given pid 12324.
		{"a reused parent pid", 12324, []Entry{
			{PID: 8672, PPID: 12324, Created: at(-3600)},
			{PID: 12324, PPID: 500, Created: at(0)},
			{PID: 12400, PPID: 12324, Created: at(5)},
			{PID: 8700, PPID: 8672, Created: at(-3500)},
		}, time.Time{}, []int{12324, 12400}},
		{"a reused pid below the root", 10, []Entry{
			{PID: 10, PPID: 1, Created: at(0)},
			{PID: 20, PPID: 10, Created: at(10)},
			{PID: 30, PPID: 20, Created: at(5)}, // its parent 20 was another process
		}, time.Time{}, []int{10, 20}},
		{"a pid cycle", 10, []Entry{
			{PID: 10, PPID: 11, Created: at(0)},
			{PID: 11, PPID: 10, Created: at(0)},
			{PID: 12, PPID: 11, Created: at(1)},
		}, time.Time{}, []int{10, 11, 12}},
		{"a pid cycle through a reused pid", 10, []Entry{
			{PID: 10, PPID: 11, Created: at(0)},
			{PID: 11, PPID: 10, Created: at(1)},
		}, time.Time{}, []int{10, 11}},
		{"its own parent", 10, []Entry{
			{PID: 10, PPID: 10, Created: at(0)},
			{PID: 11, PPID: 10, Created: at(1)},
		}, time.Time{}, []int{10, 11}},
		{"a process whose creation time is unknown, and what it started", 10, []Entry{
			{PID: 10, PPID: 1, Created: at(0)},
			{PID: 11, PPID: 10},
			{PID: 12, PPID: 11, Created: at(2)},
			{PID: 13, PPID: 10, Created: at(3)},
		}, time.Time{}, []int{10, 13}},
		{"a pid reused after the snapshot", 10, []Entry{
			{PID: 10, PPID: 1, Created: at(0)},
			{PID: 11, PPID: 10, Created: at(20)},
			{PID: 12, PPID: 10, Created: at(2)},
		}, at(10), []int{10, 12}},
		{"a root whose creation time is unknown", 10, []Entry{
			{PID: 10, PPID: 1},
			{PID: 11, PPID: 10, Created: at(1)},
		}, time.Time{}, nil},
		{"a root not in the snapshot", 10, []Entry{
			{PID: 11, PPID: 10, Created: at(1)},
		}, time.Time{}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := TreeOf(tc.root, tc.ps, tc.taken); !slices.Equal(got, tc.want) {
				t.Fatalf("TreeOf(%d) = %v, want %v", tc.root, got, tc.want)
			}
		})
	}
}
