package golist

import (
	"os"
	"testing"
)

// TestMain gives the go command a private build cache: tests never write the user's.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "golist-gocache-")
	if err != nil {
		panic(err)
	}
	os.Setenv("GOCACHE", dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
