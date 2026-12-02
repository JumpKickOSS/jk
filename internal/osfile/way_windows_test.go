//go:build windows

package osfile

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// A junction (mklink /J, which needs no privilege, unlike a symbolic link: TestLinkOnTheWay skips
// on a Windows account without it) is a link on the way: an output directory committed as a
// junction to elsewhere is refused, and one into a directory the user allows is taken.
func TestLinkOnTheWayJunction(t *testing.T) {
	base := t.TempDir()
	ws, out := filepath.Join(base, "ws"), filepath.Join(base, "out")
	for _, d := range []string{filepath.Join(ws, "deep"), out} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, l := range []string{filepath.Join(ws, "target"), filepath.Join(ws, "deep", "inner")} {
		if b, err := exec.Command("cmd", "/c", "mklink", "/J", l, out).CombinedOutput(); err != nil {
			t.Fatalf("mklink /J %s: %v: %s", l, err, b)
		}
	}
	j := func(s ...string) string { return filepath.Join(append([]string{ws}, s...)...) }
	for _, tc := range []struct {
		p     string
		self  bool
		allow []string
		want  string
	}{
		{j("target"), false, nil, ""},
		{j("target"), true, nil, j("target")},
		{j("target", "app", "classes"), false, nil, j("target")},
		{j("deep", "inner", "app"), false, nil, j("deep", "inner")},
		{j("target", "app"), false, []string{out}, ""},
	} {
		if got := LinkOnTheWay(ws, tc.p, tc.self, tc.allow); got != tc.want {
			t.Errorf("LinkOnTheWay(ws, %s, %v, %v) = %q, want %q", tc.p, tc.self, tc.allow, got, tc.want)
		}
	}
	// Within resolves a junction as it does a link: one inside ws leading out is not inside.
	if Within(ws, j("target", "x")) {
		t.Error("Within took a path through a junction out of ws as inside")
	}
	if !Within(out, j("target", "x")) {
		t.Error("Within did not follow the junction into out")
	}
}
