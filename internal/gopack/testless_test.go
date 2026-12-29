package gopack

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/gopack/testjson"
	"jumpkick.build/jk/protocol"
)

// Only a package whose test program ended without a call of m.Run is said to have run no test: with a
// cover profile the go command passes a package without tests too, in words of its own. What the plan
// read of the test files decides, on real runs of go test.
func TestNoTestRanIsSaidOfTestProgramsAlone(t *testing.T) {
	p, inst := realPack(t)
	dir := t.TempDir()
	fn := func(pkg string) string { return "package " + pkg + "\n\nfunc N() int { return 1 }\n" }
	writeAll(t, dir, map[string]string{
		"go.mod":                "module ex/cov\n\ngo 1.24\n",
		"a/a.go":                fn("a"),
		"a/a_test.go":           "package a\n\nimport \"testing\"\n\nfunc TestN(t *testing.T) { N() }\n",
		"none/n.go":             fn("none"),
		"types/n.go":            "package types\n\ntype N int\n",
		"excluded/n.go":         fn("excluded"),
		"excluded/n_test.go":    "//go:build integration\n\npackage excluded\n\nimport \"testing\"\n\nfunc TestN(t *testing.T) {}\n",
		"example/n.go":          fn("example"),
		"example/n_test.go":     "package example\n\nfunc ExampleN() { N() }\n",
		"bench/n.go":            fn("bench"),
		"bench/n_test.go":       "package bench\n\nimport \"testing\"\n\nfunc BenchmarkN(b *testing.B) { N() }\n",
		"fuzz/n.go":             fn("fuzz"),
		"fuzz/n_test.go":        "package fuzz\n\nimport \"testing\"\n\nfunc FuzzN(f *testing.F) { f.Fuzz(func(t *testing.T, i int) {}) }\n",
		"onlymain/n.go":         fn("onlymain"),
		"onlymain/n_test.go":    "package onlymain\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestMain(m *testing.M) { os.Exit(m.Run()) }\n",
		"early/n.go":            fn("early"),
		"early/n_test.go":       "package early\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestMain(m *testing.M) { os.Exit(0) }\n\nfunc TestN(t *testing.T) { t.Fatal() }\n",
		"earlyout/n.go":         fn("earlyout"),
		"earlyout/x_test.go":    "package earlyout_test\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestMain(m *testing.M) { os.Stdout.WriteString(\"half\"); os.Exit(0) }\n",
		"earlyout/sub/s.go":     fn("sub"),
		"integration/n.go":      fn("integration"),
		"integration/n_test.go": "//go:build integration\n\npackage integration\n\nimport \"testing\"\n\nfunc TestMain(m *testing.M) {}\n",
	})
	race := []string{"-race"}
	if out, err := exec.Command(goExe(inst.Home), "env", "CGO_ENABLED").Output(); err != nil || strings.TrimSpace(string(out)) != "1" {
		race = nil // the race detector needs cgo
	}
	for _, c := range []struct {
		name  string
		flags []string
		tags  string
		want  []string
	}{
		{"plain", nil, "", []string{"early", "earlyout"}},
		{"coverage", []string{"-coverprofile=PROFILE"}, "", []string{"early", "earlyout"}},
		{"coverage of all by each", []string{"-coverprofile=PROFILE", "-coverpkg=./..."}, "", []string{"early", "earlyout"}},
		{"coverage and race", append([]string{"-coverprofile=PROFILE"}, race...), "", []string{"early", "earlyout"}},
		{"coverage with the tag", []string{"-coverprofile=PROFILE"}, "integration", []string{"early", "earlyout"}},
		{"benchmarks", []string{"-coverprofile=PROFILE", "-bench=.", "-benchtime=1x"}, "", []string{"early", "earlyout"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			tables := json.RawMessage(`{}`)
			args := []string{"test", "-json", "-count=1"}
			if c.tags != "" {
				tables = json.RawMessage(`{"go":{"tags":["` + c.tags + `"]}}`)
				args = append(args, "-tags="+c.tags)
			}
			if _, err := p.memberRead(context.Background(), protocol.MemberReadParams{Root: dir, Member: ".", Dir: dir, Tables: tables}); err != nil {
				t.Fatal(err)
			}
			res, err := p.plan(context.Background(), protocol.PlanParams{Root: dir, Verb: "test", Members: []protocol.PlanInput{{Member: ".", Dir: dir}}, Platform: *inst.Platform})
			if err != nil || len(res.Diagnostics) > 0 {
				t.Fatalf("%v %+v", err, res.Diagnostics)
			}
			profile := filepath.Join(t.TempDir(), "cover.out")
			for _, f := range c.flags {
				args = append(args, strings.Replace(f, "PROFILE", profile, 1))
			}
			cmd := exec.Command(goExe(inst.Home), append(args, "./...")...)
			cmd.Dir = dir
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("go test: %v\n%s", err, out)
			}
			report := filepath.Join(t.TempDir(), "test.jsonl")
			if err := os.WriteFile(report, out, 0o644); err != nil {
				t.Fatal(err)
			}
			got, err := p.collect(context.Background(), protocol.CollectParams{Root: dir, Action: ".:go:test", Member: ".", Format: FormatTestJSON, Reports: []string{report}})
			if err != nil {
				t.Fatal(err)
			}
			var said []string
			for _, d := range got.Diagnostics {
				if d.Code == testjson.CodeNoTestRan {
					said = append(said, strings.TrimPrefix(d.Test.Container[0], "ex/cov/"))
				}
			}
			slices.Sort(said)
			want := c.want
			if c.tags != "" {
				want = append(slices.Clone(want), "integration")
			}
			if !slices.Equal(said, want) {
				t.Errorf("said to have run no test: %v, want %v\n%s", said, want, out)
			}
		})
	}
}

// The plan reads the files that [go] tags and [go] cgo choose, as the build it plans does: an edit of
// one moves the build's key.
func TestThePlanListsWithTheTablesTagsAndCgo(t *testing.T) {
	p, inst := realPack(t)
	dir := t.TempDir()
	writeAll(t, dir, map[string]string{"go.mod": "module ex/x\n\ngo 1.24\n", "x.go": "package x\n", "tagged.go": "//go:build special && fromenv\n\npackage x\n",
		"nocgo.go": "//go:build !cgo\n\npackage x\n", "tagged_test.go": "//go:build special\n\npackage x\n"})
	if _, err := p.memberRead(context.Background(), protocol.MemberReadParams{Root: dir, Member: ".", Dir: dir,
		Tables: json.RawMessage(`{"go":{"tags":["special","fromenv"],"cgo":false}}`)}); err != nil {
		t.Fatal(err)
	}
	res, err := p.plan(context.Background(), protocol.PlanParams{Root: dir, Verb: "build", Env: map[string]string{"GOFLAGS": "-tags=other", "CGO_ENABLED": "1"},
		Members: []protocol.PlanInput{{Member: ".", Dir: dir}}, Platform: *inst.Platform})
	if err != nil || len(res.Diagnostics) > 0 {
		t.Fatalf("%v %+v", err, res.Diagnostics)
	}
	if got := inputPaths(actionByID(res, ".:go:build"), "source"); !slices.Equal(got, []string{"nocgo.go", "tagged.go", "x.go"}) {
		t.Errorf("the build reads %v", got)
	}
	if got := inputPaths(actionByID(res, ".:go:test"), "test-source"); !slices.Equal(got, []string{"tagged_test.go"}) {
		t.Errorf("the tests read %v", got)
	}
}
