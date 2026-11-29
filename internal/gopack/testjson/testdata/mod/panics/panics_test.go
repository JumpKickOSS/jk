package panics

import "testing"

func TestFine(t *testing.T) {}

func TestBoom(t *testing.T) {
	var m map[string]int
	m["x"] = 1
}
