// Command casepack is a toy pack for the e2e tests of jkd's cost per test case
// (e2e/cases_test.go): its one action runs on a worker that reports a generated suite of as many
// cases as the member asks for, as fast as the worker contract carries them, so what a run costs
// beyond the worker is jkd's (and the client's). It is written with packsdk, as a pack outside
// this repository would be.
//
//	case-pack host       the pack host (pack.json runs it)
//	case-pack worker     the worker of pool "cases"
//	case-pack --describe prints the describe file
//
// A member is a directory holding cases.json, its suite:
//
//	{"cases": 1000000, "classes": 2000, "fail": 3, "skip": 10, "depth": 2, "report": false}
//
// cases are spread over classes outermost containers (each nested depth-1 levels deep, as a
// suite of suites is); fail of them fail, with a message and a stack, and skip are skipped.
// They reach jkd as worker events as they finish, or, with report, as a jk:jsonl report file
// jkd reads when the run ends (the Java pack's test driver reports so).
// The action is keyed by the file, so an edit runs it again (and jk test --rerun does).
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"jumpkick.build/jk/packsdk"
	"jumpkick.build/jk/protocol"
)

func main() {
	var err error
	switch {
	case len(os.Args) > 1 && os.Args[1] == "--describe":
		err = json.NewEncoder(os.Stdout).Encode(descriptor())
	case len(os.Args) > 1 && os.Args[1] == "host":
		packsdk.RunHost(host())
	case len(os.Args) > 1 && os.Args[1] == "worker":
		packsdk.RunWorker(worker())
	default:
		err = errors.New("usage: case-pack host | worker | --describe")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "case-pack:", err)
		os.Exit(1)
	}
}

func descriptor() protocol.Descriptor {
	return protocol.Descriptor{
		Contract: protocol.ContractVersion,
		Pack:     "cases", Version: "0.1.0", Depth: protocol.DepthIntercept,
		NativeFiles: []protocol.NativeFile{{Pattern: "cases.json", Role: "truth"}},
		Resolution:  "none",
		StepKinds:   []protocol.StepKindDecl{{Kind: "cases:test", Label: "test", Stage: "test"}},
		Workers: []protocol.WorkerLaunch{{
			Pool: "cases", Argv: []string{"${pack}/case-pack${exe}", "worker"},
			Memory: protocol.MemorySpec{DefaultBytes: 512 << 20, PerSlotBytes: 128 << 20}, Concurrency: 4, Reuse: "warm", IdleMs: 60000,
		}},
	}
}

// suite is a member's cases.json.
type suite struct {
	Cases   int  `json:"cases"`
	Classes int  `json:"classes"`
	Fail    int  `json:"fail"`
	Skip    int  `json:"skip"`
	Depth   int  `json:"depth"`
	Report  bool `json:"report"`
}

func host() packsdk.Host {
	var mu sync.Mutex
	members := map[string]string{}
	return packsdk.Host{
		Describe: func(context.Context, protocol.DescribeParams) (protocol.Descriptor, error) { return descriptor(), nil },
		ReadMember: func(_ context.Context, p protocol.MemberReadParams) (protocol.MemberReadResult, error) {
			b, err := os.ReadFile(filepath.Join(p.Dir, "cases.json"))
			if err != nil {
				return protocol.MemberReadResult{}, packsdk.Errorf(packsdk.CodeRequestFailed, "%v", err)
			}
			mu.Lock()
			members[p.Member] = string(b)
			mu.Unlock()
			return protocol.MemberReadResult{Name: filepath.Base(p.Dir), Version: "1.0.0"}, nil
		},
		Plan: func(ctx context.Context, pr *packsdk.Progress, p protocol.PlanParams) (protocol.PlanResult, error) {
			mu.Lock()
			defer mu.Unlock()
			var out protocol.PlanResult
			for _, pm := range p.Members {
				spec, _ := json.Marshal(map[string]string{"suite": members[pm.Member]})
				a := protocol.Action{
					ID: pm.Member + ":cases:test", Member: pm.Member, Kind: "cases:test",
					Inputs: []protocol.Input{{Role: "source", Path: "cases.json"}},
					Key:    protocol.KeyMaterial{Version: "cases-1"},
					Tests:  &protocol.TestReporting{Results: "neutral"},
					Run:    protocol.Run{Worker: &protocol.WorkerRun{Pool: "cases", Spec: spec}},
				}
				var s suite
				if json.Unmarshal([]byte(members[pm.Member]), &s) == nil && s.Report {
					a.Outputs = []protocol.OutputDecl{{Name: "results", Path: "results.jsonl", Kind: "file"}}
					a.Reports = []protocol.Report{{Output: "results", Format: protocol.ReportJSONL}}
				}
				out.Actions = append(out.Actions, a)
			}
			return out, nil
		},
	}
}

func worker() packsdk.Worker {
	return packsdk.Worker{
		Runtime: "go",
		Execute: func(ctx context.Context, x *packsdk.Execution) (protocol.ExecuteResult, error) {
			var spec struct {
				Suite string `json:"suite"`
			}
			var s suite
			if err := json.Unmarshal(x.Params.Spec, &spec); err != nil {
				return protocol.ExecuteResult{}, err
			}
			if err := json.Unmarshal([]byte(spec.Suite), &s); err != nil {
				return protocol.ExecuteResult{}, err
			}
			out := &reporter{x: x}
			if s.Report {
				f, err := os.Create(x.OutputPath("results"))
				if err != nil {
					return protocol.ExecuteResult{}, err
				}
				w := bufio.NewWriterSize(f, 256<<10)
				out.file = packsdk.NewReportWriter(w)
				defer func() { w.Flush(); f.Close() }()
			}
			failed := run(ctx, out, s)
			if s.Report {
				if err := out.err; err != nil {
					return protocol.ExecuteResult{}, err
				}
			}
			if failed {
				return protocol.ExecuteResult{Status: "failed"}, nil
			}
			return protocol.ExecuteResult{Status: "succeeded"}, nil
		},
	}
}

// reporter sends what a run reports as worker events, or writes it to a report file.
type reporter struct {
	x    *packsdk.Execution
	file *packsdk.ReportWriter
	err  error
}

func (r *reporter) TestCase(c protocol.TestResult) {
	if r.file == nil {
		r.x.TestCase(c)
	} else if err := r.file.TestCase(c); err != nil && r.err == nil {
		r.err = err
	}
}

func (r *reporter) TestContainer(c protocol.TestContainerResult) {
	if r.file == nil {
		r.x.TestContainer(c)
	} else if err := r.file.TestContainer(c); err != nil && r.err == nil {
		r.err = err
	}
}

// run reports the suite: each outermost container's cases, then its nested containers' and its
// own counts. Failures and skips are spread over the run. It says whether a case failed.
func run(ctx context.Context, out *reporter, s suite) bool {
	x := out.x
	s.Classes = max(1, s.Classes)
	s.Depth = max(1, s.Depth)
	per := (s.Cases + s.Classes - 1) / s.Classes
	failEvery, skipEvery := every(s.Cases, s.Fail), every(s.Cases, s.Skip)
	n, failed := 0, false
	x.Progress(0, int64(s.Cases))
	for c := 0; c < s.Classes && n < s.Cases; c++ {
		outer := fmt.Sprintf("org.example.generated.collect.Generated%04dCollectionTester", c)
		container := []string{outer}
		for d := 1; d < s.Depth; d++ {
			container = append(container, fmt.Sprintf("%s [collection size: %d, features: %d]", strings.TrimPrefix(outer, "org.example.generated.collect."), d, c%7))
		}
		res := protocol.TestContainerResult{Container: []string{outer}}
		for i := 0; i < per && n < s.Cases; i++ {
			if ctx.Err() != nil {
				return true
			}
			r := protocol.TestResult{
				Test:       protocol.TestID{Container: container, Case: fmt.Sprintf("testAddAll_supportedSomePresent_%d", i)},
				Outcome:    protocol.TestPassed,
				DurationMs: int64(n % 3),
			}
			switch {
			case failEvery > 0 && n%failEvery == failEvery-1:
				r.Outcome = protocol.TestFailed
				r.Message = fmt.Sprintf("expected:<%d> but was:<%d>", n, n+1)
				r.Exception = "java.lang.AssertionError"
				r.Stack = "java.lang.AssertionError: expected\n\tat org.example.Assert.fail(Assert.java:89)\n\tat " + outer + ".test(Generated.java:42)"
				res.Failed++
				failed = true
			case skipEvery > 0 && n%skipEvery == skipEvery/2:
				r.Outcome = protocol.TestSkipped
				r.Message = "assumption failed"
				res.Skipped++
			}
			out.TestCase(r)
			res.Tests++
			res.DurationMs += r.DurationMs
			n++
			if n%1000 == 0 {
				x.Progress(int64(n), int64(s.Cases))
			}
		}
		if len(container) > 1 { // the nested suite's own counts, then the outermost's
			nested := res
			nested.Container = container
			out.TestContainer(nested)
		}
		out.TestContainer(res)
	}
	x.Progress(int64(n), int64(s.Cases))
	return failed
}

func every(total, k int) int {
	if k <= 0 {
		return 0
	}
	return max(1, total/k)
}
