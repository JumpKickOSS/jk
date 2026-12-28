package nodepack

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/netproxy"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/packsdk"
	"jumpkick.build/jk/protocol"
)

// PackName is the pack's name in descriptors, manifests ([node]) and step kinds.
const PackName = "node"

// Step kinds.
const (
	KindInstall = "node:install"
	KindBuild   = "node:build"
	KindTest    = "node:test"
	KindStage   = "node:stage"
	KindCheck   = "node:check"
	KindImage   = "node:image"
)

// StepKinds are the kinds the pack's plans use.
var StepKinds = []protocol.StepKindDecl{
	{Kind: KindInstall, Label: "install", Stage: "resolve"},
	{Kind: KindBuild, Label: "build", Stage: "compile"},
	{Kind: KindCheck, Label: "type-check", Stage: "check"},
	{Kind: KindTest, Label: "test", Stage: "test"},
	{Kind: KindStage, Label: "stage", Stage: "package"},
	{Kind: KindImage, Label: "image", Stage: "package"},
}

// BakedEnv are the variables a front end's build bakes into what it writes (the frameworks'
// public prefixes, NODE_ENV): the plan keys the build on the ones the job's environment sets.
var BakedEnv = []string{"NODE_ENV", "VITE_*", "NEXT_PUBLIC_*", "NUXT_PUBLIC_*", "PUBLIC_*"}

// toolEnv are the variables the plan reads to find the package manager the person's shell runs
// and the person's own settings files.
var toolEnv = []string{"PATH", "HOME", "USERPROFILE", "XDG_CONFIG_HOME", "LOCALAPPDATA", "PNPM_HOME", "BUN_INSTALL"}

// installEnv are the variables a package manager's install reads as settings (installReads keys
// the ones that change what it writes).
var installEnv = []string{"npm_config_*", "pnpm_config_*", "yarn_*", "bun_config_*", bunGlobalStore}

// nodeOptions are Node's own options for every Node process of the job: what the pack adds for
// node --test goes after the ones the job's environment sets.
const nodeOptions = "NODE_OPTIONS"

// ciEnv says that a continuous-integration machine runs the job: test runners write no new snapshot
// there, and start no watch mode.
const ciEnv = "CI"

// PlanEnv is what plan/actions receives of the job's environment: BakedEnv, toolEnv, installEnv,
// nodeOptions and ciEnv.
var PlanEnv = slices.Concat(BakedEnv, toolEnv, installEnv, []string{nodeOptions, ciEnv})

// baked reports whether the variable is one of BakedEnv.
func baked(name string) bool {
	for _, p := range BakedEnv {
		if p == name || (strings.HasSuffix(p, "*") && strings.HasPrefix(name, strings.TrimSuffix(p, "*"))) {
			return true
		}
	}
	return false
}

// Options configure the pack.
type Options struct {
	// Version is the pack's version (jkd's own; the pack ships inside it).
	Version string
	// Index supplies Node.js releases for toolchain/catalog; nil reads nodejs.org.
	Index ReleaseIndex
}

// Pack is the Node pack's host: package.json and its lock file stay the truth; jk runs the
// package manager's install, the build script and the test script as keyed actions. It is safe
// for concurrent requests.
type Pack struct {
	opts Options

	mu       sync.Mutex
	platform protocol.Platform
	offline  bool
	cacheDir string // the pack's own directory under jkd's caches; "" when none
	members  packsdk.Members[*member]
	// pending are the source snapshots of test actions planned and not yet collected, by root
	// and action id: a run that passes records its snapshot as the member's last pass.
	pending  map[string]*pendingPass
	names    map[string]roundNames // by root, those of the last round of reads (packageNames)
	versions versionCache
	// tsHost is the TypeScript host's program, written under cacheDir at describe ("" with no
	// cache directory: type-checks then run as their scripts).
	tsHost string
	// tsHostErr is why it could not be written, said on the plan of a check it would answer.
	tsHostErr error
	// budget is what the daemon's workers may use (pack/describe): it sizes the host's ceiling.
	budget int64
}

// roundNames are a workspace's members by package name, as one round of member/read found them.
type roundNames struct {
	round string
	ids   map[string]protocol.WorkspaceMember
}

// member is what member/read learned of a member, for plan/actions.
type member struct {
	id, dir string
	label   string
	pj      *PackageJSON
	cfg     Config
	manager Manager
	out     Output
	warn    []string
	nested  []string // member-relative directories of other members inside this one
	// whole are, on a workspace's root as its test script sees it (wholeTree), the exclude patterns
	// of the workspace as one source tree.
	whole []string
	// installer is the member whose install the member's packages come from: its own id, or the
	// workspace root's (npm, Yarn and Bun workspaces, pnpm's) that holds the lock file.
	installer string
	// installs are the member-relative directories of the packages an install root installs
	// besides its own (their package.json files are the install's inputs).
	installs []string
	// uses are the workspace members the package's dependencies name: their builds come first,
	// and their outputs are the build's and the tests' inputs.
	uses []string
	// root: the member is the install root of other members. Its own build script, which builds
	// those members, is not run unless [node] names it, nor is a test script that only runs theirs
	// (runsTests).
	root bool
	// guardTier: jk test -g runs this member's tests, which are the default tier's: the workspace
	// root's [test] guard-suites (else the member's own) names "default", or names nothing.
	guardTier bool
}

// New returns a pack host.
func New(opts Options) *Pack {
	if opts.Version == "" {
		opts.Version = "0.0.0-dev"
	}
	if opts.Index == nil {
		opts.Index = HTTPIndex{Client: &http.Client{Transport: netproxy.Transport(), Timeout: 30 * time.Second}}
	}
	return &Pack{opts: opts, names: map[string]roundNames{}, pending: map[string]*pendingPass{}, platform: protocol.Platform{OS: runtime.GOOS, Arch: runtime.GOARCH}}
}

// Serve speaks the pack contract on rwc (the daemon's in-process host registration).
func (p *Pack) Serve(ctx context.Context, rwc io.ReadWriteCloser) error {
	return packsdk.ServeHost(ctx, rwc, p.Host())
}

// Host is the pack's handlers, for packsdk.
func (p *Pack) Host() packsdk.Host {
	return packsdk.Host{
		Describe: func(_ context.Context, in protocol.DescribeParams) (protocol.Descriptor, error) {
			p.mu.Lock()
			if in.Platform.OS != "" {
				p.platform = in.Platform
			}
			p.offline = in.Offline
			p.budget = in.MemoryBudgetBytes
			if in.Cache != nil {
				p.cacheDir = in.Cache.Dir
				p.tsHost, p.tsHostErr = "", nil
				if path, err := writeTSHost(p.cacheDir); err == nil {
					p.tsHost = path
				} else {
					p.tsHostErr = err
				}
			}
			p.mu.Unlock()
			return p.Descriptor(), nil
		},
		ReadMember: p.memberRead,
		Members:    workspaceMembers,
		Plan: func(ctx context.Context, _ *packsdk.Progress, in protocol.PlanParams) (protocol.PlanResult, error) {
			return p.plan(in)
		},
		Collect: p.collect,
		Catalog: func(ctx context.Context, in protocol.CatalogParams) (protocol.CatalogResult, error) {
			if in.Kind != Kind {
				return protocol.CatalogResult{}, rpc.Errorf(rpc.CodeInvalidParams, "toolchain kind %q is not the node pack's", in.Kind)
			}
			rs, err := p.opts.Index.Releases(netproxy.With(ctx, netproxy.Of(in.Proxies)))
			if err != nil {
				return protocol.CatalogResult{}, packsdk.Errorf(packsdk.CodeRequestFailed, "Node.js releases: %v", err)
			}
			plat := in.Platform
			if plat.OS == "" {
				plat = p.describedPlatform()
			}
			return protocol.CatalogResult{Entries: Catalog(rs, plat)}, nil
		},
	}
}

// ownDir is the pack's own directory under jkd's caches, "" when it has none.
func (p *Pack) ownDir() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cacheDir
}

func (p *Pack) describedPlatform() protocol.Platform {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.platform
}

// Descriptor is what pack/describe answers.
func (p *Pack) Descriptor() protocol.Descriptor {
	var workers []protocol.WorkerLaunch
	if host, budget := p.tsHostLaunchState(); host != "" {
		workers = append(workers, tsHostLaunch(p.describedPlatform(), host, budget))
	}
	return protocol.Descriptor{
		Contract: protocol.ContractVersion,
		Pack:     PackName,
		Version:  p.opts.Version,
		Depth:    protocol.DepthDelegate,
		Manifest: protocol.ManifestUse{Toolchain: Kind, Keys: []string{"version", "out", "build", "test", "package-manager"}},
		NativeFiles: []protocol.NativeFile{
			{Pattern: "package.json", Role: "marker"},
			{Pattern: "package.json", Role: "workspace", Contains: `"workspaces"`},
			{Pattern: fileWorkspacePnpm, Role: "workspace"},
			{Pattern: "package-lock.json", Role: "lock"},
			{Pattern: "npm-shrinkwrap.json", Role: "lock"},
			{Pattern: "pnpm-lock.yaml", Role: "lock"},
			{Pattern: "yarn.lock", Role: "lock"},
			{Pattern: "bun.lock", Role: "lock"},
			{Pattern: "bun.lockb", Role: "lock"},
		},
		Toolchains: []protocol.ToolchainKindDecl{KindDecl(p.describedPlatform())},
		Resolution: "none",
		PlanEnv:    PlanEnv,
		StepKinds:  StepKinds,
		Methods:    []string{"toolchain/catalog", "test/collect", "workspace/members"},
		Workers:    workers,
		Graph:      tsGraph,
	}
}

func (p *Pack) tsHostLaunchState() (string, int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.tsHost, p.budget
}

// tsHostState is the host's program and why it is missing.
func (p *Pack) tsHostState() (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.tsHost, p.tsHostErr
}

// memberRead reads package.json, the [node] table and the lock file. The toolchain request is
// [node] version (jkd's, which wins), else .nvmrc, .node-version or engines.node, else
// DefaultMajor.
func (p *Pack) memberRead(_ context.Context, in protocol.MemberReadParams) (protocol.MemberReadResult, error) {
	var res protocol.MemberReadResult
	pj, err := readPackageJSON(in.Dir)
	if err != nil {
		res.Diagnostics = append(res.Diagnostics, packageJSONProblem(in.Dir, err))
		return res, nil
	}
	var cfg Config
	var warn []string
	var guardSuites []string // the last [test] guard-suites read, the root's ahead of the member's
	guardSet := false
	for _, raw := range []json.RawMessage{in.Tables, in.RootTables} {
		if len(raw) == 0 {
			continue
		}
		var tables map[string]json.RawMessage
		if err := json.Unmarshal(raw, &tables); err != nil {
			return res, rpc.Errorf(rpc.CodeInvalidParams, "tables: %v", err)
		}
		var test struct {
			GuardSuites *[]string `json:"guard-suites"`
		}
		if t := tables["test"]; len(t) > 0 && json.Unmarshal(t, &test) == nil && test.GuardSuites != nil {
			guardSuites, guardSet = *test.GuardSuites, true
		}
	}
	for i, raw := range []json.RawMessage{in.RootTables, in.Tables} {
		if len(raw) == 0 {
			continue
		}
		var tables map[string]json.RawMessage
		if err := json.Unmarshal(raw, &tables); err != nil {
			return res, rpc.Errorf(rpc.CodeInvalidParams, "tables: %v", err)
		}
		c, w, err := parseConfig(tables[PackName])
		if err != nil {
			res.Diagnostics = append(res.Diagnostics, protocol.Diagnostic{Severity: protocol.SeverityError, Message: err.Error(), Code: "node:config", ManifestKey: PackName})
			continue
		}
		if i == 0 && rootIsPackage(in) {
			c.Build, c.Test, c.Out = "", "", ""
		}
		cfg = merge(cfg, c)
		warn = append(warn, w...)
	}
	m := &member{id: in.Member, dir: in.Dir, pj: pj, cfg: cfg, warn: warn,
		guardTier: !guardSet || len(guardSuites) == 0 || slices.Contains(guardSuites, "default")}
	for _, w := range in.Workspace {
		if rel, ok := osfile.Below(in.Dir, w.Dir); ok && w.Member != in.Member && rel != "." {
			m.nested = append(m.nested, filepath.ToSlash(rel))
		}
	}
	m.out = detectOutput(in.Dir, pj, cfg)
	m.label = in.Name
	if m.label == "" {
		m.label = pj.Name
	}
	if m.label == "" {
		m.label = filepath.Base(in.Dir)
	}
	deps, wsDiag := p.placeInWorkspace(m, in)
	if wsDiag != nil {
		res.Diagnostics = append(res.Diagnostics, *wsDiag)
	}
	res.DependsOn = deps
	m.root = len(m.installs) > 0
	m.manager = detectManager(in.Dir, pj, cfg)
	if m.installer != m.id {
		// The install root's manager: its lock file and packageManager decide.
		for _, w := range in.Workspace {
			if w.Member == m.installer {
				if rpj, err := readPackageJSON(w.Dir); err == nil {
					m.manager = detectManager(w.Dir, rpj, cfg)
				}
			}
		}
	}
	req := requestString(cfg.Version)
	if req == "" {
		req, _ = versionRequest(in.Dir, pj)
	}
	res.Name = m.label
	res.Version = in.Version
	if res.Version == "" {
		res.Version = pj.Version
	}
	res.Toolchains = []protocol.ToolchainRequest{{Kind: Kind, Request: req}}
	if m.builds(want{build: true}) {
		res.Builds = []protocol.BuiltDir{{Dir: m.out.Dir, By: fmt.Sprintf("the %q script of package.json", m.buildScript())}}
	}
	for _, w := range warn {
		res.Diagnostics = append(res.Diagnostics, protocol.Diagnostic{Severity: protocol.SeverityWarning, Message: w, Code: "node:unsupported", ManifestKey: PackName})
	}
	res.Section = packsdk.MustJSON(map[string]any{"manager": m.manager.Name, "lock": m.manager.Lock, "framework": m.out.Framework, "out": m.out.Dir, "installer": m.installer})
	p.members.Put(in.Root, in.Member, in.Dir, m)
	return res, nil
}

// rootIsPackage reports whether the workspace's root is a package of its own beside the member read: the
// build, test and out of the root's [node] are then that package's, not the member's.
func rootIsPackage(in protocol.MemberReadParams) bool {
	return osfile.IsFile(filepath.Join(in.Root, filePackageJSON)) && slices.ContainsFunc(in.Workspace, func(w protocol.WorkspaceMember) bool {
		return w.Member != in.Member && filepath.Clean(w.Dir) == filepath.Clean(in.Root)
	})
}

// merge lays the member's [node] keys over the root's.
func merge(base, over Config) Config {
	if over.Version != nil {
		base.Version = over.Version
	}
	if over.Out != "" {
		base.Out = over.Out
	}
	if over.Build != "" {
		base.Build = over.Build
	}
	if over.Test != "" {
		base.Test = over.Test
	}
	if over.PackageManager != "" {
		base.PackageManager = over.PackageManager
	}
	return base
}
