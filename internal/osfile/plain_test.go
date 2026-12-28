package osfile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"testing"
)

func TestPlain(t *testing.T) {
	held := errors.New("it is in use")
	unlink := &fs.PathError{Op: "unlinkat", Path: "t/a.jar", Err: held}
	rename := &os.LinkError{Op: "renameat", Old: "bin/jk.exe", New: "bin/jk.exe.old-1", Err: held}
	for _, tt := range []struct {
		err  error
		want string
	}{
		{unlink, "t/a.jar: it is in use"},
		{fmt.Errorf("clean t: %w", unlink), "clean t: t/a.jar: it is in use"},
		{errors.Join(held, fmt.Errorf("undo: %w", unlink)), "it is in use\nundo: t/a.jar: it is in use"},
		// What a person's own words name stays.
		{&fs.PathError{Op: "open", Path: "a", Err: held}, "open a: it is in use"},
		{&fs.PathError{Op: "stat", Path: "a", Err: held}, "stat a: it is in use"},
		{held, "it is in use"},
	} {
		got := Plain(tt.err)
		if got.Error() != tt.want {
			t.Errorf("Plain(%v) = %q, want %q", tt.err, got, tt.want)
		}
		if !errors.Is(got, held) {
			t.Errorf("Plain(%v) lost its cause", tt.err)
		}
	}
	for _, err := range []error{unlink, fmt.Errorf("moving: %w", rename), held} {
		got := Refused("C:/bin/jk.exe", err)
		if got.Error() != "C:/bin/jk.exe: it is in use" || !errors.Is(got, held) {
			t.Errorf("Refused(%v) = %q", err, got)
		}
	}
	if Plain(nil) != nil || Refused("a", nil) != nil {
		t.Error("no error became one")
	}
}
