package gopack

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/pack/packtest"
	"jumpkick.build/jk/protocol"
)

// Every variable the go command reads is in the key of a step once, given by the environment, by go
// env -w or by both, and one that changes what is built moves the build's and the link's keys. The
// environment's wins, as it does for go.
func TestGoVariablesAreKeyedOnce(t *testing.T) {
	p, inst := realPack(t)
	dir := t.TempDir()
	writeAll(t, dir, map[string]string{"go.mod": "module ex/x\n\ngo 1.24\n", "main.go": "package main\n\nfunc main() {}\n",
		"x_test.go": "package main\n\nimport \"testing\"\n\nfunc TestX(t *testing.T) {}\n"})
	exec := &protocol.BuildRequest{Packs: map[string]json.RawMessage{"go": json.RawMessage(`{"testFlags":["-exec=true"]}`)}} // tests of any platform are planned
	keys := func(t *testing.T, target string, env, file map[string]string) packtest.Items {
		t.Helper()
		job := maps.Clone(env)
		job["GOENV"] = filepath.Join(t.TempDir(), "goenv")
		goos, goarch, _ := strings.Cut(target, "/")
		set := map[string]string{"GOOS": goos, "GOARCH": goarch}
		if env["CGO_ENABLED"] == "" && file["CGO_ENABLED"] == "" {
			set["CGO_ENABLED"] = "0"
		}
		maps.Copy(set, file)
		var text strings.Builder
		for _, n := range slices.Sorted(maps.Keys(set)) {
			fmt.Fprintf(&text, "%s=%s\n", n, set[n])
		}
		if err := os.WriteFile(job["GOENV"], []byte(text.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS == "windows" {
			job["SystemRoot"], job["LocalAppData"] = os.Getenv("SystemRoot"), os.Getenv("LocalAppData")
		} else {
			job["HOME"] = os.Getenv("HOME")
		}
		out := packtest.Items{}
		for _, verb := range []string{"build", "package", "check", "test"} {
			res, err := p.plan(context.Background(), protocol.PlanParams{Root: dir, Verb: verb, Env: job, Request: exec,
				Members: []protocol.PlanInput{{Member: ".", Dir: dir}}, Platform: *inst.Platform})
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range res.Diagnostics {
				if d.Severity == protocol.SeverityError {
					t.Fatalf("%s: %s", verb, d.Message)
				}
			}
			if len(res.Actions) == 0 {
				t.Fatalf("%s planned nothing", verb)
			}
			for _, a := range res.Actions {
				seen := map[string]bool{}
				for _, in := range a.Inputs {
					if in.Env != "" && seen[in.Env] {
						t.Errorf("%s: %s takes %s twice", verb, a.ID, in.Env)
					}
					seen[in.Env] = true
				}
				for n := range env {
					if verb == "test" && !seen[n] {
						t.Errorf("a test reads %s, which its key does not hold", n)
					}
				}
			}
			job := maps.Clone(job)
			job["GOENV"] = "" // its path is the case's own
			out.Merge(verb, packtest.Keyed{Root: dir, Dir: dir, Env: job}.KeyItems(t, res.Actions...))
		}
		return out
	}
	host := inst.Platform.OS + "/" + inst.Platform.Arch
	cgo := map[string]string{"CGO_ENABLED": "1"}
	for _, c := range []struct {
		name, a, b string // two values
		target     string
		with       map[string]string // set in the file beside it
		builds     bool              // it changes what is built
		envOnly    bool              // no go setting: go env -w refuses it
	}{
		{name: "GOAMD64", a: "v2", b: "v3", target: "linux/amd64", builds: true},
		{name: "GOARM64", a: "v8.1", b: "v9.0", target: "linux/arm64", builds: true},
		{name: "GOARM", a: "6", b: "5", target: "linux/arm", builds: true},
		{name: "GO386", a: "softfloat", b: "sse2", target: "linux/386", builds: true},
		{name: "GOPPC64", a: "power9", b: "power10", target: "linux/ppc64le", builds: true},
		{name: "GORISCV64", a: "rva22u64", b: "rva23u64", target: "linux/riscv64", builds: true},
		{name: "GOWASM", a: "satconv", b: "signext", target: "js/wasm", builds: true},
		{name: "GOMIPS", a: "softfloat", b: "hardfloat", target: "linux/mips", builds: true},
		{name: "GOMIPS64", a: "softfloat", b: "hardfloat", target: "linux/mips64", builds: true},
		{name: "GOFLAGS", a: "-trimpath", b: "-ldflags=-w", target: host, builds: true},
		{name: "GOEXPERIMENT", a: "nojsonv2", b: "jsonv2", target: host, builds: true},
		{name: "GOFIPS140", a: "latest", b: "off", target: host, builds: true},
		{name: "GODEBUG", a: "panicnil=1", b: "http2client=0", target: host, builds: true},
		{name: "CGO_ENABLED", a: "1", b: "0", target: host, builds: true},
		{name: "CGO_CFLAGS", a: "-O1", b: "-O2", target: host, with: cgo, builds: true},
		{name: "CC", a: "one-cc", b: "two-cc", target: host, with: cgo, builds: true},
		{name: "CPATH", a: "/a", b: "/b", target: host, with: cgo, builds: true, envOnly: true},
		{name: "PKG_CONFIG_PATH", a: "/a", b: "/b", target: host, with: cgo, builds: true, envOnly: true},
		{name: "GOPRIVATE", a: "ex/a", b: "ex/b", target: host},
		{name: "GONOSUMDB", a: "ex/a", b: "ex/b", target: host},
		{name: "GOTOOLCHAIN", a: "local", b: "auto", target: host},
	} {
		t.Run(c.name, func(t *testing.T) {
			none := keys(t, c.target, map[string]string{}, c.with)
			file := maps.Clone(c.with)
			if file == nil {
				file = map[string]string{}
			}
			env := map[string]string{c.name: c.a}
			byEnv := keys(t, c.target, env, c.with)
			file[c.name] = c.b
			built := func(i packtest.Items) string {
				out := map[string]map[string]string{}
				for id, items := range i {
					if !strings.Contains(id, "go:test") {
						out[id] = items
					}
				}
				return fmt.Sprint(out)
			}
			if moved := built(byEnv) != built(none); moved != c.builds {
				t.Errorf("in the environment it moves the build's keys: %v, want %v", moved, c.builds)
			}
			if c.envOnly {
				return
			}
			byFile, both := keys(t, c.target, map[string]string{}, file), keys(t, c.target, env, file)
			if c.with["CGO_ENABLED"] == "" && c.name != "CGO_ENABLED" || c.name == "CGO_ENABLED" {
				if moved := built(byFile) != built(byEnv); moved != c.builds {
					t.Errorf("another value by go env -w has another key: %v, want %v", moved, c.builds)
				}
			}
			if built(both) != built(byEnv) {
				t.Errorf("the environment's value does not win over go env -w's:\n%s\n%s", built(both), built(byEnv))
			}
		})
	}
}
