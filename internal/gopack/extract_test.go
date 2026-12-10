package gopack

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// One extractor per member, kept while its inputs hold, made anew when one changes.
func TestGraphMemberKept(t *testing.T) {
	p := New(Options{})
	a := p.graphMember(".", "go", []string{"GOTOOLCHAIN=local"}, "/r", "/r")
	for _, tc := range []struct {
		name               string
		member, bin        string
		env                []string
		root, dir          string
		same               bool
		wantEnvContainsKey string
	}{
		{"same inputs", ".", "go", []string{"GOTOOLCHAIN=local"}, "/r", "/r", true, ""},
		{"another go binary", ".", "/opt/go/bin/go", []string{"GOTOOLCHAIN=local"}, "/r", "/r", false, ""},
		{"another environment", ".", "go", []string{"GOTOOLCHAIN=local", "GOCACHEPROG=x"}, "/r", "/r", false, "GOCACHEPROG"},
		{"another directory", ".", "go", []string{"GOTOOLCHAIN=local"}, "/r", "/r/sub", false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := New(Options{})
			first := p.graphMember(".", "go", []string{"GOTOOLCHAIN=local"}, "/r", "/r")
			got := p.graphMember(tc.member, tc.bin, tc.env, tc.root, tc.dir)
			if (got == first) != tc.same {
				t.Errorf("kept %v, want %v", got == first, tc.same)
			}
			if tc.wantEnvContainsKey != "" && !strings.Contains(strings.Join(got.Env, " "), tc.wantEnvContainsKey) {
				t.Errorf("env %v", got.Env)
			}
		})
	}
	if b := p.graphMember("other", "go", []string{"GOTOOLCHAIN=local"}, "/r", "/r/other"); b == a {
		t.Error("two members share an extractor")
	}
}

// The exact pass runs go list with the build's GOCACHEPROG: a helper that does not exist fails
// the pass, and naming it is the proof that it reached the go command.
func TestExtractUsesGraphCacheProg(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go command")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module m\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package m\n\nfunc A() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, tc := range []struct {
		name, prog string
		wantErr    bool
	}{
		{"own cache", "", false},
		{"missing helper", filepath.Join(root, "no-such-helper"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := New(Options{GraphCacheProg: tc.prog})
			if _, err := p.describe(ctx, protocol.DescribeParams{Offline: true}); err != nil {
				t.Fatal(err)
			}
			frags, _, _, err := p.ExtractFragments(ctx, protocol.ExtractParams{Root: root, Tier: "exact", Member: ".", Files: []string{"a.go"}})
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), "no-such-helper") {
					t.Errorf("err %v, want the missing helper named", err)
				}
				return
			}
			if err != nil || len(frags) != 1 || len(frags[0].Decls) == 0 {
				t.Fatalf("fragments %d err %v", len(frags), err)
			}
			// The wire method answers the same facts.
			r, err := p.Host().Extract(ctx, nil, protocol.ExtractParams{Root: root, Tier: "exact", Member: ".", Files: []string{"a.go"}})
			var wire struct {
				Decls []json.RawMessage `json:"decls"`
			}
			if err == nil && len(r.Fragments) == 1 {
				err = json.Unmarshal(r.Fragments[0], &wire)
			}
			if err != nil || len(r.Fragments) != 1 || len(wire.Decls) != len(frags[0].Decls) {
				t.Errorf("wire answer %d fragments, %d decls, err %v", len(r.Fragments), len(wire.Decls), err)
			}
		})
	}
}

// The exact pass runs in the asker's environment (ExtractParams.Env): a GOFLAGS the go command
// refuses fails the pass, naming it, and the same pass without it succeeds. The descriptor asks
// for the go settings, not for every variable of a shell.
func TestExtractRunsInTheAskersEnvironment(t *testing.T) {
	d := New(Options{}).Descriptor()
	if d.Graph == nil || len(d.Graph.Env) == 0 || slices.Contains(d.Graph.Env, "*") || !slices.Contains(d.Graph.Env, "GO*") {
		t.Fatalf("graph.env %v: want the go settings, not everything", d.Graph)
	}
	if testing.Short() {
		t.Skip("runs the go command")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module m\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package m\n\nfunc A() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	p := New(Options{})
	if _, err := p.describe(ctx, protocol.DescribeParams{Offline: true}); err != nil {
		t.Fatal(err)
	}
	in := protocol.ExtractParams{Root: root, Tier: "exact", Member: ".", Files: []string{"a.go"}, Env: map[string]string{"GOFLAGS": "-no-such-flag"}}
	if _, _, _, err := p.ExtractFragments(ctx, in); err == nil || !strings.Contains(err.Error(), "no-such-flag") {
		t.Fatalf("err %v: the asker's GOFLAGS did not reach the go command", err)
	}
	in.Env = map[string]string{"GOFLAGS": "-mod=mod"}
	if frags, _, _, err := p.ExtractFragments(ctx, in); err != nil || len(frags) != 1 {
		t.Fatalf("fragments %d err %v", len(frags), err)
	}
}

// The GOCACHEPROG line's program, as the go command splits it, is looked for before the pass.
func TestCacheProgStarts(t *testing.T) {
	dir := t.TempDir()
	helper := filepath.Join(dir, "with space", exeName("helper"))
	if err := os.MkdirAll(filepath.Dir(helper), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(helper, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(filepath.Dir(helper), exeName("jk"))
	if err := cacheProgStarts(cacheProgLine(missing, "", "/x", "/y")); err == nil || !strings.Contains(err.Error(), missing) {
		t.Errorf("a missing helper in a quoted dir: %v", err)
	}
	for _, line := range []string{`"` + helper + `" -dir x`, "'" + helper + "'", helper} {
		if strings.Contains(line, " ") && !strings.ContainsAny(line, `"'`) {
			continue // unquoted with a space: not a line cacheProgLine writes
		}
		if err := cacheProgStarts(line); err != nil {
			t.Errorf("%s: %v", line, err)
		}
	}
	if err := cacheProgStarts(filepath.Join(dir, "no-such-helper") + " -dir x"); err == nil || !strings.Contains(err.Error(), "no-such-helper") {
		t.Errorf("missing: %v", err)
	}
}
