//go:build !windows

package trust

import (
	"fmt"
	"os"
	"syscall"
)

// private refuses a trust list another account could have written: one this user does not own, or
// that its group or others may write. What it lists runs code as you, so a list someone else could
// edit is no list of yours.
// It reads f's own metadata, so the file checked is the one f reads.
func private(f *os.File, file string) error {
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%s may be written by its group or others (mode %v); jk trusts nothing from it: chmod go-w %s", file, fi.Mode().Perm(), file)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return fmt.Errorf("%s belongs to another user (uid %d); jk trusts nothing from it", file, st.Uid)
	}
	return nil
}
