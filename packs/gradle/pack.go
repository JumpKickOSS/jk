// Package gradlepack is the Gradle harness: a pack at delegate depth, hosted in jkd, that builds
// and tests an unmodified Gradle build (a settings or build script and no jk.toml) with the
// project's own Gradle: its wrapper, else the Gradle the person has installed. The build is one
// member; one invocation of Gradle is one keyed action, its pass kept when its inputs can be
// known; Gradle's JUnit XML reports become jk's test results. Gradle's daemon, up-to-date checks
// and build cache stay Gradle's. Writing jk.toml (jk import) moves the project to JumpKick Java,
// at full depth. docs/design/native-builds.md is the design.
package gradlepack

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/packs/jvmtool"
	"jumpkick.build/jk/packsdk"
	"jumpkick.build/jk/protocol"
)

// PackName is the pack's name in descriptors and step kinds.
const PackName = "gradle"

// JDKKind is the toolchain kind Gradle runs on: the JDK kind the Java harness declares and jkd's
// toolchain service serves (discovery, the store).
const JDKKind = "jdk"

// Step kinds.
const (
	KindBuild = "gradle:build"
	KindTest  = "gradle:test"
)

// StepKinds are the kinds the pack's plans use.
var StepKinds = []protocol.StepKindDecl{
	{Kind: KindBuild, Label: "gradle build", Stage: "compile"},
	{Kind: KindTest, Label: "gradle test", Stage: "test"},
}

// ScanEnv is the variable through which a person lets a build publish the build scan its scripts
// configure: set to 1, jk starts such a build and passes no --no-scan.
const ScanEnv = "JK_GRADLE_BUILD_SCAN"

// PlanEnv is what the plan reads of the job's environment: where Gradle is (PATH, GRADLE_HOME,
// SDKMAN_DIR, the home), the person's Gradle home (GRADLE_USER_HOME, whose gradle.properties and
// init scripts are keyed), the variables Gradle's launcher reads into every build (launcherEnv) and
// those Gradle takes a project property from (projectEnv), all keyed, and the build scan opt-in.
var PlanEnv = append([]string{"PATH", "GRADLE_HOME", "SDKMAN_DIR", "HOME", "USERPROFILE", "GRADLE_USER_HOME", projectEnv + "*", ScanEnv}, launcherEnv...)

// launcherEnv are the variables gradlew and gradle hand the JVM that runs the build.
var launcherEnv = []string{"GRADLE_OPTS", "JAVA_OPTS"}

// projectEnv begins the name of a variable whose value is the project property the rest names.
const projectEnv = "ORG_GRADLE_PROJECT_"

// Options configure the pack.
type Options struct {
	// Version is the pack's version (jkd's own; the pack ships inside it).
	Version string
}

// Pack is the Gradle harness's host. It is safe for concurrent requests.
type Pack struct {
	opts Options

	mu       sync.Mutex
	platform protocol.Platform
	members  map[string]*member // by root + "\x00" + member id
}

// member is what member/read learned of a build, for plan/actions and test/collect.
type member struct {
	id, dir, label string
	build          *Build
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
		Collect: func(_ context.Context, in protocol.CollectParams) (protocol.CollectResult, error) {
			if in.Format != ReportJUnit {
				return protocol.CollectResult{}, rpc.Errorf(rpc.CodeInvalidParams, "test/collect: format %q is not the gradle pack's", in.Format)
			}
			m := p.collectMember(in)
			if m == nil {
				return protocol.CollectResult{}, rpc.Errorf(rpc.CodeInvalidParams, "test/collect: member %s of %s was not read", in.Member, in.Root)
			}
			res, err := collectResults(m, in.Reports)
			if err != nil {
				return res, packsdk.Errorf(packsdk.CodeRequestFailed, "%v", err)
			}
			return res, nil
		},
	}
}

// Descriptor is what pack/describe answers.
func (p *Pack) Descriptor() protocol.Descriptor {
	var native []protocol.NativeFile
	for _, n := range append(append([]string{}, settingsNames...), buildNames...) {
		native = append(native, protocol.NativeFile{Pattern: n, Role: "build"})
	}
	native = append(native, protocol.NativeFile{Pattern: gradleTool.Wrapper, Role: "wrapper"}, protocol.NativeFile{Pattern: gradleTool.Wrapper + gradleTool.WinExt, Role: "wrapper"})
	return protocol.Descriptor{
		Contract:    protocol.ContractVersion,
		Pack:        PackName,
		Version:     p.opts.Version,
		Depth:       protocol.DepthDelegate,
		NativeFiles: native,
		Resolution:  "none",
		PlanEnv:     PlanEnv,
		StepKinds:   StepKinds,
		Graph:       &protocol.GraphSupport{SkipDirs: []string{"build", ".gradle", ".kotlin"}},
		Methods:     []string{"test/collect"},
	}
}

// collectMember is the member whose reports test/collect hands over: the one whose build holds
// them (jkd names no root there).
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
	return p.members[memberKey(root, id)]
}

// memberRead reads the build: the settings script, its projects and their scripts.
func (p *Pack) memberRead(_ context.Context, in protocol.MemberReadParams) (protocol.MemberReadResult, error) {
	var res protocol.MemberReadResult
	b, err := readBuild(in.Dir)
	if err != nil {
		return res, rpc.Errorf(rpc.CodeRequestFailed, "%v", err)
	}
	name := b.Name
	if b.Dir != b.Root {
		name = filepath.Base(b.Dir) // one project of a larger build
	}
	label := firstNonEmpty(in.Name, name, filepath.Base(in.Dir))
	m := &member{id: in.Member, dir: in.Dir, label: label, build: b, offline: in.Offline, request: jdkRequest(b)}
	res.Name = label
	res.Version = in.Version
	res.Toolchains = []protocol.ToolchainRequest{{Kind: JDKKind, Request: m.request}}
	res.Section = mustJSON(map[string]any{"projects": len(b.Projects), "javaLevel": b.javaLevel()})
	p.mu.Lock()
	p.members[memberKey(in.Root, in.Member)] = m
	p.mu.Unlock()
	return res, nil
}

// jdkRequest is the JDK the build asks for: the version a version manager's file in its root
// names (.java-version, .sdkmanrc, .tool-versions), else the highest Java level its scripts ask
// for; at least 17 when the wrapper pins Gradle 9 or later, which runs on nothing older. A floor:
// a newer JDK serves when that one is not installed. "" when nothing says.
func jdkRequest(b *Build) string {
	if v := jvmtool.PinnedJDK(b.Root); v != "" {
		return v
	}
	level := jvmtool.Major(b.javaLevel())
	if major, _, _ := strings.Cut(wrapperVersion(b.Root), "."); atoi(major) >= 9 && level < 17 {
		level = 17
	}
	if level == 0 {
		return ""
	}
	return fmt.Sprint(level)
}

func atoi(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0
	}
	return n
}

func firstNonEmpty(xs ...string) string {
	for _, x := range xs {
		if x != "" {
			return x
		}
	}
	return ""
}

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("gradlepack: %v", err))
	}
	return b
}
