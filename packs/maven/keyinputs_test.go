package mavenpack

import (
	"cmp"
	"maps"
	"path/filepath"
	"reflect"
	"testing"

	"jumpkick.build/jk/internal/pack/packtest"
	"jumpkick.build/jk/protocol"
)

// TestMavenKeyInputs: every kind of input the pack writes into a key has a row here, whose edit, made
// alone, must move it. A build that reads what no key holds is not kept at all: TestReactorFacts and
// TestParentOutside.
func TestMavenKeyInputs(t *testing.T) {
	type job struct {
		edit      map[string]string // under the reactor
		home      map[string]string // under the person's home
		install   map[string]string // under Maven's
		version   string            // Maven's
		req       *protocol.BuildRequest
		env       map[string]string
		platform  string
		toolchain string
	}
	kinds := packtest.ReadKeyKinds(t, ".")
	whole := true
	for _, c := range []struct {
		name, kind string
		job        job
	}{
		{"a source", "source files", job{edit: map[string]string{"core/src/main/java/A.java": "1"}}},
		{"a POM", "source files", job{edit: map[string]string{"core/pom.xml": modulePOM("core", " ")}}},
		{"MAVEN_OPTS", "env variable", job{env: map[string]string{"MAVEN_OPTS": "-Dx=1"}}},
		{"MAVEN_ARGS", "env variable", job{env: map[string]string{"MAVEN_ARGS": "-Pfast"}}},
		{"what is run", "key command", job{req: &protocol.BuildRequest{SkipTests: true}}},
		{"Maven", "key maven", job{version: "3.9.16"}},
		{"the platform", "key platform", job{platform: "arm64"}},
		{"the person's settings", "key user-settings", job{home: map[string]string{".m2/settings.xml": "<settings/>"}}},
		{"the person's toolchains", "key user-toolchains", job{home: map[string]string{".m2/toolchains.xml": "<toolchains/>"}}},
		{"the installation's settings", "key global-settings", job{install: map[string]string{"conf/settings.xml": "<settings/>"}}},
		{"the JDK", "toolchain", job{toolchain: "toolchain:jdk:temurin-25.0.1"}},
	} {
		whole = t.Run(c.name, func(t *testing.T) {
			root, user, install := reactorTree(t, ""), t.TempDir(), t.TempDir()
			items := func(j job) packtest.Items {
				t.Helper()
				r, err := readReactor(root)
				if err != nil {
					t.Fatal(err)
				}
				env := map[string]string{"PATH": filepath.Join(install, j.version, "bin"), "HOME": user}
				maps.Copy(env, j.env)
				a, diags, _ := memberAction(&member{id: ".", dir: root, label: "reactor", reactor: r}, cmp.Or(j.toolchain, "toolchain:jdk:temurin-21.0.5"),
					protocol.Platform{OS: "linux", Arch: cmp.Or(j.platform, "amd64")}, "build", j.req, env)
				if a == nil {
					t.Fatalf("no action: %+v", diags)
				}
				return packtest.Keyed{Root: root, Dir: root, Env: env}.KeyItems(t, *a)
			}
			mavenHome(t, install, "3.9.15")
			before := items(job{})
			if again := items(job{}); !reflect.DeepEqual(again, before) {
				t.Fatal("the key moved with nothing changed")
			}
			write(t, root, c.job.edit)
			write(t, user, c.job.home)
			write(t, install, c.job.install)
			if v := c.job.version; v != "" {
				mavenHome(t, filepath.Join(install, v), v)
			}
			kinds.Moved(t, before, items(c.job), c.kind)
		}) && whole
	}
	if whole {
		kinds.Done(t)
	}
}
