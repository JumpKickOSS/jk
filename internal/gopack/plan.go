package gopack

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/gopack/golist"
	"jumpkick.build/jk/internal/gopack/gomod"
	"jumpkick.build/jk/internal/gopack/testwatch"
	"jumpkick.build/jk/internal/phases"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/internal/treekey"
	"jumpkick.build/jk/protocol"
)

// KeyVersion is the pack's key scheme; bump it to invalidate every Go action.
const KeyVersion = "go-3"

// Plan granularity (why so few actions)
//
// At intercept depth the go command stays the build tool, and it already caches every package
// compile, link and test result by content (and, through GOCACHEPROG, in jk's CAS). An action per
// package compile would re-implement cmd/go's action graph, fight its scheduler, and pay a go
// process start per package for nothing the go cache does not already skip. So a member (a module)
// plans what the go command itself would run:
//
//	<member>:go:build                 go build ./...: compiles every package once; the module's
//	                                  compile errors surface here, once. With main packages and
//	                                  links wanted it is GOBIN=<dir> go install ./..., which
//	                                  compiles every package as go build ./... does and writes the
//	                                  executables for this platform (go build ./... links every
//	                                  main package anyway). Not go build -o <dir>/ ./...: with a
//	                                  directory -o builds only the main packages and what they
//	                                  import, so a package no main imports went uncompiled (its
//	                                  errors unseen; helm's test step compiled 258 such actions)
//	<member>:go:vet                   go vet -json ./...: findings as warnings; jk check's, and
//	                                  jk build's after the build when [go] vet = true
//	<member>:go:link:<dir>:<os-arch>  go build -o for each main package, per other target platform
//	                                  ([go] targets), keyed with the target
//	<member>:go:test                  one go test -json over the packages: ./... unless the
//	                                  request names packages. One go process loads and hashes the
//	                                  dependency graph once and shares the compiles, links and
//	                                  vets across packages as go test ./... does; a process per
//	                                  package paid that per package, each with all the CPUs (helm:
//	                                  1.3x go test's wall, caddy and helm 1.7-1.9x its peak).
//	                                  Results stay per package (test2json names each); go test
//	                                  ./... builds and reports packages without tests too, so jk
//	                                  test plans no go build before it
//
// plan answers plan/actions.
func (p *Pack) plan(ctx context.Context, in protocol.PlanParams) (protocol.PlanResult, error) {
	var out protocol.PlanResult
	if in.Request != nil && in.Request.Tests != nil {
		// go test selects by package (containers) and -run (cases); it has no suites or tags.
		out.AppliedTests = []string{protocol.TestSelectionContainers, protocol.TestSelectionCases, protocol.TestSelectionCoverage}
	}
	var reqSec RequestSection
	if in.Request != nil {
		if raw, ok := in.Request.Packs[PackName]; ok && len(raw) > 0 {
			if err := json.Unmarshal(raw, &reqSec); err != nil {
				return out, rpc.Errorf(rpc.CodeInvalidParams, "packs.go: %v", err)
			}
		}
	}
	bound := map[string]protocol.BoundToolchain{}
	for _, b := range in.Toolchains {
		bound[b.Member] = b
	}
	p.mu.Lock()
	offline := p.offline || (in.Request != nil && in.Request.Offline)
	p.mu.Unlock()
	sel := &selectionMatch{matched: map[string]bool{}}
	for _, m := range in.Members {
		acts, images, diags, err := p.planMember(ctx, in, m, bound[m.Member], reqSec, offline, sel)
		if err != nil {
			return out, err
		}
		out.Actions = append(out.Actions, acts...)
		out.Images = append(out.Images, images...)
		for _, d := range diags {
			// One environment aims every member alike.
			if d.Code != codeTarget || !slices.ContainsFunc(out.Diagnostics, func(o protocol.Diagnostic) bool { return o.Code == codeTarget && o.Message == d.Message }) {
				out.Diagnostics = append(out.Diagnostics, d)
			}
		}
	}
	out.UnmatchedTests = sel.unmatched(in.Request)
	if in.Request != nil && len(in.Request.SkipKinds) > 0 {
		out.Actions = skipKinds(out.Actions, in.Request.SkipKinds)
	}
	return out, nil
}

func skipKinds(acts []protocol.Action, patterns []string) []protocol.Action {
	var out []protocol.Action
	dropped := map[string]bool{}
	for _, a := range acts {
		skip := false
		for _, pat := range patterns {
			if ok, _ := path.Match(pat, a.Kind); ok || pat == a.Kind {
				skip = true
			}
		}
		if skip {
			dropped[a.ID] = true
			continue
		}
		out = append(out, a)
	}
	for i := range out {
		out[i].Deps = slices.DeleteFunc(out[i].Deps, func(d string) bool { return dropped[d] })
		if len(out[i].Deps) == 0 {
			out[i].Deps = nil
		}
	}
	return out
}

type planCtx struct {
	member    string
	dir       string
	toolchain string
	host      protocol.Platform
	aimed     bool // host is another platform than this machine's (aim)
	config    Config
	req       RequestSection
	request   *protocol.BuildRequest
	offline   bool
	cacheProg string
	watch     string // the jk gotest program a test action runs go test under ("" for none)
	mod       *gomod.File
	pkgs      []*golist.Package
	byID      map[string]*golist.Package
	hasGoSum  bool
	modules   []string // moduleFiles
	goenv     *goEnv
	jobEnv    map[string]string // the job's environment (PlanParams.env: all of it)
	sel       *selectionMatch   // what the plan call learns of the request's test containers
	root      string            // the workspace root (PlanParams.root)
}

// environ turns a job environment into NAME=value lines, sorted.
func environ(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	slices.Sort(out)
	return out
}

func (p *Pack) planMember(ctx context.Context, in protocol.PlanParams, m protocol.PlanInput, b protocol.BoundToolchain, reqSec RequestSection, offline bool, sel *selectionMatch) ([]protocol.Action, []protocol.ImagePlan, []protocol.Diagnostic, error) {
	p.mu.Lock()
	st := p.members[m.Member]
	p.mu.Unlock()
	if st == nil || st.dir != m.Dir {
		_, s, err := p.readMember(in.Root, m.Member, m.Dir, Config{}, nil)
		if err != nil {
			return nil, nil, []protocol.Diagnostic{{Severity: protocol.SeverityError, Message: err.Error(), Code: "go:member"}}, nil
		}
		st = s
	}
	if st.mod.Module == "" {
		return nil, nil, nil, nil // a go.work member: its modules plan themselves
	}
	pc := &planCtx{
		member: m.Member, dir: m.Dir, mod: st.mod, config: st.config, req: reqSec, request: in.Request,
		offline: offline, cacheProg: p.cacheProg(), watch: p.watchProg(), host: in.Platform, jobEnv: in.Env, sel: sel,
	}
	goBin := ""
	if b.Toolchain != "" {
		pc.toolchain = b.Toolchain
		goBin = goExe(b.Home)
	} else {
		req, _, _ := MemberRequest(st.mod, st.config.Toolchain)
		inst := p.defaultInstall(req)
		if inst == nil {
			return nil, nil, []protocol.Diagnostic{{Severity: protocol.SeverityError, Code: "go:toolchain",
				Message: fmt.Sprintf("member %s: no Go toolchain satisfies %q and none was bound", m.Member, req.String())}}, nil
		}
		pc.toolchain, goBin = inst.Toolchain, goExe(inst.Home)
	}
	if v, _, ok := ParseToken(pc.toolchain); ok && BelowFloor(v) {
		// Selection never binds one (Select); a toolchain bound some other way is refused here,
		// before go runs, rather than failing on go build's "flag provided but not defined: -json".
		return nil, nil, []protocol.Diagnostic{{Severity: protocol.SeverityError, Code: "go:toolchain",
			Message: fmt.Sprintf("member %s: %v", m.Member, floorError("the bound toolchain is Go "+v, "install Go "+Floor+" or newer, or let jk download one (not --offline)"))}}, nil
	}
	pc.root = in.Root
	p.mu.Lock()
	if pc.root == "" {
		pc.root = m.Dir
	}
	if p.planBins == nil {
		p.planBins = map[string]string{}
	}
	if p.planOffline == nil {
		p.planOffline = map[string]bool{}
	}
	p.planOffline[m.Member] = offline
	p.planBins[m.Member] = goBin // the exact graph pass uses it too, so it shares the build's cache keys
	p.mu.Unlock()
	if _, err := os.Stat(filepath.Join(m.Dir, "go.sum")); err == nil {
		pc.hasGoSum = true
	}
	if in.Verb == "image" {
		if m.Image == nil {
			return nil, nil, nil, nil
		}
		return p.image(ctx, pc, in, *m.Image, goBin)
	}
	diags, err := p.load(ctx, pc, goBin, pc.listsTests(in.Verb))
	if err != nil || pc.goenv == nil || pc.pkgs == nil && len(diags) > 0 {
		return nil, nil, diags, err
	}
	if pc.listsTests(in.Verb) {
		p.mu.Lock()
		if p.planTested == nil {
			p.planTested = map[string]map[string]bool{}
		}
		p.planTested[testedKey(in.Root, m.Member)] = pc.tested()
		p.mu.Unlock()
	}
	aimed, ok := pc.aim(in.Verb)
	if diags = append(diags, aimed...); !ok {
		return nil, nil, diags, nil
	}
	return pc.actions(in.Verb), nil, diags, nil
}

// codeTarget is the notice of a build for another platform than this machine's.
const codeTarget = "go:build-target"

// aim takes the platform the go command builds for here as the member's: GOOS and GOARCH in the job's
// environment, or as go env -w set them, are what go build in the same place would build for, and
// the go environment's key holds them. Another than this machine's is said, and ok is false when
// the verb runs what is built and this machine cannot.
func (pc *planCtx) aim(verb string) (diags []protocol.Diagnostic, ok bool) {
	here := pc.host
	goos, goarch := pc.goenv.keyed["GOOS"], pc.goenv.keyed["GOARCH"]
	if goos == here.OS && goarch == here.Arch || goos == pc.goenv.keyed["GOHOSTOS"] && goarch == pc.goenv.keyed["GOHOSTARCH"] {
		return nil, true
	}
	pc.host.OS, pc.host.Arch, pc.aimed = goos, goarch, true
	var by []string
	for _, s := range [][3]string{{"GOOS", goos, here.OS}, {"GOARCH", goarch, here.Arch}} {
		if s[1] == s[2] {
			continue
		}
		from := s[0] + "=" + s[1] + " in the environment"
		if pc.jobEnv[s[0]] == "" {
			from = s[0] + "=" + s[1] + " in " + pc.goenv.file
		}
		by = append(by, from)
	}
	target, machine, why := goos+"/"+goarch, here.OS+"/"+here.Arch, strings.Join(by, " and ")
	w, _ := pc.wants(verb)
	runs := ""
	switch {
	case goos == here.OS: // the machine may run another architecture's programs (386 on amd64)
	case verb == "run":
		runs = "the program"
	case w.test && !pc.runsElsewhere(target) && len(pc.testPackages()) > 0:
		runs = "the tests"
	}
	if runs == "" {
		return []protocol.Diagnostic{{Severity: protocol.SeverityNotice, Code: codeTarget,
			Message: fmt.Sprintf("built for %s, not this machine's %s: %s", target, machine, why)}}, true
	}
	msg := fmt.Sprintf("%s cannot run on this machine (%s): %s has them built for %s. Unset it; [go] targets = [%q] builds the programs for that platform too", runs, machine, why, target, target)
	if verb == "run" {
		msg = strings.Replace(msg, "has them built", "has it built", 1)
	} else {
		msg += ", and jk build -S builds for it alone"
	}
	return []protocol.Diagnostic{{Severity: protocol.SeverityError, Code: codeTarget, Message: msg}}, false
}

// runsElsewhere reports whether go test has a program to run test binaries of target with: -exec, or
// go_<os>_<arch>_exec on the job's PATH.
func (pc *planCtx) runsElsewhere(target string) bool {
	if pc.goFlag("exec") != "" || slices.ContainsFunc(pc.req.TestFlags, func(f string) bool {
		name, _, _ := strings.Cut(strings.TrimLeft(f, "-"), "=")
		return strings.HasPrefix(f, "-") && name == "exec"
	}) {
		return true
	}
	return lookPathIn("go_"+strings.ReplaceAll(target, "/", "_")+"_exec", environ(pc.jobEnv)) != ""
}

// load asks the go command for pc's environment and packages, in the job's environment, as the build
// will run (PlanParams.env: the descriptor asks for all of it, since the go command reads what it
// likes). A diagnostic with no packages is why there are none.
func (p *Pack) load(ctx context.Context, pc *planCtx, goBin string, tests bool) ([]protocol.Diagnostic, error) {
	env := append(environ(pc.jobEnv), golist.GoEnv(pc.offline)...)
	t0 := time.Now()
	ge, err := p.goenvs.resolve(ctx, p.opts.Runner, goBin, pc.dir, env)
	if err != nil {
		return []protocol.Diagnostic{{Severity: protocol.SeverityError, Code: "go:env", Message: err.Error()}}, nil
	}
	phases.Mark("go.env", t0, "member", pc.member, "toolchain", pc.toolchain)
	pc.goenv = ge
	t0 = time.Now()
	pc.modules = moduleFiles(pc.dir, ge)
	own := append(golist.GoEnv(pc.offline), pc.listEnv()...)
	pkgs, err := p.lists.list(ctx, p.opts.Runner, goBin, pc.dir, ge.listKey+"\x00"+strings.Join(own, "\x00"), append(env, own...), pc.modules, tests)
	phases.Mark("go.list", t0, "member", pc.member, "packages", len(pkgs))
	if err != nil {
		return []protocol.Diagnostic{{Severity: protocol.SeverityError, Code: "go:list", Message: goMessage(err.Error(), pc.offline)}}, nil
	}
	pc.pkgs = pkgs
	pc.byID = map[string]*golist.Package{}
	for _, pk := range pkgs {
		pc.byID[pk.ImportPath] = pk
	}
	var diags []protocol.Diagnostic
	for _, pk := range pkgs {
		if !pk.InModule() || pk.IsTestVariant() {
			continue
		}
		if pk.Error != nil {
			diags = append(diags, listDiagnostic(pk.ImportPath, pk.Error, pc.offline))
		}
	}
	return diags, nil
}

// listEnv is what go list has of the member's [go] table: its tags and cgo, which choose the files that
// its builds and tests compile.
func (pc *planCtx) listEnv() []string {
	var out []string
	if len(pc.config.Tags) > 0 {
		out = append(out, "GOFLAGS="+strings.TrimSpace(pc.goenv.keyed["GOFLAGS"]+" -tags="+strings.Join(pc.config.Tags, ",")))
	}
	if pc.config.Cgo != nil {
		out = append(out, "CGO_ENABLED="+cgoValue(*pc.config.Cgo))
	}
	return out
}

func listDiagnostic(ip string, e *golist.PackageError, offline bool) protocol.Diagnostic {
	d := protocol.Diagnostic{Severity: protocol.SeverityError, Message: goMessage(e.Err, offline), Code: "go:list", Key: "go:list:" + ip}
	if e.Pos != "" {
		if file, line, col, ok := splitPos(e.Pos); ok {
			d.Location = &protocol.Location{File: file, Line: line, Col: col}
		}
	}
	return d
}

// goMessage is msg, the go command's, with jk's account before it when what it lacks is a module the
// offline run it is of may not fetch (GOPROXY=off, env).
func goMessage(msg string, offline bool) string {
	if !offline || !strings.Contains(msg, "module lookup disabled by GOPROXY=off") {
		return msg
	}
	return protocol.NotHere("a module the go command needs") + ": " + msg
}

func splitPos(s string) (string, int, int, bool) {
	parts := strings.Split(s, ":")
	if len(parts) < 2 {
		return "", 0, 0, false
	}
	var line, col int
	n := len(parts)
	if _, err := fmt.Sscan(parts[n-1], &col); err != nil {
		return "", 0, 0, false
	}
	if _, err := fmt.Sscan(parts[n-2], &line); err != nil || n < 3 {
		return strings.Join(parts[:n-1], ":"), col, 0, true
	}
	return strings.Join(parts[:n-2], ":"), line, col, true
}

// steps is what a verb plans.
type steps struct{ build, vet, link, test bool }

// wants is what verb plans; ok is false for a verb the pack plans nothing for. jk run plans only
// links (runActions).
func (pc *planCtx) wants(verb string) (w steps, ok bool) {
	switch verb {
	case "build":
		// go build vets nothing and go test ./... vets what the tests compile (its default
		// analyzers, as failures): the whole go vet ./... beside a build cost helm 1.7x go build's
		// wall and 2.7x its peak (two go processes compiling the same packages at once). It is
		// jk check's, and the build's when [go] vet = true.
		w = steps{build: true, link: true, test: true}
		w.vet = pc.config.Vet != nil && *pc.config.Vet
		if pc.request != nil && pc.request.SkipTests {
			w.test = false
		}
		if pc.request != nil && pc.request.TestOnly {
			w.vet, w.link = false, false
		}
	case "test":
		// go test ./... compiles and reports every package, with tests or not, and a narrowed run
		// what the selected packages need: no go build before it.
		w.test = true
	case "compile":
		w.build = true
	case "check", "vet", "lint":
		w.vet = true
	case "package", "dist":
		w.build, w.link = true, true
	case "run":
		w.link = true
	default:
		return w, false
	}
	if pc.config.Vet != nil && !*pc.config.Vet {
		w.vet = false
	}
	return w, true
}

// listsTests reports whether verb's plan reads test variants: a test step, or go vet, which
// checks the test files. A build without them lists as go build ./... loads, so a cold module
// cache does not fetch the modules only tests import.
func (pc *planCtx) listsTests(verb string) bool {
	w, _ := pc.wants(verb)
	return w.test || w.vet
}

// actions: what each verb plans.
func (pc *planCtx) actions(verb string) []protocol.Action {
	var acts []protocol.Action
	w, ok := pc.wants(verb)
	if !ok {
		return nil
	}
	if verb == "run" {
		// The programs jk run can start: each main package linked for this machine (only the one a
		// narrowed request names), marked as a program. Nothing else is built.
		for _, pk := range pc.mainPackages() {
			if pc.narrowed() && !pc.selects(pk) {
				continue
			}
			a := pc.linkAction(pk, pc.targets()[0], "", false)
			a.Program = &protocol.Program{Name: pc.relDir(pk.Dir), Output: "bin"}
			acts = append(acts, a)
		}
		return acts
	}
	wantBuild, wantVet, wantLink, wantTest := w.build, w.vet, w.link, w.test
	build := pc.id("go:build", "")
	// The host's executables come from the build itself when it builds the whole module anyway.
	hostBins := wantBuild && wantLink && pc.buildWritesMains()
	if wantBuild {
		acts = append(acts, pc.buildAction(build, hostBins))
	}
	if wantVet {
		v := pc.vetAction()
		if wantBuild {
			v.Deps = []string{build} // after it, from its compiles, not beside it compiling them again
		}
		acts = append(acts, v)
	}
	if wantLink {
		for _, pk := range pc.mainPackages() {
			for i, t := range pc.targets() {
				if i == 0 && hostBins {
					continue
				}
				acts = append(acts, pc.linkAction(pk, t, build, wantBuild))
			}
		}
	}
	if wantTest {
		if a := pc.testAction(build, wantBuild); a != nil {
			acts = append(acts, *a)
		}
	}
	return acts
}

// skips reports whether the request drops actions of kind (SkipKinds patterns).
func (pc *planCtx) skips(kind string) bool {
	if pc.request == nil {
		return false
	}
	for _, pat := range pc.request.SkipKinds {
		if ok, _ := path.Match(pat, kind); ok || pat == kind {
			return true
		}
	}
	return false
}

// buildWritesMains reports whether go build -o <dir>/ can write the module's executables: there
// are main packages, links are not skipped, and no two would get the same file name.
func (pc *planCtx) buildWritesMains() bool {
	mains := pc.mainPackages()
	if len(mains) == 0 || pc.skips("go:link") {
		return false
	}
	if pc.aimed {
		return false // go install writes no other platform's executables into GOBIN
	}
	seen := map[string]bool{}
	for _, pk := range mains {
		n := pc.binName(pk)
		if seen[n] {
			return false
		}
		seen[n] = true
	}
	return true
}

// binName is the executable's name the go command gives a main package (its directory's base,
// the module path's for the root).
func (pc *planCtx) binName(pk *golist.Package) string {
	rel := pc.relDir(pk.Dir)
	if rel != "." {
		return path.Base(rel)
	}
	return path.Base(pk.ImportPath)
}

func (pc *planCtx) id(kind, rest string) string {
	if rest == "" {
		return pc.member + ":" + kind
	}
	return pc.member + ":" + kind + ":" + rest
}

// relDir is a package directory relative to the member, slash-separated ("." for the root).
func (pc *planCtx) relDir(dir string) string {
	r, err := filepath.Rel(pc.dir, dir)
	if err != nil {
		return filepath.ToSlash(dir)
	}
	return filepath.ToSlash(r)
}

// moduleInputs are the files that decide the module versions and language versions the member
// builds with: its own go.mod and go.sum by path, and the other modules' (moduleFiles) by one
// literal digest per directory ("modules:<dir relative to the member>"), since they lie outside it;
// and what an -overlay in GOFLAGS puts in place of other files, with the overlay itself, by one more.
func (pc *planCtx) moduleInputs() []protocol.Input {
	in := []protocol.Input{{Role: "module", Path: "go.mod"}}
	if pc.hasGoSum {
		in = append(in, protocol.Input{Role: "lock", Path: "go.sum"})
	}
	byDir := map[string][]string{}
	overlay, replaces := pc.overlay()
	if overlay != "" {
		files := []string{overlay}
		for _, f := range replaces {
			if f != "" {
				files = append(files, f)
			}
		}
		in = append(in, protocol.Input{Role: "overlay", Name: "overlay", Digest: treeDigest(filepath.Dir(overlay), files)})
	}
	for _, f := range pc.modules {
		if f == overlay || overlaid(replaces, f) {
			continue
		}
		if _, err := os.Stat(f); err == nil {
			byDir[filepath.Dir(f)] = append(byDir[filepath.Dir(f)], f)
		}
	}
	for _, d := range slices.Sorted(maps.Keys(byDir)) {
		in = append(in, protocol.Input{Role: "module", Name: "modules:" + pc.relDir(d), Digest: treeDigest(d, byDir[d])})
	}
	return in
}

// overlay is goEnv.overlay of the member.
func (pc *planCtx) overlay() (file string, replaces map[string]string) {
	if pc.goenv == nil {
		return "", nil
	}
	return pc.goenv.overlay(pc.dir)
}

// overlaid reports whether f is what an overlay puts in place of another file.
func overlaid(replaces map[string]string, f string) bool {
	for _, with := range replaces {
		if with == f {
			return true
		}
	}
	return false
}

// pgoInputs are the profiles the compiler optimises by: with -pgo=auto, go's default, the
// default.pgo beside each of mains (go list does not name it); with a file named in GOFLAGS, that
// file, by content.
func (pc *planCtx) pgoInputs(mains ...*golist.Package) []protocol.Input {
	var in []protocol.Input
	switch pgo := pc.goFlag("pgo"); pgo {
	case "off":
	case "", "auto":
		for _, pk := range mains {
			f := filepath.Join(pk.Dir, "default.pgo")
			if _, err := os.Stat(f); err == nil {
				in = append(in, protocol.Input{Role: "pgo", Path: pc.relDir(f)})
			}
		}
	default:
		if !filepath.IsAbs(pgo) {
			pgo = filepath.Join(pc.dir, pgo)
		}
		in = append(in, protocol.Input{Role: "pgo", Name: "profile", Digest: treeDigest(filepath.Dir(pgo), []string{pgo})})
	}
	return in
}

// vcsArgs is how a build that writes executables treats the version control stamp go puts in them
// (vcs.revision, vcs.modified, the main module's version from its tag). It is left out: it changes
// with every commit and every first edit though no input of the build did, so a replayed binary
// named the commit before, and a key that held it would run git on every plan and link again on
// every commit. A person whose GOFLAGS sets -buildvcs gets the stamp, and then stamped says so: the
// step is never replayed, so what it stamps is true.
func (pc *planCtx) vcsArgs() (args []string, stamped bool) {
	if v := pc.goFlag("buildvcs"); v != "" && v != "false" {
		return nil, true
	}
	return []string{"-buildvcs=false"}, false
}

// envInputs are the variables the go command's output depends on beyond the files and the
// effective go environment (keyed whole as key material, goEnvItems): the target's architecture
// level, which go env reports only for the host's architecture, and with cgo on what the C
// compiler reads.
//
// also are more names the step reads (a test step's testEnvNames). The variables are one set, each an
// input once whatever names it: a key takes a variable once.
func (pc *planCtx) envInputs(arch string, also ...string) []protocol.Input {
	names := slices.Clone(also)
	if lvl := archLevelVar(arch); lvl != "" {
		names = append(names, lvl)
	}
	if pc.goenv != nil && pc.goenv.cgo() {
		names = append(names, cgoEnvInputs...)
	}
	slices.Sort(names)
	var out []protocol.Input
	for _, n := range slices.Compact(names) {
		out = append(out, protocol.Input{Role: "env", Env: n})
	}
	return out
}

// levelItems key the architecture level of a target that go env does not name (it says the level of
// GOARCH's own architecture alone) as go env -w or the toolchain set it; the environment's is an env
// input.
func (pc *planCtx) levelItems(arch string) []protocol.KeyItem {
	lvl := archLevelVar(arch)
	if lvl == "" || pc.goenv == nil || pc.jobEnv[lvl] != "" {
		return nil
	}
	if _, ok := pc.goenv.keyed[lvl]; ok {
		return nil
	}
	v, err := pc.goenv.setting(nil, lvl)
	if err != nil {
		v = "unread: " + err.Error()
	}
	if v == "" {
		return nil
	}
	v = lvl + "=" + v
	return []protocol.KeyItem{{Name: "architecture level", Value: &v}}
}

func archLevelVar(arch string) string {
	switch arch {
	case "amd64":
		return "GOAMD64"
	case "arm64":
		return "GOARM64"
	case "arm":
		return "GOARM"
	case "386":
		return "GO386"
	case "ppc64", "ppc64le":
		return "GOPPC64"
	case "riscv64":
		return "GORISCV64"
	case "wasm":
		return "GOWASM"
	case "mips", "mipsle":
		return "GOMIPS"
	case "mips64", "mips64le":
		return "GOMIPS64"
	}
	return ""
}

// fileInputs are the files of the packages, relative to the member, as source inputs. Files
// outside the member (a dependency replaced by a local directory elsewhere) cannot be named by a
// member-relative path: they are keyed by one literal digest per module directory, computed here
// over their names and contents ("replace:<dir relative to the member>"), as a vendor directory's
// are wherever it is ("vendor:<dir>"): they are many. A path an overlay speaks for is left out, for
// moduleInputs keys what the go command reads there.
func (pc *planCtx) fileInputs(pkgs []*golist.Package, tests bool) []protocol.Input {
	seen := map[string]bool{}
	var out []protocol.Input
	outside := map[string][]string{} // module dir -> absolute files
	vendored := map[string][]string{}
	_, replaces := pc.overlay()
	add := func(pk *golist.Package, files []string, role string) {
		for _, f := range files {
			if !filepath.IsAbs(f) {
				f = filepath.Join(pk.Dir, f)
			}
			rel := pc.relDir(f)
			if seen[rel] {
				continue
			}
			seen[rel] = true
			if _, over := replaces[f]; over {
				continue
			}
			if d := vendorDir(pk); d != "" {
				vendored[d] = append(vendored[d], f)
				continue
			}
			if rel == ".." || strings.HasPrefix(rel, "../") || filepath.IsAbs(filepath.FromSlash(rel)) {
				root := pk.Dir
				if pk.Module != nil && pk.Module.Dir != "" {
					root = pk.Module.Dir
				}
				outside[root] = append(outside[root], f)
				continue
			}
			out = append(out, protocol.Input{Role: role, Path: rel})
		}
	}
	for _, pk := range pkgs {
		add(pk, pk.GoFiles, "source")
		add(pk, pk.CgoFiles, "source")
		for _, l := range [][]string{pk.CFiles, pk.CXXFiles, pk.MFiles, pk.HFiles, pk.FFiles, pk.SFiles, pk.SwigFiles, pk.SwigCXXFiles, pk.SysoFiles} {
			add(pk, l, "source")
		}
		add(pk, pk.EmbedFiles, protocol.RoleEmbed)
		if tests {
			add(pk, pk.TestGoFiles, "test-source")
			add(pk, pk.XTestGoFiles, "test-source")
			add(pk, pk.TestEmbedFiles, protocol.RoleEmbed)
			add(pk, pk.XTestEmbedFiles, protocol.RoleEmbed)
		}
	}
	slices.SortFunc(out, func(a, b protocol.Input) int { return strings.Compare(a.Path, b.Path) })
	for _, d := range slices.Sorted(maps.Keys(vendored)) {
		out = append(out, protocol.Input{Role: "source", Name: "vendor:" + pc.relDir(d), Digest: treeDigest(d, vendored[d])})
	}
	for _, d := range slices.Sorted(maps.Keys(outside)) {
		out = append(out, protocol.Input{Role: "source", Name: "replace:" + pc.relDir(d), Digest: treeDigest(d, outside[d])})
	}
	return out
}

// treeDigest is "sha256:" + the SHA-256 of sorted "<path relative to dir>\x00<sha256 hex>\n"
// lines; a file that cannot be read is keyed by the error, so the next plan sees it change.
func treeDigest(dir string, files []string) string {
	lines := make([]string, 0, len(files))
	for _, f := range files {
		rel, _ := filepath.Rel(dir, f)
		lines = append(lines, filepath.ToSlash(rel)+"\x00"+treekey.FileSum(f)+"\n")
	}
	slices.Sort(lines)
	h := sha256.New()
	for _, l := range lines {
		h.Write([]byte(l))
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// local reports whether a package's files are part of the build's inputs: the module's own, a
// dependency replaced by a local directory, or a vendored one, which go.sum does not vouch for (the
// go command compiles what lies there, unchecked).
func local(pk *golist.Package) bool {
	if pk.Standard || pk.Module == nil {
		return false
	}
	if pk.Module.Main || vendorDir(pk) != "" {
		return true
	}
	return pk.Module.Replace != nil && pk.Module.Replace.Version == ""
}

// vendorDir is the vendor directory pk was taken from, "" for a package that is none's.
func vendorDir(pk *golist.Package) string {
	if pk.Module == nil || pk.Module.Main {
		return ""
	}
	path, _, _ := strings.Cut(pk.ImportPath, " ")
	if d, ok := strings.CutSuffix(filepath.ToSlash(pk.Dir), "/vendor/"+path); ok {
		return filepath.Join(filepath.FromSlash(d), "vendor")
	}
	return ""
}

// basePackages are the module's non-test packages.
func (pc *planCtx) basePackages() []*golist.Package {
	var out []*golist.Package
	for _, pk := range pc.pkgs {
		if pk.InModule() && !pk.IsTestVariant() && !pk.DepOnly {
			out = append(out, pk)
		}
	}
	return out
}

// closure is pk and the local packages it depends on (through the given variant's Deps).
func (pc *planCtx) closure(pks ...*golist.Package) []*golist.Package {
	seen := map[string]bool{}
	var out []*golist.Package
	for _, pk := range pks {
		if !seen[pk.ImportPath] {
			seen[pk.ImportPath] = true
			out = append(out, pk)
		}
		for _, d := range pk.Deps {
			dp := pc.byID[d]
			if dp == nil || seen[d] || !local(dp) {
				continue
			}
			seen[d] = true
			out = append(out, dp)
		}
	}
	return out
}

func (pc *planCtx) tags() []string {
	var flags []string
	if len(pc.config.Tags) > 0 {
		flags = append(flags, "-tags="+strings.Join(pc.config.Tags, ","))
	}
	if pc.config.Trimpath {
		flags = append(flags, "-trimpath")
	}
	return flags
}

// trimmed reports whether the member's builds run with -trimpath, by [go] trimpath or GOFLAGS (the
// command line's wins, and jk writes only the flag that turns it on).
func (pc *planCtx) trimmed() bool {
	on, err := strconv.ParseBool(pc.goFlag("trimpath"))
	return pc.config.Trimpath || err == nil && on
}

// pathItems key the directories that an executable linked from mains holds, so one that names a
// checkout is never another's. Without -trimpath it holds the directory of every package compiled
// into it but the standard library's (what runtime.Caller answers, panics and debuggers print, also
// under -ldflags="-s -w") and the GOROOT (the standard library's files, runtime.GOROOT): the go
// command keys its own compiles and links on just these. With -trimpath it holds none, but where a
// #cgo line writes ${SRCDIR} into it (a -rpath).
//
// A module of the module cache is named by the cache: the module files key the rest of its path. A
// program without one does not hold where the cache is.
func (pc *planCtx) pathItems(mains ...*golist.Package) []protocol.KeyItem {
	trimmed := pc.trimmed()
	goroot, modcache := "", ""
	if pc.goenv != nil {
		goroot, modcache = pc.goenv.goroot, pc.goenv.modcache
	}
	cached := false
	dirs := map[string]bool{}
	seen := map[string]bool{}
	add := func(pk *golist.Package) {
		if pk == nil || pk.Standard || seen[pk.ImportPath] {
			return
		}
		seen[pk.ImportPath] = true
		if trimmed && !cgoNamesDir(pk) {
			return
		}
		root := pk.Dir
		if d := vendorDir(pk); d != "" {
			root = d
		} else if pk.Module != nil && pk.Module.Dir != "" {
			root = pk.Module.Dir
		}
		if modcache != "" && strings.HasPrefix(root, modcache+string(filepath.Separator)) {
			cached = true
			return
		}
		dirs[root] = true
	}
	for _, pk := range mains {
		add(pk)
		for _, d := range pk.Deps {
			add(pc.byID[d])
		}
	}
	var items []protocol.KeyItem
	if !trimmed && goroot != "" {
		items = append(items, protocol.KeyItem{Name: "goroot", Value: &goroot})
	}
	if cached {
		it := protocol.KeyItem{Name: "modcache", Value: &modcache}
		for _, n := range []string{"GOMODCACHE", "GOPATH"} {
			if pc.jobEnv[n] != "" {
				it.Env = append(it.Env, n)
			}
		}
		items = append(items, it)
	}
	if len(dirs) > 0 {
		v := strings.Join(slices.Sorted(maps.Keys(dirs)), string(filepath.ListSeparator))
		items = append(items, protocol.KeyItem{Name: "source directories", Value: &v})
	}
	return items
}

// cgoNamesDir reports whether pk's #cgo lines write its directory into what is linked from it: a flag
// that names it otherwise than as a place to search (-I, -L) or a file to link.
func cgoNamesDir(pk *golist.Package) bool {
	for _, flags := range [][]string{pk.CgoCFLAGS, pk.CgoCPPFLAGS, pk.CgoCXXFLAGS, pk.CgoFFLAGS, pk.CgoLDFLAGS} {
		for _, f := range flags {
			if strings.Contains(f, pk.Dir) && !strings.HasPrefix(f, "-I") && !strings.HasPrefix(f, "-L") && !strings.HasPrefix(f, pk.Dir) {
				return true
			}
		}
	}
	return false
}

func (pc *planCtx) keyMaterial(extra ...protocol.KeyItem) protocol.KeyMaterial {
	km := protocol.KeyMaterial{Version: KeyVersion}
	str := func(s string) *string { return &s }
	if len(pc.config.Tags) > 0 {
		km.Material = append(km.Material, protocol.KeyItem{Name: "tags", Value: str(strings.Join(pc.config.Tags, ","))})
	}
	if pc.config.Trimpath {
		km.Material = append(km.Material, protocol.KeyItem{Name: "trimpath", Value: str("true")})
	}
	if pc.config.Cgo != nil {
		km.Material = append(km.Material, protocol.KeyItem{Name: "cgo", Value: str(fmt.Sprint(*pc.config.Cgo))})
	}
	km.Material = append(km.Material, pc.goEnvItems()...)
	km.Material = append(km.Material, extra...)
	return km
}

// goEnvItems key the effective go environment, and with cgo on the C compiler it finds (by path
// and stamp: a compiler upgraded in place moves it).
func (pc *planCtx) goEnvItems() []protocol.KeyItem {
	if pc.goenv == nil {
		return nil
	}
	str := func(s string) *string { return &s }
	// The keyed settings the job's environment gives, not a default or go env -w (an empty one is
	// unset to go).
	var set []string
	for _, n := range slices.Sorted(maps.Keys(pc.jobEnv)) {
		if _, ok := pc.goenv.keyed[n]; ok && pc.jobEnv[n] != "" {
			set = append(set, n)
		}
	}
	items := []protocol.KeyItem{{Name: "goenv", Digest: "sha256:" + pc.goenv.digest, Env: set}}
	if pc.goenv.cc != "" {
		cc := protocol.KeyItem{Name: "cc", Value: str(pc.goenv.cc + "@" + pc.goenv.ccTag)}
		if slices.Contains(set, "CC") {
			cc.Env = []string{"CC"}
		}
		items = append(items, cc)
	}
	return items
}

func (pc *planCtx) env(target *protocol.Platform) map[string]string {
	env := map[string]string{}
	if pc.goenv != nil {
		env = pc.goenv.passed() // the keyed values, so the process cannot see others
	}
	env["GOTOOLCHAIN"] = "local"
	if pc.cacheProg != "" {
		env["GOCACHEPROG"] = pc.cacheProg
	}
	if pc.offline {
		env["GOPROXY"] = "off"
	}
	if target != nil {
		env["GOOS"], env["GOARCH"] = target.OS, target.Arch
	}
	if pc.config.Cgo != nil {
		env["CGO_ENABLED"] = cgoValue(*pc.config.Cgo)
	}
	return env
}

// testEnv is what jk adds to the environment of go test, which the tests see: nothing that go test run
// by hand would not show them, but what the project's [go] cgo or an offline job says, and what the
// command cannot do without here.
func (pc *planCtx) testEnv() map[string]string {
	all, env := pc.env(nil), map[string]string{}
	keep := func(name string, yes bool) {
		if v, ok := all[name]; ok && yes {
			env[name] = v
		}
	}
	keep("CGO_ENABLED", pc.config.Cgo != nil)
	keep("GOPROXY", pc.offline)
	keep("GOCACHEPROG", true)
	keep("GOTOOLCHAIN", pc.goSwitches())
	return env
}

// goSwitches reports whether the bound go would run another toolchain in its place, left to itself
// (GOTOOLCHAIN): the user's setting names a version, or go.mod or go.work asks for a newer one than is
// bound. What cannot be read or compared counts as one.
func (pc *planCtx) goSwitches() bool {
	bound, _, ok := ParseToken(pc.toolchain)
	if !ok || pc.goenv == nil || pc.mod == nil {
		return true
	}
	setting, err := pc.goenv.setting(pc.jobEnv, "GOTOOLCHAIN")
	if err != nil {
		return true
	}
	if setting == "local" {
		return false
	}
	if name, _, _ := strings.Cut(setting, "+"); !slices.Contains([]string{"", "auto", "path", "local", "go" + bound}, name) {
		return true
	}
	files := []*gomod.File{pc.mod}
	if w := pc.goenv.work; w != "" {
		b, err := os.ReadFile(w)
		if err != nil {
			return true
		}
		work, err := gomod.Parse(w, b)
		if err != nil {
			return true
		}
		files = append(files, work)
	}
	return slices.ContainsFunc(files, func(f *gomod.File) bool {
		return f.Go != "" && CompareVersions(f.Go, bound) > 0 || f.Toolchain != "" && CompareVersions(f.Toolchain, bound) > 0
	})
}

// freshTestEnv is the test step's environment when jk asks its tests to run (jk test --rerun, -F,
// a key whose last run went red): go's -count=1 skips its test cache, which would otherwise answer
// "(cached)" for a package whose test binary did not change. jk gotest gives go the flag and keeps the
// variable that asks for it from the tests; without it the flag is first in GOFLAGS. A -count of the
// caller's, on the command line or in GOFLAGS, wins. Not key material: the run is the plain step's, so
// a red one holds its key red and a green one is kept as its result.
func (pc *planCtx) freshTestEnv() map[string]string {
	if pc.watch != "" {
		if slices.ContainsFunc(pc.goFlags(), func(f string) bool { return strings.HasPrefix(strings.TrimLeft(f, "-"), "count") }) {
			return nil
		}
		return map[string]string{testwatch.FreshEnv: "1"}
	}
	return map[string]string{"GOFLAGS": strings.Join(append([]string{"-count=1"}, pc.goFlags()...), " ")}
}

func goArgv(args ...string) []string { return append([]string{"${toolchain}/bin/go"}, args...) }

// testArgv runs go test with args under jk gotest (testwatch), which takes a package's test binary
// for hung when it runs far longer than the package took before (${testTimes}). go test itself
// is run as written: no -timeout is added, so its cache keys a package's result as a plain run's.
// A -timeout the request or GOFLAGS gives is the caller's bound, and the run is not watched. jk
// gotest also writes the report portable, which is why it runs then too.
func (pc *planCtx) testArgv(args []string) []string {
	if pc.watch == "" {
		return goArgv(args...)
	}
	argv := []string{pc.watch, testwatch.Command}
	if boundsTimeout(pc.req.TestFlags) || boundsTimeout(pc.goFlags()) {
		argv = append(argv, "-unwatched")
	} else {
		argv = append(argv, "-times", "${testTimes}")
	}
	if pc.goenv != nil {
		argv = append(argv, "-goroot", pc.goenv.goroot, "-modcache", pc.goenv.modcache)
	}
	if pc.jobEnv["GOROOT"] == "" {
		argv = append(argv, "-withhold", "GOROOT") // the bound toolchain's: jkd sets it for every step
	}
	return append(append(argv, "--"), goArgv(args...)...)
}

// captured is an exec that writes both of the go command's streams to one declared report
// output: go build -json and go test -json write their events to stdout and plain build output to
// stderr, go vet -json writes its findings to stderr. The report is collected whether the command
// succeeds or fails.
func (pc *planCtx) captured(output string, argv []string, env map[string]string) *protocol.Exec {
	return &protocol.Exec{Argv: argv, Env: env, Stdout: output, Stderr: output}
}

func weight(inputs []protocol.Input) int64 {
	var n int64
	for _, in := range inputs {
		if in.Role == "source" || in.Role == "test-source" {
			n++
		}
	}
	return max(n, 1)
}

func (pc *planCtx) buildAction(id string, bins bool) protocol.Action {
	base := pc.basePackages()
	pkgs := pc.closure(base...)
	inputs := append(pc.moduleInputs(), pc.fileInputs(pkgs, false)...)
	inputs = append(inputs, pc.envInputs(pc.host.Arch)...)
	inputs = append(inputs, pc.pgoInputs(pc.mainPackages()...)...)
	vcs, stamped := pc.vcsArgs()
	args := append([]string{"build", "-json"}, vcs...)
	outputs := []protocol.OutputDecl{{Name: "log", Path: "go/build.jsonl", Kind: "file"}}
	soft := true
	var target *protocol.Platform
	switch {
	case bins:
		// The executables of every main package, for this platform: the binaries are outputs and
		// key the exact toolchain and the target, as a link's do. go install into GOBIN, not
		// go build -o <dir>/, which compiles only the main packages' closure.
		host := pc.targets()[0]
		target = &host
		args[0] = "install"
		outputs = append(outputs, protocol.OutputDecl{Name: "bin", Path: "go/bin/" + host.OS + "-" + host.Arch, Kind: "dir"})
		soft = false
	case len(base) == 1:
		// go build writes a lone main package's executable into the member's directory; the link
		// actions make the binaries, so this one is thrown away.
		args = append(args, "-o", os.DevNull)
	}
	argv := goArgv(append(append(args, pc.tags()...), "./...")...)
	env := pc.env(target)
	var cacheable *bool
	var paths []protocol.KeyItem
	if bins {
		env["GOBIN"] = "${output:bin}"
		paths = pc.pathItems(pc.mainPackages()...)
		if stamped {
			cacheable = new(bool)
		}
	}
	return protocol.Action{
		ID: id, Member: pc.member, Kind: "go:build", Label: "build", Stage: "compile",
		// Without executables its output is the compile log; the compiled packages live in the go
		// cache, which keys the exact toolchain itself. A patch release need not re-run it.
		Inputs: inputs, Toolchain: pc.toolchain, ToolchainSoft: soft, Target: target, Key: pc.keyMaterial(paths...),
		Outputs:   outputs,
		Reports:   []protocol.Report{{Output: "log", Format: FormatBuildJSON}},
		Run:       protocol.Run{Exec: pc.captured("log", argv, env)},
		Cacheable: cacheable,
		Cost:      &protocol.Cost{Weight: weight(inputs)},
	}
}

func (pc *planCtx) vetAction() protocol.Action {
	var pkgs []*golist.Package
	for _, pk := range pc.pkgs {
		if pk.InModule() && !pk.IsTestMain() {
			pkgs = append(pkgs, pk)
		}
	}
	inputs := append(pc.moduleInputs(), pc.fileInputs(pc.closure(pkgs...), true)...)
	inputs = append(inputs, pc.envInputs(pc.host.Arch)...)
	argv := goArgv(append(append([]string{"vet", "-json"}, pc.tags()...), "./...")...)
	return protocol.Action{
		ID: pc.id("go:vet", ""), Member: pc.member, Kind: "go:vet", Label: "vet", Stage: "check",
		Inputs: inputs, Toolchain: pc.toolchain, ToolchainSoft: true, Key: pc.keyMaterial(),
		Outputs: []protocol.OutputDecl{{Name: "report", Path: "go/vet.json", Kind: "file"}},
		Reports: []protocol.Report{{Output: "report", Format: FormatVetJSON}},
		Run:     protocol.Run{Exec: pc.captured("report", argv, pc.env(nil))},
		Cost:    &protocol.Cost{Weight: weight(inputs)},
	}
}

func (pc *planCtx) mainPackages() []*golist.Package {
	var out []*golist.Package
	for _, pk := range pc.basePackages() {
		if pk.Name == "main" {
			out = append(out, pk)
		}
	}
	return out
}

// targets are the platforms main packages are linked for: the host, then the configured extras.
func (pc *planCtx) targets() []protocol.Platform {
	out := []protocol.Platform{{OS: pc.host.OS, Arch: pc.host.Arch}}
	for _, t := range pc.config.Targets {
		if p, ok := parseTarget(t); ok && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

func (pc *planCtx) linkAction(pk *golist.Package, t protocol.Platform, build string, depBuild bool) protocol.Action {
	rel := pc.relDir(pk.Dir)
	name := pc.binName(pk)
	if t.OS == "windows" {
		name += ".exe"
	}
	idRest := rel
	if t.OS != pc.host.OS || t.Arch != pc.host.Arch {
		idRest += ":" + t.OS + "-" + t.Arch
	}
	inputs := append(pc.moduleInputs(), pc.fileInputs(pc.closure(pk), false)...)
	inputs = append(inputs, pc.envInputs(t.Arch)...)
	inputs = append(inputs, pc.pgoInputs(pk)...)
	vcs, stamped := pc.vcsArgs()
	args := append(append([]string{"build"}, vcs...), pc.tags()...)
	args = append(args, "-o", "${output:bin}", "./"+strings.TrimPrefix(rel, "./"))
	if rel == "." {
		args[len(args)-1] = "."
	}
	target := t
	env := pc.env(&target)
	if pc.config.Cgo == nil && (t.OS != pc.host.OS || t.Arch != pc.host.Arch) {
		env["CGO_ENABLED"] = "0" // what the go command defaults to when cross-compiling without CC
	}
	a := protocol.Action{
		ID: pc.id("go:link", idRest), Member: pc.member, Kind: "go:link", Label: "link " + name, Stage: "package",
		Inputs:    inputs,
		Outputs:   []protocol.OutputDecl{{Name: "bin", Path: "go/bin/" + t.OS + "-" + t.Arch + "/" + name, Kind: "file"}},
		Toolchain: pc.toolchain, Target: &target, Key: pc.keyMaterial(append(pc.pathItems(pk), pc.levelItems(t.Arch)...)...),
		Run:  protocol.Run{Exec: &protocol.Exec{Argv: goArgv(args...), Env: env}},
		Cost: &protocol.Cost{Weight: weight(inputs)},
	}
	if stamped {
		a.Cacheable = new(bool)
	}
	if depBuild {
		a.Deps = []string{build}
	}
	return a
}

// selects reports whether a narrowed request's containers ("./<dir>/..." or "./<dir>") name the
// package's directory.
func (pc *planCtx) selects(pk *golist.Package) bool {
	rel := pc.relDir(pk.Dir)
	for _, c := range pc.request.Tests.Containers {
		c = strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(c, "./"), "/..."), "/")
		if c == rel || c == "" && rel == "." {
			return true
		}
	}
	return false
}

// selected reports whether the request selects tests: containers or cases.
func (pc *planCtx) selected() bool {
	return pc.narrowed() || pc.request != nil && pc.request.Tests != nil && len(pc.request.Tests.Cases) > 0
}

// narrowed reports whether the request selects test containers.
func (pc *planCtx) narrowed() bool {
	return pc.request != nil && pc.request.Tests != nil && len(pc.request.Tests.Containers) > 0
}

// hasTests reports whether the go command builds a test program for pk: it has a test file that the
// build's constraints do not leave out.
func hasTests(pk *golist.Package) bool { return len(pk.TestGoFiles)+len(pk.XTestGoFiles) > 0 }

// tested says, by import path, which of the module's packages have tests.
func (pc *planCtx) tested() map[string]bool {
	out := map[string]bool{}
	for _, pk := range pc.basePackages() {
		out[pk.ImportPath] = hasTests(pk)
	}
	return out
}

// testPackages are the module's packages with test files.
func (pc *planCtx) testPackages() []*golist.Package {
	var out []*golist.Package
	sel := pc.request
	for _, pk := range pc.basePackages() {
		if !hasTests(pk) {
			continue
		}
		if sel != nil && sel.Tests != nil && len(sel.Tests.Containers) > 0 {
			hit := false
			for _, c := range sel.Tests.Containers {
				if matchesContainer(pk.ImportPath, []string{c}) || matchesDir(pc.relDir(pk.Dir), []string{c}) {
					hit = true
					if pc.sel != nil {
						pc.sel.matched[c] = true
					}
				}
			}
			if !hit {
				continue
			}
		}
		out = append(out, pk)
	}
	return out
}

// selectionMatch is what one plan/actions call learns of the request's test containers: whether
// it planned tests for any member, and which containers name a test package of one.
type selectionMatch struct {
	tested  bool
	matched map[string]bool
}

// unmatched are the request's test containers that name no test package of a member the call
// planned tests for (PlanResult.UnmatchedTests); none when it planned no tests, since then it
// cannot tell.
func (s *selectionMatch) unmatched(req *protocol.BuildRequest) []string {
	if !s.tested || req == nil || req.Tests == nil {
		return nil
	}
	var out []string
	for _, c := range req.Tests.Containers {
		if !s.matched[c] {
			out = append(out, c)
		}
	}
	return out
}

// matchesContainer: a container selector names a package (its import path, or a prefix ending in
// "/..."), or a test inside one ("<path>/TestX" is matched by its package part).
func matchesContainer(ip string, sels []string) bool {
	for _, s := range sels {
		if s == ip || strings.HasPrefix(s, ip+"/Test") || strings.HasSuffix(s, "/...") && (ip == strings.TrimSuffix(s, "/...") || strings.HasPrefix(ip, strings.TrimSuffix(s, "..."))) {
			return true
		}
	}
	return false
}

// matchesDir: a container selector starting with "./" names a package directory relative to the
// member, or with "/..." every directory below it ("./internal/cas", "./internal/...").
func matchesDir(rel string, sels []string) bool {
	for _, s := range sels {
		if !strings.HasPrefix(s, "./") {
			continue
		}
		d := strings.TrimPrefix(s, "./")
		if base, ok := strings.CutSuffix(d, "/..."); ok {
			if rel == base || strings.HasPrefix(rel, base+"/") {
				return true
			}
		} else if rel == d {
			return true
		}
	}
	return false
}

// runPattern turns case selectors (go test -run names: "TestX", "TestX/sub") into a -run
// regular expression, each level anchored.
func runPattern(cases []string) string {
	if len(cases) == 0 {
		return ""
	}
	// Group by depth: go test -run splits on unbracketed slashes, one alternative per level.
	var alts []string
	for _, c := range cases {
		var levels []string
		for _, l := range strings.Split(c, "/") {
			levels = append(levels, "^"+regexp.QuoteMeta(l)+"$")
		}
		alts = append(alts, strings.Join(levels, "/"))
	}
	if len(alts) == 1 {
		return alts[0]
	}
	// Different cases at the top level only: one alternation (deeper selectors keep the first).
	top := make([]string, 0, len(cases))
	for _, c := range cases {
		first, _, _ := strings.Cut(c, "/")
		top = append(top, regexp.QuoteMeta(first))
	}
	slices.Sort(top)
	return "^(" + strings.Join(slices.Compact(top), "|") + ")$"
}

// testAction is one go test -json over the module's packages (./...), or over the packages a
// narrowed request selects; nil when it selects none.
func (pc *planCtx) testAction(build string, depBuild bool) *protocol.Action {
	var targets []string
	var variants []*golist.Package
	if pc.sel != nil {
		pc.sel.tested = true
	}
	tested := pc.testPackages()
	if pc.narrowed() {
		if len(tested) == 0 {
			return nil
		}
		for _, pk := range tested {
			rel := pc.relDir(pk.Dir)
			if rel == "." {
				targets = append(targets, ".")
			} else {
				targets = append(targets, "./"+rel)
			}
			variants = append(variants, pc.testVariants(pk)...)
		}
	} else {
		base := pc.basePackages()
		if len(base) == 0 {
			return nil
		}
		targets = []string{"./..."}
		for _, pk := range base {
			variants = append(variants, pc.testVariants(pk)...)
		}
	}
	inputs := append(pc.moduleInputs(), pc.fileInputs(pc.closure(variants...), true)...)
	env := pc.testEnv()
	inputs = append(inputs, pc.envInputs(pc.host.Arch, pc.testEnvNames(env)...)...)
	inputs = append(inputs, pc.pgoInputs()...) // a default.pgo is in the tree
	// The module root, where go's test cache checks what a test read (a package's module root).
	inputs = append(inputs, protocol.Input{Role: "tree", Path: ".", Tree: true})
	args := append(slices.Clone(goTest), pc.tags()...)
	str := func(s string) *string { return &s }
	var extra []protocol.KeyItem
	if pc.req.Race {
		args = append(args, "-race")
		extra = append(extra, protocol.KeyItem{Name: "race", Value: str("true")})
	}
	if pc.req.Short {
		args = append(args, "-short")
		extra = append(extra, protocol.KeyItem{Name: "short", Value: str("true")})
	}
	if pc.request != nil && pc.request.Tests != nil {
		if r := runPattern(pc.request.Tests.Cases); r != "" {
			args = append(args, "-run", r)
			extra = append(extra, protocol.KeyItem{Name: "run", Value: str(r)})
		}
	}
	outputs := []protocol.OutputDecl{{Name: "report", Path: "go/test.jsonl", Kind: "file"}}
	reports := []protocol.Report{{Output: "report", Format: FormatTestJSON}}
	if pc.request != nil && pc.request.Tests != nil && pc.request.Tests.Coverage {
		// go's own profile: each package's statements as its own tests run them. A build that
		// fails writes none.
		args = append(args, "-coverprofile", "${output:coverage}")
		extra = append(extra, protocol.KeyItem{Name: "coverage", Value: str("true")})
		outputs = append(outputs, protocol.OutputDecl{Name: "coverage", Path: "go/coverage.out", Kind: "file", Optional: true})
		reports = append(reports, protocol.Report{Output: "coverage", Format: FormatCoverProfile})
	}
	if len(pc.req.TestFlags) > 0 {
		args = append(args, pc.req.TestFlags...)
		extra = append(extra, protocol.KeyItem{Name: "testFlags", Value: str(strings.Join(pc.req.TestFlags, " "))})
	}
	args = append(args, targets...)
	label := "test"
	if len(tested) == 1 {
		label = "test " + tested[0].ImportPath
	} else if len(tested) > 1 {
		label = fmt.Sprintf("test (%d packages)", len(tested))
	}
	var cacheable *bool
	if !testFlagsCacheable(pc.req.TestFlags) || !testFlagsCacheable(pc.goFlags()) {
		no := false
		cacheable = &no
	}
	a := &protocol.Action{
		ID: pc.id("go:test", ""), Member: pc.member, Kind: "go:test", Label: label, Stage: "test",
		Inputs: inputs, Toolchain: pc.toolchain, Key: pc.keyMaterial(extra...),
		Outputs:   outputs,
		Reports:   reports,
		Tests:     &protocol.TestReporting{Results: "native", FreshEnv: pc.freshTestEnv()},
		Run:       protocol.Run{Exec: pc.captured("report", pc.testArgv(args), env)},
		Cacheable: cacheable,
		Cost:      &protocol.Cost{Weight: weight(inputs)},
	}
	if depBuild {
		a.Deps = []string{build}
	}
	if pc.selected() {
		// The whole suite under the same request: what a red selection holds red.
		whole := *pc
		req := *pc.request
		tests := *req.Tests
		tests.Containers, tests.Cases = nil, nil
		req.Tests = &tests
		whole.request, whole.sel = &req, nil
		a.Tests.Whole = whole.testAction(build, depBuild)
	}
	return a
}

// Replaying a passed test step (when jk answers without starting go)
//
// The go command replays a package's passed tests from its test cache, keyed by the test binary
// and the cacheable flags, and checked against what the last run read (its test log): the value of
// each environment variable the tests looked up, and the size, mode and modification time of each
// file or directory they opened or stat-ed inside the package's module root (a directory by its
// listing too). Files outside the module root are not checked by go (cmd/go/internal/test,
// computeTestInputsID), nor is anything a test learns from the network, the clock or a process it
// starts. A replay through go still loads and hashes the module and its dependencies (cobra 0.06
// s, helm 0.75-1.1 s, jk's own tree 4.5 s on a Mac), so jk keeps a passed step's result itself
// and replays it without starting go while its key holds:
//
//   - The key holds a superset of what go's check reads: every variable of the job's environment
//     the test binaries are given, set or not as the plan saw it (testEnvNames), and every entry
//     of the member's module root (nested modules included) by path, type, mode, size and content
//     (where go takes a modification time for the content it does not read: internal/treekey), a
//     symbolic link by its target and what it leads to, a directory by its mode and listing (a tree input,
//     protocol.Input.Tree). Left out of the tree: .git directories and jk's own output tree, which
//     every build and git command writes; a test that opens a file under .git or jk's target is
//     the one in-module read jk does not see change. Another action's output written into the
//     tree (a web member's bundle under web/dist, which a Go package embeds) is keyed as that
//     output, by content, and the step runs after it. Any key change sends the step back to go,
//     which answers from its own cache what it can.
//   - A run is kept when every package passed or has no test files (test/collect,
//     notPassedWhole), whether go ran the tests or answered them from its cache. Asking for go's
//     "(cached)" answer as well cost an unchanged second build a pass through go, and through
//     every package whose go check moved where jk's key did not: jk's tree on a Mac (graphsvc's
//     tests read .git, which git writes), most of it on Windows (e2e/BENCH.md, "A second build
//     with nothing changed").
//   - A run go never caches is never kept: flags outside go's cacheable set, given to the step or
//     in GOFLAGS (testFlagsCacheable). The other runs go declines to cache read a file in the
//     module younger than 2 s, which jk keys by content and so need not refuse.
//
// So jk never replays a pass under inputs go would check and find changed, but in the .git/target
// case above; a file outside the module root that a test reads (under HOME or a temporary
// directory, say) is as unchecked by jk as by go, and so are the network and the clock. The tree is
// digested when the step is about to run, after the actions it follows (digested when the step was
// planned, a web build's new bundle moved the next build's key: one more pass through go after
// every web edit, JK-WRWM4): a suite that writes into its own tree (helm's tests rewrite a chart
// archive under cmd/helm/testdata) moves its own key on every run, so its next run goes through go
// again. jk test --rerun runs it whatever the key says.

// testEnvNames are the job's environment variables as a test step reads them: a test may read any of them, and
// go does not say which it read. So a variable that names the person or the machine (HOME, JK_HOME,
// PATH, a terminal's own) is in the key, and a result passes only between places where they are
// alike, as go's own cache has it for the ones a test read. What no test can read is left out
// (testReplayIgnored), and so are the variables that jk gives go test itself (set): an env input's
// value is the job's, which would take the place of jk's.
func (pc *planCtx) testEnvNames(set map[string]string) []string {
	var in []string
	for _, n := range slices.Sorted(maps.Keys(pc.jobEnv)) {
		if _, jks := set[n]; !jks && !pc.testReplayIgnored(n) {
			in = append(in, n)
		}
	}
	return in
}

// testReplayIgnored are the variables a test cannot read as the job has them: PWD, which the go
// command sets to the package's directory for each test binary; GOROOT, which it sets to its own, the
// bound toolchain's (the job's may name another install, whose compiler the bound go refuses); jk's own secrets, which jkd takes
// out of every process it starts; and how this one jk command answers, which jk gotest takes out of
// the go test it runs (testwatch.Withheld).
func (pc *planCtx) testReplayIgnored(name string) bool {
	return name == "PWD" || name == "GOROOT" || secrets.Own(name) || pc.watch != "" && testwatch.Withheld(name)
}

// boundsTimeout reports whether go test flags (the request's, or GOFLAGS) set -timeout: the
// caller's own bound on the test binaries, which jk's leaves alone.
func boundsTimeout(flags []string) bool {
	for _, f := range flags {
		if f == "-args" || f == "--args" {
			return false
		}
		name, _, _ := strings.Cut(strings.TrimLeft(f, "-"), "=")
		if strings.HasPrefix(f, "-") && strings.TrimPrefix(name, "test.") == "timeout" {
			return true
		}
	}
	return false
}

// testFlagsCacheable reports whether a passed run under these go test flags may be replayed by
// jk: every flag is one the go command caches a run under (go help testflag: -benchtime, -cpu,
// -failfast, -fullpath, -list, -parallel, -run, -short, -skip, -timeout, -v) or a build flag
// whose effect is the test binary, which the step's key holds (-tags, -race and the like). Any
// other flag (-count, the go command's own way to say "run them", benchmarks, fuzzing,
// profiles, -shuffle), an argument, or -args makes go run the tests every time, and so does jk.
// -coverprofile and -outputdir, which go caches under but whose files it writes again on a cached
// answer and jk's replay would not, and -cover, -covermode and -coverpkg, are not replayed either.
func testFlagsCacheable(flags []string) bool {
	for i := 0; i < len(flags); i++ {
		f := flags[i]
		if !strings.HasPrefix(f, "-") || f == "-" || f == "--" || f == "-args" || f == "--args" {
			return false
		}
		name, _, hasValue := strings.Cut(strings.TrimLeft(f, "-"), "=")
		boolean, ok := replayableFlags[strings.TrimPrefix(name, "test.")]
		if !ok {
			return false
		}
		if !boolean && !hasValue {
			i++ // the value is the next argument
		}
	}
	return true
}

// replayableFlags are the go test flags a replay by jk may run under, each with whether it is a
// boolean flag (one that takes no separate value).
var replayableFlags = map[string]bool{
	// go's cacheable test flags
	"benchtime": false, "cpu": false, "failfast": true, "fullpath": true, "list": false,
	"parallel": false, "run": false, "short": true, "skip": false, "timeout": false, "v": true,
	// build flags: their effect is the test binary
	"a": true, "asan": true, "asmflags": false, "buildvcs": true, "gcflags": false, "json": true,
	"ldflags": false, "mod": false, "modcacherw": true, "msan": true, "p": false, "pgo": false,
	"race": true, "tags": false, "trimpath": true, "vet": false, "x": true, "work": true,
}

// goFlags are the effective GOFLAGS, as go env resolved them for the plan: the go command applies
// each to the go test it runs.
func (pc *planCtx) goFlags() []string {
	if pc.goenv == nil {
		return nil
	}
	return pc.goenv.flags()
}

// goFlag is goEnv.flag of the plan's.
func (pc *planCtx) goFlag(name string) string {
	if pc.goenv == nil {
		return ""
	}
	return pc.goenv.flag(name)
}

// testVariants are a package and its test variants (internal and external test packages).
func (pc *planCtx) testVariants(pk *golist.Package) []*golist.Package {
	out := []*golist.Package{pk}
	if v := pc.byID[pk.ImportPath+" ["+pk.ImportPath+".test]"]; v != nil {
		out = append(out, v)
	}
	if v := pc.byID[pk.ImportPath+"_test ["+pk.ImportPath+".test]"]; v != nil {
		out = append(out, v)
	}
	return out
}
