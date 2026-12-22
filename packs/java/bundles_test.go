package javapack_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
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
	// The caller's shell names the GraalVM; the member's own JDK has no native-image.
	graal := t.TempDir()
	launcher := filepath.Join(graal, "bin", "native-image")
	if runtime.GOOS == "windows" {
		launcher += ".cmd"
	}
	write(t, launcher, "#!/bin/sh\n")
	write(t, filepath.Join(graal, "release"), "JAVA_VERSION=\"25\"\n")
	if err := os.Chmod(launcher, 0o755); err != nil {
		t.Fatal(err)
	}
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
