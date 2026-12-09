package gopack

import (
	"os"
	"testing"
)

// TestMain gives the go command one private build cache for the whole test process: tests never
// write the user's, and the standard library compiles once, not once per test.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "gopack-gocache-")
	if err != nil {
		panic(err)
	}
	os.Setenv("GOCACHE", dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
