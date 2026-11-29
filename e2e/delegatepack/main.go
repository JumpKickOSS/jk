// Command delegatepack is a toy pack at delegate depth for the e2e tests (e2e/delegate_test.go),
// shaped like a Node pack: an ecosystem tool does the work, a root lock file is the truth of what
// gets installed, and the install is a tree of files and symbolic links at the workspace root
// (a pnpm-style node_modules), which jkd keys, caches and restores without owning the ecosystem.
// It is written with packsdk, as a pack outside this repository would be.
//
// One binary, its role by the name it runs under:
//
//	deleg-pack host          the pack host (pack.json runs it)
//	deleg-pack --describe    prints the describe file
//	deleg-tool install|build|test
//	                         the "ecosystem tool" (bin/deleg-tool of a toynode toolchain): it
//	                         finds its helpers on PATH (deleg-node from toynode, deleg-javac
//	                         from toyjdk), as npm's #!/usr/bin/env node does, so it runs only when
//	                         jkd activated both toolchains the action names
//	deleg-node, deleg-javac  the helpers: they do nothing
//
// The workspace: a root member (".") holding deleg-lock.txt ("<name> <version>" lines) and
// deleg.config (shared configuration every build reads), and members with deleg.json (their
// truth file: one dependency name per line) and src/*.js. Actions:
//
//	.:deleg:install      root lock + every deleg.json → node_modules at the workspace root
//	<m>:deleg:build      src/*.js + node_modules + deleg.config → <m>/dist (in the member's tree;
//	                     store digest for a member whose deleg.json says "digest")
//	<m>:deleg:test       src/*.js → a jk:jsonl report of one case per file (a file containing
//	                     FAIL fails), for a member whose deleg.json says "test"
//
// The tool appends "<verb> <member>" to $JK_DELEG_LOG.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/packsdk"
	"jumpkick.build/jk/protocol"
)

func main() {
	role := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")
	var err error
	switch {
	case role == "deleg-tool":
		err = tool(os.Args[1:])
	case role == "deleg-node" || role == "deleg-javac":
		fmt.Println(role, "ok")
	case len(os.Args) > 1 && os.Args[1] == "--describe":
		err = json.NewEncoder(os.Stdout).Encode(descriptor())
	case len(os.Args) > 1 && os.Args[1] == "host":
		packsdk.RunHost(host())
	default:
		err = errors.New("usage: deleg-pack host | --describe")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, role+":", err)
		os.Exit(1)
	}
}

func kind(name, envDir, prefix string) protocol.ToolchainKindDecl {
	return protocol.ToolchainKindDecl{
		Kind: name, Identity: "{version}",
		Discover: protocol.ToolchainDiscovery{Dirs: []string{"${" + envDir + "}/" + prefix + "-*"}},
		Inspect: protocol.ToolchainInspection{
			Markers:     []string{"VERSION"},
			VersionFile: &protocol.ToolchainVersionFile{Path: "VERSION", Version: `^(\S+)`},
		},
		Activate: protocol.ToolchainActivation{Path: []string{"bin"}, Env: map[string]string{strings.ToUpper(name) + "_HOME": "{home}"}},
	}
}

func descriptor() protocol.Descriptor {
	return protocol.Descriptor{
		Contract: protocol.ContractVersion,
		Pack:     "deleg", Version: "0.1.0", Depth: protocol.DepthDelegate,
		Manifest:    protocol.ManifestUse{Toolchain: "toynode"},
		NativeFiles: []protocol.NativeFile{{Pattern: "deleg.json", Role: "truth"}, {Pattern: "deleg-lock.txt", Role: "lock"}},
		Toolchains:  []protocol.ToolchainKindDecl{kind("toynode", "JK_DELEG_TOOLCHAINS", "toynode"), kind("toyjdk", "JK_DELEG_TOOLCHAINS", "toyjdk")},
		Resolution:  "none",
		StepKinds: []protocol.StepKindDecl{
			{Kind: "deleg:install", Label: "install", Stage: "resolve"},
			{Kind: "deleg:build", Label: "build", Stage: "compile"},
			{Kind: "deleg:test", Label: "test", Stage: "test"},
		},
	}
}

type member struct {
	deps   []string
	digest bool // its dist is store digest
	test   bool
}

func readDeleg(dir string) (member, error) {
	var m member
	b, err := os.ReadFile(filepath.Join(dir, "deleg.json"))
	if err != nil {
		return m, err
	}
	for _, l := range strings.Split(string(b), "\n") {
		switch l = strings.TrimSpace(l); l {
		case "":
		case "digest":
			m.digest = true
		case "test":
			m.test = true
		default:
			m.deps = append(m.deps, l)
		}
	}
	return m, nil
}

func host() packsdk.Host {
	var mu sync.Mutex
	members := map[string]member{}
	return packsdk.Host{
		Describe: func(context.Context, protocol.DescribeParams) (protocol.Descriptor, error) { return descriptor(), nil },
		ReadMember: func(_ context.Context, p protocol.MemberReadParams) (protocol.MemberReadResult, error) {
			m, err := readDeleg(p.Dir)
			if err != nil {
				return protocol.MemberReadResult{}, packsdk.Errorf(packsdk.CodeRequestFailed, "%v", err)
			}
			mu.Lock()
			members[p.Member] = m
			mu.Unlock()
			return protocol.MemberReadResult{Name: filepath.Base(p.Dir), Version: "1.0.0",
				Toolchains: []protocol.ToolchainRequest{{Kind: "toynode", Request: "1"}, {Kind: "toyjdk", Request: "17"}}}, nil
		},
		Plan: func(ctx context.Context, pr *packsdk.Progress, p protocol.PlanParams) (protocol.PlanResult, error) {
			mu.Lock()
			defer mu.Unlock()
			bound := map[string]map[string]string{} // member -> kind -> token
			for _, b := range p.Toolchains {
				if bound[b.Member] == nil {
					bound[b.Member] = map[string]string{}
				}
				k := strings.SplitN(b.Toolchain, ":", 3)[1]
				bound[b.Member][k] = b.Toolchain
			}
			var out protocol.PlanResult
			key := protocol.KeyMaterial{Version: "deleg-1"}
			exe := "${toolchain}/bin/deleg-tool${exe}"
			for _, pm := range p.Members {
				m := members[pm.Member]
				tc := bound[pm.Member]
				if pm.Member == "." {
					out.Actions = append(out.Actions, protocol.Action{
						ID: ".:deleg:install", Member: ".", Kind: "deleg:install",
						Toolchain: tc["toynode"], Tools: []string{tc["toyjdk"]},
						Inputs: []protocol.Input{
							{Role: "lock", Path: "deleg-lock.txt", Base: protocol.BaseWorkspace},
							{Role: "manifest", Glob: "**/deleg.json", Base: protocol.BaseWorkspace, Exclude: []string{"target/**"}},
						},
						Outputs: []protocol.OutputDecl{{Name: "modules", Path: "node_modules", Kind: "dir", Base: protocol.BaseWorkspace}},
						Key:     key,
						Run:     protocol.Run{Exec: &protocol.Exec{Argv: []string{exe, "install"}}},
					})
					continue
				}
				store := ""
				if m.digest {
					store = protocol.StoreDigest
				}
				out.Actions = append(out.Actions, protocol.Action{
					ID: pm.Member + ":deleg:build", Member: pm.Member, Kind: "deleg:build",
					Toolchain: tc["toynode"], Tools: []string{tc["toyjdk"]},
					Inputs: []protocol.Input{
						{Role: "source", Glob: "src/*.js"},
						{Role: "config", Path: "deleg.config", Base: protocol.BaseWorkspace},
						{Role: "modules", Action: ".:deleg:install", Output: "modules"},
					},
					Outputs: []protocol.OutputDecl{{Name: "dist", Path: "dist", Kind: "dir", Base: protocol.BaseMember, Store: store}},
					Key:     key,
					Run:     protocol.Run{Exec: &protocol.Exec{Argv: []string{exe, "build", pm.Member}}},
				})
				if m.test {
					out.Actions = append(out.Actions, protocol.Action{
						ID: pm.Member + ":deleg:test", Member: pm.Member, Kind: "deleg:test",
						Toolchain: tc["toynode"], Tools: []string{tc["toyjdk"]},
						Inputs:  []protocol.Input{{Role: "source", Glob: "src/*.js"}},
						Outputs: []protocol.OutputDecl{{Name: "report", Path: "test.jsonl", Kind: "file"}},
						Reports: []protocol.Report{{Output: "report", Format: protocol.ReportJSONL}},
						Tests:   &protocol.TestReporting{Results: "native"},
						Key:     key,
						Run:     protocol.Run{Exec: &protocol.Exec{Argv: []string{exe, "test", pm.Member, "${output:report}"}}},
					})
				}
			}
			pr.Label(ctx, fmt.Sprintf("planned %d actions", len(out.Actions)))
			return out, nil
		},
	}
}

// tool is the ecosystem tool. It runs in the action's directory (the member's).
func tool(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: deleg-tool install|build|test")
	}
	// The helpers are found on PATH, so only an activated environment runs the tool: both
	// toolchains' bin directories in front, their homes in the environment.
	for _, h := range []struct{ name, home string }{{"deleg-node", "TOYNODE_HOME"}, {"deleg-javac", "TOYJDK_HOME"}} {
		p, err := exec.LookPath(h.name + exeSuffix())
		home := os.Getenv(h.home)
		if err != nil || home == "" || !strings.HasPrefix(p, home) {
			return fmt.Errorf("%s is %q on PATH and %s is %q: the action's toolchains are not activated", h.name, p, h.home, home)
		}
	}
	logf(strings.Join(args[:min(2, len(args))], " "))
	switch args[0] {
	case "install":
		return install()
	case "build":
		return build()
	case "test":
		if len(args) < 3 {
			return errors.New("usage: deleg-tool test <member> <report>")
		}
		return test(args[2])
	}
	return fmt.Errorf("unknown verb %q", args[0])
}

func exeSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

func logf(line string) {
	if p := os.Getenv("JK_DELEG_LOG"); p != "" {
		f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err == nil {
			fmt.Fprintln(f, line)
			f.Close()
		}
	}
}

// install lays node_modules down from deleg-lock.txt: a store directory per package, a link to
// it per package at the top, and a .bin link per package.
func install() error {
	b, err := os.ReadFile("deleg-lock.txt")
	if err != nil {
		return err
	}
	if err := os.RemoveAll("node_modules"); err != nil {
		return err
	}
	sc := bufio.NewScanner(strings.NewReader(string(b)))
	n := 0
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) != 2 {
			continue
		}
		name, ver := f[0], f[1]
		store := filepath.Join("node_modules", ".store", name+"@"+ver, "node_modules", name)
		if err := os.MkdirAll(store, 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(store, "index.js"), []byte(fmt.Sprintf("module.exports = %q\n", name+"@"+ver)), 0o755); err != nil {
			return err
		}
		if err := os.Symlink(filepath.Join(".store", name+"@"+ver, "node_modules", name), filepath.Join("node_modules", name)); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Join("node_modules", ".bin"), 0o755); err != nil {
			return err
		}
		if err := os.Symlink(filepath.Join("..", name, "index.js"), filepath.Join("node_modules", ".bin", name)); err != nil {
			return err
		}
		n++
	}
	fmt.Printf("installed %d packages\n", n)
	return nil
}

// root is the workspace root: the nearest parent holding deleg-lock.txt.
func root() (string, error) {
	d, _ := os.Getwd()
	for {
		if _, err := os.Stat(filepath.Join(d, "deleg-lock.txt")); err == nil {
			return d, nil
		}
		p := filepath.Dir(d)
		if p == d {
			return "", errors.New("no deleg-lock.txt above the member")
		}
		d = p
	}
}

// build writes dist/bundle.js: the shared config, each dependency read through its link, and the
// sources.
func build() error {
	r, err := root()
	if err != nil {
		return err
	}
	m, err := readDeleg(".")
	if err != nil {
		return err
	}
	var out strings.Builder
	cfg, err := os.ReadFile(filepath.Join(r, "deleg.config"))
	if err != nil {
		return err
	}
	fmt.Fprintf(&out, "// config %s", cfg)
	for _, d := range m.deps {
		b, err := os.ReadFile(filepath.Join(r, "node_modules", d, "index.js"))
		if err != nil {
			return fmt.Errorf("dependency %s: %w", d, err)
		}
		fmt.Fprintf(&out, "// dep %s", b)
	}
	srcs, _ := filepath.Glob(filepath.Join("src", "*.js"))
	sort.Strings(srcs)
	for _, s := range srcs {
		b, err := os.ReadFile(s)
		if err != nil {
			return err
		}
		out.Write(b)
	}
	if err := os.MkdirAll("dist", 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join("dist", "bundle.js"), []byte(out.String()), 0o644)
}

// test writes one case per source file to a jk:jsonl report, a line at a time.
func test(report string) error {
	f, err := os.Create(report)
	if err != nil {
		return err
	}
	defer f.Close()
	w := packsdk.NewReportWriter(f)
	srcs, _ := filepath.Glob(filepath.Join("src", "*.js"))
	sort.Strings(srcs)
	c := protocol.TestContainerResult{Container: []string{"deleg"}}
	failed := false
	for _, s := range srcs {
		b, err := os.ReadFile(s)
		if err != nil {
			return err
		}
		res := protocol.TestResult{Test: protocol.TestID{Container: c.Container, Case: filepath.Base(s)}, Outcome: protocol.TestPassed, DurationMs: 1}
		if strings.Contains(string(b), "FAIL") {
			res.Outcome, res.Message = protocol.TestFailed, "the file says FAIL"
			c.Failed++
			failed = true
		}
		c.Tests++
		if err := w.TestCase(res); err != nil {
			return err
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := w.TestContainer(c); err != nil {
		return err
	}
	if failed {
		return errors.New("tests failed")
	}
	return nil
}
