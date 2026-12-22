package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"jumpkick.build/jk/internal/release"
)

func junction(t *testing.T, link, target string) {
	t.Helper()
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v %s", err, out)
	}
	t.Cleanup(func() { _ = os.Remove(link) })
}

// Scoop shims apps\jk\current\bin\jk.exe, current a junction to the version's directory: jk run by
// that path is an entry point, and a home below a junction is one it installs into and hands over to.
func TestFindEntryThroughJunctions(t *testing.T) {
	l := layEntry(t, true)
	root := filepath.Dir(l.home)
	current := filepath.Join(root, "current")
	junction(t, current, filepath.Join(root, "libexec"))
	exe := filepath.Join(current, "bin", "jk.exe")

	e := findEntry(exe, lookupOf(map[string]string{"JK_HOME": l.home}))
	if e == nil || e.home != l.home || e.run != "" || e.refused != "" || e.unusable != "" {
		t.Fatalf("nothing installed: %+v", e)
	}
	installed := l.install(t, "1.0.0")
	if e = findEntry(exe, lookupOf(map[string]string{"JK_HOME": l.home})); e == nil || e.run != installed {
		t.Fatalf("installed: %+v, want run %s", e, installed)
	}

	moved := filepath.Join(t.TempDir(), "moved")
	junction(t, moved, root)
	home := filepath.Join(moved, "home")
	if e = findEntry(exe, lookupOf(map[string]string{"JK_HOME": home})); e == nil || e.run == "" || e.unusable != "" {
		t.Errorf("a home below a junction: %+v", e)
	}
	if got := release.InstalledHome(filepath.Join(home, "bin", "jk.exe")); !release.SameDir(got, l.home) {
		t.Errorf("InstalledHome below a junction = %q, want %s", got, l.home)
	}
	if _, err := release.PrepareInstall(home); err != nil {
		t.Errorf("PrepareInstall below a junction: %v", err)
	}
}

// What is itself a junction is refused: the home, and the directories jk runs from and writes to.
func TestEntryRefusesJunctionsOfTheHome(t *testing.T) {
	for _, name := range []string{"home", "bin", "versions"} {
		t.Run(name, func(t *testing.T) {
			l := layEntry(t, true)
			l.install(t, "1.0.0")
			at := l.home
			if name != "home" {
				at = filepath.Join(l.home, name)
			}
			aside := at + "-aside"
			if err := os.Rename(at, aside); err != nil {
				t.Fatal(err)
			}
			junction(t, at, aside)
			exe := filepath.Join(filepath.Dir(l.home), "libexec", "bin", "jk.exe")
			e := findEntry(exe, lookupOf(map[string]string{"JK_HOME": l.home}))
			if e == nil || e.refused == "" || e.run != "" {
				t.Errorf("%s a junction: %+v, want a refusal", name, e)
			}
		})
	}
}
