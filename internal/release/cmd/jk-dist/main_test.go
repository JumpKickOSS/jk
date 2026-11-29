package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// TestNoticesUpToDate regenerates THIRD_PARTY_NOTICES.md and compares it with the checked-in
// file: a dependency or a vendored asset that changed without its notice fails here.
func TestNoticesUpToDate(t *testing.T) {
	if testing.Short() {
		t.Skip("lists every platform's module graph")
	}
	root, err := filepath.Abs("../../../..")
	if err != nil {
		t.Fatal(err)
	}
	want, err := RootNotices(root)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(root, NoticesFile))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s is out of date: run go run ./internal/release/cmd/jk-dist notices", NoticesFile)
	}
}
