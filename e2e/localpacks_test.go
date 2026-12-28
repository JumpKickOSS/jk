package e2e

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/protocol"
)

// A person's own pack, in <home>/local-packs, builds under the installed jk, the one jk self update
// installs, the one it rolls back to and after another install over the home, its files untouched.
// One of another contract, and two of one name, are refused with the reason, which a restart of the
// daemon does not change.
func TestLocalPackOutlivesUpdates(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture makes symbolic links")
	}
	h := newUpdateHome(t, "2.0.0")
	// By its real path, as jk names it (macOS's /var is a link).
	local := filepath.Join(transport.Paths(h.e.home).Home, pack.LocalDir)
	tcs := delegatePack(t, filepath.Join(local, "deleg"))
	h.vars = append(h.vars, "JK_AUTO_UPDATE=0", "JK_DELEG_TOOLCHAINS="+tcs)
	files := func() map[string]string {
		out := map[string]string{}
		ents, _ := os.ReadDir(filepath.Join(local, "deleg"))
		for _, e := range ents {
			out[e.Name()] = readText(t, filepath.Join(local, "deleg", e.Name()))
		}
		return out
	}
	before := files()

	ws := t.TempDir()
	write(t, filepath.Join(ws, "jk.toml"), "[workspace]\nmembers = [\".\", \"app\"]\n")
	write(t, filepath.Join(ws, "deleg.json"), "\n")
	write(t, filepath.Join(ws, "deleg-lock.txt"), "left-pad 1.3.0\n")
	write(t, filepath.Join(ws, "deleg.config"), "strict\n")
	mkdir(t, filepath.Join(ws, "app", "src"))
	write(t, filepath.Join(ws, "app", "deleg.json"), "left-pad\n")
	builds := func(when, version string) {
		t.Helper()
		if st := release.State(h.e.home); st.Current != version {
			t.Fatalf("%s: the home is at %+v, want %s", when, st, version)
		}
		if got := files(); len(got) != len(before) || got["pack.json"] != before["pack.json"] || got["describe.json"] != before["describe.json"] || got["deleg-pack"] != before["deleg-pack"] {
			t.Fatalf("%s: the pack's files are changed", when)
		}
		write(t, filepath.Join(ws, "app", "src", "main.js"), "console.log('"+when+"')\n")
		if r := h.run(t, ws, nil, "-O", "jsonl", "build"); r.code != 0 || stepStatuses(t, r.stdout)["app deleg:build"] != "succeeded" {
			t.Fatalf("%s: %s", when, r)
		}
	}
	builds("installed", "2.0.0")
	h.rel.latest(t, h.site, "2.0.1", 0)
	if r := h.run(t, ws, h.installVars, "self", "update"); r.code != 0 {
		t.Fatalf("self update: %s", r)
	}
	builds("updated", "2.0.1")
	if r := h.run(t, ws, h.installVars, "self", "rollback"); r.code != 0 {
		t.Fatalf("self rollback: %s", r)
	}
	builds("rolled back", "2.0.0")
	root, _ := repoRoot()
	if r := h.e.run(t.TempDir(), h.installVars, "sh", filepath.Join(root, "install.sh")); r.code != 0 {
		t.Fatalf("installed over the home: %s", r)
	}
	builds("installed over", "2.0.1")

	refused := func(what string, want ...string) {
		t.Helper()
		_ = h.run(t, ws, nil, "daemon", "stop")
		for _, args := range [][]string{{"--no-ansi", "build"}, {"--no-ansi", "daemon", "restart"}, {"--no-ansi", "build"}, {"--no-ansi", "pack", "list"}, {"--no-ansi", "doctor"}} {
			r := h.run(t, ws, nil, args...)
			if args[1] == "daemon" {
				continue
			}
			said := strings.Join(strings.Fields(r.stdout+r.stderr), " ")
			for _, w := range want {
				if !strings.Contains(said, w) {
					t.Errorf("%s: jk %v lacks %q: %s", what, args, w, r)
				}
			}
			if args[1] == "build" && (r.code == 0 || strings.Contains(said, "daemon restart")) {
				t.Errorf("%s: %s", what, r)
			}
		}
	}
	describe := filepath.Join(local, "deleg", "describe.json")
	write(t, describe, strings.Replace(before["describe.json"], protocol.ContractVersion, "pack/3", 1))
	refused("an older contract", "the deleg pack in ", "speaks contract pack/3", protocol.ContractVersion, "its author must rebuild it")
	write(t, describe, before["describe.json"])
	mkdir(t, filepath.Join(local, "copy"))
	for name, text := range before {
		write(t, filepath.Join(local, "copy", name), text)
	}
	refused("two of one name", filepath.Join(local, "copy")+" and "+filepath.Join(local, "deleg"), "all named deleg")
}
