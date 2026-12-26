package e2e

import (
	"archive/tar"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// runsJar runs the image's entrypoint in its own directory with java in place of the image's, and
// returns what it prints.
func runsJar(t *testing.T, img builtImage, java string, args ...string) string {
	t.Helper()
	if len(img.Config.Entrypoint) == 0 || img.Config.Entrypoint[0] != "java" {
		t.Fatalf("the image's entrypoint is %v", img.Config.Entrypoint)
	}
	// Every file of an image's layers is of one second past the epoch.
	at := time.Unix(1, 0)
	for _, f := range img.files {
		if !strings.HasPrefix(f, "app/") {
			continue // the base's
		}
		if err := os.Chtimes(filepath.Join(img.dir, filepath.FromSlash(f)), at, at); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(java, append(slices.Clone(img.Config.Entrypoint[1:]), args...)...)
	cmd.Dir = filepath.Join(img.dir, filepath.FromSlash(img.Config.WorkingDir))
	b, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %v\n%s", cmd.Args, err, b)
	}
	return strings.TrimSpace(string(b))
}

// attached are the documents an image's registry lists for it, by artifact type.
func (r *ociRegistry) attached(t *testing.T, name, digest string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	list, ok := r.manifest(name, strings.Replace(digest, ":", "-", 1))
	if !ok {
		return out
	}
	var index struct {
		Manifests []struct{ Digest, ArtifactType string }
	}
	if err := json.Unmarshal(list.body, &index); err != nil {
		t.Fatal(err)
	}
	for _, d := range index.Manifests {
		m, _ := r.manifest(name, d.Digest)
		var artifact struct {
			Subject struct{ Digest string }
			Layers  []struct{ Digest string }
		}
		if err := json.Unmarshal(m.body, &artifact); err != nil || artifact.Subject.Digest != digest {
			t.Fatalf("%s: %v %s", d.ArtifactType, err, m.body)
		}
		r.mu.Lock()
		out[d.ArtifactType] = r.blobs[artifact.Layers[0].Digest]
		r.mu.Unlock()
	}
	return out
}

// layersOf are the digests of a manifest's layers.
func layersOf(t *testing.T, manifest []byte) (out []string) {
	t.Helper()
	var m struct{ Layers []struct{ Digest string } }
	if err := json.Unmarshal(manifest, &m); err != nil {
		t.Fatal(err)
	}
	for _, l := range m.Layers {
		out = append(out, l.Digest)
	}
	return out
}

// TestJavaImage is jk image of a program with a dependency, over a base from a registry on this
// machine: written to an archive (its jar started from the image's own files) and pushed with the
// documents that say what it holds and how it was built.
func TestJavaImage(t *testing.T) {
	e := javaEnv(t)
	reg := newOCIRegistry(t)
	reg.seedBase(t, "e2e/base", "25-jre")
	dir := bundleApp(t, `
[image]
base = "`+reg.host()+`/e2e/base:{java-major-version}-jre"
`)
	archive := filepath.Join(t.TempDir(), "hello.tar")
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "image", "--tarball", archive)
	if r.code != 0 {
		t.Fatalf("jk image --tarball: %s", r)
	}
	img := unpack(t, archive)
	if want := []string{"etc/base-image", "app/libs/commons-lang3-3.21.0.jar", "app/hello.jar"}; !slices.Equal(img.files, want) {
		t.Errorf("the image holds %v, want %v", img.files, want)
	}
	if got := runsJar(t, img, filepath.Join(jdkHome(), "bin", exe("java")), "jo"); got != "hello Jo" {
		t.Errorf("the image says %q", got)
	}

	r = e.jk(dir, "-O", "jsonl", "image", "--registry", reg.host())
	if r.code != 0 {
		t.Fatalf("jk image --registry: %s", r)
	}
	// Tagged with the version the build ships: the next release's snapshot outside git.
	m, ok := reg.manifest("hello", "1.2.0-SNAPSHOT")
	if !ok || !strings.Contains(string(m.body), "layers") {
		t.Fatalf("the registry holds no hello:1.2.0-SNAPSHOT manifest after the push (%v)", ok)
	}
	docs := reg.attached(t, "hello", sha(m.body))
	if sbom := string(docs["application/vnd.cyclonedx+json"]); !strings.Contains(sbom, "pkg:maven/org.apache.commons/commons-lang3@3.21.0") {
		t.Errorf("the bill of materials attached: %s", sbom)
	}
	if how := string(docs["application/vnd.in-toto+json"]); !strings.Contains(how, "pkg:maven/org.apache.commons/commons-lang3@3.21.0") ||
		!strings.Contains(how, "pkg:docker/"+reg.host()+"/e2e/base") || !strings.Contains(how, strings.TrimPrefix(sha(m.body), "sha256:")) {
		t.Errorf("the statement of how it was built: %s", how)
	}

	// An edit of one class sends one layer: the program's.
	main := filepath.Join(dir, "src/main/java/hello/Main.java")
	src, _ := os.ReadFile(main)
	writeFile(t, main, strings.Replace(string(src), "\"hello \"", "\"bye \"", 1))
	if r = e.jk(dir, "image", "--registry", reg.host(), "--tag", "edited"); r.code != 0 {
		t.Fatalf("jk image after an edit: %s", r)
	}
	edited, _ := reg.manifest("hello", "edited")
	was, is := layersOf(t, m.body), layersOf(t, edited.body)
	if len(was) != 3 || len(is) != 3 || was[0] != is[0] || was[1] != is[1] || was[2] == is[2] {
		t.Errorf("the layers were %v and after an edit of a class are %v", was, is)
	}

	// The image is there; an answer to its documents that cannot be read is a warning, no failure.
	reg.html = "/manifests/sha256-"
	if r = e.jk(dir, "image", "--registry", reg.host(), "--tag", "again"); r.code != 0 || !strings.Contains(r.String(), "is pushed, without the documents") {
		t.Errorf("a push whose documents met a page of HTML: %s", r)
	}
	if _, ok := reg.manifest("hello", "again"); !ok {
		t.Error("the image itself was not pushed")
	}
	reg.html = ""
	toml, _ := os.ReadFile(filepath.Join(dir, "jk.toml"))
	writeFile(t, filepath.Join(dir, "jk.toml"), string(toml)+"referrers = false\nlabels = { x = \"y\" }\n")
	if r = e.jk(dir, "image", "--registry", reg.host(), "--tag", "bare"); r.code != 0 {
		t.Fatalf("jk image without documents: %s", r)
	}
	if m, _ = reg.manifest("hello", "bare"); len(reg.attached(t, "hello", sha(m.body))) != 0 {
		t.Error("[image] referrers = false attached documents")
	}

	r = e.jk(dir, "image", "--registry", reg.host(), "--sigstore")
	if r.code == 0 || !strings.Contains(r.stdout+r.stderr, "jk does not sign images yet") {
		t.Errorf("a signed push: want a refusal, got %s", r)
	}
}

// TestJavaImageAotCache is [java.image] aot-cache: the cache is trained with the base's own JVM and
// the image's program starts with it. The base is a runtime jlink makes of the test's JDK.
func TestJavaImageAotCache(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("the base's JVM runs on linux/amd64")
	}
	e := javaEnv(t)
	jre := filepath.Join(t.TempDir(), "jre")
	if b, err := exec.Command(filepath.Join(jdkHome(), "bin", "jlink"), "--add-modules", "java.base", "--output", jre).CombinedOutput(); err != nil {
		t.Fatalf("jlink: %v %s", err, b)
	}
	reg := newOCIRegistry(t)
	reg.seedImage(t, "e2e/jre", "25", func(tw *tar.Writer) error {
		return filepath.WalkDir(jre, func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			rel, _ := filepath.Rel(jre, p)
			fi, err := d.Info()
			if err != nil {
				return err
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			if err := tw.WriteHeader(&tar.Header{Name: "opt/jre/" + rel, Mode: int64(fi.Mode().Perm()), Size: fi.Size(), Typeflag: tar.TypeReg, ModTime: time.Unix(1_700_000_000, 0)}); err != nil {
				return err
			}
			_, err = tw.Write(b)
			return err
		})
	})
	dir := bundleApp(t, `
[image]
base = "`+reg.host()+`/e2e/jre:25"
env = { JAVA_OPTS = "-Xmx64m -XX:+UseSerialGC" }

[java.image]
aot-cache = true
training-env = { TRAINING = "1" }
`)
	archive := filepath.Join(t.TempDir(), "hello.tar")
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "image", "--tarball", archive)
	if r.code != 0 {
		t.Fatalf("jk image: %s", r)
	}
	img := unpack(t, archive)
	if !slices.Contains(img.files, "app/app.aot") || slices.Contains(img.Config.Env, "TRAINING=1") {
		t.Fatalf("the image: %v %v", img.files, img.Config)
	}
	java := filepath.Join(img.dir, "opt/jre/bin/java")
	// The JVM refuses to start with a cache it cannot take.
	img.Config.Entrypoint = slices.Insert(img.Config.Entrypoint, 1, "-XX:AOTMode=on")
	if err := os.Chtimes(filepath.Join(img.dir, "opt/jre/lib/modules"), time.Unix(1_700_000_000, 0), time.Unix(1_700_000_000, 0)); err != nil {
		t.Fatal(err)
	}
	if got := runsJar(t, img, java, "jo"); got != "hello Jo" {
		t.Errorf("with the cache the image says %q", got)
	}

	// Nothing changed: nothing is trained again.
	if r = e.jk(dir, "-O", "jsonl", "image", "--tarball", archive); r.code != 0 {
		t.Fatalf("jk image again: %s", r)
	}
	if st := stepStatuses(t, r.stdout)[". hello:java:image-aot"]; st == "succeeded" || st == "" {
		t.Errorf("the cache's step the second time: %q", st)
	}

	// Two platforms have no one cache: said, and built without.
	toml, _ := os.ReadFile(filepath.Join(dir, "jk.toml"))
	writeFile(t, filepath.Join(dir, "jk.toml"), strings.Replace(string(toml), "\nenv = {", "\nplatforms = [\"linux/amd64\", \"linux/arm64\"]\nenv = {", 1))
	if r = e.jk(dir, "image", "--tarball", archive); !strings.Contains(r.String(), "built without [java.image] aot-cache") {
		t.Errorf("an image for two platforms: %s", r)
	}
}

// TestJavaImageWorkspace is jk image in a workspace of a program and the library it is built from:
// the program's image is built, whole or by -m, with the library's jar inside it and no word of
// the library; a workspace of libraries alone is refused in one line that names them.
func TestJavaImageWorkspace(t *testing.T) {
	e := javaEnv(t)
	reg := newOCIRegistry(t)
	reg.seedBase(t, "e2e/base", "25-jre")
	dir := filepath.Join(t.TempDir(), "shop")
	java := "\n[java]\ngroup = \"com.example\"\nversion = 25\n"
	writeFile(t, filepath.Join(dir, "jk.toml"), "name = \"shop\"\nversion = \"1.2.0\"\n\n[workspace]\nmembers = [\"core\", \"api\", \"app\"]\n"+java)
	writeFile(t, filepath.Join(dir, "core/jk.toml"), "name = \"core\"\n")
	writeFile(t, filepath.Join(dir, "core/src/main/java/core/Core.java"), "package core;\n\npublic final class Core {\n    public static String hi() {\n        return \"hi\";\n    }\n}\n")
	writeFile(t, filepath.Join(dir, "api/jk.toml"), "name = \"api\"\n")
	writeFile(t, filepath.Join(dir, "api/src/main/java/api/Api.java"), "package api;\n\npublic interface Api {}\n")
	writeFile(t, filepath.Join(dir, "app/jk.toml"), `name = "app"

[java.application]
main = "app.Main"

[java.dependencies]
core.workspace = true

[image]
base = "`+reg.host()+`/e2e/base:25-jre"
`)
	writeFile(t, filepath.Join(dir, "app/src/main/java/app/Main.java"), "package app;\n\npublic final class Main {\n    public static void main(String[] args) {\n        System.out.println(core.Core.hi());\n    }\n}\n")

	for _, sel := range [][]string{nil, {"-m", "app"}} {
		archive := filepath.Join(t.TempDir(), "app.tar")
		r := firstJavaBuild(t, e, dir, append([]string{"image", "--tarball", archive}, sel...)...)
		if r.code != 0 {
			t.Fatalf("jk image %v: %s", sel, r)
		}
		if strings.Contains(r.String(), "main class") {
			t.Errorf("jk image %v speaks of a library's main class: %s", sel, r)
		}
		img := unpack(t, archive)
		if !slices.Contains(img.files, "app/libs/core-1.2.0-SNAPSHOT.jar") {
			t.Errorf("jk image %v: the library's jar is not in the image: %v", sel, img.files)
		}
		if got := runsJar(t, img, filepath.Join(jdkHome(), "bin", exe("java"))); got != "hi" {
			t.Errorf("jk image %v: the image says %q", sel, got)
		}
	}

	if err := os.RemoveAll(filepath.Join(dir, "app")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "jk.toml"), "name = \"shop\"\nversion = \"1.2.0\"\n\n[workspace]\nmembers = [\"core\", \"api\"]\n"+java)
	r := e.jk(dir, "image")
	if r.code == 0 || !strings.Contains(r.String(), "no image to build: none of api, core has a main class") {
		t.Errorf("a workspace with nothing runnable: %s", r)
	}
}
