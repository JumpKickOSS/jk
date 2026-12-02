package trust

import (
	"testing"

	"jumpkick.build/jk/internal/osfile"
)

// privateDir is a temporary directory as jk makes its own: owner-only. On Windows one under a
// directory that grants other users access (C:\ does, to what is made under it) would inherit it,
// and the checks under test refuse what such a directory holds.
func privateDir(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	if err := osfile.MkdirPrivate(d); err != nil {
		t.Fatal(err)
	}
	return d
}
