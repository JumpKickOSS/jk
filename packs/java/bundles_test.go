package javapack_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/protocol"
)

// TestJavaNativeReachability: jk native's image takes GraalVM's reachability metadata for the
// runtime packages, as jk's PlannerNative did: the lock pins the metadata repository release, the
// matched directories reach native-image by -H:ConfigurationFileDirectories ahead of [native]
// args. Offline, without the pin, the plan says it builds without them and fetches nothing. The
// network half (JK_PACK_JAVA_NETWORK=1) pins and fetches the release from Maven Central;
// native-image itself is not run (TestJavaNativeImage in e2e does, opt-in).
func TestJavaNativeReachability(t *testing.T) {
	f := setup(t)
	dir := fixture(t)
	toml := fixtureToml + `
[java.application]
main = "com.example.Greeter"

[java.native]
args = ["--no-fallback"]
`
	// commons-lang3 is in the metadata repository.
	network := os.Getenv("JK_PACK_JAVA_NETWORK") == "1"
	write(t, filepath.Join(dir, "jk.toml"), toml)
	b := newBuilder(t, f, dir)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	// The caller's shell names the GraalVM; a member's own JDK with a native-image would be asked first.
	for _, name := range []string{"native-image", "native-image.cmd", "native-image.exe"} {
		if _, err := os.Stat(filepath.Join(f.home, "bin", name)); err == nil {
			t.Skipf("the JDK the tests run on is a GraalVM itself (%s)", f.home)
		}
	}
	// The caller's shell names the GraalVM; the member's own JDK has no native-image.
	graal, launcher := standInGraalVM(t, "25.0.1")
	plan, err := b.m.Plan(ctx, pack.PlanRequest{
		Verb: "native", Members: []pack.Member{b.member}, ResolveMode: protocol.ResolveLock,
		Env: map[string]string{"GRAALVM_HOME": graal, "PATH": ""},
	})
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	var spec string
	for _, a := range plan.Actions {
		if strings.HasSuffix(a.ID, "java:native") && a.Run.Worker != nil {
			spec = string(a.Run.Worker.Spec)
		}
	}
	if spec == "" {
		t.Fatalf("no java:native action planned")
	}
	if name, _ := json.Marshal(launcher); !strings.Contains(spec, string(name)) {
		t.Errorf("the image is not linked by the caller's GRAALVM_HOME (%s): %s", launcher, spec)
	}
	if !strings.Contains(spec, "--no-fallback") {
		t.Errorf("the image's args lost [native] args: %s", spec)
	}
	said := ""
	for _, dg := range plan.Diagnostics {
		if dg.Code == "java:native-metadata" {
			said += dg.Message
		}
	}
	if !network {
		if !strings.Contains(said, "without reachability metadata") {
			t.Errorf("offline: want a java:native-metadata warning, got %q (spec %s)", said, spec)
		}
		return
	}
	if !strings.Contains(spec, "-H:ConfigurationFileDirectories=") || !strings.Contains(spec, "commons-lang3") {
		t.Errorf("the image's args carry no reachability metadata for commons-lang3: %s (said %q)", spec, said)
	}
	if strings.Index(spec, "ConfigurationFileDirectories") > strings.Index(spec, "--no-fallback") {
		t.Errorf("[native] args must come after the metadata flag, so the user's win: %s", spec)
	}
}

// standInGraalVM is GraalVM Community's home as far as a plan reads it, and its launcher.
func standInGraalVM(t *testing.T, version string) (home, launcher string) {
	t.Helper()
	home = t.TempDir()
	launcher = filepath.Join(home, "bin", "native-image")
	if runtime.GOOS == "windows" {
		launcher += ".cmd"
	}
	write(t, launcher, "#!/bin/sh\n")
	write(t, filepath.Join(home, "release"), "IMPLEMENTOR=\"GraalVM Community\"\nJAVA_VERSION=\""+version+"\"\nJAVA_RUNTIME_VERSION=\""+version+"+9\"\n")
	if err := os.Chmod(launcher, 0o755); err != nil {
		t.Fatal(err)
	}
	return home, launcher
}

// alsoBinds binds what next does, and the GraalVM at home for the role a plan asked for.
type alsoBinds struct {
	next pack.ToolchainBinder
	home string
}

func (b alsoBinds) Bind(ctx context.Context, h *pack.Host, member string, reqs []protocol.ToolchainRequest) ([]protocol.BoundToolchain, error) {
	out, err := b.next.Bind(ctx, h, member, reqs)
	return append(out, protocol.BoundToolchain{Member: member, Toolchain: "toolchain:jdk:graalvm-ce-25.0.1", Home: b.home, Role: "native"}), err
}

// TestJavaNativeGraalVM: jk native asks jkd for the GraalVM the project's graal table names when
// nothing at hand has native-image, and links with the one bound. Only the image is keyed on it:
// every other action of the member is the same one whichever GraalVM links, so what is compiled,
// tested and cached stays when it changes, and jk build asks for none.
func TestJavaNativeGraalVM(t *testing.T) {
	f := setup(t)
	dir := fixture(t)
	write(t, filepath.Join(dir, "jk.toml"), fixtureToml+"\n[java.application]\nmain = \"com.example.Greeter\"\n\n"+
		"[java.native]\ngraal = { vendor = \"graalvm-ce\", version = \"25\", required = true }\n")
	b := newBuilder(t, f, dir)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	plan := func(verb string, bind pack.ToolchainBinder) (*pack.Plan, error) {
		return b.m.Plan(ctx, pack.PlanRequest{Verb: verb, Members: []pack.Member{b.member}, ResolveMode: protocol.ResolveLock,
			Env: map[string]string{"GRAALVM_HOME": "", "PATH": ""}, Bind: bind})
	}
	built, err := plan("build", nil)
	if err != nil || len(built.Needs) != 0 {
		t.Fatalf("jk build: %v; it asks for %+v", err, built)
	}
	_, err = plan("native", nil)
	var pe *pack.PlanError
	if !errors.As(err, &pe) || pe.Planned == nil {
		t.Fatalf("jk native without a GraalVM: %v", err)
	}
	if !strings.Contains(err.Error(), "jk toolchain install jdk \"=graalvm-ce-25\"") {
		t.Errorf("the error does not say how to install the one named: %v", err)
	}
	want := protocol.ToolchainRequest{Kind: "jdk", Role: "native", Request: "=graalvm-ce-25", Level: "25", Features: []string{"native-image"}}
	if n := pe.Planned.Needs; len(n) != 1 || n[0].Member != b.member.ID || n[0].Request.Request != want.Request || n[0].Request.Role != want.Role || !slices.Equal(n[0].Request.Features, want.Features) {
		t.Fatalf("jk native asks for %+v, want %+v", n, want)
	}
	actions := func(home string) map[string]string {
		p, err := plan("native", alsoBinds{next: boundTo{"toolchain:jdk:own-25", f.home}, home: home})
		if err != nil {
			t.Fatalf("jk native with a GraalVM bound: %v", err)
		}
		out := map[string]string{}
		for id, a := range p.Actions {
			j, err := json.Marshal(a.Action)
			if err != nil {
				t.Fatal(err)
			}
			out[id] = string(j)
		}
		return out
	}
	one, launcher := standInGraalVM(t, "25.0.1")
	two, _ := standInGraalVM(t, "25.0.2")
	before, after := actions(one), actions(two)
	if name, _ := json.Marshal(launcher); !strings.Contains(before["app:java:native"], string(name)) {
		t.Errorf("the image is not linked by the GraalVM bound: %s", before["app:java:native"])
	}
	if len(before) < 3 || len(before) != len(after) {
		t.Errorf("the plans have %d and %d actions", len(before), len(after))
	}
	for id, a := range before {
		if moved := a != after[id]; moved != (id == "app:java:native") {
			t.Errorf("another GraalVM: %s changes: %v", id, moved)
		}
	}
}
