// Package toypack is a small pack for tests: a host and a worker that speak the real pack and
// worker contracts, in process (ServeHost, ServeWorker) or as a re-executed test binary (Main).
//
// The toy language: a member has src/*.txt files. Its compile action concatenates them into
// out/all.txt and writes api.txt with the lines that start with "pub " (the member's
// interface); out declares api as its interface, so a change to a non-pub line leaves dependents
// keyed alike. A line containing "error" fails the compile with an error diagnostic; one
// containing "warn" adds a warning. Member tables (jk.toml's [toy] table, as JSON):
//
//	{"deps": ["lib"], "op": "compile|crash|sleep|mem", "package": true}
//
// package adds an exec action that copies out/all.txt to pkg.txt by running the test binary
// with JK_TOY_ROLE=exec. Environment knobs (read by the host and worker processes):
//
//	JK_TOY_ROLE        host, worker or exec (Main)
//	JK_TOY_PACK        the pack's name (default toy)
//	JK_TOY_EXE         the binary the worker and exec argv run (default os.Executable)
//	JK_TOY_LOG         a file every execution appends "<pack> <action>" to
//	JK_TOY_UNCACHEABLE a reason every worker execution reports its result not storable for
//	JK_TOY_FAIL_IF     a file whose presence fails every compile, its key none the wiser
//	JK_TOY_READS       what every worker execution reports it read beyond its key
//	                   (ExecuteResult.Reads), comma-separated: env:NAME, file:/abs, dir:/abs,
//	                   material:NAME, input:NAME (an execution given a dep of that name)
//	JK_TOY_READABLE    NAME=VALUE: readable key material every compile is planned with
//	JK_TOY_READ_DIGESTS 1: the plan reports the content it read of JK_TOY_READS (PlanReads.Digests)
//	JK_TOY_READS_REWRITE 1: the plan writes the bytes it read of JK_TOY_READS back after reading
//	                   them (a file written during the plan)
//	JK_TOY_MEMBER_READS a file member/read reads and, when it exists, reports
//	                   (MemberReadResult.Reads); the plan labels every compile with what the
//	                   member's read found in it
//	JK_TOY_RETIRE      1: the worker's reports ask to be retired once idle
//	JK_TOY_CRASH_PLAN  a marker path: the first plan/actions that finds it absent creates it and
//	                   crashes the host
//	JK_TOY_EARLY       1: compiles may run early (StepKindDecl.Early); a deps/resolve asked for
//	                   early resolutions sends one early event per member (JK_TOY_EARLY_ORDER
//	                   =reverse: last member first), then, with JK_TOY_EARLY_WAIT=1 (or a list
//	                   of members), waits (10 s at most) until each member's compile is in
//	                   JK_TOY_LOG before it answers
//	JK_TOY_EARLY_GATE  a file such a resolve also waits for (10 s at most) before it answers
//	JK_TOY_EARLY_VERBS the verbs the compile kind names (StepKindDecl.Verbs), comma-separated
//	JK_TOY_EARLY_LEVEL the key material level an early plan gives its compiles (default the
//	                   real plan's): another keys them otherwise
//	JK_TOY_RESOLVE_ERROR a member whose resolve fails (an error diagnostic, after the wait)
//	JK_TOY_RESOLVE_REFUSED a member the lock made is right for and no plan follows of
//	JK_TOY_DESCRIBE_GATE a file the host's pack/describe waits for (10 s at most) before it answers
//	JK_TOY_SHUTDOWN_GATE a file the host's pack/shutdown waits for (10 s at most) before it answers
//	JK_TOY_NO_FACTS    1: a compile of a member with graph facts writes none (its output is optional)
//	JK_TOY_STACK_ARG   an argument the toyc worker's launch adds after its own -toy.stack=1m
//	                   (as a person's added argument would: -toy.stack=2m)
//	JK_TOY_CONCURRENCY the toyc pool's concurrency (default 2)
package toypack

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"jumpkick.build/jk/packsdk"
	"jumpkick.build/jk/protocol"
)

// Options configure an in-process toy host or worker; zero fields read the environment.
type Options struct {
	Pack string
	Exe  string
	Log  string
	// InProcess: the host's descriptor still names a worker argv, but an in-process worker serves
	// it; crash ops make the worker return instead of exiting the process.
	InProcess bool
}

func (o Options) fill() Options {
	if o.Pack == "" {
		o.Pack = env("JK_TOY_PACK", "toy")
	}
	if o.Exe == "" {
		o.Exe = os.Getenv("JK_TOY_EXE")
		if o.Exe == "" {
			o.Exe, _ = os.Executable()
		}
	}
	if o.Log == "" {
		o.Log = os.Getenv("JK_TOY_LOG")
	}
	return o
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// Main runs the role named by JK_TOY_ROLE, a host or a worker over the channel jkd gave it, and exits. Call it from TestMain before
// m.Run when JK_TOY_ROLE is set.
func Main() {
	o := Options{}.fill()
	var err error
	switch os.Getenv("JK_TOY_ROLE") {
	case "host":
		var c io.ReadWriteCloser
		if c, err = packsdk.Channel(); err == nil {
			err = ServeHost(context.Background(), c, o)
		}
	case "worker":
		var c io.ReadWriteCloser
		if c, err = packsdk.Channel(); err == nil {
			err = ServeWorker(context.Background(), c, o)
		}
	case "exec":
		err = execCopy(os.Args[1:])
	case "lint":
		err = lint()
	case "count":
		err = count()
	case "env":
		err = showEnv()
	case "kept":
		err = keptTests()
	default:
		err = errors.New("JK_TOY_ROLE: want host, worker or exec")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "toypack:", err)
		os.Exit(2)
	}
	os.Exit(0)
}

type memberCfg struct {
	Deps    []string `json:"deps"`
	Op      string   `json:"op"`
	Package bool     `json:"package"`
	Tests   string   `json:"tests"` // a native test action reporting these lines ("pass a\nfail b")
	// LiveTests adds a worker test action writing these cases ("pass c/a\npass c/b") to a jk:jsonl
	// file report as it runs, each container's line after its cases, then waiting for the file
	// JK_TOY_HOLD names before it ends.
	LiveTests string `json:"liveTests"`
	// Lint adds an exec action printing these lines ("warn x" and "nostore why" to stdout, "err y" and "fatal z" to
	// stderr, and fails when one is an err or a fatal) into a captured report output collected as
	// diagnostics (a fatal line is none: the tool's own words, in no format the report knows).
	Lint string `json:"lint"`
	// Count adds an exec action with persistent state: it counts its runs in its state directory
	// and writes the count to its output.
	Count bool `json:"count"`
	// Kept adds an exec test action whose tool keeps its own report current (keptTests), its
	// report declared kept (protocol.KeptReport).
	Kept bool `json:"kept"`
	// Cleared adds the same action with a report jkd clears before each run, as a tool's in its own
	// folder that it writes anew each time.
	Cleared bool `json:"cleared"`
	// read is what member/read found in JK_TOY_MEMBER_READS.
	read string
	// EnvKeyed adds an exec action taking these variables as env inputs that writes what it
	// sees of EnvShown ("NAME=value", or "NAME unset") to its output.
	EnvKeyed []string `json:"envKeyed"`
	EnvShown []string `json:"envShown"`
	// EnvSet are further variables of that action's exec (Exec.Env).
	EnvSet map[string]string `json:"envSet"`
	// Logins are the registries the compile declares (Action.Logins); its worker asks jkd for
	// them (worker/logins) and writes "<realm> <scheme> <username> <secret>" per login, or
	// "error <message>", to the file LoginsOut names, which is no output.
	Logins    []protocol.LoginRef `json:"logins"`
	LoginsOut string              `json:"loginsOut"`
	// Soft marks the compile toolchainSoft.
	Soft bool `json:"soft"`
	// Graph declares the compile's graph report (protocol.ReportGraph, optional output "graph"):
	// one line per source, {"path":…,"digest":…,"from":"compile"}. A stateful compile (StateHint)
	// finds its last run's report at the output's path and keeps the line of each source whose
	// digest it still holds ("from":"kept"), as an incremental compile keeps the facts of what it
	// did not compile again.
	Graph bool `json:"graph"`
	// EnvToolchain and EnvTools name the env action's toolchain and further tools (their
	// activation reaches what it shows); Tools the compile's tools.
	EnvToolchain string   `json:"envToolchain"`
	EnvTools     []string `json:"envTools"`
	Tools        []string `json:"tools"`
	// JobEnv asks for the job's environment on the compile (Action.jobEnv); op "jobenv" writes
	// the TOY_* variables it was handed.
	JobEnv bool `json:"jobEnv"`
	// Secrets names the jk secrets the compile reads (Action.secrets); op "jobenv" also writes
	// the JK_REPO_* and JK_GPG_PASSPHRASE variables it was handed.
	Secrets []string `json:"secrets"`
	// Listed plans one extra action per file in the member's src directory (a plan that depends
	// on the file list).
	Listed bool `json:"listed"`
	// Toolchain is a toolchain kind member/read asks for.
	Toolchain string `json:"toolchain"`
	// StateHint gives the compile state and its deps' state directories as unkeyed hints
	// (role dep-state): it counts its runs in its state and writes what it found in each dep's
	// to hint.txt in its output.
	StateHint bool `json:"stateHint"`
	// ChildMiB declares the compile's cost.childBytes (the processes an execution starts). Op
	// "hold" compiles once the file JK_TOY_HOLD names exists.
	ChildMiB int64 `json:"childMiB"`
	// ChildReserveMiB declares cost.childReserveBytes: what the children are expected to hold.
	ChildReserveMiB int64 `json:"childReserveMiB"`
	// ReserveMiB declares cost.reserveBytes: what a worker started for the compile is expected to
	// hold while nothing of the pool's process is remembered.
	ReserveMiB int64 `json:"reserveMiB"`
	// ChildCeilingMiB is what the compile answers as childCeilingBytes (its children's ladder).
	ChildCeilingMiB int64 `json:"childCeilingMiB"`
	// ChildScale declares the compile's cost.scale (what its children's memory grows with).
	ChildScale int64 `json:"childScale"`
	// ChildDemandMiB is what the compile answers as childDemandBytes (what one child needed);
	// ChildSize and ChildBasis declare cost.childSize and cost.childBasis.
	ChildDemandMiB int64  `json:"childDemandMiB"`
	ChildSize      int64  `json:"childSize"`
	ChildBasis     string `json:"childBasis"`
	// Pool runs the compile on this pool instead of toyc.
	Pool string `json:"pool"`
}

// toycArgv is the toyc worker's launch: its memory, its stack limit (-toy.stack, which the
// "stack:<KiB>" op runs out of), and JK_TOY_STACK_ARG.
func toycArgv(o Options) []string {
	argv := []string{o.Exe, "-toy.mem=${memoryMiB}", "-toy.stack=1m"}
	if a := os.Getenv("JK_TOY_STACK_ARG"); a != "" {
		argv = append(argv, a)
	}
	return argv
}

// toyLimits are the toy worker's limits apart from its ceiling: its stack, which its launch sets,
// and its handles, which it does not.
var toyLimits = []protocol.MemoryLimit{
	{Name: "stack", Lines: []string{outOfStackLine}, Remedy: "raise -toy.stack in JK_TOY_STACK_ARG", Arg: "-toy.stack="},
	{Name: "handles", Lines: []string{outOfHandlesLine}, Remedy: "the machine's handle limit"},
}

// toyWorkers are the toy pack's pools: toyc, and with JK_TOY_SHARED=1 a second pool toyd that
// names the same process as toyc and launches it alike.
func toyWorkers(o Options, p string) []protocol.WorkerLaunch {
	toyc := protocol.WorkerLaunch{
		Pool: "toyc", Argv: toycArgv(o),
		Env:    map[string]string{"JK_TOY_ROLE": "worker", "JK_TOY_PACK": p, "JK_TOY_MIB": "${memoryMiB}"},
		Memory: protocol.MemorySpec{DefaultBytes: 64 << 20, OutOfMemory: &protocol.OutOfMemory{Signals: []string{"killed"}, Lines: []string{outOfMemoryLine}, Limits: toyLimits}}, Concurrency: toyConcurrency(), Reuse: "warm",
		Toolchain: os.Getenv("JK_TOY_WORKER_TOOLCHAIN"), // a kind: the pool runs on an install of it
		Scope:     os.Getenv("JK_TOY_SCOPE"),            // "workspace": a process per workspace
	}
	if os.Getenv("JK_TOY_SHARED") != "1" {
		return []protocol.WorkerLaunch{toyc}
	}
	toyc.Process = "tools"
	toyd := toyc
	toyd.Pool = "toyd"
	return []protocol.WorkerLaunch{toyc, toyd}
}

// extracted counts the passes this process answered (extract's before=).
var extracted atomic.Int64

// toyConcurrency is the toyc pool's concurrency: JK_TOY_CONCURRENCY, default 2.
func toyConcurrency() int {
	if n, err := strconv.Atoi(os.Getenv("JK_TOY_CONCURRENCY")); err == nil && n > 0 {
		return n
	}
	return 2
}

// Descriptor is the toy host's pack/describe answer.
func Descriptor(o Options) protocol.Descriptor {
	o = o.fill()
	p := o.Pack
	methods := []string{"test/collect", protocol.MethodWorkspaceHold}
	if os.Getenv("JK_TOY_CREDS") == "1" { // said, not served: a test sees what is sent before it
		methods = append(methods, "creds/lookup")
	}
	return protocol.Descriptor{
		Contract: cmp.Or(os.Getenv("JK_TOY_CONTRACT"), protocol.ContractVersion), // another, to refuse in tests
		Pack:     p, Version: "1.0.0", Depth: protocol.DepthIntercept,
		Manifest:   protocol.ManifestUse{},
		Resolution: resolution(),
		Methods:    methods,
		PlanCache:  planCacheDecl(),
		StepKinds:  stepKinds(p),
		PlanEnv:    planEnvDecl(),
		Workers:    toyWorkers(o, p),
		Graph:      graphDecl(),
	}
}

// graphDecl is, with JK_TOY_GRAPH_WORKER=1, an exact tier the toyc pool answers (worker/extract),
// a pass's first reservation 8 MiB and 4 MiB per file.
func graphDecl() *protocol.GraphSupport {
	if os.Getenv("JK_TOY_GRAPH_WORKER") != "1" {
		return nil
	}
	return &protocol.GraphSupport{Exact: true, Worker: &protocol.GraphWorker{Pool: "toyc", ReserveBytes: 8 << 20, PerFileBytes: 4 << 20}}
}

// extract is the toy worker's exact pass: no fragments, one info diagnostic saying where it ran
// ("pid=<pid> budget=<MiB> cwd=<dir> member=<m> files=<n> before=<passes>", before the passes
// this process answered earlier: what a warm program would know). A first file "needs:<MiB>" dies
// of memory on a worker given less; "killed" and "killed-once" die of a SIGKILL; "crash-once" dies the first time (as the execution's op);
// "replaced" asks to be retired by a process that answered a pass before (its tool is another now);
// "sleep" waits to be cancelled; "hold:<gate>" writes <gate>.held, then answers once <gate>
// exists; "fragments:<n>:<KiB>" answers n fragments of about KiB each.
func extract(ctx context.Context, o Options, hello protocol.WorkerHelloParams, p protocol.WorkerExtractParams) (protocol.ExtractResult, error) {
	first := p.Files[0]
	if n, ok := strings.CutPrefix(first, "needs:"); ok && !o.InProcess {
		need, _ := strconv.ParseInt(n, 10, 64)
		if hello.MemoryBudgetBytes < need<<20 {
			fmt.Fprintf(os.Stderr, "%s: %d MiB of %d\n", outOfMemoryLine, need, hello.MemoryBudgetBytes>>20)
			os.Exit(3)
		}
	}
	if !o.InProcess && killedNow(first) {
		killSelf()
	}
	if first == "crash-once" && !o.InProcess {
		marker := os.Getenv("JK_TOY_CRASH_ONCE")
		if _, err := os.Stat(marker); err != nil {
			_ = os.WriteFile(marker, nil, 0o644)
			fmt.Fprintln(os.Stderr, "toy worker: crashing once on purpose")
			os.Exit(3)
		}
	}
	if first == "replaced" && extracted.Load() > 0 {
		return protocol.ExtractResult{Retire: true}, nil
	}
	if first == "sleep" {
		<-ctx.Done()
		return protocol.ExtractResult{}, ctx.Err()
	}
	if gate, ok := strings.CutPrefix(first, "hold:"); ok {
		if err := os.WriteFile(gate+".held", nil, 0o644); err != nil {
			return protocol.ExtractResult{}, err
		}
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		for {
			if _, err := os.Stat(gate); err == nil {
				break
			}
			select {
			case <-ctx.Done():
				return protocol.ExtractResult{}, ctx.Err()
			case <-tick.C:
			}
		}
	}
	before := extracted.Add(1) - 1
	msg := fmt.Sprintf("pid=%d budget=%d cwd=%s member=%s files=%d before=%d", os.Getpid(), hello.MemoryBudgetBytes>>20, p.Cwd, p.Member, len(p.Files), before)
	res := protocol.ExtractResult{Diagnostics: []protocol.Diagnostic{{Severity: protocol.SeverityInfo, Code: "toy:extract", Message: msg}}}
	if spec, ok := strings.CutPrefix(first, "fragments:"); ok {
		// "fragments:<n>:<KiB>": n fragments of about KiB each, {"unit":"<i>","pad":"…"}.
		n, kib, _ := strings.Cut(spec, ":")
		count, _ := strconv.Atoi(n)
		size, _ := strconv.Atoi(kib)
		pad := strings.Repeat("x", size<<10)
		for i := range count {
			res.Fragments = append(res.Fragments, json.RawMessage(fmt.Sprintf(`{"unit":"%d","pad":"%s"}`, i, pad)))
		}
	}
	return res, nil
}

func stepKinds(p string) []protocol.StepKindDecl {
	return []protocol.StepKindDecl{
		{Kind: p + ":compile", Label: "compile", Stage: "compile", Early: os.Getenv("JK_TOY_EARLY") == "1", Verbs: earlyVerbs()},
		{Kind: p + ":package", Label: "package", Stage: "package"},
		{Kind: p + ":test", Label: "test", Stage: "test"},
		{Kind: p + ":lint", Label: "lint", Stage: "check"},
		{Kind: p + ":count", Label: "count", Stage: "check"},
		{Kind: p + ":env", Label: "env", Stage: "check"},
	}
}

// earlyVerbs are the verbs the compile kind names (JK_TOY_EARLY_VERBS, comma-separated); nil: any.
func earlyVerbs() []string {
	if v := os.Getenv("JK_TOY_EARLY_VERBS"); v != "" {
		return strings.Split(v, ",")
	}
	return nil
}

// resolveEarly sends a resolve's early events and waits, as JK_TOY_EARLY* say.
func resolveEarly(ctx context.Context, pr *packsdk.Progress, o Options, p protocol.ResolveParams) {
	if !p.Early || os.Getenv("JK_TOY_EARLY") != "1" {
		return
	}
	ids := slices.Clone(p.Members)
	if os.Getenv("JK_TOY_EARLY_ORDER") == "reverse" {
		slices.Reverse(ids)
	}
	for _, id := range ids {
		pr.Early(ctx, id, nil)
	}
	if gate := os.Getenv("JK_TOY_EARLY_GATE"); gate != "" {
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat(gate); err == nil || ctx.Err() != nil {
				break
			}
		}
	}
	wait := os.Getenv("JK_TOY_EARLY_WAIT")
	if wait == "" || o.Log == "" {
		return
	}
	if wait != "1" {
		ids = strings.Split(wait, ",")
	}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline) && ctx.Err() == nil; time.Sleep(10 * time.Millisecond) {
		b, _ := os.ReadFile(o.Log)
		all := true
		for _, id := range ids {
			if !strings.Contains(string(b), " "+id+":"+o.Pack+":compile\n") {
				all = false
			}
		}
		if all {
			return
		}
	}
}

// resolution is "own" when JK_TOY_RESOLVE is set (deps/resolve answers nothing and logs the
// offline it was handed), else "none".
func resolution() string {
	if os.Getenv("JK_TOY_RESOLVE") != "" {
		return "own"
	}
	return "none"
}

// planCacheDecl is JK_TOY_PLANCACHE (a protocol.PlanCacheDecl as JSON), else none.
func planCacheDecl() *protocol.PlanCacheDecl {
	v := os.Getenv("JK_TOY_PLANCACHE")
	if v == "" {
		return nil
	}
	var d protocol.PlanCacheDecl
	if err := json.Unmarshal([]byte(v), &d); err != nil {
		panic("JK_TOY_PLANCACHE: " + err.Error())
	}
	return &d
}

// planEnvDecl is JK_TOY_PLANENV, comma-separated; the plan labels its compiles with those values.
func planEnvDecl() []string {
	if v := os.Getenv("JK_TOY_PLANENV"); v != "" {
		return strings.Split(v, ",")
	}
	return nil
}

// logCall appends method to JK_TOY_CALLS, when set: what the host was asked.
func logCall(method string) {
	if f := os.Getenv("JK_TOY_CALLS"); f != "" {
		fh, err := os.OpenFile(f, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err == nil {
			fmt.Fprintln(fh, method)
			_ = fh.Close()
		}
	}
}

// ServeHost serves the toy pack host on rwc (through packsdk, as a pack outside jkd would).
func ServeHost(ctx context.Context, rwc io.ReadWriteCloser, o Options) error {
	o = o.fill()
	var mu sync.Mutex
	members := map[string]memberCfg{}
	return packsdk.ServeHost(ctx, rwc, packsdk.Host{
		Describe: func(_ context.Context, _ protocol.DescribeParams) (protocol.Descriptor, error) {
			awaitGate(os.Getenv("JK_TOY_DESCRIBE_GATE"))
			return Descriptor(o), nil
		},
		Shutdown: func(context.Context) error {
			awaitGate(os.Getenv("JK_TOY_SHUTDOWN_GATE"))
			return nil
		},
		Hold: func(p protocol.WorkspaceHoldParams) {
			if os.Getenv("JK_TOY_HOLDS") == "1" {
				logCall(fmt.Sprintf("%s:%v", protocol.MethodWorkspaceHold, p.Held))
			}
		},
		// A one-entry catalog of a kind "toyrt", for the tests of a kind whose catalog is the pack's.
		Catalog: func(_ context.Context, p protocol.CatalogParams) (protocol.CatalogResult, error) {
			logCall("toolchain/catalog")
			return protocol.CatalogResult{Entries: []protocol.ToolchainCatalogEntry{{
				Vendor: "toy", Version: "1.0.0", Platform: p.Platform, URL: "https://example.invalid/toyrt-1.0.0.tar.gz",
				SHA256: strings.Repeat("a", 64), Archive: "tar.gz",
			}}}, nil
		},
		ReadMember: func(_ context.Context, p protocol.MemberReadParams) (protocol.MemberReadResult, error) {
			logCall("member/read")
			var c memberCfg
			if len(p.Tables) > 0 {
				var tables map[string]json.RawMessage
				if err := json.Unmarshal(p.Tables, &tables); err != nil {
					return protocol.MemberReadResult{}, packsdk.Errorf(packsdk.CodeInvalidParams, "tables: %v", err)
				}
				if t, ok := tables[o.Pack]; ok {
					if err := json.Unmarshal(t, &c); err != nil {
						return protocol.MemberReadResult{}, packsdk.Errorf(packsdk.CodeInvalidParams, "%s table: %v", o.Pack, err)
					}
				}
			}
			r := protocol.MemberReadResult{Name: filepath.Base(p.Dir), Version: "1", DependsOn: c.Deps}
			if f := os.Getenv("JK_TOY_MEMBER_READS"); f != "" {
				if b, err := os.ReadFile(f); err == nil {
					c.read = strings.TrimSpace(string(b))
					r.Reads = &protocol.PlanReads{Files: []string{f}}
				}
			}
			mu.Lock()
			members[p.Member] = c
			mu.Unlock()
			if c.Toolchain != "" {
				r.Toolchains = []protocol.ToolchainRequest{{Kind: c.Toolchain}}
			}
			return r, nil
		},
		Plan: func(ctx context.Context, pr *packsdk.Progress, p protocol.PlanParams) (protocol.PlanResult, error) {
			if m := os.Getenv("JK_TOY_CRASH_PLAN"); m != "" && !o.InProcess {
				if _, err := os.Stat(m); err != nil {
					_ = os.WriteFile(m, nil, 0o644)
					fmt.Fprintln(os.Stderr, "toy host: crashing on purpose")
					os.Exit(7)
				}
			}
			if p.Early {
				logCall("plan/actions:early")
			} else {
				logCall("plan/actions")
			}
			pr.Label(ctx, fmt.Sprintf("planning %d members", len(p.Members)))
			mu.Lock()
			defer mu.Unlock()
			var out protocol.PlanResult
			// JK_TOY_READS names a file the plan reads (its content labels every compile) and
			// reports; JK_TOY_PLAN_UNCACHEABLE a reason the answer may not be reused.
			label := ""
			if f := os.Getenv("JK_TOY_READS"); f != "" {
				b, _ := os.ReadFile(f)
				label = strings.TrimSpace(string(b))
				if os.Getenv("JK_TOY_READS_REWRITE") == "1" {
					_ = os.WriteFile(f, b, 0o644)
				}
				out.Reads = &protocol.PlanReads{Files: []string{f}}
				if os.Getenv("JK_TOY_READ_DIGESTS") == "1" {
					out.Reads.Digests = map[string]string{f: fmt.Sprintf("sha256:%x", sha256.Sum256(b))}
				}
			}
			if why := os.Getenv("JK_TOY_PLAN_UNCACHEABLE"); why != "" {
				out.Reads = &protocol.PlanReads{Uncacheable: why}
			}
			var envs []string
			for _, k := range planEnvDecl() {
				envs = append(envs, k+"="+p.Env[k])
			}
			if p.Request != nil && p.Request.Tests != nil && os.Getenv("JK_TOY_APPLIES_TESTS") != "" {
				out.AppliedTests = strings.Split(os.Getenv("JK_TOY_APPLIES_TESTS"), ",")
			}
			for _, pm := range p.Members {
				acts := plan(o.Pack, o.Exe, pm.Member, members[pm.Member], p.Upstream)
				if p.Early {
					// Only the compile runs early, keyed as the real plan keys it unless
					// JK_TOY_EARLY_LEVEL says otherwise; a warning no one is shown.
					acts = acts[:1]
					if lv := os.Getenv("JK_TOY_EARLY_LEVEL"); lv != "" {
						acts[0].Key.Material = []protocol.KeyItem{{Name: "level", Value: &lv}}
					}
					out.Diagnostics = append(out.Diagnostics, protocol.Diagnostic{Severity: protocol.SeverityWarning, Message: "early view of " + pm.Member})
				}
				for i := range acts {
					if acts[i].Kind == o.Pack+":compile" {
						words := []string{"compile", label}
						if r := members[pm.Member].read; r != "" {
							words = append(words, r)
						}
						acts[i].Label = strings.TrimSpace(strings.Join(append(words, envs...), " "))
						for _, t := range p.Toolchains {
							if t.Member == pm.Member {
								acts[i].Label += " " + t.Toolchain
							}
						}
					}
				}
				if members[pm.Member].Listed {
					ents, _ := os.ReadDir(filepath.Join(pm.Dir, "src"))
					for _, e := range ents {
						acts = append(acts, protocol.Action{
							ID: pm.Member + ":" + o.Pack + ":file:" + e.Name(), Member: pm.Member, Kind: o.Pack + ":package",
							Inputs:  []protocol.Input{{Role: "source", Path: "src/" + e.Name()}},
							Outputs: []protocol.OutputDecl{{Name: "copy", Path: "files/" + e.Name(), Kind: "file"}},
							Key:     protocol.KeyMaterial{Version: "toy-1"},
							Run: protocol.Run{Exec: &protocol.Exec{Argv: []string{o.Exe, "${output:copy}"},
								Env: map[string]string{"JK_TOY_ROLE": "exec", "JK_TOY_PACK": o.Pack}}},
						})
					}
				}
				out.Actions = append(out.Actions, acts...)
			}
			return out, nil
		},
		Resolve: func(ctx context.Context, pr *packsdk.Progress, p protocol.ResolveParams) (protocol.ResolveResult, error) {
			logCall(fmt.Sprintf("deps/resolve:%s:offline=%v:early=%v", p.Mode, p.Offline, p.Early))
			resolveEarly(ctx, pr, o, p)
			if p.Early {
				logExec(o, "deps/resolve:answered") // where the answer falls among the executions
			}
			var r protocol.ResolveResult
			if bad := os.Getenv("JK_TOY_RESOLVE_ERROR"); bad != "" {
				r.Diagnostics = append(r.Diagnostics, protocol.Diagnostic{Severity: protocol.SeverityError, Code: "toy:resolve",
					Message: "resolving " + bad + ": no version of toy-lib matches"})
			}
			if refused := os.Getenv("JK_TOY_RESOLVE_REFUSED"); refused != "" {
				r.Lock = p.Lock
				if p.Mode != protocol.ResolveFrozen {
					r.Lock = json.RawMessage(`{"made":true}`)
				}
				if p.Builds {
					r.Diagnostics = append(r.Diagnostics, protocol.Diagnostic{Severity: protocol.SeverityError, Code: "toy:resolve",
						Message: refused + " cannot be built here"})
				}
			}
			return r, nil
		},
		Collect: func(ctx context.Context, p protocol.CollectParams) (protocol.CollectResult, error) {
			logCall("test/collect")
			return collect(ctx, p)
		},
	})
}

func collect(_ context.Context, p protocol.CollectParams) (protocol.CollectResult, error) {
	var r protocol.CollectResult
	if p.Format == "toy-log" {
		for _, rep := range p.Reports {
			b, err := os.ReadFile(rep)
			if err != nil {
				return r, err
			}
			for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
				sev, msg, _ := strings.Cut(line, " ")
				switch sev {
				case "err":
					r.Diagnostics = append(r.Diagnostics, protocol.Diagnostic{Severity: protocol.SeverityError, Message: msg})
				case "warn":
					r.Diagnostics = append(r.Diagnostics, protocol.Diagnostic{Severity: protocol.SeverityWarning, Message: msg})
				case "pack":
					r.Diagnostics = append(r.Diagnostics, protocol.Diagnostic{Severity: protocol.SeverityInfo, Message: "pack " + msg})
				case "nostore": // the report says the run must not be stored
					r.Uncacheable = msg
				}
			}
		}
		return r, nil
	}
	for _, rep := range p.Reports {
		b, err := os.ReadFile(filepath.Join(rep, "report.txt"))
		if err != nil {
			return r, err
		}
		// A case "<container>/<case>" sits in that container, any other in one named for the member.
		byName := map[string]*protocol.TestContainerResult{}
		var order []string
		for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			outcome, name, _ := strings.Cut(line, " ")
			switch outcome {
			case "tool-passes":
				continue
			case "unreadable":
				return r, fmt.Errorf("%s: no report", rep)
			}
			container := p.Member
			if c, k, ok := strings.Cut(name, "/"); ok {
				container, name = c, k
			}
			c := byName[container]
			if c == nil {
				c = &protocol.TestContainerResult{Container: []string{container}}
				byName[container] = c
				order = append(order, container)
			}
			res := protocol.TestResult{Test: protocol.TestID{Container: c.Container, Case: name}, Outcome: protocol.TestPassed}
			if outcome == "fail" {
				res.Outcome = protocol.TestFailed
				c.Failed++
			}
			if outcome == "abort" {
				res.Outcome = protocol.TestAborted
				name, res.Message, _ = strings.Cut(name, ": ")
				res.Test.Case = name
				c.Failed++
			}
			c.Tests++
			r.Cases = append(r.Cases, res)
		}
		for _, n := range order {
			r.Containers = append(r.Containers, *byName[n])
		}
	}
	return r, nil
}

// compileSpec is the compile's worker spec: its op, the child ceiling it ends needing, and the
// registries whose logins it asks for and where it writes what it got.
func compileSpec(c memberCfg) json.RawMessage {
	b, _ := json.Marshal(map[string]any{
		"op": orDefault(c.Op, "compile"), "childCeilingMiB": c.ChildCeilingMiB, "childDemandMiB": c.ChildDemandMiB,
		"logins": c.Logins, "loginsOut": c.LoginsOut,
	})
	return b
}

func plan(pack, exe, member string, c memberCfg, up []protocol.UpstreamOutput) []protocol.Action {
	level := "1"
	compile := protocol.Action{
		ID: member + ":" + pack + ":compile", Member: member, Kind: pack + ":compile", Label: "compile",
		Inputs: []protocol.Input{{Role: "source", Glob: "src/*.txt"}},
		Outputs: []protocol.OutputDecl{
			{Name: "out", Path: "out", Kind: "dir", Interface: &protocol.InterfaceDecl{From: "output", Output: "api"}},
			{Name: "api", Path: "api.txt", Kind: "file", Interface: &protocol.InterfaceDecl{From: "self"}},
		},
		Toolchain: "toolchain:toy:v1", ToolchainSoft: c.Soft, Tools: c.Tools,
		Key:     protocol.KeyMaterial{Version: "toy-1", Material: []protocol.KeyItem{{Name: "level", Value: &level}}},
		Run:     protocol.Run{Worker: &protocol.WorkerRun{Pool: orDefault(c.Pool, "toyc"), Spec: compileSpec(c)}},
		Cost:    &protocol.Cost{Weight: 10},
		JobEnv:  c.JobEnv,
		Secrets: c.Secrets,
		Logins:  c.Logins,
	}
	if n, v, ok := strings.Cut(os.Getenv("JK_TOY_READABLE"), "="); ok {
		compile.Key.Readable = []protocol.KeyItem{{Name: n, Value: &v}}
	}
	for _, d := range c.Deps {
		id := d + ":" + pack + ":compile"
		for _, u := range up {
			if u.Member == d && u.Output == "out" {
				id = u.Action
			}
		}
		compile.Inputs = append(compile.Inputs, protocol.Input{Role: "dep", Name: id, Action: id, Output: "out", Interface: true})
		if c.StateHint {
			compile.Inputs = append(compile.Inputs, protocol.Input{Role: "dep-state", Name: id, Action: id, State: true})
		}
	}
	compile.State = c.StateHint
	if c.Graph {
		compile.Outputs = append(compile.Outputs, protocol.OutputDecl{Name: "graph", Path: "compile-graph.jsonl", Kind: "file", Optional: true})
		compile.Reports = append(compile.Reports, protocol.Report{Output: "graph", Format: protocol.ReportGraph})
	}
	compile.Cost.ReserveBytes = c.ReserveMiB << 20
	if c.ChildMiB > 0 {
		compile.Cost.ChildBytes = c.ChildMiB << 20
		compile.Cost.ChildReserveBytes = c.ChildReserveMiB << 20
		compile.Cost.Scale = c.ChildScale
		compile.Cost.ChildSize = c.ChildSize
		compile.Cost.ChildBasis = c.ChildBasis
	}
	acts := []protocol.Action{compile}
	if c.Tests != "" {
		acts = append(acts, protocol.Action{
			ID: member + ":" + pack + ":test", Member: member, Kind: pack + ":test",
			Inputs:  []protocol.Input{{Role: "classes", Action: compile.ID, Output: "out"}},
			Outputs: []protocol.OutputDecl{{Name: "reports", Path: "reports", Kind: "dir"}},
			Key:     protocol.KeyMaterial{Version: "toy-1"},
			Run:     protocol.Run{Worker: &protocol.WorkerRun{Pool: "toyc", Spec: json.RawMessage(fmt.Sprintf(`{"op":"test","lines":%q}`, c.Tests))}},
			Reports: []protocol.Report{{Output: "reports", Format: "toy"}},
			Tests:   &protocol.TestReporting{Results: "native"},
		})
	}
	if c.LiveTests != "" {
		acts = append(acts, protocol.Action{
			ID: member + ":" + pack + ":live", Member: member, Kind: pack + ":test",
			Inputs:  []protocol.Input{{Role: "classes", Action: compile.ID, Output: "out"}},
			Outputs: []protocol.OutputDecl{{Name: "live", Path: "live.jsonl", Kind: "file"}},
			Key:     protocol.KeyMaterial{Version: "toy-1"},
			Run:     protocol.Run{Worker: &protocol.WorkerRun{Pool: "toyc", Spec: json.RawMessage(fmt.Sprintf(`{"op":"live","lines":%q}`, c.LiveTests))}},
			Reports: []protocol.Report{{Output: "live", Format: protocol.ReportJSONL}},
			Tests:   &protocol.TestReporting{Results: "native"},
		})
	}
	if c.Lint != "" {
		acts = append(acts, protocol.Action{
			ID: member + ":" + pack + ":lint", Member: member, Kind: pack + ":lint",
			Inputs:  []protocol.Input{{Role: "source", Glob: "src/*.txt"}},
			Outputs: []protocol.OutputDecl{{Name: "log", Path: "lint.log", Kind: "file"}},
			Key:     protocol.KeyMaterial{Version: "toy-1"},
			Reports: []protocol.Report{{Output: "log", Format: "toy-log"}},
			Run: protocol.Run{Exec: &protocol.Exec{
				Argv:   []string{exe},
				Env:    map[string]string{"JK_TOY_ROLE": "lint", "JK_TOY_LINT": c.Lint, "JK_TOY_PACKDIR": "${pack}"},
				Stdout: "log", Stderr: "log",
			}},
		})
	}
	if c.Count {
		acts = append(acts, protocol.Action{
			ID: member + ":" + pack + ":count", Member: member, Kind: pack + ":count",
			Inputs:  []protocol.Input{{Role: "source", Glob: "src/*.txt"}},
			Outputs: []protocol.OutputDecl{{Name: "n", Path: "count.txt", Kind: "file"}},
			Key:     protocol.KeyMaterial{Version: "toy-1"},
			State:   true,
			Run: protocol.Run{Exec: &protocol.Exec{
				Argv: []string{exe},
				Env:  map[string]string{"JK_TOY_ROLE": "count", "JK_TOY_STATE": "${state}", "JK_TOY_OUT": "${output:n}"},
			}},
		})
	}
	if c.Kept || c.Cleared {
		name, kept := "cleared", (*protocol.KeptReport)(nil)
		if c.Kept {
			name, kept = "kept", &protocol.KeptReport{Current: `^toy: tests up to date$`}
		}
		acts = append(acts, protocol.Action{
			ID: member + ":" + pack + ":" + name, Member: member, Kind: pack + ":test",
			Inputs:  []protocol.Input{{Role: "source", Glob: "src/*.txt"}},
			Outputs: []protocol.OutputDecl{{Name: "reports", Path: "build/reports", Kind: "dir", Base: protocol.BaseMember, Optional: true}},
			Key:     protocol.KeyMaterial{Version: "toy-1"},
			Run: protocol.Run{Exec: &protocol.Exec{
				Argv: []string{exe},
				Env:  map[string]string{"JK_TOY_ROLE": "kept", "JK_TOY_OUT": "${output:reports}"},
			}},
			Reports: []protocol.Report{{Output: "reports", Format: "toy", Kept: kept}},
			Tests:   &protocol.TestReporting{Results: "native"},
		})
	}
	if len(c.EnvShown) > 0 {
		var in []protocol.Input
		for _, n := range c.EnvKeyed {
			in = append(in, protocol.Input{Role: "env", Env: n})
		}
		env := map[string]string{"JK_TOY_ROLE": "env", "JK_TOY_SHOW": strings.Join(c.EnvShown, ","), "JK_TOY_OUT": "${output:seen}"}
		maps.Copy(env, c.EnvSet)
		acts = append(acts, protocol.Action{
			ID: member + ":" + pack + ":env", Member: member, Kind: pack + ":env",
			Toolchain: c.EnvToolchain, Tools: c.EnvTools,
			Inputs:  in,
			Outputs: []protocol.OutputDecl{{Name: "seen", Path: "env.txt", Kind: "file"}},
			Key:     protocol.KeyMaterial{Version: "toy-1"},
			Run: protocol.Run{Exec: &protocol.Exec{
				Argv: []string{exe},
				Env:  env,
			}},
		})
	}
	if c.Package {
		acts = append(acts, protocol.Action{
			ID: member + ":" + pack + ":package", Member: member, Kind: pack + ":package",
			Inputs:  []protocol.Input{{Role: "classes", Name: "classes", Action: compile.ID, Output: "out"}},
			Outputs: []protocol.OutputDecl{{Name: "pkg", Path: "pkg.txt", Kind: "file"}},
			Key:     protocol.KeyMaterial{Version: "toy-1"},
			Run: protocol.Run{Exec: &protocol.Exec{
				Argv: []string{exe, "${input:classes}", "${output:pkg}"},
				Env:  map[string]string{"JK_TOY_ROLE": "exec", "JK_TOY_PACK": pack, "JK_TOY_PKG_MIB": "${memoryMiB}"},
			}},
		})
	}
	return acts
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// ServeWorker serves the toy worker on rwc (through packsdk).
func ServeWorker(ctx context.Context, rwc io.ReadWriteCloser, o Options) error {
	o = o.fill()
	var hello protocol.WorkerHelloParams
	crashed := make(chan struct{})
	var crashOnce sync.Once
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-crashed:
			_ = rwc.Close()
		case <-sctx.Done():
		}
	}()
	return packsdk.ServeWorker(sctx, rwc, packsdk.Worker{
		MaxConcurrency: toyConcurrency(), Runtime: "toy",
		Hello: func(_ context.Context, p protocol.WorkerHelloParams) error { hello = p; return nil },
		Extract: func(ctx context.Context, p protocol.WorkerExtractParams) (protocol.ExtractResult, error) {
			return extract(ctx, o, hello, p)
		},
		Report: func() protocol.WorkerReport {
			// JK_TOY_NOISE: the worker prints beside each report, a line with no end and one
			// shaped like an answer.
			if os.Getenv("JK_TOY_NOISE") != "" {
				fmt.Print("{\"jsonrpc\":\"2.0\",\"id\":1,\"error\":{\"code\":1,\"message\":\"printed\"}}\nhalf a line")
			}
			// JK_TOY_RETIRE=1: the worker keeps nothing warm, and says so (WorkerReport.Retire).
			return protocol.WorkerReport{RSSBytes: 1 << 20, Retire: os.Getenv("JK_TOY_RETIRE") == "1"}
		},
		Execute: func(ctx context.Context, x *packsdk.Execution) (protocol.ExecuteResult, error) {
			p := x.Params
			emit := func(ev protocol.WorkerEvent) {
				switch ev.Type {
				case protocol.WevLabel:
					x.Label(ev.Text)
				case protocol.WevProgress:
					x.Progress(*ev.Done, ev.Total)
				case protocol.WevOutput:
					x.Output(ev.Stream, *ev.Line)
				case protocol.WevDiagnostic:
					x.Diagnostic(*ev.Diagnostic)
				}
			}
			logExec(o, p.Action)
			var spec struct {
				Op    string `json:"op"`
				Lines string `json:"lines"`
				// ChildCeilingMiB is answered as childCeilingBytes: what its children's own ladder
				// ended needing; the file JK_TOY_CHILDBYTES names gets the childBytes it was leased.
				ChildCeilingMiB int64 `json:"childCeilingMiB"`
				// ChildDemandMiB is answered as childDemandBytes; the file JK_TOY_CHILDDEMAND
				// names gets the childDemandBytes jkd handed it.
				ChildDemandMiB int64               `json:"childDemandMiB"`
				Logins         []protocol.LoginRef `json:"logins"`
				LoginsOut      string              `json:"loginsOut"`
			}
			_ = json.Unmarshal(p.Spec, &spec)
			res := protocol.ExecuteResult{Status: "succeeded", ChildCeilingBytes: spec.ChildCeilingMiB << 20, ChildDemandBytes: spec.ChildDemandMiB << 20}
			if f := os.Getenv("JK_TOY_CHILDDEMAND"); f != "" {
				_ = os.WriteFile(f, []byte(strconv.FormatInt(p.ChildDemandBytes, 10)), 0o644)
			}
			if len(spec.Logins) > 0 && spec.LoginsOut != "" {
				var lines []string
				if r, err := x.Logins(spec.Logins); err != nil {
					lines = append(lines, "error "+err.Error())
				} else {
					for _, l := range r.Logins {
						lines = append(lines, strings.Join([]string{l.Realm, l.Scheme, l.Username, l.Secret, strconv.FormatBool(l.Withheld)}, " "))
					}
				}
				_ = os.WriteFile(spec.LoginsOut, []byte(strings.Join(lines, "\n")+"\n"), 0o600)
			}
			if f := os.Getenv("JK_TOY_CHILDBYTES"); f != "" {
				_ = os.WriteFile(f, []byte(strconv.FormatInt(p.ChildBytes, 10)), 0o644)
			}
			if f := os.Getenv("JK_TOY_SCALE"); f != "" { // the scale jkd says it leased for (0: all)
				_ = os.WriteFile(f, []byte(strconv.FormatInt(p.Scale, 10)), 0o644)
			}
			if n, ok := strings.CutPrefix(spec.Op, "lease:"); ok { // op "lease:<bytes>"
				spec.Op, spec.Lines = "lease", n
			}
			// Op "needs:<MiB>": a compile that dies of memory, as its runtime says it does
			// (outOfMemoryLine), on a worker given less than that.
			if n, ok := strings.CutPrefix(spec.Op, "needs:"); ok {
				need, _ := strconv.ParseInt(n, 10, 64)
				if hello.MemoryBudgetBytes < need<<20 && !o.InProcess {
					fmt.Fprintf(os.Stderr, "%s: %d MiB of %d\n", outOfMemoryLine, need, hello.MemoryBudgetBytes>>20)
					os.Exit(3)
				}
				spec.Op = "compile"
			}
			// Op "stack:<KiB>": a compile that runs out of the worker's stack limit (its last
			// -toy.stack argument), saying so on stdout outside the protocol, as some runtimes
			// do as they exit; op "handles" always runs out of handles.
			if n, ok := strings.CutPrefix(spec.Op, "stack:"); ok && !o.InProcess {
				need, _ := strconv.ParseInt(n, 10, 64)
				if have := toyStack(); have < need<<10 {
					fmt.Fprintf(os.Stdout, "%s: %d KiB of %d\n", outOfStackLine, need, have>>10)
					os.Exit(3)
				}
				spec.Op = "compile"
			}
			if spec.Op == "handles" && !o.InProcess {
				fmt.Fprintln(os.Stderr, outOfHandlesLine)
				os.Exit(3)
			}
			// Op "crash-once": the worker dies the first time (no file at JK_TOY_CRASH_ONCE yet,
			// which it writes first), then compiles.
			if spec.Op == "crash-once" && !o.InProcess {
				marker := os.Getenv("JK_TOY_CRASH_ONCE")
				if _, err := os.Stat(marker); err != nil {
					_ = os.WriteFile(marker, nil, 0o644)
					fmt.Fprintln(os.Stderr, "toy worker: crashing once on purpose")
					os.Exit(3)
				}
				spec.Op = "compile"
			}
			// Op "killed": the worker dies of a SIGKILL every time; "killed-once", the first time.
			if !o.InProcess && killedNow(spec.Op) {
				killSelf()
			}
			if spec.Op == "killed-once" {
				spec.Op = "compile"
			}
			if len(p.Outputs) > 0 {
				spec.Lines = strings.ReplaceAll(spec.Lines, here, filepath.Dir(p.Outputs[0].Path))
			}
			switch spec.Op {
			case "crash":
				if !o.InProcess {
					fmt.Fprintln(os.Stderr, "toy worker: crashing on purpose")
					os.Exit(3)
				}
				crashOnce.Do(func() { close(crashed) })
				<-ctx.Done()
				return res, ctx.Err()
			case "test":
				dir := p.Outputs[0].Path
				if err := os.MkdirAll(dir, 0o755); err != nil {
					return res, err
				}
				// A "flaky <name>" line fails while the file JK_TOY_FLAKY names exists, and passes
				// otherwise: an outcome no key holds. A "lost <name>" one is aborted where that fails.
				lines := spec.Lines
				if f := os.Getenv("JK_TOY_FLAKY"); f != "" {
					word, lost := "pass ", "pass "
					if _, err := os.Stat(f); err == nil {
						word, lost = "fail ", "abort "
					}
					lines = strings.ReplaceAll(strings.ReplaceAll(lines, "flaky ", word), "lost ", lost)
				}
				// A settled container's lines are left out, and said so (ExecuteResult.leftOut).
				if len(p.Settled) > 0 {
					var kept []string
					for _, l := range strings.Split(lines, "\n") {
						_, name, _ := strings.Cut(l, " ")
						c, _, ok := strings.Cut(name, "/")
						if ok && slices.Contains(p.Settled, c) {
							if !slices.Contains(res.LeftOut, c) {
								res.LeftOut = append(res.LeftOut, c)
							}
							continue
						}
						kept = append(kept, l)
					}
					lines = strings.Join(kept, "\n")
				}
				if err := os.WriteFile(filepath.Join(dir, "report.txt"), []byte(lines+"\n"), 0o644); err != nil {
					return res, err
				}
				// With "tool-passes" its tool says that all went well whatever the report holds, and with
				// "unreadable" the report is none.
				if !strings.Contains(lines, "tool-passes") && (strings.Contains(lines, "fail ") || strings.Contains(lines, "abort ")) {
					res.Status = "failed"
				}
			case "live":
				if err := liveCases(p, spec.Lines, &res); err != nil {
					return res, err
				}
			case "hold":
				for {
					if _, err := os.Stat(os.Getenv("JK_TOY_HOLD")); err == nil || ctx.Err() != nil {
						break
					}
					time.Sleep(10 * time.Millisecond)
				}
				if err := compile(p, hello, "mem", emit, &res); err != nil {
					return res, err
				}
			case "lease":
				// Op "lease:<bytes>" asks for that many bytes more (worker/lease), labels the answer,
				// and with the grant held waits for the file JK_TOY_HOLD names, so a test can look at
				// the ledger.
				n, _ := strconv.ParseInt(spec.Lines, 10, 64)
				r, err := x.Lease(n, "a toy asked")
				if err != nil {
					return res, err
				}
				x.Label(fmt.Sprintf("lease granted=%v refused=%q", r.Granted, r.Refused))
				for r.Granted {
					if _, err := os.Stat(os.Getenv("JK_TOY_HOLD")); err == nil || ctx.Err() != nil {
						break
					}
					time.Sleep(10 * time.Millisecond)
				}
				if err := compile(p, hello, "compile", emit, &res); err != nil {
					return res, err
				}
			case "sleep":
				x.Label("sleeping")
				<-ctx.Done()
				res.Status = "cancelled"
			default:
				if err := compile(p, hello, spec.Op, emit, &res); err != nil {
					return res, err
				}
			}
			if why := os.Getenv("JK_TOY_UNCACHEABLE"); why != "" && res.Status == "succeeded" {
				res.Uncacheable = why
			}
			if reads := os.Getenv("JK_TOY_READS"); reads != "" {
				res.Reads = &protocol.ExecReads{}
				for _, r := range strings.Split(reads, ",") {
					kind, v, _ := strings.Cut(r, ":")
					switch kind {
					case "env":
						res.Reads.Env = append(res.Reads.Env, v)
					case "file":
						res.Reads.Files = append(res.Reads.Files, v)
					case "dir":
						res.Reads.Dirs = append(res.Reads.Dirs, protocol.ReadDir{Path: v})
					case "material":
						res.Reads.Material = append(res.Reads.Material, v)
					case "input":
						for _, in := range p.Inputs {
							if in.Name == v && in.Role == "dep" {
								res.Reads.Inputs = append(res.Reads.Inputs, v)
							}
						}
					}
				}
			}
			return res, nil
		},
	})
}

// liveCases writes lines ("pass c/a") to the action's jk:jsonl file output as test cases, each
// container's line after its last case, leaving out the containers p settled (ExecuteResult.leftOut);
// then waits for the file JK_TOY_HOLD names, if any. A first execution while the file JK_TOY_DIE
// names is absent writes it and dies after its first container (a worker gone mid-run).
func liveCases(p protocol.ExecuteParams, lines string, res *protocol.ExecuteResult) error {
	f, err := os.Create(p.Outputs[0].Path)
	if err != nil {
		return err
	}
	defer f.Close()
	order := []string{}
	byC := map[string][]string{}
	for _, l := range strings.Split(lines, "\n") {
		_, name, _ := strings.Cut(l, " ")
		c, cs, ok := strings.Cut(name, "/")
		if !ok {
			continue
		}
		if slices.Contains(p.Settled, c) {
			if !slices.Contains(res.LeftOut, c) {
				res.LeftOut = append(res.LeftOut, c)
			}
			continue
		}
		if _, seen := byC[c]; !seen {
			order = append(order, c)
		}
		byC[c] = append(byC[c], cs)
	}
	for i, c := range order {
		var b strings.Builder
		for _, cs := range byC[c] {
			fmt.Fprintf(&b, `{"type":"test-case","result":{"test":{"container":[%q],"case":%q},"outcome":"passed"}}`+"\n", c, cs)
		}
		fmt.Fprintf(&b, `{"type":"test-container","result":{"container":[%q],"tests":%d}}`+"\n", c, len(byC[c]))
		if _, err := f.WriteString(b.String()); err != nil {
			return err
		}
		if die := os.Getenv("JK_TOY_DIE"); die != "" && i == 0 {
			if _, err := os.Stat(die); err != nil {
				_ = os.WriteFile(die, nil, 0o644)
				time.Sleep(300 * time.Millisecond) // read by jkd's tail before the worker goes
				fmt.Fprintf(os.Stderr, "%s: dying on purpose\n", outOfMemoryLine)
				os.Exit(3)
			}
		}
	}
	if hold := os.Getenv("JK_TOY_HOLD"); hold != "" {
		for {
			if _, err := os.Stat(hold); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	return nil
}

// here, in the lines of a lint or of tests, is a directory of the checkout the tool runs in, which it
// writes in its report as compilers and test frameworks do: the member's, for a worker its outputs'.
const here = "@here@"

// killedNow reports whether op says to die of a SIGKILL now: "killed" always, "killed-once" while
// there is no file at JK_TOY_CRASH_ONCE, which it writes.
func killedNow(op string) bool {
	if op != "killed-once" {
		return op == "killed"
	}
	marker := os.Getenv("JK_TOY_CRASH_ONCE")
	if _, err := os.Stat(marker); err == nil {
		return false
	}
	_ = os.WriteFile(marker, nil, 0o644)
	return true
}

func killSelf() {
	if p, err := os.FindProcess(os.Getpid()); err == nil {
		_ = p.Kill()
	}
	select {}
}

// outOfMemoryLine is what the toy worker says when it dies of memory; its pools declare it.
const outOfMemoryLine = "toy worker: out of memory"

// outOfStackLine and outOfHandlesLine are what it says when it dies of its limits apart from its
// memory ceiling (toyLimits).
const (
	outOfStackLine   = "toy worker: out of stack"
	outOfHandlesLine = "toy worker: out of handles"
)

// toyStack is the toy worker's stack limit in bytes: its last -toy.stack argument (k, m suffixes).
func toyStack() int64 {
	var have int64
	for _, a := range os.Args[1:] {
		v, ok := strings.CutPrefix(a, "-toy.stack=")
		if !ok {
			continue
		}
		shift := 0
		switch {
		case strings.HasSuffix(v, "k"):
			shift, v = 10, strings.TrimSuffix(v, "k")
		case strings.HasSuffix(v, "m"):
			shift, v = 20, strings.TrimSuffix(v, "m")
		}
		n, _ := strconv.ParseInt(v, 10, 64)
		have = n << shift
	}
	return have
}

func logExec(o Options, action string) {
	if o.Log == "" {
		return
	}
	f, err := os.OpenFile(o.Log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s\n", o.Pack, action)
}

func compile(p protocol.ExecuteParams, hello protocol.WorkerHelloParams, op string, emit func(protocol.WorkerEvent), res *protocol.ExecuteResult) error {
	var sources, deps []protocol.MaterialInput
	var hint strings.Builder
	for _, in := range p.Inputs {
		switch in.Role {
		case "source":
			sources = append(sources, in)
		case "dep":
			deps = append(deps, in)
		case "dep-state":
			b, _ := os.ReadFile(filepath.Join(in.Path, "runs"))
			fmt.Fprintf(&hint, "%s %s runs=%s\n", in.Name, filepath.Base(in.Path), strings.TrimSpace(string(b)))
		}
	}
	if p.StateDir != "" {
		f := filepath.Join(p.StateDir, "runs")
		b, _ := os.ReadFile(f)
		n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		if err := os.WriteFile(f, []byte(strconv.Itoa(n+1)), 0o644); err != nil {
			return err
		}
	}
	sort.Slice(sources, func(i, j int) bool { return sources[i].Path < sources[j].Path })
	emit(protocol.WorkerEvent{Type: protocol.WevLabel, Text: fmt.Sprintf("compiling %d files", len(sources))})
	var all, api strings.Builder
	_, broken := os.Stat(os.Getenv("JK_TOY_FAIL_IF"))
	failed := broken == nil
	for i, s := range sources {
		b, err := os.ReadFile(s.Path)
		if err != nil {
			return err
		}
		for n, line := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
			all.WriteString(line + "\n")
			if strings.HasPrefix(line, "pub ") {
				api.WriteString(line + "\n")
			}
			loc := &protocol.Location{File: s.Path, Line: n + 1}
			if strings.Contains(line, "error") {
				failed = true
				emit(protocol.WorkerEvent{Type: protocol.WevDiagnostic, Diagnostic: &protocol.Diagnostic{Severity: protocol.SeverityError, Message: "toy error: " + line, Location: loc}})
			} else if strings.Contains(line, "warn") {
				emit(protocol.WorkerEvent{Type: protocol.WevDiagnostic, Diagnostic: &protocol.Diagnostic{Severity: protocol.SeverityWarning, Message: "toy warning: " + line, Location: loc}})
			}
		}
		done := int64(i + 1)
		emit(protocol.WorkerEvent{Type: protocol.WevProgress, Done: &done, Total: int64(len(sources))})
	}
	for _, d := range deps {
		b, err := os.ReadFile(filepath.Join(d.Path, "all.txt"))
		if err != nil {
			return err
		}
		fmt.Fprintf(&all, "dep %d bytes\n", len(b))
	}
	if op == "jobenv" {
		var names []string
		for k := range p.JobEnv {
			if strings.HasPrefix(k, "TOY_") || strings.HasPrefix(k, "JK_REPO_") || k == "JK_GPG_PASSPHRASE" {
				names = append(names, k)
			}
		}
		sort.Strings(names)
		for _, k := range names {
			fmt.Fprintf(&all, "jobenv %s=%s\n", k, p.JobEnv[k])
		}
	}
	if op == "mem" {
		fmt.Fprintf(&all, "budget env=%s mib=%s hello=%d\n", os.Getenv(protocol.MemoryBudgetEnv), os.Getenv("JK_TOY_MIB"), hello.MemoryBudgetBytes)
	}
	line := "compiled"
	emit(protocol.WorkerEvent{Type: protocol.WevOutput, Stream: "stdout", Line: &line})
	if failed {
		res.Status = "failed"
		one := 1
		res.ExitCode = &one
		return nil
	}
	outs := map[string]string{}
	for _, o := range p.Outputs {
		outs[o.Name] = o.Path
	}
	if err := os.MkdirAll(outs["out"], 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(outs["out"], "all.txt"), []byte(all.String()), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(outs["api"], []byte(api.String()), 0o644); err != nil {
		return err
	}
	if hint.Len() > 0 {
		if err := os.WriteFile(filepath.Join(outs["out"], "hint.txt"), []byte(hint.String()), 0o644); err != nil {
			return err
		}
	}
	if g := outs["graph"]; g != "" && os.Getenv("JK_TOY_NO_FACTS") != "1" {
		if err := writeFacts(g, sources, p.StateDir != ""); err != nil {
			return err
		}
	}
	zero := 0
	res.ExitCode = &zero
	return nil
}

// factLine is one line of the toy's graph report.
type factLine struct {
	Path   string `json:"path"`
	Digest string `json:"digest"`
	From   string `json:"from"`
}

// writeFacts writes the graph report at path: a line per source; with keep, a source whose line in
// the report already at path names its digest keeps that line, marked kept.
func writeFacts(path string, sources []protocol.MaterialInput, keep bool) error {
	prev := map[string]string{}
	if b, err := os.ReadFile(path); err == nil && keep {
		for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			var f factLine
			if json.Unmarshal([]byte(l), &f) == nil {
				prev[f.Path] = f.Digest
			}
		}
	}
	var b strings.Builder
	for _, s := range sources {
		body, err := os.ReadFile(s.Path)
		if err != nil {
			return err
		}
		f := factLine{Path: "src/" + filepath.Base(s.Path), Digest: fmt.Sprintf("%x", sha256.Sum256(body)), From: "compile"}
		if prev[f.Path] == f.Digest {
			f.From = "kept"
		}
		line, _ := json.Marshal(f)
		b.Write(line)
		b.WriteByte('\n')
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

// lint is the lint role: JK_TOY_LINT's lines, warnings to stdout and errors to stderr, then the
// pack directory it was given; exit 1 when a line is an error.
func lint() error {
	failed := false
	cwd, _ := os.Getwd()
	for _, l := range strings.Split(strings.ReplaceAll(os.Getenv("JK_TOY_LINT"), here, cwd), "\n") {
		if strings.HasPrefix(l, "err ") || strings.HasPrefix(l, "fatal ") { // fatal: no report line parses it
			fmt.Fprintln(os.Stderr, l)
			failed = true
		} else {
			fmt.Println(l)
		}
	}
	fmt.Println("pack " + os.Getenv("JK_TOY_PACKDIR"))
	if failed {
		os.Exit(1)
	}
	return nil
}

// keptTests is the kept role, a tool that keeps its own test report current, as a build tool's
// up-to-date test task does: a source line holding "error" fails the compile (exit 1, nothing
// written). Otherwise, when src/tests.txt is what its last run tested (the file .toolstate in its
// directory) and its report is still there, it says "toy: tests up to date" and writes nothing;
// else it writes the report ($JK_TOY_OUT/report.txt: src/tests.txt's lines), says "toy: tests
// ran", and fails when a line is a fail (remembering the run only when it passed).
func keptTests() error {
	srcs, _ := filepath.Glob(filepath.Join("src", "*.txt"))
	for _, f := range srcs {
		b, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		if strings.Contains(string(b), "error") {
			fmt.Println("error: " + f + " does not compile")
			os.Exit(1)
		}
	}
	tests, err := os.ReadFile(filepath.Join("src", "tests.txt"))
	if err != nil {
		return err
	}
	cwd, _ := os.Getwd()
	tests = []byte(strings.ReplaceAll(string(tests), here, cwd))
	report := filepath.Join(os.Getenv("JK_TOY_OUT"), "report.txt")
	if last, err := os.ReadFile(".toolstate"); err == nil && string(last) == string(tests) {
		if _, err := os.Stat(report); err == nil {
			fmt.Println("toy: tests up to date")
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(report), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(report, tests, 0o644); err != nil {
		return err
	}
	fmt.Println("toy: tests ran")
	if strings.Contains(string(tests), "fail ") {
		os.Exit(1) // a failed run is never up to date
	}
	return os.WriteFile(".toolstate", tests, 0o644)
}

// count is the count role: the number in $JK_TOY_STATE/n plus one, written back and to
// $JK_TOY_OUT.
func count() error {
	st := filepath.Join(os.Getenv("JK_TOY_STATE"), "n")
	n := 0
	if b, err := os.ReadFile(st); err == nil {
		n, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	}
	n++
	if err := os.WriteFile(st, []byte(strconv.Itoa(n)), 0o644); err != nil {
		return err
	}
	return os.WriteFile(os.Getenv("JK_TOY_OUT"), []byte(strconv.Itoa(n)+"\n"), 0o644)
}

// showEnv is the env role: each of $JK_TOY_SHOW's names as it sees it, to $JK_TOY_OUT.
func showEnv() error {
	var b strings.Builder
	for _, n := range strings.Split(os.Getenv("JK_TOY_SHOW"), ",") {
		if v, ok := os.LookupEnv(n); ok {
			fmt.Fprintf(&b, "%s=%s\n", n, v)
		} else {
			fmt.Fprintf(&b, "%s unset\n", n)
		}
	}
	return os.WriteFile(os.Getenv("JK_TOY_OUT"), []byte(b.String()), 0o644)
}

// execCopy is the exec role: copy <classes dir>/all.txt to <pkg file>, adding the budget line.
func execCopy(args []string) error {
	var in, out string
	for _, a := range args {
		if strings.HasPrefix(a, "-test.") || strings.HasPrefix(a, "-toy.") {
			continue
		}
		if in == "" {
			in = a
		} else {
			out = a
		}
	}
	if in == "" || out == "" {
		return fmt.Errorf("exec: want <classes> <pkg>, got %q", args)
	}
	b, err := os.ReadFile(filepath.Join(in, "all.txt"))
	if err != nil {
		return err
	}
	fmt.Println("packaging", len(b), "bytes")
	b = append(b, fmt.Sprintf("budget env=%s mib=%s\n", os.Getenv(protocol.MemoryBudgetEnv), os.Getenv("JK_TOY_PKG_MIB"))...)
	if o := os.Getenv("JK_TOY_LOG"); o != "" {
		logExec(Options{Pack: env("JK_TOY_PACK", "toy"), Log: o}, "exec "+filepath.Base(out))
	}
	return os.WriteFile(out, b, 0o644)
}

// awaitGate waits for the file gate to exist, 10 s at most; "" waits for nothing.
func awaitGate(gate string) {
	if gate == "" {
		return
	}
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(gate); err == nil {
			return
		}
	}
}
