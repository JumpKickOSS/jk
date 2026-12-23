package pack

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// UnreadableDir is an action's input under a directory that is there and refuses to be listed: the
// action has not failed on what it holds, nothing knows what that is. Every action reading the
// directory fails with it.
type UnreadableDir struct{ Dir string }

func (e *UnreadableDir) Error() string {
	return "cannot read the directory " + e.Dir + ": permission denied"
}

// inputError is why the input named what of action id could not be read: the directory that
// refused, when one did, else err with what was asked.
func inputError(id, what string, err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) && errors.Is(pe, fs.ErrPermission) {
		// An entry that cannot be looked at (a directory without its search bit) is its
		// directory's refusal; one that opens and is no directory is a file nobody may read.
		if fi, serr := os.Lstat(pe.Path); serr != nil {
			return &UnreadableDir{Dir: filepath.Dir(pe.Path)}
		} else if fi.IsDir() {
			return &UnreadableDir{Dir: pe.Path}
		}
	}
	return fmt.Errorf("%s: input %s: %w", id, what, err)
}
