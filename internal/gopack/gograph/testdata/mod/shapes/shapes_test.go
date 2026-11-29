package shapes

import "testing"

func TestTotal(t *testing.T) {
	got, err := Total(Default, NewCircle("c", 1))
	if err != nil || got < 4 {
		t.Fatal(got, err)
	}
	if counter != 1 {
		t.Fatal(counter)
	}
}
