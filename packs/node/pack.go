package nodepack

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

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
)

// StepKinds are the kinds the pack's plans use.
var StepKinds = []protocol.StepKindDecl{
	{Kind: KindInstall, Label: "install", Stage: "resolve"},
	{Kind: KindBuild, Label: "build", Stage: "compile"},
	{Kind: KindTest, Label: "test", Stage: "test"},
	{Kind: KindStage, Label: "stage", Stage: "package"},
}

// PlanEnv are the variables a front end's build bakes into what it writes (the frameworks'
// public prefixes, NODE_ENV): the plan keys the build on the ones the job's environment sets.
var PlanEnv = []string{"NODE_ENV", "VITE_*", "NEXT_PUBLIC_*", "NUXT_PUBLIC_*", "PUBLIC_*"}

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
	members  map[string]*member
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
		opts.Index = HTTPIndex{}
	}
	return &Pack{opts: opts, members: map[string]*member{}, platform: protocol.Platform{OS: runtime.GOOS, Arch: runtime.GOARCH}}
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
			p.mu.Unlock()
			return p.Descriptor(), nil
		},
		ReadMember: p.memberRead,
		Plan: func(ctx context.Context, _ *packsdk.Progress, in protocol.PlanParams) (protocol.PlanResult, error) {
			return p.plan(in)
		},
		Collect: func(_ context.Context, in protocol.CollectParams) (protocol.CollectResult, error) {
			if in.Format != ReportJUnit {
				return protocol.CollectResult{}, rpc.Errorf(rpc.CodeInvalidParams, "test/collect: format %q is not the node pack's", in.Format)
			}
			p.mu.Lock()
			label := in.Member
			if m := p.members[in.Member]; m != nil {
				label = m.label
			}
			p.mu.Unlock()
			res, err := collectJUnit(label, in.Reports)
			if err != nil {
				return res, packsdk.Errorf(packsdk.CodeRequestFailed, "%v", err)
			}
			return res, nil
		},
		Catalog: func(ctx context.Context, in protocol.CatalogParams) (protocol.CatalogResult, error) {
			if in.Kind != Kind {
				return protocol.CatalogResult{}, rpc.Errorf(rpc.CodeInvalidParams, "toolchain kind %q is not the node pack's", in.Kind)
			}
			rs, err := p.opts.Index.Releases(ctx)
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

func (p *Pack) describedPlatform() protocol.Platform {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.platform
}

// Descriptor is what pack/describe answers.
func (p *Pack) Descriptor() protocol.Descriptor {
	return protocol.Descriptor{
		Contract: protocol.ContractVersion,
		Pack:     PackName,
		Version:  p.opts.Version,
		Depth:    protocol.DepthDelegate,
		Manifest: protocol.ManifestUse{Toolchain: Kind, Keys: []string{"version", "out", "build", "test", "package-manager"}},
		NativeFiles: []protocol.NativeFile{
			{Pattern: "package.json", Role: "marker"},
			{Pattern: "package-lock.json", Role: "lock"},
			{Pattern: "npm-shrinkwrap.json", Role: "lock"},
			{Pattern: "pnpm-lock.yaml", Role: "lock"},
			{Pattern: "yarn.lock", Role: "lock"},
			{Pattern: "bun.lock", Role: "lock"},
		},
		Toolchains: []protocol.ToolchainKindDecl{KindDecl(p.describedPlatform())},
		Resolution: "none",
		PlanEnv:    PlanEnv,
		StepKinds:  StepKinds,
		Methods:    []string{"toolchain/catalog", "test/collect"},
	}
}

// memberRead reads package.json, the [node] table and the lock file. The toolchain request is
// [node] version (jkd's, which wins), else .nvmrc, .node-version or engines.node, else
// DefaultMajor.
func (p *Pack) memberRead(_ context.Context, in protocol.MemberReadParams) (protocol.MemberReadResult, error) {
	var res protocol.MemberReadResult
	pj, err := readPackageJSON(in.Dir)
	if err != nil {
		return res, rpc.Errorf(rpc.CodeRequestFailed, "%s: %v", in.Dir, err)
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
	for _, raw := range []json.RawMessage{in.RootTables, in.Tables} {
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
		cfg = merge(cfg, c)
		warn = append(warn, w...)
	}
	m := &member{id: in.Member, dir: in.Dir, pj: pj, cfg: cfg, warn: warn,
		guardTier: !guardSet || len(guardSuites) == 0 || slices.Contains(guardSuites, "default")}
	for _, w := range in.Workspace {
		if rel, err := filepath.Rel(in.Dir, w.Dir); err == nil && w.Member != in.Member && rel != "." && !strings.HasPrefix(rel, "..") {
			m.nested = append(m.nested, filepath.ToSlash(rel))
		}
	}
	m.manager = detectManager(in.Dir, pj, cfg)
	m.out = detectOutput(in.Dir, pj, cfg)
	m.label = in.Name
	if m.label == "" {
		m.label = pj.Name
	}
	if m.label == "" {
		m.label = filepath.Base(in.Dir)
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
	for _, w := range warn {
		res.Diagnostics = append(res.Diagnostics, protocol.Diagnostic{Severity: protocol.SeverityWarning, Message: w, Code: "node:unsupported", ManifestKey: PackName})
	}
	res.Section = mustJSON(map[string]any{"manager": m.manager.Name, "lock": m.manager.Lock, "framework": m.out.Framework, "out": m.out.Dir})
	p.mu.Lock()
	p.members[in.Member] = m
	p.mu.Unlock()
	return res, nil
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

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("nodepack: %v", err))
	}
	return b
}
