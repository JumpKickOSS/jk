package graph

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// Pages a read faults into a mapped graph file leave the resident set once they pass the budget:
// a scattered read (no pass of its own that lets them go) of a whole 96 MiB mapping is back
// within MappedBudget of the process's other file pages moments later, and the mapping still
// reads the file's bytes after its pages were let go.
func TestMappedPagesStayWithinBudget(t *testing.T) {
	if !residentReadable() {
		t.Skip("the file-backed resident set is read on Linux only")
	}
	const size = 96 << 20
	p := filepath.Join(t.TempDir(), "big.bin")
	b := make([]byte, size)
	for i := range b {
		b[i] = byte(i >> 12)
	}
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	b = nil
	data, release, err := mapFile(p)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	dropResident(data)
	before, _ := fileResident()

	Nudge()
	sum := 0
	for i := 0; i < len(data); i += 4096 {
		sum += int(data[i]) // every page, as a scan across the base's tables would
	}
	deadline := time.Now().Add(hungAfter)
	var over int64
	for {
		r, _ := fileResident()
		if over = r - before; over <= MappedBudget+(4<<20) || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if over > MappedBudget+(4<<20) {
		t.Fatalf("after a read of every page, %d MiB of the mapping stayed resident (budget %d MiB) for %v%s", over>>20, MappedBudget>>20, hungAfter, loadNote())
	}
	if trimCount() == 0 {
		t.Fatal("the trimmer never let pages go")
	}
	want := 0
	for i := 0; i < size; i += 4096 {
		want += (i >> 12) & 0xff
	}
	got := 0
	for i := 0; i < len(data); i += 4096 {
		got += int(data[i])
	}
	if sum != want || got != want {
		t.Fatalf("the mapping read %d then %d, want %d", sum, got, want)
	}
}

// A mapping released while the trimmer runs leaves its registry first: the trimmer never advises
// a range that was unmapped, and stops once nothing is mapped.
func TestTrimmerStopsWithNoMapping(t *testing.T) {
	if !residentReadable() {
		t.Skip("the file-backed resident set is read on Linux only")
	}
	p := filepath.Join(t.TempDir(), "small.bin")
	if err := os.WriteFile(p, make([]byte, 1<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	for range 20 {
		data, release, err := mapFile(p)
		if err != nil {
			t.Fatal(err)
		}
		Nudge()
		_ = data[len(data)-1]
		release()
	}
	deadline := time.Now().Add(hungAfter)
	for {
		runtime.GC() // graphs earlier tests mapped and dropped release their mappings when collected
		maps.mu.Lock()
		running, live := maps.running, len(maps.live)
		maps.mu.Unlock()
		if live == 0 && !running {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("trimmer running %v with %d live mappings after every release for %v%s", running, live, hungAfter, loadNote())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A mapped delta's segment starts inside its mapping, past the header: its pages leave the
// resident set all the same.
func TestDropResidentInsideAMapping(t *testing.T) {
	if !residentReadable() {
		t.Skip("the file-backed resident set is read on Linux only")
	}
	const size = 16 << 20 // under MappedBudget, so the trimmer leaves it alone
	if size > MappedBudget {
		t.Fatal("the trimmer would let the mapping go by itself")
	}
	p := filepath.Join(t.TempDir(), "delta.bin")
	if err := os.WriteFile(p, make([]byte, size), 0o600); err != nil {
		t.Fatal(err)
	}
	data, release, err := mapFile(p)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	dropResident(data)
	before, _ := fileResident()
	sum := 0
	for i := 0; i < len(data); i += 4096 {
		sum += int(data[i])
	}
	read, _ := fileResident()
	dropResident(data[deltaHeader:])
	after, _ := fileResident()
	if sum != 0 || read-before < size/2 {
		t.Fatalf("reading %d MiB made %d MiB resident", size>>20, (read-before)>>20)
	}
	if left := after - before; left > size/4 {
		t.Errorf("%d of %d MiB stayed resident after the segment was let go", left>>20, size>>20)
	}
}
