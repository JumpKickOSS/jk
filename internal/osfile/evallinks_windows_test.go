package osfile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Resolving name by name, as on a volume with no DOS name: a plain path resolves, and a junction is
// an error wherever it is in the path, never os.ErrNotExist (RealPath would take it for a name yet to
// be made).
func TestEvalByName(t *testing.T) {
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "real", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := MakeJunction(filepath.Join(base, "real"), filepath.Join(base, "junction")); err != nil {
		t.Fatal(err)
	}
	if got, err := evalByName(filepath.Join(base, "real", "x")); err != nil || filepath.Base(got) != "x" {
		t.Errorf("a plain path: %s, %v", got, err)
	}
	for _, sub := range []string{"junction", `junction\x`} {
		if got, err := evalByName(filepath.Join(base, sub)); err == nil || errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: %s, %v; want an error that is not ErrNotExist", sub, got, err)
		}
	}
}
