package protocol

import (
	"slices"
	"testing"
)

// The arguments of a captured program come before its own, which win; the command is not changed.
func TestCaptured(t *testing.T) {
	r := &RunCommand{Argv: []string{"tool", "-a", "main"}, CapturedArgs: []string{"-utf8"}}
	if got := r.Captured(); !slices.Equal(got, []string{"tool", "-utf8", "-a", "main"}) {
		t.Errorf("captured %q", got)
	}
	if !slices.Equal(r.Argv, []string{"tool", "-a", "main"}) {
		t.Errorf("the command became %q", r.Argv)
	}
	r.CapturedArgs = nil
	if got := r.Captured(); !slices.Equal(got, r.Argv) {
		t.Errorf("with none %q", got)
	}
}
