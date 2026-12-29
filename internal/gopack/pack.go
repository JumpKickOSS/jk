package gopack

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/gopack/cacheprog"
	"jumpkick.build/jk/internal/gopack/gograph"
	"jumpkick.build/jk/internal/gopack/golist"
	"jumpkick.build/jk/internal/gopack/gomod"
	"jumpkick.build/jk/internal/gopack/gomove"
	"jumpkick.build/jk/internal/gopack/testjson"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/netproxy"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/packsdk"
	"jumpkick.build/jk/protocol"
)

// PackName is the pack's name in descriptors, sections and step kinds.
const PackName = "go"

// Options configure the pack.
type Options struct {
	// Version is the pack's version (jkd's own; the pack ships inside it).
	Version string
	// Runner runs the go command for reads (go list, go env); nil runs the real binary.
	Runner golist.Runner
	// Exe is the jk executable the pack ships in, whose `gocacheprog` sub-command
	// (cacheprog.Command) is the GOCACHEPROG helper. Its directory is the pack's, ${pack} in its
	// exec actions. pack/describe's cache offer is used when it is set.
	Exe string
	// CacheProg is the GOCACHEPROG command line actions run go with, e.g.
	// `${pack}/jk gocacheprog -dir <cache>/gocacheprog -cas <cas>` (an exec env value: jkd
	// substitutes ${pack}). Empty: made at pack/describe from its cache offer and Exe when
	// CacheThroughCAS is set and both are there; else the go command keeps its own cache.
	CacheProg string
	// CacheThroughCAS routes the go command's cache through jk's CAS (GOCACHEPROG) when
	// pack/describe offers one (jkd: JK_GO_CACHEPROG=1). Off by default: the go command's own
	// cache is the one a go build by hand uses too, and the cache program cost what jk must not
	// add to the tool it wraps (helm, the second quiet box: a cold build +0.3-0.5 s, the test step after
	// it +0.9-1.2 s, go's own replay of a passed suite 1.12 → 1.32 s: every body base64 on one
	// pipe, written one at a time under the go command's lock, and hashed again). What it buys, a
	// fresh GOCACHE served from the CAS and a shared remote cache, is the opt-in's.
	CacheThroughCAS bool
	// GraphCacheProg is the GOCACHEPROG command line the exact graph pass (graph/extract) runs go
	// list with, placeholders expanded (it runs inside the pack, not as an exec action): the
	// build's own, so the export data the pass needs is what builds compiled. Empty: made with
	// CacheProg.
	GraphCacheProg string
	// Index supplies the go.dev download index for toolchain/select; nil fetches it over HTTPS
	// (cached in CacheDir) when a download is needed and the build is not offline.
	Index ReleaseIndex
	// CacheDir holds the pack's own small caches (the download index); empty takes pack/describe's
	// cache offer, else keeps none.
	CacheDir string
	// Installs, when set, replaces FindInstalls for plans that arrive without a bound toolchain.
	Installs func() []protocol.Install
}

// Pack is the Go language pack's host. It is safe for concurrent requests.
type Pack struct {
	opts Options

	mu          sync.Mutex
	offline     bool
	platform    protocol.Platform
	members     map[string]*memberState
	lists       listCache
	goenvs      goEnvCache
	graphs      map[string]*memberGraph    // exact extractors by member
	planBins    map[string]string          // the go binary each member's last plan builds with
	planOffline map[string]bool            // whether that plan may use no network
	planTested  map[string]map[string]bool // by testedKey, which packages the last plan of tests found tests in
	shutdown    chan struct{}
	once        sync.Once
}

type memberState struct {
	dir    string
	mod    *gomod.File
	config Config
}

// Config is the [go] table of a member's jk.toml: small, because go.mod is the truth.
type Config struct {
	// Toolchain overrides the go.mod's request: "1.27" (at least), "=1.27.3" (exactly). It is
	// written [go] version, the key jkd also reads as the member's toolchain request.
	Toolchain string `json:"version,omitempty"`
	// Targets are extra platforms main packages are built for ("linux/arm64"); the host's
	// platform is always built.
	Targets []string `json:"targets,omitempty"`
	// Cgo sets CGO_ENABLED for builds; unset keeps the go command's default (off when cross
	// compiling).
	Cgo *bool `json:"cgo,omitempty"`
	// Tags are build tags for every action.
	Tags []string `json:"tags,omitempty"`
	// Vet: false keeps go vet out of jk check too; true runs it in jk build as well, after the
	// build. Unset: jk check vets, jk build does not (go test vets what the tests compile).
	Vet *bool `json:"vet,omitempty"`
	// Trimpath builds with -trimpath (reproducible binaries across machines).
	Trimpath bool `json:"trimpath,omitempty"`
	// Image is [go.image].
	Image ImageConfig `json:"image,omitzero"`
}

// RequestSection is the pack's section of BuildRequest.packs.
type RequestSection struct {
	Race      bool     `json:"race,omitempty"`
	Short     bool     `json:"short,omitempty"`
	TestFlags []string `json:"testFlags,omitempty"`
}

// ProjectSection is the pack's section of ProjectInfo.packs for a member.
type ProjectSection struct {
	Module    string   `json:"module,omitempty"`
	Go        string   `json:"go,omitempty"`
	Toolchain string   `json:"toolchain,omitempty"`
	Work      bool     `json:"work,omitempty"`
	Use       []string `json:"use,omitempty"`
}

// New returns a pack host.
func New(opts Options) *Pack {
	if opts.Version == "" {
		opts.Version = "0.0.0-dev"
	}
	if opts.Runner == nil {
		opts.Runner = golist.ExecRunner{}
	}
	return &Pack{
		opts:     opts,
		members:  map[string]*memberState{},
		shutdown: make(chan struct{}),
		platform: protocol.Platform{OS: runtime.GOOS, Arch: runtime.GOARCH},
	}
}

// Serve speaks the pack contract on rwc until the peer closes it, ctx ends, or jkd sends
// pack/shutdown. Its shape is what the daemon's in-process host registration takes, so the Go
// pack runs inside jkd through the same framing (packsdk's) as an out-of-process host.
func (p *Pack) Serve(ctx context.Context, rwc io.ReadWriteCloser) error {
	return packsdk.ServeHost(ctx, rwc, p.Host())
}

// Host is the pack's handlers, for packsdk.
func (p *Pack) Host() packsdk.Host {
	return packsdk.Host{
		Describe:   p.describe,
		ReadMember: p.memberRead,
		Members:    workspaceMembers,
		Plan: func(ctx context.Context, _ *packsdk.Progress, in protocol.PlanParams) (protocol.PlanResult, error) {
			return p.plan(ctx, in)
		},
		Resolve: func(ctx context.Context, _ *packsdk.Progress, in protocol.ResolveParams) (protocol.ResolveResult, error) {
			return p.resolve(ctx, in)
		},
		Collect: p.collect,
		Extract: func(ctx context.Context, _ *packsdk.Progress, in protocol.ExtractParams) (protocol.ExtractResult, error) {
			if in.Identity {
				id, err := p.EnvIdentity(ctx, in)
				return protocol.ExtractResult{Identity: id}, err
			}
			if in.MoveType != nil || len(in.Moves) > 0 {
				return p.moveChange(ctx, in)
			}
			frags, diags, partial, err := p.ExtractFragments(ctx, in)
			if err != nil {
				return protocol.ExtractResult{}, err
			}
			out := protocol.ExtractResult{Diagnostics: diags, Partial: partial}
			for _, f := range frags {
				b, err := json.Marshal(f)
				if err != nil {
					return protocol.ExtractResult{}, err
				}
				out.Fragments = append(out.Fragments, b)
			}
			return out, nil
		},
		Discover: func(ctx context.Context, in protocol.DiscoverParams) (protocol.DiscoverResult, error) {
			if err := checkKind(in.Kind); err != nil {
				return protocol.DiscoverResult{}, err
			}
			return DiscoverRules(in.Platform), nil
		},
		Inspect: func(ctx context.Context, in protocol.InspectParams) (protocol.InspectResult, error) {
			if err := checkKind(in.Kind); err != nil {
				return protocol.InspectResult{}, err
			}
			var out protocol.InspectResult
			for _, h := range in.Homes {
				if inst, ok := InspectHome(h); ok {
					out.Installs = append(out.Installs, inst)
				}
			}
			return out, nil
		},
		Select: func(ctx context.Context, in protocol.SelectParams) (protocol.SelectResult, error) {
			if err := checkKind(in.Kind); err != nil {
				return protocol.SelectResult{}, err
			}
			res, err := Select(netproxy.With(ctx, netproxy.Of(in.Proxies)), in, p.index())
			if err != nil {
				return res, packsdk.Errorf(packsdk.CodeRequestFailed, "%v", err)
			}
			return res, nil
		},
		Shutdown: func(context.Context) error {
			p.once.Do(func() { close(p.shutdown) })
			return nil
		},
	}
}

func checkKind(kind string) error {
	if kind != Kind {
		return rpc.Errorf(rpc.CodeInvalidParams, "toolchain kind %q is not the Go pack's (%q)", kind, Kind)
	}
	return nil
}

func (p *Pack) index() ReleaseIndex {
	if p.opts.Index != nil {
		return p.opts.Index
	}
	h := &HTTPIndex{MaxAge: 6 * time.Hour, Client: &http.Client{Transport: netproxy.Transport(), Timeout: 30 * time.Second}}
	p.mu.Lock()
	dir := p.opts.CacheDir
	p.mu.Unlock()
	if dir != "" {
		h.CacheFile = filepath.Join(dir, "go-dl-index.json")
	}
	return h
}

// watchProg is the program a test action runs go test under, `${pack}/<jk's executable>` (its
// gotest sub-command): "" when the pack was not told the executable it ships in.
func (p *Pack) watchProg() string {
	if p.opts.Exe == "" {
		return ""
	}
	return filepath.Join("${pack}", filepath.Base(p.opts.Exe))
}

// cacheProg is the GOCACHEPROG line of exec actions ("" for none).
func (p *Pack) cacheProg() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.opts.CacheProg
}

// ---- describe ----

// StepKinds are the kinds the pack's plans use.
var StepKinds = []protocol.StepKindDecl{
	{Kind: "go:build", Label: "build", Stage: "compile"},
	{Kind: "go:vet", Label: "vet", Stage: "check", CheckDefault: true, CheckKey: "vet"},
	{Kind: "go:link", Label: "link", Stage: "package"},
	{Kind: "go:test", Label: "test", Stage: "test"},
}

// Descriptor is what pack/describe answers.
func (p *Pack) Descriptor() protocol.Descriptor {
	return protocol.Descriptor{
		Contract: protocol.ContractVersion,
		Pack:     PackName,
		Version:  p.opts.Version,
		Depth:    protocol.DepthIntercept,
		Manifest: protocol.ManifestUse{
			Toolchain: Kind,
			Keys:      configKeys,
		},
		NativeFiles: []protocol.NativeFile{
			{Pattern: "go.mod", Role: "truth"},
			{Pattern: "go.work", Role: "workspace"},
			{Pattern: "go.sum", Role: "lock"},
		},
		Toolchains: []protocol.ToolchainKindDecl{KindDecl(p.describedPlatform())},
		Resolution: "lock-adapter",
		// The go command reads whatever it likes of its environment (GOFLAGS, CC, the go env -w
		// file's location, PATH for the C compiler): go list and go env must see the job's.
		PlanEnv:   []string{"*"},
		StepKinds: StepKinds,
		Methods:   []string{"toolchain/discover", "toolchain/inspect", "toolchain/select", "deps/resolve", "test/collect", "graph/extract", "workspace/members"},
		// The go command reads no vendor directory as a member's own source, and a package below
		// testdata only where another imports it: the exact pass answers for those. The
		// exact pass runs go list and the type checker in the asker's environment, as far as it
		// changes the facts or where the go command finds modules: not "*" (planEnv's), since
		// the core keys the facts on what it hands over and every shell differs in TERM or PWD.
		Graph: &protocol.GraphSupport{Exact: true, Languages: []string{"go"}, Suffixes: []string{".go"},
			SkipDirs: []string{"vendor"}, AsideDirs: []string{"testdata"}, Env: GraphEnv, EnvIdentity: true, Refactor: RefactorRules},
	}
}

// RefactorRules are Go's for jkd's refactorings: an identifier, not a keyword or a predeclared
// name a rename would shadow; no companions (no accessors by convention), and no file is named
// after what it declares.
var RefactorRules = &protocol.RefactorRules{
	Schemes:    []string{"go"},
	Identifier: `[\p{L}_][\p{L}\p{Nd}_]*`,
	Reserved: []string{"break", "case", "chan", "const", "continue", "default", "defer", "else", "fallthrough", "for",
		"func", "go", "goto", "if", "import", "interface", "map", "package", "range", "return", "select", "struct",
		"switch", "type", "var", "_"},
	Entry:      []string{"main", "init", "Test*", "Benchmark*", "Example*", "Fuzz*"},
	Comments:   []string{"//"},
	Signatures: true,
	// A method satisfies an interface by name and signature, which encoding/json, fmt and others
	// check at run time; the facts link it to the named interfaces of the workspace and of every
	// package it depends on (gograph's relations), but not to an interface written in place in a
	// type assertion (errors.Is's Is), nor to a call by name through reflection (text/template),
	// so they cannot show it implements none.
	ImplicitInterfaces: true,
	// A new context parameter's caller with no context to pass: context.TODO() is the standard
	// library's value for a function not yet extended to accept one.
	Placeholders: []protocol.RefactorPlaceholder{{Type: "context.Context", Value: "context.TODO()"}},
	FileMoves:    fileMoves,
	// A type renamed to another package's qualified name moves there with its methods and
	// constructors (gomove).
	TypeMoves: true,
	// A module nested in the member's, in no go.work, is not in its ./... patterns.
	Projects: []string{"go.mod"},
}

// fileMoves is what moving a Go file means: a file is its directory's package, so moving it to
// another directory moves its every declaration to that package, whose edits the exact tier
// answers (gomove); within the directory nothing names it. Its name's suffixes are build
// constraints and tests, and a leading _ or . has the go command ignore it, so a new name keeps
// each.
var fileMoves = &protocol.RefactorFileMoves{
	Edits: true,
	// A package is named by its import path, under the module's: moving a file to one moves it
	// into that package's directory.
	Namespace: "/",
	Names: []protocol.RefactorFileName{
		{Pattern: `^[_.]`, What: "a file the go command ignores"},
		{Pattern: `_test\.go$`, What: "a test file"},
		{Pattern: `_(` + goOS + `)(_(` + goArch + `))?(_test)?\.go$|_(` + goArch + `)(_test)?\.go$`, What: "a build constraint"},
	},
}

// goOS and goArch are the values of GOOS and GOARCH a file name's suffix constrains a build to
// (go/build's lists).
const (
	goOS   = "aix|android|darwin|dragonfly|freebsd|hurd|illumos|ios|js|linux|nacl|netbsd|openbsd|plan9|solaris|wasip1|windows|zos"
	goArch = "386|amd64|amd64p32|arm|armbe|arm64|arm64be|loong64|mips|mipsle|mips64|mips64le|mips64p32|mips64p32le|ppc|ppc64|ppc64le|riscv|riscv64|s390|s390x|sparc|sparc64|wasm"
)

// describedPlatform is the platform pack/describe named; zero before it (KindDecl then uses the
// host's).
func (p *Pack) describedPlatform() protocol.Platform {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.platform
}

func (p *Pack) describe(ctx context.Context, in protocol.DescribeParams) (protocol.Descriptor, error) {
	p.mu.Lock()
	p.offline = in.Offline
	if c := in.Cache; c != nil {
		if p.opts.CacheDir == "" {
			p.opts.CacheDir = c.Dir
		}
		if p.opts.CacheProg == "" && p.opts.CacheThroughCAS && c.CAS != "" && p.opts.Exe != "" {
			dir, exe := filepath.Split(p.opts.Exe)
			index := filepath.Join(c.Dir, "gocacheprog")
			p.opts.CacheProg = cacheProgLine(filepath.Join("${pack}", exe), dir, index, c.CAS)
			p.opts.GraphCacheProg = cacheProgLine(p.opts.Exe, "", index, c.CAS)
		}
	}
	if p.opts.GraphCacheProg == "" && !strings.Contains(p.opts.CacheProg, "${pack}") {
		p.opts.GraphCacheProg = p.opts.CacheProg
	}
	if in.Platform.OS != "" {
		p.platform = in.Platform
	}
	p.mu.Unlock()
	return p.Descriptor(), nil
}

// ---- members ----

// configKeys and imageKeys are the keys of the [go] table and of [go.image].
var (
	configKeys = []string{"version", "targets", "cgo", "tags", "vet", "trimpath", "image"}
	imageKeys  = []string{"programs"}
)

// codeConfig is the diagnostic of a [go] table the pack cannot take.
const codeConfig = "go:config"

// readConfig is a member's [go] table: the root's first, then the member's, a key the member
// writes winning. bad says what is wrong with one.
func readConfig(rootTables, tables json.RawMessage) (cfg Config, bad *protocol.Diagnostic, _ error) {
	for i, src := range []struct {
		what string
		raw  json.RawMessage
	}{{"the workspace root's tables", rootTables}, {"tables", tables}} {
		if len(src.raw) == 0 {
			continue
		}
		var t map[string]json.RawMessage
		if err := json.Unmarshal(src.raw, &t); err != nil {
			return cfg, nil, rpc.Errorf(rpc.CodeInvalidParams, "%s: %v", src.what, err)
		}
		if raw, ok := t[PackName]; ok {
			if bad := decodeConfig(raw, &cfg); bad != nil {
				return cfg, bad, nil
			}
			if i == 0 {
				cfg.Image = ImageConfig{} // the root's programs are its own
			}
		}
	}
	return cfg, nil, nil
}

// decodeConfig lays the [go] table raw over cfg.
func decodeConfig(raw json.RawMessage, cfg *Config) *protocol.Diagnostic {
	unknown := func(table string, raw json.RawMessage, keys []string) *protocol.Diagnostic {
		var t map[string]json.RawMessage
		if json.Unmarshal(raw, &t) != nil {
			return nil // no table: the decoding says so
		}
		for _, k := range slices.Sorted(maps.Keys(t)) {
			if !slices.Contains(keys, k) {
				d := packsdk.UnknownKey(codeConfig, table, k, keys)
				return &d
			}
		}
		return nil
	}
	if bad := unknown(PackName, raw, configKeys); bad != nil {
		return bad
	}
	var image struct {
		Image json.RawMessage `json:"image"`
	}
	if json.Unmarshal(raw, &image) == nil {
		if bad := unknown(PackName+".image", image.Image, imageKeys); bad != nil {
			return bad
		}
	}
	err := json.Unmarshal(raw, cfg)
	if err == nil {
		return nil
	}
	d := protocol.Diagnostic{Severity: protocol.SeverityError, Message: "[go]: " + err.Error(), Code: codeConfig, ManifestKey: PackName}
	var wrong *json.UnmarshalTypeError
	if errors.As(err, &wrong) && wrong.Field != "" {
		want := map[reflect.Kind]string{reflect.String: "a string", reflect.Bool: "true or false", reflect.Slice: "a list of strings", reflect.Struct: "a table"}[wrong.Type.Kind()]
		d.Message, d.ManifestKey = fmt.Sprintf("[go] %s: want %s, not %s", wrong.Field, want, wrong.Value), PackName+"."+wrong.Field
	}
	return &d
}

func (p *Pack) memberRead(ctx context.Context, in protocol.MemberReadParams) (protocol.MemberReadResult, error) {
	cfg, bad, err := readConfig(in.RootTables, in.Tables)
	if err != nil {
		return protocol.MemberReadResult{}, err
	}
	res, st, err := p.readMember(in.Root, in.Member, in.Dir, cfg, in.Workspace)
	if err != nil {
		return res, err
	}
	if bad != nil {
		res.Diagnostics = append([]protocol.Diagnostic{*bad}, res.Diagnostics...)
	}
	p.mu.Lock()
	p.members[in.Member] = st
	p.mu.Unlock()
	return res, nil
}

// workspaceMembers answers workspace/members for a go.work: its use directives, as the go command
// reads them (relative to the file's directory), those inside it.
func workspaceMembers(_ context.Context, in protocol.WorkspaceMembersParams) (protocol.WorkspaceMembersResult, error) {
	var out protocol.WorkspaceMembersResult
	if in.File != "go.work" {
		return out, rpc.Errorf(rpc.CodeInvalidParams, "workspace/members: %s is not a Go workspace file", in.File)
	}
	data, err := os.ReadFile(filepath.Join(in.Root, in.File))
	if err != nil {
		return out, rpc.Errorf(rpc.CodeRequestFailed, "%v", err)
	}
	wf, err := gomod.Parse("go.work", data)
	if err != nil {
		out.Diagnostics = append(out.Diagnostics, protocol.Diagnostic{Severity: protocol.SeverityError, Message: err.Error(), Code: "go:work"})
		return out, nil
	}
	for _, u := range wf.Use {
		if filepath.IsAbs(u) {
			continue
		}
		rel := filepath.ToSlash(filepath.Clean(filepath.FromSlash(u)))
		if rel == ".." || strings.HasPrefix(rel, "../") || slices.Contains(out.Members, rel) {
			continue
		}
		out.Members = append(out.Members, rel)
	}
	return out, nil
}

// readMember reads a member's go.mod (or go.work) into the neutral facts; siblings are the
// workspace's members.
func (p *Pack) readMember(root, member, dir string, cfg Config, siblings []protocol.WorkspaceMember) (protocol.MemberReadResult, *memberState, error) {
	st := &memberState{dir: dir, config: cfg}
	var res protocol.MemberReadResult
	modData, modErr := os.ReadFile(filepath.Join(dir, "go.mod"))
	if modErr != nil {
		workData, err := os.ReadFile(filepath.Join(dir, "go.work"))
		if err != nil {
			return res, nil, rpc.Errorf(rpc.CodeRequestFailed, "%s: no go.mod or go.work", dir)
		}
		wf, err := gomod.Parse("go.work", workData)
		if err != nil {
			return res, nil, rpc.Errorf(rpc.CodeRequestFailed, "%v", err)
		}
		st.mod = wf
		res.Name = filepath.Base(dir)
		for _, u := range wf.Use {
			if m := siblingOf(root, member, u, siblings); m != "" {
				res.DependsOn = append(res.DependsOn, m)
			}
		}
		res.Section = packsdk.MustJSON(ProjectSection{Go: wf.Go, Toolchain: wf.Toolchain, Work: true, Use: wf.Use})
	} else {
		mf, err := gomod.Parse("go.mod", modData)
		if err != nil {
			return res, nil, rpc.Errorf(rpc.CodeRequestFailed, "%v", err)
		}
		st.mod = mf
		res.Name = mf.Module
		for _, r := range mf.Replace {
			if r.IsLocal() {
				if m := siblingOf(root, member, r.New, siblings); m != "" && !slices.Contains(res.DependsOn, m) {
					res.DependsOn = append(res.DependsOn, m)
				}
			}
		}
		res.Section = packsdk.MustJSON(ProjectSection{Module: mf.Module, Go: mf.Go, Toolchain: mf.Toolchain})
	}
	req, level, err := MemberRequest(st.mod, cfg.Toolchain)
	if err != nil {
		res.Diagnostics = append(res.Diagnostics, protocol.Diagnostic{Severity: protocol.SeverityError, Message: err.Error(), Code: "go:toolchain"})
	} else {
		res.Toolchains = []protocol.ToolchainRequest{{Kind: Kind, Request: req.String(), Level: level}}
	}
	for _, t := range cfg.Targets {
		if _, ok := parseTarget(t); !ok {
			res.Diagnostics = append(res.Diagnostics, protocol.Diagnostic{Severity: protocol.SeverityError, Message: fmt.Sprintf("[go] targets: %q is not os/arch", t), Code: codeConfig, ManifestKey: "go.targets"})
		}
	}
	return res, st, nil
}

// siblingOf maps a directory written relative to a member (a go.work use, a replace target) to the
// other workspace member it is, "" for none: a module below or beside the member that no go.work
// uses is no member, only sources the member's build reads.
func siblingOf(root, member, rel string, siblings []protocol.WorkspaceMember) string {
	if root == "" || filepath.IsAbs(rel) {
		return ""
	}
	joined := filepath.ToSlash(filepath.Clean(filepath.Join(filepath.FromSlash(member), filepath.FromSlash(rel))))
	if joined == path.Clean(member) || !slices.ContainsFunc(siblings, func(m protocol.WorkspaceMember) bool { return path.Clean(m.Member) == joined }) {
		return ""
	}
	return joined
}

func parseTarget(s string) (protocol.Platform, bool) {
	os_, arch, ok := strings.Cut(s, "/")
	if !ok || os_ == "" || arch == "" || strings.Contains(arch, "/") {
		return protocol.Platform{}, false
	}
	return protocol.Platform{OS: os_, Arch: arch}, true
}

// ---- dependencies (lock adapter: go.mod and go.sum stay the truth) ----

func (p *Pack) resolve(ctx context.Context, in protocol.ResolveParams) (protocol.ResolveResult, error) {
	p.mu.Lock()
	names := in.Members
	if len(names) == 0 {
		for m := range p.members {
			names = append(names, m)
		}
	}
	states := map[string]*memberState{}
	for _, m := range names {
		states[m] = p.members[m]
	}
	p.mu.Unlock()
	slices.Sort(names)
	byPkg := map[string]*protocol.ResolvedPackage{}
	var res protocol.ResolveResult
	for _, m := range names {
		st := states[m]
		if st == nil || st.mod == nil {
			res.Diagnostics = append(res.Diagnostics, protocol.Diagnostic{Severity: protocol.SeverityWarning, Message: "member " + m + " was not read"})
			continue
		}
		for _, r := range st.mod.Require {
			key := r.Path + "@" + r.Version
			rp := byPkg[key]
			if rp == nil {
				rp = &protocol.ResolvedPackage{Package: "go:" + r.Path, Version: r.Version, Source: "go.sum"}
				byPkg[key] = rp
			}
			rp.Members = append(rp.Members, m)
		}
	}
	keys := make([]string, 0, len(byPkg))
	for k := range byPkg {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		res.Packages = append(res.Packages, *byPkg[k])
	}
	return res, nil
}

// ---- test/collect ----

// Report formats test/collect reads.
const (
	FormatTestJSON  = "go-test-json"
	FormatBuildJSON = "go-build-json"
	FormatVetJSON   = "go-vet-json"
	// FormatCoverProfile is go test's -coverprofile file.
	FormatCoverProfile = "go-coverprofile"
)

func (p *Pack) collect(ctx context.Context, in protocol.CollectParams) (protocol.CollectResult, error) {
	var out protocol.CollectResult
	format := in.Format
	if format == "" {
		format = FormatTestJSON
	}
	p.mu.Lock()
	tested := p.planTested[testedKey(in.Root, in.Member)]
	p.mu.Unlock()
	src := newSources(in.Root, filepath.Join(in.Root, filepath.FromSlash(in.Member)))
	for _, path := range in.Reports {
		data, err := os.ReadFile(path)
		if err != nil {
			return out, rpc.Errorf(rpc.CodeRequestFailed, "report %s: %v", path, err)
		}
		switch format {
		case FormatTestJSON:
			r, err := testjson.Parse(strings.NewReader(string(data)), src.dir, src.locate, tested)
			if err != nil {
				return out, rpc.Errorf(rpc.CodeRequestFailed, "report %s: %v", path, err)
			}
			if out.Uncacheable == "" {
				out.Uncacheable = notPassedWhole(data)
			}
			out.Cases = append(out.Cases, r.Cases...)
			out.Containers = append(out.Containers, r.Containers...)
			out.Diagnostics = append(out.Diagnostics, r.Diagnostics...)
			if len(r.Unparsed) > 0 {
				out.Diagnostics = append(out.Diagnostics, testjson.ParseCompilerOutput(strings.Join(r.Unparsed, "\n"))...)
			}
		case FormatBuildJSON:
			d, err := testjson.ParseBuildJSON(strings.NewReader(string(data)))
			if err != nil {
				return out, rpc.Errorf(rpc.CodeRequestFailed, "report %s: %v", path, err)
			}
			out.Diagnostics = append(out.Diagnostics, d...)
		case FormatCoverProfile:
			d, err := coverage(data, path)
			if err != nil {
				return out, rpc.Errorf(rpc.CodeRequestFailed, "report %s: %v", path, err)
			}
			out.Diagnostics = append(out.Diagnostics, d)
		case FormatVetJSON:
			out.Diagnostics = append(out.Diagnostics, testjson.ParseVetJSON(data)...)
		default:
			return out, rpc.Errorf(rpc.CodeInvalidParams, "unknown report format %q", format)
		}
	}
	if format == FormatBuildJSON || format == FormatTestJSON {
		p.mu.Lock()
		st, offline := p.members[in.Member], p.planOffline[in.Member]
		p.mu.Unlock()
		dir := filepath.Join(in.Root, filepath.FromSlash(in.Member))
		var tags []string
		if st != nil {
			dir, tags = st.dir, st.config.Tags
		}
		out.Diagnostics = excludedNames(dir, tags, out.Diagnostics)
		for i, d := range out.Diagnostics {
			out.Diagnostics[i].Message = goMessage(d.Message, offline)
			if d.Severity == protocol.SeverityWarning && d.Location != nil && !inProject(in.Root, dir, d.Location.File) {
				out.Diagnostics[i].Severity = protocol.SeverityInfo // of a library's C code: nothing to act on
			}
		}
	}
	return out, nil
}

// inProject reports whether file, as a compiler run in dir names it, is one of the project at root: a
// library's is named from its own directory, or by its place outside.
func inProject(root, dir, file string) bool {
	if !filepath.IsAbs(file) {
		file = filepath.Join(dir, file)
	}
	rel, err := filepath.Rel(root, file)
	if err != nil || !filepath.IsLocal(rel) {
		return false
	}
	_, err = os.Stat(file)
	return !errors.Is(err, fs.ErrNotExist)
}

// testedKey names a member of a workspace in Pack.planTested.
func testedKey(root, member string) string { return filepath.Clean(root) + "\x00" + member }

// notPassedWhole says why a go test -json stream's result must not be kept for jk to replay
// without go: some package failed, or the stream does not say how a package ended (go was killed,
// a build failed). "" when every package passed, from go's own test cache or not, or has no test
// files. Whether the go command would itself answer the run "(cached)" next time is not asked: the
// step's key holds more than its check reads, and the flags it never caches under keep the step
// out of the cache at plan time (plan.go, "Replaying a passed test step").
func notPassedWhole(data []byte) string {
	type pkgState struct{ failed, ended bool }
	pkgs := map[string]*pkgState{}
	var order []string
	for _, line := range bytes.Split(data, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 || line[0] != '{' || bytes.Contains(line, []byte(`"Test":"`)) {
			continue // a test's own event: only the packages' are read
		}
		var ev struct{ Action, Package, Test string }
		if json.Unmarshal(line, &ev) != nil || ev.Package == "" || ev.Test != "" {
			continue
		}
		st := pkgs[ev.Package]
		if st == nil {
			st = &pkgState{}
			pkgs[ev.Package] = st
			order = append(order, ev.Package)
		}
		switch ev.Action {
		case "pass", "skip": // skip: [no test files]
			st.ended = true
		case "fail":
			st.failed, st.ended = true, true
		}
	}
	var bad []string
	for _, p := range order {
		if st := pkgs[p]; st.failed || !st.ended {
			bad = append(bad, p)
		}
	}
	switch len(bad) {
	case 0:
		return ""
	case 1:
		return bad[0] + " did not pass"
	}
	return fmt.Sprintf("%s and %d more packages did not pass", bad[0], len(bad)-1)
}

// ---- graph/extract ----

// GraphEnv are the variables of the asker's environment the exact pass runs in (the descriptor's
// graph.env): the go command's own settings and what locates them (readsGoEnv: GO*, CGO_*, the C
// toolchain, PATH, the home and config directories of the go env -w file), what a C compiler
// reads when cgo is on (cgoEnvInputs), and the proxy settings a module download obeys.
var GraphEnv = append([]string{"GO*", "CGO_*", "CC", "CXX", "AR", "FC", "PKG_CONFIG",
	"PATH", "HOME", "XDG_CONFIG_HOME", "APPDATA", "USERPROFILE", "home",
	"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy"}, cgoEnvInputs...)

// ExtractFragments is graph/extract with typed fragments: what jkd calls when the pack runs in
// its process, skipping the JSON round-trip of every fragment (the wire method encodes the same
// answer). The go command runs in the asker's environment (in.Env, as far as GraphEnv names),
// as a plan's go list runs in the job's. The facts come from one [gograph.Member] per member, kept while the go binary, its
// environment and the member's directory stay the same, so a pass after an edit re-checks only
// the packages whose inputs changed. The exact pass runs go list with the build's GOCACHEPROG
// (Options.GraphCacheProg), so the export data it needs is what the last jk build compiled.
// A Quick call runs the host pass alone (gograph.Member.ExtractHost): the files this platform
// builds, from the export data the build left, partial when the other platforms' and tags'
// passes would read more. A Background call (no question asked: jkd's refresh after a build)
// reads the member's own module and leaves a nested one whose last answer no longer holds to the
// next call without it (gograph.Member.ExtractBuilt), partial. The caller must not modify the fragments: an unchanged nested module
// answers with the same ones again.
func (p *Pack) ExtractFragments(ctx context.Context, in protocol.ExtractParams) (_ []*graph.Fragment, _ []protocol.Diagnostic, partial bool, _ error) {
	if in.Tier != "exact" {
		return nil, nil, false, rpc.Errorf(rpc.CodeUnsupported, "the Go pack extracts the exact tier only (jkd's syntactic tier covers Go)")
	}
	ps, err := p.passFor(in)
	if err != nil {
		return nil, nil, false, err
	}
	member, root, dir, env, flags, cfg := ps.member, ps.root, ps.dir, ps.env, ps.flags, ps.cfg
	m := p.graphMember(member, p.goBinFor(member), env, flags, cfg.Tags, root, dir)
	extract := m.Extract
	switch {
	case in.Background:
		extract = func(ctx context.Context, files []string) (*gograph.Result, error) {
			return m.ExtractBuilt(ctx, files, in.Quick)
		}
	case in.Quick:
		extract = m.ExtractHost
	}
	r, err := extract(ctx, in.Files)
	if err != nil {
		return nil, nil, false, rpc.Errorf(rpc.CodeRequestFailed, "%v", err)
	}
	return r.Fragments, r.Diagnostics, r.Partial, nil
}

// pass is how the exact pass reads a member: its directory, the go command's environment and
// flags, and the member's [go] settings.
type pass struct {
	member, root, dir string
	env, flags        []string
	cfg               Config
}

// passFor is the pass a graph/extract call reads the member with: as the member's builds do (its
// tags, -trimpath and cgo setting, planCtx.tags and planCtx.env), so it reads the files they
// build and its listing hits the export data they compiled, with the build's GOCACHEPROG.
func (p *Pack) passFor(in protocol.ExtractParams) (pass, error) {
	root := in.Root
	p.mu.Lock()
	member := in.Member
	if member == "" {
		member = "."
	}
	var dir string
	var cfg Config
	if st := p.members[member]; st != nil {
		dir, cfg = st.dir, st.config
	}
	offline := p.offline
	graphProg := p.opts.GraphCacheProg
	p.mu.Unlock()
	if root == "" {
		return pass{}, rpc.Errorf(rpc.CodeRequestFailed, "graph/extract names no workspace root")
	}
	if dir == "" {
		dir = filepath.Join(root, filepath.FromSlash(member))
	}
	env := append(environ(in.Env), golist.GoEnv(offline)...)
	if graphProg != "" {
		// A helper that does not start fails the pass, naming it, before the go command runs: how
		// go list reports it differs by platform (on Windows a listing came back without the
		// error, and the pass answered as if the cache were there; branch ports).
		if err := cacheProgStarts(graphProg); err != nil {
			return pass{}, rpc.Errorf(rpc.CodeRequestFailed, "%v", err)
		}
		env = append(env, "GOCACHEPROG="+graphProg)
	}
	// The [go] tables come with the call (a plan need not have read the member first).
	if len(in.Tables) > 0 || len(in.RootTables) > 0 {
		c, bad, err := readConfig(in.RootTables, in.Tables)
		if err != nil {
			return pass{}, err
		}
		if bad != nil {
			return pass{}, rpc.Errorf(rpc.CodeRequestFailed, "%s", bad.Message)
		}
		cfg = c
	}
	if cfg.Cgo != nil {
		env = append(env, "CGO_ENABLED="+cgoValue(*cfg.Cgo))
	}
	var flags []string
	if cfg.Trimpath {
		flags = append(flags, "-trimpath")
	}
	return pass{member: member, root: root, dir: dir, env: env, flags: flags, cfg: cfg}, nil
}

// moveChange answers graph/extract with Moves or MoveType: the change moving a Go file to
// another directory, or a type to another package (gomove), or the refusal as an error
// diagnostic.
func (p *Pack) moveChange(ctx context.Context, in protocol.ExtractParams) (protocol.ExtractResult, error) {
	ps, err := p.passFor(in)
	if err != nil {
		return protocol.ExtractResult{}, err
	}
	ld := gomove.Loader{GoBin: p.goBinFor(ps.member), Env: ps.env, BuildFlags: ps.flags, Tags: ps.cfg.Tags, Root: ps.root, Dir: ps.dir}
	var ch *gomove.Change
	switch {
	case in.MoveType != nil:
		ch, err = gomove.MoveType(ctx, ld, in.MoveType.Symbol, in.MoveType.File, in.MoveType.To)
	case len(in.Moves) == 1:
		ch, err = gomove.MoveFile(ctx, ld, in.Moves[0].From, in.Moves[0].To)
	default:
		return protocol.ExtractResult{}, rpc.Errorf(rpc.CodeRequestFailed, "the Go pack moves one file at a time")
	}
	if msg, ok := gomove.IsRefusal(err); ok {
		return protocol.ExtractResult{Diagnostics: []protocol.Diagnostic{{Severity: protocol.SeverityError, Message: msg}}}, nil
	}
	if err != nil {
		return protocol.ExtractResult{}, rpc.Errorf(rpc.CodeRequestFailed, "%v", err)
	}
	return protocol.ExtractResult{Edits: ch.Edits, Moves: ch.Moves, Creates: ch.Creates, Deletes: ch.Deletes, Notes: ch.Notes}, nil
}

// EnvIdentity is graph/extract with Identity set: the identity of the exact facts a pass under
// in.Env reads, which is the go command's effective settings there (go env -json, resolved as a
// plan resolves them: the keyed values, where the module cache, GOPATH and the workspace file
// are) and, with cgo on, what the C compiler reads. PATH, HOME and the proxy settings reach it
// only through what they resolve to: two shells that differ in them and find the same go env -w
// file and settings share the facts. The go binary is not part of it: it is the member's bound
// toolchain, whichever environment asks.
func (p *Pack) EnvIdentity(ctx context.Context, in protocol.ExtractParams) (string, error) {
	if in.Root == "" {
		return "", rpc.Errorf(rpc.CodeRequestFailed, "graph/extract names no workspace root")
	}
	member := cmp.Or(in.Member, ".")
	p.mu.Lock()
	dir, offline := "", p.offline
	if st := p.members[member]; st != nil {
		dir = st.dir
	}
	p.mu.Unlock()
	if dir == "" {
		dir = filepath.Join(in.Root, filepath.FromSlash(member))
	}
	env := append(environ(in.Env), golist.GoEnv(offline)...)
	ge, err := p.goenvs.resolve(ctx, p.opts.Runner, p.goBinFor(member), dir, env)
	if err != nil {
		return "", rpc.Errorf(rpc.CodeRequestFailed, "%v", err)
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\n", ge.listKey)
	if ge.cgo() {
		for _, k := range cgoEnvInputs {
			if v, ok := in.Env[k]; ok {
				fmt.Fprintf(h, "%s=%s\n", k, v)
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// graphMember is the member's extractor, made anew when the go binary, the environment, the
// workspace root or the member's directory changed since the last call.
func (p *Pack) graphMember(member, goBin string, env, flags, tags []string, root, dir string) *gograph.Member {
	key := strings.Join(append(append(append([]string{goBin, root, dir}, env...), flags...), "-tags="+strings.Join(tags, ",")), "\x00")
	p.mu.Lock()
	defer p.mu.Unlock()
	if g := p.graphs[member]; g != nil && g.key == key {
		return g.m
	}
	if p.graphs == nil {
		p.graphs = map[string]*memberGraph{}
	}
	g := &memberGraph{key: key, m: &gograph.Member{GoBin: goBin, Env: env, BuildFlags: flags, Tags: slices.Clone(tags), Root: root, Dir: dir}}
	p.graphs[member] = g
	return g.m
}

// cgoValue is CGO_ENABLED's value for cgo on or off.
func cgoValue(on bool) string {
	if on {
		return "1"
	}
	return "0"
}

// memberGraph is one member's exact extractor and the inputs it was made for.
type memberGraph struct {
	key string
	m   *gograph.Member
}

// goBinFor is the go binary for a member's reads: the one its last plan builds with (the bound
// toolchain), so the exact graph pass's go list hits the export data the build compiled (a
// different go version keys every compile differently); before any plan, an install satisfying
// the member's go.mod, else the newest install found.
func (p *Pack) goBinFor(member string) string {
	p.mu.Lock()
	bin := p.planBins[member]
	st := p.members[member]
	p.mu.Unlock()
	if bin != "" {
		return bin
	}
	req := Request{}
	if st != nil && st.mod != nil {
		if r, _, err := MemberRequest(st.mod, st.config.Toolchain); err == nil {
			req = r
		}
	}
	if in := p.defaultInstall(req); in != nil {
		return goExe(in.Home)
	}
	if in := p.defaultInstall(Request{}); in != nil {
		return goExe(in.Home)
	}
	return "go"
}

func (p *Pack) defaultInstall(req Request) *protocol.Install {
	var installs []protocol.Install
	if p.opts.Installs != nil {
		installs = p.opts.Installs()
	} else {
		installs = FindInstalls(nil)
	}
	for i := range installs {
		if req.Satisfied(installs[i].Version) && !BelowFloor(installs[i].Version) {
			return &installs[i]
		}
	}
	return nil
}

func goExe(home string) string {
	name := "go"
	if runtime.GOOS == "windows" {
		name = "go.exe"
	}
	return filepath.Join(home, "bin", name)
}

// cacheProgLine is the GOCACHEPROG command line of the helper, `<exe> gocacheprog` (exe written
// as the line has it, which may start with the placeholder ${pack}; real is what that stands
// for): it keeps the go command's ActionID index in index and its blobs in jkd's CAS. Each field
// is quoted the way the go command splits the variable (cmd/internal/quoted) when it, or what it
// stands for, holds a space or a quote: a Windows user directory's jk.exe.
func cacheProgLine(exe, real, index, cas string) string {
	return quoteField(exe, real) + " " + cacheprog.Command + " -dir " + quoteField(index, "") + " -cas " + quoteField(cas, "")
}

// cacheProgStarts reports whether the program of GOCACHEPROG command line line can be found:
// its first field, as the go command splits it (spaces, single or double quotes), is a file or a
// program on PATH.
func cacheProgStarts(line string) error {
	prog := progField(line)
	if prog == "" {
		return fmt.Errorf("GOCACHEPROG %q names no program", line)
	}
	if _, err := exec.LookPath(prog); err != nil {
		return fmt.Errorf("the GOCACHEPROG helper %s does not start: %v", prog, err)
	}
	return nil
}

// progField is line's first field as the go command's quoted.Split reads it: up to the first
// space, or the text inside a leading pair of single or double quotes.
func progField(line string) string {
	line = strings.TrimLeft(line, " \t\n\r")
	if line == "" {
		return ""
	}
	if q := line[0]; q == '"' || q == '\'' {
		if end := strings.IndexByte(line[1:], q); end >= 0 {
			return line[1 : 1+end]
		}
		return ""
	}
	if i := strings.IndexAny(line, " \t\n\r"); i >= 0 {
		return line[:i]
	}
	return line
}

func quoteField(s, sub string) string {
	if !strings.ContainsAny(s+sub, " \t'\"") {
		return s
	}
	if !strings.ContainsRune(s+sub, '"') {
		return `"` + s + `"`
	}
	return "'" + s + "'"
}
