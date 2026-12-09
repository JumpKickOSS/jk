//go:build unix

package graph

import (
	"os"
	"testing"
	"unsafe"

	"golang.org/x/sys/unix"
)

// ProtectEdges makes the pages of g's edge sections (edges, the in, out and file indices of
// edges) unreadable until the returned function is called: g must be a mapped snapshot. A read
// of them faults; under debug.SetPanicOnFault the reader panics.
func ProtectEdges(t *testing.T, g *Graph) (restore func()) {
	t.Helper()
	if g.mapped == nil || len(g.edges) == 0 || len(g.fileIdx) == 0 {
		t.Fatal("ProtectEdges: not a mapped graph with edges")
	}
	start := unsafe.Pointer(&g.edges[0])
	lo := uintptr(start)
	hi := uintptr(unsafe.Pointer(&g.fileIdx[len(g.fileIdx)-1])) + 4
	page := uintptr(os.Getpagesize())
	skip := (page - lo%page) % page
	if hi&^(page-1) <= lo+skip {
		t.Fatal("ProtectEdges: the edge sections fill no whole page")
	}
	b := unsafe.Slice((*byte)(unsafe.Add(start, skip)), hi&^(page-1)-(lo+skip))
	if err := unix.Mprotect(b, unix.PROT_NONE); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := unix.Mprotect(b, unix.PROT_READ); err != nil {
			t.Fatal(err)
		}
	}
}
