package pipeline

import "testing"

func TestCIRun(t *testing.T) {
	for _, c := range []struct {
		v    string
		want bool
	}{{"", false}, {"0", false}, {"false", false}, {"No", false}, {"true", true}, {"1", true}, {"github", true}} {
		if got := ciRun(map[string]string{"CI": c.v}); got != c.want {
			t.Errorf("CI=%q: %v, want %v", c.v, got, c.want)
		}
	}
	if ciRun(nil) {
		t.Error("no environment is not CI")
	}
}
