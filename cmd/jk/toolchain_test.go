package main

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"jumpkick.build/jk/protocol"
)

// jk toolchain install asks for what was written: jkd does not answer 21 with an installed 25.
// ensure and home take what satisfies the request, as a build does.
func TestToolchainInstallIsAsWritten(t *testing.T) {
	for verb, exact := range map[string]bool{"install": true, "ensure": false, "home": false} {
		h := newHarness(t, nil)
		h.d.running = true
		h.d.answers = map[string]any{"toolchains/install": protocol.ToolchainsResult{}}
		h.run("toolchain", verb, "acmert", "21")
		var p protocol.ToolchainsParams
		if err := json.Unmarshal(h.d.asked["toolchains/install"], &p); err != nil || p.Request != "21" || p.Exact != exact {
			t.Errorf("%s asked %+v (%v), want exact %v", verb, p, err, exact)
		}
	}
}

// A file's toolchain-download reaches jkd with the file it is from; a variable goes as it is.
func TestToolchainDownloadNamesItsFile(t *testing.T) {
	ws := t.TempDir()
	manifest := filepath.Join(ws, "jk.toml")
	writeFile(t, manifest, "name = \"ws\"\n\n[config]\ntoolchain-download = false\n")
	for _, c := range []struct{ env, value, from string }{{"", "false", manifest}, {"true", "true", ""}} {
		env := map[string]string{}
		if c.env != "" {
			env["JK_TOOLCHAIN_DOWNLOAD"] = c.env
		}
		h := newHarness(t, env)
		h.c.getwd = func() (string, error) { return ws, nil }
		h.c.environ = func() []string {
			var out []string
			for k, v := range env {
				out = append(out, k+"="+v)
			}
			return out
		}
		h.run("build")
		if len(h.d.submits) != 1 {
			t.Fatalf("submits %d: %s", len(h.d.submits), h.err.String())
		}
		got := h.d.submits[0].Env
		if got["JK_TOOLCHAIN_DOWNLOAD"] != c.value || got["JK_TOOLCHAIN_DOWNLOAD_FROM"] != c.from {
			t.Errorf("env %q: sent %q from %q, want %q from %q", c.env, got["JK_TOOLCHAIN_DOWNLOAD"], got["JK_TOOLCHAIN_DOWNLOAD_FROM"], c.value, c.from)
		}
	}
}
