package release

import "testing"

func TestCISet(t *testing.T) {
	for v, want := range map[string]bool{"": false, "0": false, "false": false, "FALSE": false, " False ": false,
		"true": true, "1": true, "yes": true, "no": true, "TRUE": true, "github": true} {
		if _, got := CISet(func(string) string { return v }); got != want {
			t.Errorf("CI=%q: %v, want %v", v, got, want)
		}
	}
}
