// Package mavenpack is the Maven harness: a pack at delegate depth, hosted in jkd, that builds and
// tests an unmodified Maven project (a pom.xml and no jk.toml) with the project's own Maven: its
// wrapper, else the Maven the person has installed. The reactor is one member; one invocation of
// Maven is one keyed action, its pass kept when its inputs can be known; Surefire's reports become
// jk's test results. Writing jk.toml (jk import) moves the project to JumpKick Java, at full depth.
// docs/design/native-builds.md is the design.
package mavenpack

import (
	"context"
	"io"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/packs/jvmtool"
	"jumpkick.build/jk/packsdk"
	"jumpkick.build/jk/protocol"
)

// PackName is the pack's name in descriptors and step kinds.
const PackName = "maven"

// JDKKind is the toolchain kind Maven runs on: the JDK kind the Java harness declares and jkd's
// toolchain service serves (discovery, the store).
const JDKKind = "jdk"

// Step kinds.
const (
	KindBuild = "maven:build"
	KindTest  = "maven:test"
)

// StepKinds are the kinds the pack's plans use.
var StepKinds = []protocol.StepKindDecl{
	{Kind: KindBuild, Label: "mvn package", Stage: "compile"},
	{Kind: KindTest, Label: "mvn test", Stage: "test"},
}

// PlanEnv is what the plan reads of the job's environment: where Maven is (PATH, MAVEN_HOME,
// M2_HOME, SDKMAN_DIR, the home), and the two variables Maven's own launcher reads into every
// build (MAVEN_OPTS, MAVEN_ARGS), which are keyed.
var PlanEnv = []string{"PATH", "MAVEN_HOME", "M2_HOME", "SDKMAN_DIR", "HOME", "USERPROFILE", "MAVEN_OPTS", "MAVEN_ARGS"}

// Options configure the pack.
type Options struct {
	// Version is the pack's version (jkd's own; the pack ships inside it).
	Version string
}

// Pack is the Maven harness's host. It is safe for concurrent requests.
type Pack struct {
	opts Options

	mu       sync.Mutex
	platform protocol.Platform
	members  map[string]*member // by root + "\x00" + member id
}

// member is what member/read learned of a reactor, for plan/actions and test/collect.
type member struct {
	id, dir, label string
	reactor        *Reactor
	offline        bool
	request        string // the JDK request
}

// New returns a pack host.
func New(opts Options) *Pack {
	if opts.Version == "" {
		opts.Version = "0.0.0-dev"
	}
	return &Pack{opts: opts, members: map[string]*member{}, platform: protocol.Platform{OS: runtime.GOOS, Arch: runtime.GOARCH}}
}

// Serve speaks the pack contract on rwc.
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
			p.mu.Unlock()
			return p.Descriptor(), nil
		},
		ReadMember: p.memberRead,
		Plan: func(_ context.Context, _ *packsdk.Progress, in protocol.PlanParams) (protocol.PlanResult, error) {
			return p.plan(in)
		},
		Members: reactorMembers,
		Collect: func(_ context.Context, in protocol.CollectParams) (protocol.CollectResult, error) {
			if in.Format != ReportSurefire {
				return protocol.CollectResult{}, rpc.Errorf(rpc.CodeInvalidParams, "test/collect: format %q is not the maven pack's", in.Format)
			}
			m := p.collectMember(in)
			if m == nil {
				return protocol.CollectResult{}, rpc.Errorf(rpc.CodeInvalidParams, "test/collect: member %s of %s was not read", in.Member, in.Root)
			}
			res, err := collectSurefire(m.reactor, in.Reports)
			if err != nil {
				return res, packsdk.Errorf(packsdk.CodeRequestFailed, "%v", err)
			}
			return res, nil
		},
	}
}

// Descriptor is what pack/describe answers.
func (p *Pack) Descriptor() protocol.Descriptor {
	return protocol.Descriptor{
		Contract: protocol.ContractVersion,
		Pack:     PackName,
		Version:  p.opts.Version,
		Depth:    protocol.DepthDelegate,
		NativeFiles: []protocol.NativeFile{{Pattern: "pom.xml", Role: "build"}, {Pattern: "pom.xml", Role: "workspace", Contains: "<modules>"},
			{Pattern: mavenTool.Wrapper, Role: "wrapper"}, {Pattern: mavenTool.Wrapper + mavenTool.WinExt, Role: "wrapper"}},
		Resolution: "none",
		PlanEnv:    PlanEnv,
		StepKinds:  StepKinds,
		Graph:      &protocol.GraphSupport{SkipDirs: []string{"target"}},
		Methods:    []string{"test/collect", "workspace/members"},
	}
}

// reactorMembers answers workspace/members for an aggregator POM (one with modules): the reactor
// is one member, its root, so a directory inside any of its modules (jk build in core/) builds the
// reactor that module belongs to, as Maven's own run at the root would. The nearest aggregator
// above the directory is the reactor.
func reactorMembers(_ context.Context, in protocol.WorkspaceMembersParams) (protocol.WorkspaceMembersResult, error) {
	if in.File != "pom.xml" {
		return protocol.WorkspaceMembersResult{}, rpc.Errorf(rpc.CodeInvalidParams, "workspace/members: %s is not a Maven POM", in.File)
	}
	return protocol.WorkspaceMembersResult{Members: []string{"."}}, nil
}

// collectMember is the member whose reports test/collect hands over: the one whose reactor
// holds them (jkd names no root there).
func (p *Pack) collectMember(in protocol.CollectParams) *member {
	if in.Root != "" {
		return p.member(in.Root, in.Member)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var best *member
	for _, m := range p.members {
		if m.id != in.Member || len(in.Reports) == 0 {
			continue
		}
		rel, err := filepath.Rel(m.dir, in.Reports[0])
		if err == nil && !strings.HasPrefix(rel, "..") && (best == nil || len(m.dir) > len(best.dir)) {
			best = m
		}
	}
	return best
}

func memberKey(root, id string) string { return filepath.Clean(root) + "\x00" + id }

func (p *Pack) member(root, id string) *member {
	p.mu.Lock()
	defer p.mu.Unlock()
	if m := p.members[memberKey(root, id)]; m != nil {
		return m
	}
	return nil
}

// memberRead reads the reactor: the root POM and its modules. A member with a jk.toml is never
// the maven pack's (its pom.xml is what jk import read), so its tables are not read here.
func (p *Pack) memberRead(_ context.Context, in protocol.MemberReadParams) (protocol.MemberReadResult, error) {
	var res protocol.MemberReadResult
	r, err := readReactor(in.Dir)
	if err != nil {
		return res, rpc.Errorf(rpc.CodeRequestFailed, "%v", err)
	}
	root := r.Modules[0].POM
	label := firstNonEmpty(in.Name, root.ArtifactID, filepath.Base(in.Dir))
	m := &member{id: in.Member, dir: in.Dir, label: label, reactor: r, offline: in.Offline, request: jdkRequest(in.Dir, r)}
	res.Name = label
	res.Version = firstNonEmpty(in.Version, root.Version, root.Parent.Version)
	res.Toolchains = []protocol.ToolchainRequest{{Kind: JDKKind, Request: m.request}}
	res.Section = mustJSON(map[string]any{"modules": len(r.Modules), "javaLevel": r.javaLevel()})
	p.mu.Lock()
	p.members[memberKey(in.Root, in.Member)] = m
	p.mu.Unlock()
	return res, nil
}

// jdkRequest is the JDK the reactor asks for: the version a version manager's file in its root
// names (.java-version, .sdkmanrc, .tool-versions), else the Java level its POMs compile for,
// as a major version; a floor, so a newer JDK serves when that one is not installed. "" when
// nothing says.
func jdkRequest(dir string, r *Reactor) string {
	if v := jvmtool.PinnedJDK(dir); v != "" {
		return v
	}
	return r.javaLevel()
}
