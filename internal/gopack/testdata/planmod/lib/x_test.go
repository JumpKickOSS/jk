package lib_test

import (
	"testing"

	"example.com/plan/lib"
)

func TestExternal(t *testing.T) {
	if lib.Greet("y") == "" {
		t.Fatal("empty")
	}
}
