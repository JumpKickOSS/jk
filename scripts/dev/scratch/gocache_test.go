package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/osfile"
)

func TestTrimGoCache(t *testing.T) {
	const hour = time.Hour
	id := func(n int) string { return fmt.Sprintf("%064x", n) }
	for _, tc := range []struct {
		name  string
		ages  []time.Duration // the entries' last uses
		limit int             // in entries
		left  []bool
	}{
		{"under the limit nothing goes", []time.Duration{90 * hour, 5 * hour}, 2, []bool{true, true}},
		{"the longest unused go first", []time.Duration{5 * hour, 90 * hour, 30 * hour}, 1, []bool{true, false, false}},
		{"what a running build may hold stays over the limit", []time.Duration{2 * hour, 0, 9 * hour}, 1, []bool{true, true, false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := testHost(t, 0)
			dir := filepath.Join(h.root, "go-build")
			put(t, dir, "trim.txt")
			others := []string{put(t, dir, "README"), put(t, dir, "00", "notes.txt"), put(t, dir, "fuzz", "p", id(1)+"-d"), put(t, dir, "zz", id(1)+"-d")}
			var each int64
			var paths []string
			for i, age := range tc.ages {
				p := put(t, dir, fmt.Sprintf("%02x", i), id(i)+[]string{"-a", "-d"}[i%2])
				if err := os.WriteFile(p, []byte(strings.Repeat("x", 100_000)), 0o644); err != nil {
					t.Fatal(err)
				}
				when := time.Now().Add(-age)
				if err := os.Chtimes(p, when, when); err != nil {
					t.Fatal(err)
				}
				fi, err := os.Stat(p)
				if err != nil {
					t.Fatal(err)
				}
				each, paths = max(each, osfile.DiskBytes(fi)), append(paths, p)
			}
			var out strings.Builder
			if err := h.trimGoCache(dir, each*int64(tc.limit), &out); err != nil {
				t.Fatal(err)
			}
			for i, p := range paths {
				if there(p) != tc.left[i] {
					t.Errorf("entry %d, unused for %v: there %v\n%s", i, tc.ages[i], there(p), out.String())
				}
			}
			for _, p := range others {
				if !there(p) {
					t.Errorf("%s is no entry of Go's and was deleted", p)
				}
			}
		})
	}
}

func TestTrimGoCacheRefusesAnotherFolder(t *testing.T) {
	h := testHost(t, 0)
	p := put(t, h.root, "x", "00", strings.Repeat("0", 64)+"-d")
	if err := h.trimGoCache(filepath.Join(h.root, "x"), 0, &strings.Builder{}); err == nil || !there(p) {
		t.Errorf("a folder that is no Go cache: %v", err)
	}
}
