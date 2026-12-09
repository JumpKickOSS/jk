package cas

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// A small tree is synced entry by entry, every regular file and directory; a larger one by one
// call for the filesystem where there is one, else entry by entry.
func TestSyncTree(t *testing.T) {
	cases := []struct {
		name      string
		files     int  // regular files under root/d
		haveWhole bool // the system can flush a filesystem in one call
		wantWhole bool
	}{
		{"small tree, one by one", 3, true, false},
		{"at the limit, one by one", 6, true, false}, // root, d and 6 files: 8 entries
		{"past the limit, whole filesystem", 7, true, true},
		{"past the limit, no whole call", 7, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "tree")
			d := filepath.Join(root, "d")
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
			want := []string{"dir " + root, "dir " + d}
			for i := range c.files {
				p := filepath.Join(d, fmt.Sprintf("f%d", i))
				if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
				want = append(want, "file "+p)
			}
			var got []string
			s := treeSyncer{limit: 8,
				whole: func(p string) (bool, error) {
					if c.haveWhole {
						got = append(got, "whole "+p)
					}
					return c.haveWhole, nil
				},
				file: func(p string) error { got = append(got, "file "+p); return nil },
				dir:  func(p string) error { got = append(got, "dir "+p); return nil },
			}
			if err := s.sync(root); err != nil {
				t.Fatal(err)
			}
			if c.wantWhole {
				want = []string{"whole " + root}
			}
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("synced\n%v\nwant\n%v", got, want)
			}
		})
	}
}
