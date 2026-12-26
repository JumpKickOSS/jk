package gradlepack

import (
	"cmp"
	"maps"
	"path/filepath"
	"reflect"
	"testing"

	"jumpkick.build/jk/internal/pack/packtest"
	"jumpkick.build/jk/protocol"
)

// TestGradleKeyInputs: every kind of input the pack writes into a key has a row here, whose edit, made
// alone, must move it. A build that reads what no key holds is not kept at all: TestBuildFacts.
func TestGradleKeyInputs(t *testing.T) {
	type job struct {
		edit      map[string]string // under the build
		home      map[string]string // under the person's home
		install   map[string]string // under Gradle's
		version   string            // Gradle's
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
		{"a build script", "source files", job{edit: map[string]string{"core/build.gradle": coreScript + "\n"}}},
		{"GRADLE_OPTS", "env variable", job{env: map[string]string{"GRADLE_OPTS": "-Dx=1"}}},
		{"JAVA_OPTS", "env variable", job{env: map[string]string{"JAVA_OPTS": "-Dx=1"}}},
		{"a project property's variable", "env variable", job{env: map[string]string{"ORG_GRADLE_PROJECT_flavor": "x"}}},
		{"what is run", "key command", job{req: &protocol.BuildRequest{SkipTests: true}}},
		{"Gradle", "key gradle", job{version: "9.8.0"}},
		{"the platform", "key platform", job{platform: "arm64"}},
		{"the person's gradle.properties", "key user-gradle-properties", job{home: map[string]string{".gradle/gradle.properties": "x=1"}}},
		{"the person's init script", "key user-init", job{home: map[string]string{".gradle/init.gradle": "1"}}},
		{"the person's Kotlin init script", "key user-init-kts", job{home: map[string]string{".gradle/init.gradle.kts": "1"}}},
		{"the person's init scripts", "key user-init-d", job{home: map[string]string{".gradle/init.d/a.gradle": "1"}}},
		{"the installation's init scripts", "key gradle-init-d", job{install: map[string]string{"init.d/a.gradle": "1"}}},
		{"the JDK", "toolchain", job{toolchain: "toolchain:jdk:temurin-25.0.1"}},
	} {
		whole = t.Run(c.name, func(t *testing.T) {
			root, user, install := buildTree(t, nil), t.TempDir(), realDir(t)
			items := func(j job) packtest.Items {
				t.Helper()
				b, err := readBuild(root)
				if err != nil {
					t.Fatal(err)
				}
				env := map[string]string{"PATH": filepath.Join(install, j.version, "bin"), "HOME": user}
				maps.Copy(env, j.env)
				a, diags, _ := memberAction(&member{id: ".", dir: root, label: "greeter", build: b}, cmp.Or(j.toolchain, "toolchain:jdk:temurin-21.0.5"),
					protocol.Platform{OS: "linux", Arch: cmp.Or(j.platform, "amd64")}, "build", j.req, env)
				if a == nil {
					t.Fatalf("no action: %+v", diags)
				}
				return packtest.Keyed{Root: root, Dir: root, Env: env}.KeyItems(t, *a)
			}
			gradleHome(t, install, "9.7.1")
			before := items(job{})
			if again := items(job{}); !reflect.DeepEqual(again, before) {
				t.Fatal("the key moved with nothing changed")
			}
			write(t, root, c.job.edit)
			write(t, user, c.job.home)
			write(t, install, c.job.install)
			if v := c.job.version; v != "" {
				gradleHome(t, filepath.Join(install, v), v)
			}
			kinds.Moved(t, before, items(c.job), c.kind)
		}) && whole
	}
	if whole {
		kinds.Done(t)
	}
}
