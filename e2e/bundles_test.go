package e2e

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// writeFile writes text at path, making its directories.
func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, path, text)
}

// bundleApp writes an application member with one runtime dependency and returns its directory.
func bundleApp(t *testing.T, extra string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "hello")
	writeFile(t, filepath.Join(dir, "jk.toml"), `name = "hello"
version = "1.2.0"

[java]
group = "com.example"
version = 25

[java.dependencies]
commons-lang3 = "3.21.0"

[java.application]
main = "hello.Main"
`+extra)
	writeFile(t, filepath.Join(dir, "src/main/java/hello/Main.java"), `package hello;

import org.apache.commons.lang3.StringUtils;

/** Says hello. */
public final class Main {
    private Main() {}

    /** Prints the greeting. */
    public static void main(String[] args) {
        System.out.println("hello " + StringUtils.capitalize(String.join(" ", args)));
    }
}
`)
	return dir
}

// findOut is the one file under dir's target matching pattern.
func findOut(t *testing.T, dir, pattern string) string {
	t.Helper()
	out := filepath.Join(dir, "target")
	for _, p := range []string{pattern, filepath.Join("*", pattern)} {
		if m, _ := filepath.Glob(filepath.Join(out, p)); len(m) == 1 {
			return m[0]
		}
	}
	var all []string
	_ = filepath.Walk(out, func(p string, fi os.FileInfo, _ error) error {
		if fi != nil && !fi.IsDir() && !strings.Contains(p, ".state") {
			all = append(all, strings.TrimPrefix(p, out))
		}
		return nil
	})
	t.Fatalf("no one %s under %s (it holds %v)", pattern, out, all)
	return ""
}

// TestJavaDocsVerb: the pack's javadoc (its alias of the core's docs verb) builds a library's
// javadoc jar, as jk javadoc did, and runs no test.
func TestJavaDocsVerb(t *testing.T) {
	e := javaEnv(t)
	dir := filepath.Join(t.TempDir(), "lib")
	writeFile(t, filepath.Join(dir, "jk.toml"), `name = "lib"
version = "0.3.0"

[java]
group = "com.example"
version = 25

[java.test-dependencies]
junit-jupiter = "6.1.3"
`)
	writeFile(t, filepath.Join(dir, "src/main/java/lib/Greeter.java"), `package lib;

/** Greets. */
public final class Greeter {
    private Greeter() {}

    /** The greeting for {@code name}. */
    public static String greet(String name) {
        return "hi " + name;
    }
}
`)
	writeFile(t, filepath.Join(dir, "src/test/java/lib/GreeterTest.java"), `package lib;

import org.junit.jupiter.api.Test;

class GreeterTest {
    @Test
    void fails() {
        throw new AssertionError("docs must not run tests");
    }
}
`)
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "javadoc")
	if r.code != 0 {
		t.Fatalf("jk javadoc: %s", r)
	}
	st := stepStatuses(t, r.stdout)
	if st[". lib:java:javadoc"] != "succeeded" {
		t.Fatalf("javadoc step: %v", st)
	}
	for step := range st {
		if strings.Contains(step, "java:test") {
			t.Errorf("jk javadoc ran a test step %s", step)
		}
	}
	jar, err := os.ReadFile(findOut(t, dir, "lib-0.3.0-SNAPSHOT-javadoc.jar"))
	if err != nil {
		t.Fatal(err)
	}
	if !zipHas(t, jar, "lib/Greeter.html") {
		t.Errorf("the javadoc jar documents no lib.Greeter")
	}
	// The core's own word for it.
	if r := e.jk(dir, "-O", "jsonl", "docs"); r.code != 0 {
		t.Fatalf("jk docs: %s", r)
	}
}

// TestJavaAssemble is jk assemble: refused with nothing to bundle, then a one-off --fat jar that
// runs, leaving jk.toml as it was.
func TestJavaAssemble(t *testing.T) {
	e := javaEnv(t)
	dir := bundleApp(t, "")
	before, _ := os.ReadFile(filepath.Join(dir, "jk.toml"))
	r := firstJavaBuild(t, e, dir, "assemble")
	if r.code == 0 || !strings.Contains(r.stdout+r.stderr, "--fat") {
		t.Fatalf("jk assemble with no bundle configured: want a refusal naming --fat, got %s", r)
	}
	if r := e.jk(dir, "assemble", "--fat"); r.code != 0 {
		t.Fatalf("jk assemble --fat: %s", r)
	}
	jar := findOut(t, dir, "hello-1.2.0-SNAPSHOT-all.jar")
	java := filepath.Join(jdkHome(), "bin", exe("java"))
	if b, err := exec.Command(java, "-jar", jar, "fat").CombinedOutput(); err != nil || strings.TrimSpace(string(b)) != "hello Fat" {
		t.Errorf("java -jar the fat jar: %v %s", err, b)
	}
	after, _ := os.ReadFile(filepath.Join(dir, "jk.toml"))
	if !bytes.Equal(before, after) {
		t.Errorf("jk assemble --fat rewrote jk.toml:\n%s", after)
	}
	if r := e.jk(dir, "assemble", "--fat", "--minified"); r.code == 0 && os.Getenv("JK_E2E_NETWORK") != "1" {
		// Offline, R8 cannot be had: the minified jar must fail loudly, never be skipped.
		t.Errorf("jk assemble --minified offline succeeded: %s", r)
	}
}

// TestJavaWar: [java.war] builds jk's war beside the jar: the webapp at the root, the classes
// under WEB-INF/classes, the runtime jars under WEB-INF/lib by their own names.
func TestJavaWar(t *testing.T) {
	e := javaEnv(t)
	dir := bundleApp(t, `
[java.war]
webapp = "src/main/webapp"
`)
	writeFile(t, filepath.Join(dir, "src/main/webapp/index.html"), "<p>hello</p>\n")
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "build", "-S")
	if r.code != 0 {
		t.Fatalf("jk build -S: %s", r)
	}
	if strings.Contains(r.stdout, "built without war") {
		t.Errorf("the war is still reported missing: %s", r.stdout)
	}
	b, err := os.ReadFile(findOut(t, dir, "hello-1.2.0-SNAPSHOT.war"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{"index.html", "WEB-INF/classes/hello/Main.class", "WEB-INF/lib/commons-lang3-3.21.0.jar"} {
		if !zipHas(t, b, entry) {
			t.Errorf("the war has no %s (it has %v)", entry, zipNames(t, b))
		}
	}
}

func zipNames(t *testing.T, b []byte) []string {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, f := range z.File {
		out = append(out, f.Name)
	}
	return out
}

// ociRegistry is a container registry on loopback, in memory: the distribution API's blob
// uploads (monolithic and chunked), manifests by tag and digest, no referrers API (a client falls
// back to its tag scheme). It holds one small base image to build on.
type ociRegistry struct {
	srv       *httptest.Server
	mu        sync.Mutex
	blobs     map[string][]byte
	manifests map[string]ociManifest // "<name>@<tag or digest>"
	uploads   map[string][]byte
	n         int
	html      string // answers what the path holds this with a page and 200, as some proxies do
}

type ociManifest struct {
	mediaType string
	body      []byte
}

func sha(b []byte) string {
	h := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(h[:])
}

func newOCIRegistry(t *testing.T) *ociRegistry {
	t.Helper()
	r := &ociRegistry{blobs: map[string][]byte{}, manifests: map[string]ociManifest{}, uploads: map[string][]byte{}}
	r.srv = httptest.NewServer(http.HandlerFunc(r.serve))
	t.Cleanup(r.srv.Close)
	return r
}

// host is the registry's authority (127.0.0.1:port).
func (r *ociRegistry) host() string { return strings.TrimPrefix(r.srv.URL, "http://") }

// seedBase stores a linux/amd64 base image of one layer (a file /etc/base-image) under name:tag.
func (r *ociRegistry) seedBase(t *testing.T, name, tag string) {
	t.Helper()
	r.seedImage(t, name, tag, func(tw *tar.Writer) error {
		content := []byte("e2e base\n")
		_ = tw.WriteHeader(&tar.Header{Name: "etc/base-image", Mode: 0o644, Size: int64(len(content)), Typeflag: tar.TypeReg})
		_, err := tw.Write(content)
		return err
	})
}

// seedImage stores a linux/amd64 image of the one layer fill writes under name:tag.
func (r *ociRegistry) seedImage(t *testing.T, name, tag string, fill func(tw *tar.Writer) error) {
	t.Helper()
	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	if err := fill(tw); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write(tarBuf.Bytes())
	_ = zw.Close()
	layer := gz.Bytes()
	config := []byte(`{"architecture":"amd64","os":"linux","config":{"Env":["PATH=/usr/bin:/bin"]},"rootfs":{"type":"layers","diff_ids":["` + sha(tarBuf.Bytes()) + `"]}}`)
	manifest := []byte(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json",` +
		`"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"` + sha(config) + `","size":` + strconv.Itoa(len(config)) + `},` +
		`"layers":[{"mediaType":"application/vnd.oci.image.layer.v1.tar+gzip","digest":"` + sha(layer) + `","size":` + strconv.Itoa(len(layer)) + `}]}`)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.blobs[sha(config)] = config
	r.blobs[sha(layer)] = layer
	m := ociManifest{"application/vnd.oci.image.manifest.v1+json", manifest}
	r.manifests[name+"@"+tag] = m
	r.manifests[name+"@"+sha(manifest)] = m
}

// manifest is what the registry holds for name:ref.
func (r *ociRegistry) manifest(name, ref string) (ociManifest, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m, ok := r.manifests[name+"@"+ref]
	return m, ok
}

func (r *ociRegistry) serve(w http.ResponseWriter, q *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p := q.URL.Path
	if r.html != "" && strings.Contains(p, r.html) {
		_, _ = io.WriteString(w, "<html>sign in</html>")
		return
	}
	if p == "/v2/" || p == "/v2" {
		w.WriteHeader(http.StatusOK)
		return
	}
	rest, ok := strings.CutPrefix(p, "/v2/")
	if !ok {
		http.NotFound(w, q)
		return
	}
	for _, kind := range []string{"/manifests/", "/blobs/uploads/", "/blobs/", "/referrers/"} {
		at := strings.LastIndex(rest, kind)
		if at < 0 {
			continue
		}
		name, ref := rest[:at], rest[at+len(kind):]
		switch kind {
		case "/manifests/":
			r.manifestOp(w, q, name, ref)
		case "/blobs/uploads/":
			r.uploadOp(w, q, name, ref)
		case "/blobs/":
			b, ok := r.blobs[ref]
			if !ok {
				http.NotFound(w, q)
				return
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(b)))
			w.Header().Set("Docker-Content-Digest", ref)
			if q.Method != http.MethodHead {
				_, _ = w.Write(b)
			}
		default:
			http.NotFound(w, q)
		}
		return
	}
	http.NotFound(w, q)
}

func (r *ociRegistry) manifestOp(w http.ResponseWriter, q *http.Request, name, ref string) {
	switch q.Method {
	case http.MethodPut:
		b, _ := io.ReadAll(q.Body)
		m := ociManifest{q.Header.Get("Content-Type"), b}
		r.manifests[name+"@"+ref] = m
		r.manifests[name+"@"+sha(b)] = m
		w.Header().Set("Docker-Content-Digest", sha(b))
		w.Header().Set("Location", "/v2/"+name+"/manifests/"+sha(b))
		w.WriteHeader(http.StatusCreated)
	case http.MethodGet, http.MethodHead:
		m, ok := r.manifests[name+"@"+ref]
		if !ok {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"errors":[{"code":"MANIFEST_UNKNOWN","message":"manifest unknown"}]}`)
			return
		}
		w.Header().Set("Content-Type", m.mediaType)
		w.Header().Set("Docker-Content-Digest", sha(m.body))
		w.Header().Set("Content-Length", strconv.Itoa(len(m.body)))
		if q.Method == http.MethodGet {
			_, _ = w.Write(m.body)
		}
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (r *ociRegistry) uploadOp(w http.ResponseWriter, q *http.Request, name, id string) {
	done := func(digest string, b []byte) {
		if sha(b) != digest {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		r.blobs[digest] = b
		w.Header().Set("Docker-Content-Digest", digest)
		w.Header().Set("Location", "/v2/"+name+"/blobs/"+digest)
		w.WriteHeader(http.StatusCreated)
	}
	switch q.Method {
	case http.MethodPost:
		if mount := q.URL.Query().Get("mount"); mount != "" {
			if _, ok := r.blobs[mount]; ok {
				w.Header().Set("Location", "/v2/"+name+"/blobs/"+mount)
				w.Header().Set("Docker-Content-Digest", mount)
				w.WriteHeader(http.StatusCreated)
				return
			}
		}
		if d := q.URL.Query().Get("digest"); d != "" {
			b, _ := io.ReadAll(q.Body)
			done(d, b)
			return
		}
		r.n++
		uid := "u" + strconv.Itoa(r.n)
		r.uploads[uid] = nil
		w.Header().Set("Location", "/v2/"+name+"/blobs/uploads/"+uid)
		w.Header().Set("Range", "0-0")
		w.WriteHeader(http.StatusAccepted)
	case http.MethodPatch:
		b, _ := io.ReadAll(q.Body)
		r.uploads[id] = append(r.uploads[id], b...)
		w.Header().Set("Location", "/v2/"+name+"/blobs/uploads/"+id)
		w.Header().Set("Range", "0-"+strconv.Itoa(max(len(r.uploads[id])-1, 0)))
		w.WriteHeader(http.StatusAccepted)
	case http.MethodPut:
		b, _ := io.ReadAll(q.Body)
		all := append(r.uploads[id], b...)
		delete(r.uploads, id)
		done(q.URL.Query().Get("digest"), all)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// TestJavaMinified is jk assemble --minified: jk's minified plugin (R8 over the classes and the
// runtime closure) writes -min.jar beside the fat jar, and it runs; beside it lie the rules R8 ran
// with and, when it renames, its map of names, the same after a restore from the cache. R8 comes from Google's Maven
// repository, so this needs JK_E2E_NETWORK=1.
func TestJavaMinified(t *testing.T) {
	if os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skip("R8 is fetched from Google's Maven repository: set JK_E2E_NETWORK=1")
	}
	e := javaEnv(t)
	dir := bundleApp(t, `
[java.repositories]
google = "https://dl.google.com/dl/android/maven2/"
`)
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "assemble", "--minified")
	if r.code != 0 {
		t.Fatalf("jk assemble --minified: %s", r)
	}
	if st := stepStatuses(t, r.stdout); st[". hello:java:minified"] != "succeeded" {
		t.Fatalf("minified step: %v", st)
	}
	fat, small := findOut(t, dir, "hello-1.2.0-SNAPSHOT-all.jar"), findOut(t, dir, "hello-1.2.0-SNAPSHOT-min.jar")
	java := filepath.Join(jdkHome(), "bin", exe("java"))
	if b, err := exec.Command(java, "-jar", small, "small").CombinedOutput(); err != nil || strings.TrimSpace(string(b)) != "hello Small" {
		t.Errorf("java -jar the minified jar: %v %s", err, b)
	}
	fi, _ := os.Stat(fat)
	si, _ := os.Stat(small)
	if si.Size() >= fi.Size() {
		t.Errorf("the minified jar (%d bytes) is not smaller than the fat jar (%d)", si.Size(), fi.Size())
	}
	if rules, err := os.ReadFile(findOut(t, dir, "hello-1.2.0-SNAPSHOT-min-keep.pro")); err != nil || !strings.Contains(string(rules), "-keep class ") {
		t.Errorf("the rules R8 ran with: %v %.200s", err, rules)
	}
	manifest := filepath.Join(dir, "jk.toml")
	b, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	renames := strings.Replace(string(b), "[java.application]\n", "[java.application]\nminified = true\n", 1) + "\n[java.minified]\nobfuscate = true\n"
	if err := os.WriteFile(manifest, []byte(renames), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"succeeded", "cached"} {
		if err := os.RemoveAll(filepath.Join(dir, "target")); err != nil {
			t.Fatal(err)
		}
		r := e.jk(dir, "-O", "jsonl", "assemble", "--minified")
		if st := stepStatuses(t, r.stdout); r.code != 0 || st[". hello:java:minified"] != want {
			t.Fatalf("jk assemble --minified, renaming: %v, want the step %s\n%s", st, want, r)
		}
		for _, name := range []string{"-min.jar", "-min-keep.pro", "-min-mapping.txt"} {
			findOut(t, dir, "hello-1.2.0-SNAPSHOT"+name)
		}
	}
}
