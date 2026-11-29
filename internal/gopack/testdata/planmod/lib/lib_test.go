package lib

import (
	"os"
	"testing"
)

func TestGreet(t *testing.T) {
	if Greet("x") != "HELLO x" {
		t.Fatal(Greet("x"))
	}
	if _, err := os.ReadFile("testdata/input.txt"); err != nil {
		t.Fatal(err)
	}
}

func TestSub(t *testing.T) {
	t.Run("a", func(t *testing.T) {})
	t.Run("b", func(t *testing.T) { t.Skip("later") })
}
