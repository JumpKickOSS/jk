package workspace

import (
	"strings"
	"testing"
)

// The cases of the Java engine's ReleaseVersionTest that are the manifest's: the rewrite keeps
// comments, spacing and key order and touches only the root's literal; an inherited version has
// nothing to rewrite; every match's one group of a [release] files pattern moves.
func TestDeclaredAndSetVersion(t *testing.T) {
	manifest := "# the widget\nname    = \"widget\"\nversion = \"1.4.7\"   # next release\ngroup   = \"com.example\"\n\n[dependencies]\nversion = \"9.9.9\"\n"
	if v, ok := DeclaredVersion(manifest); !ok || v != "1.4.7" {
		t.Fatalf("declared %q %v", v, ok)
	}
	got, err := SetVersion(manifest, "1.4.8")
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.Replace(manifest, `version = "1.4.7"   # next release`, `version = "1.4.8"   # next release`, 1); got != want {
		t.Errorf("rewrite:\n%s\nwant\n%s", got, want)
	}
	crlf := strings.ReplaceAll(manifest, "\n", "\r\n")
	if got, err := SetVersion(crlf, "2.0.0"); err != nil || !strings.Contains(got, "version = \"2.0.0\"   # next release\r\n") || strings.Count(got, "\r\n") != strings.Count(crlf, "\r\n") {
		t.Errorf("CRLF rewrite %q %v", got, err)
	}
	for _, inherited := range []string{"name = \"widget\"\nversion.workspace = true\n", "name = \"w\"\n[java]\nversion = \"25\"\n", ""} {
		if v, ok := DeclaredVersion(inherited); ok {
			t.Errorf("%q declares %q", inherited, v)
		}
		if _, err := SetVersion(inherited, "1.0.1"); err == nil || !strings.Contains(err.Error(), "no `version") {
			t.Errorf("SetVersion(%q): %v", inherited, err)
		}
	}
}

func TestReplaceGroup(t *testing.T) {
	file := "A=\"1.0.0\"\nB=\"1.0.0\" # keep\n"
	got, err := ReplaceGroup(file, `(?m)^[AB]="([^"]+)"`, "1.0.1")
	if err != nil || got != "A=\"1.0.1\"\nB=\"1.0.1\" # keep\n" {
		t.Errorf("%q %v", got, err)
	}
	if _, err := ReplaceGroup(file, `Z="([^"]+)"`, "1.0.1"); err == nil || !strings.Contains(err.Error(), "matches nothing") {
		t.Errorf("no match: %v", err)
	}
	if _, err := ReplaceGroup(file, `A=`, "1"); err == nil {
		t.Error("a pattern without a group was taken")
	}
}
