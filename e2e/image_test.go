package e2e

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// builtImage is an image out of its archive: its configuration, and its files in dir.
type builtImage struct {
	Architecture string
	Config       struct {
		User, WorkingDir string
		Entrypoint, Env  []string
		ExposedPorts     map[string]any
	}
	dir   string
	files []string
}

// unpack reads the image docker load would take from an archive jk image wrote.
func unpack(t *testing.T, archive string) builtImage {
	t.Helper()
	b, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	blobs := map[string][]byte{}
	each := func(r io.Reader, f func(h *tar.Header, b []byte)) {
		tr := tar.NewReader(r)
		for {
			h, err := tr.Next()
			if err == io.EOF {
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			b, err := io.ReadAll(tr)
			if err != nil {
				t.Fatal(err)
			}
			f(h, b)
		}
	}
	each(bytes.NewReader(b), func(h *tar.Header, b []byte) { blobs[h.Name] = b })
	var m []struct {
		Config string
		Layers []string
	}
	if err := json.Unmarshal(blobs["manifest.json"], &m); err != nil || len(m) != 1 {
		t.Fatalf("%s: manifest.json: %v %s", archive, err, blobs["manifest.json"])
	}
	img := builtImage{dir: t.TempDir()}
	if err := json.Unmarshal(blobs[m[0].Config], &img); err != nil {
		t.Fatal(err)
	}
	for _, l := range m[0].Layers {
		z, err := gzip.NewReader(bytes.NewReader(blobs[l]))
		if err != nil {
			t.Fatal(err)
		}
		each(z, func(h *tar.Header, b []byte) {
			p := filepath.Join(img.dir, filepath.FromSlash(h.Name))
			switch h.Typeflag {
			case tar.TypeReg:
				img.files = append(img.files, h.Name)
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, b, h.FileInfo().Mode().Perm()); err != nil {
					t.Fatal(err)
				}
			case tar.TypeDir:
				_ = os.MkdirAll(p, 0o755)
			}
		})
	}
	return img
}

// serve starts a server of the image's own files as the image would (argv its entrypoint, in the
// image's directory and environment, vars over it), and returns where it listens and what stops it
// before the test's end does. It is not a container: a program that needs the image's root is not
// shown to run by it.
func serve(t *testing.T, img builtImage, vars []string, argv ...string) (url string, stop func()) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(l.Addr().String())
	_ = l.Close()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = filepath.Join(img.dir, filepath.FromSlash(img.Config.WorkingDir))
	cmd.Env = append(append(slices.Clone(img.Config.Env), "PORT="+port, "HOSTNAME=127.0.0.1", "NITRO_HOST=127.0.0.1", "HOST=127.0.0.1", "NITRO_PORT="+port), vars...)
	if runtime.GOOS == "windows" { // no socket opens without it
		cmd.Env = append(cmd.Env, "SystemRoot="+os.Getenv("SystemRoot"))
	}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stop = sync.OnceFunc(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	t.Cleanup(stop)
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		c, err := net.Dial("tcp", "127.0.0.1:"+port)
		if err == nil {
			_ = c.Close()
			return "http://127.0.0.1:" + port, stop
		}
	}
	stop()
	t.Fatalf("%v listens nowhere:\n%s", argv, out.String())
	return "", stop
}

// answer is what url answers.
func answer(t *testing.T, url string) string {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// said are the images a run's events tell of, by name: the digest and where each went.
func saidImages(t *testing.T, r result) map[string]struct{ Digest, Did, To string } {
	t.Helper()
	out := map[string]struct{ Digest, Did, To string }{}
	for s := bufio.NewScanner(strings.NewReader(r.stdout)); s.Scan(); {
		var ev struct {
			Diagnostic struct {
				Code string
				Data struct{ Image, Digest, Did, To string }
			}
		}
		if json.Unmarshal(s.Bytes(), &ev) == nil && ev.Diagnostic.Code == "core:image" && ev.Diagnostic.Data.Image != "" {
			d := ev.Diagnostic.Data
			n, _, _ := strings.Cut(path.Base(d.Image), ":")
			out[n] = struct{ Digest, Did, To string }{d.Digest, d.Did, d.To}
		}
	}
	return out
}

// imageShop is a workspace of a Go server that embeds a front end of Vite's shape, and a server of
// Nuxt's shape. The build scripts stand in for the frameworks' and need no package.
func imageShop(t *testing.T, base string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "shop")
	in := func(rel, text string) { writeFile(t, filepath.Join(dir, filepath.FromSlash(rel)), text) }
	in("jk.toml", "name = \"shop\"\nversion = \"1.0.0\"\n\n[workspace]\nmembers = [\".\", \"web\", \"api\"]\n\n[image]\nbase = \""+base+"\"\nenv = { GREETING = \"hi\" }\n")
	in("go.mod", "module example.com/shop\n\ngo 1.24\n")
	in("main.go", `package main

import (
	"embed"
	"net/http"
	"os"
)

//go:embed all:web/dist
var files embed.FS

func main() {
	page, _ := files.ReadFile("web/dist/index.html")
	_ = http.ListenAndServe("127.0.0.1:"+os.Getenv("PORT"), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(os.Getenv("GREETING") + " " + string(page)))
	}))
}
`)
	in("web/dist/.gitkeep", "")
	for _, m := range []string{"web", "api"} {
		in(m+"/package.json", `{ "name": "`+m+`", "version": "1.0.0", "private": true, "scripts": { "build": "node build.mjs" } }`+"\n")
		in(m+"/package-lock.json", `{ "name": "`+m+`", "version": "1.0.0", "lockfileVersion": 3, "requires": true, "packages": { "": { "name": "`+m+`", "version": "1.0.0" } } }`+"\n")
	}
	in("web/jk.toml", "name = \"web\"\n\n[image.files]\n\"nginx/api.conf\" = \"/etc/nginx/site.d/api.conf\"\n")
	in("web/nginx/api.conf", "location /api/ { proxy_pass http://api:3000; }\n")
	in("web/vite.config.js", "export default {};\n")
	in("web/index.html", "<p>hello</p>\n")
	in("web/build.mjs", "import fs from \"node:fs\";\nfs.mkdirSync(\"dist\", { recursive: true });\nfs.copyFileSync(\"index.html\", \"dist/index.html\");\n")
	in("api/jk.toml", "name = \"api\"\n\n[image]\nbase = \""+base+"\"\n")
	in("api/nuxt.config.ts", "export default {};\n")
	in("api/build.mjs", `import fs from "node:fs";
fs.mkdirSync(".output/server", { recursive: true });
fs.writeFileSync(".output/server/index.mjs", "import http from 'node:http';\nhttp.createServer((_, r) => r.end('api ' + process.env.NODE_ENV)).listen(process.env.PORT, process.env.HOSTNAME);\n");
`)
	return dir
}

// TestImages is jk image over languages: every program of the workspace gets an image, a front end
// that ships in one gets none until asked, the images answer, hold the current files, are the same
// from another checkout and home, are pushed, and are written to a file for an agent.
func TestImages(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node on PATH")
	}
	e := newEnv(t)
	reg := newOCIRegistry(t)
	reg.seedBase(t, "e2e/base", "1")
	base := reg.host() + "/e2e/base:1"
	dir := imageShop(t, base)
	// web's own [image.files] asks for its image; the first runs are without it.
	webToml := filepath.Join(dir, "web", "jk.toml")
	asks, _ := os.ReadFile(webToml)
	writeFile(t, webToml, "name = \"web\"\n")

	out := t.TempDir()
	r := e.jk(dir, "-O", "jsonl", "image", "--tarball", out)
	if r.code != 0 {
		t.Fatalf("jk image: %s", r)
	}
	made := saidImages(t, r)
	if len(made) != 2 || made["shop"].To != filepath.Join(out, "shop.tar") || made["api"].Did != "wrote" {
		t.Fatalf("images %v, want shop and api: %s", made, r)
	}
	if !strings.Contains(r.stdout, "web ships in shop") {
		t.Errorf("nothing says why web has no image: %s", r)
	}
	shop := unpack(t, filepath.Join(out, "shop.tar"))
	if shop.Architecture != "amd64" || shop.Config.User == "" || shop.Config.User == "0" || !slices.Contains(shop.files, "etc/base-image") {
		t.Errorf("the Go image: %+v", shop)
	}
	program := filepath.Join(shop.dir, filepath.FromSlash(shop.Config.Entrypoint[0]))
	runs := runtime.GOOS == "linux" && runtime.GOARCH == "amd64"
	if runs {
		url, stop := serve(t, shop, nil, program)
		if got := answer(t, url+"/"); got != "hi <p>hello</p>\n" {
			t.Errorf("the Go image answers %q", got)
		}
		stop()
	} else if b, _ := os.ReadFile(program); !bytes.HasPrefix(b, []byte("\x7fELF")) || !bytes.Contains(b, []byte("<p>hello</p>")) {
		t.Error("the Go image's program is no Linux program with the front end in it")
	}
	api := unpack(t, filepath.Join(out, "api.tar"))
	if api.Config.User != "65532" || !slices.Contains(api.Config.Env, "NODE_ENV=production") || api.Config.ExposedPorts["3000/tcp"] == nil || api.Config.Entrypoint[1] != "/app/server/index.mjs" {
		t.Errorf("the Node image: %+v", api.Config)
	}
	url, stop := serve(t, api, nil, node, filepath.Join(api.dir, "app/server/index.mjs"))
	if got := answer(t, url+"/"); got != "api production" {
		t.Errorf("the Node image answers %q", got)
	}
	stop()

	// The same on every machine with one Go release and one major version of Node: compare runs by these.
	t.Logf("the images' digests: shop %s, api %s", made["shop"].Digest, made["api"].Digest)

	// Another checkout, another home, another day's file times: the same images.
	e2 := e.sub(t)
	r = e2.jk(func() string {
		d := imageShop(t, base)
		writeFile(t, filepath.Join(d, "web", "jk.toml"), "name = \"web\"\n")
		return d
	}(), "-O", "jsonl", "image", "--tarball", t.TempDir())
	again := saidImages(t, r)
	for _, n := range []string{"shop", "api"} {
		if made[n].Digest == "" || again[n].Digest != made[n].Digest {
			t.Errorf("%s: %s here, %s in another checkout and home: %s", n, made[n].Digest, again[n].Digest, r)
		}
	}

	// An edit of the front end reaches the program's image.
	writeFile(t, filepath.Join(dir, "web", "index.html"), "<p>goodbye</p>\n")
	if r = e.jk(dir, "image", "-m", ".", "--tarball", out); r.code != 0 {
		t.Fatalf("jk image after an edit: %s", r)
	}
	if !strings.Contains(r.String(), "shop:1.0.0") || !strings.Contains(r.String(), "written to ") {
		t.Errorf("a person is not told what was made: %s", r)
	}
	if b, _ := os.ReadFile(filepath.Join(unpack(t, filepath.Join(out, "shop.tar")).dir, filepath.FromSlash(shop.Config.Entrypoint[0]))); !bytes.Contains(b, []byte("goodbye")) {
		t.Error("the program holds the front end's old page")
	}

	// Asked for by its own table, the front end has an image too, with the project's own settings.
	writeFile(t, webToml, strings.Replace(string(asks), "[image.files]", "[image]\nbase = \""+base+"\"\n\n[image.files]", 1))
	if r = e.jk(dir, "-O", "jsonl", "image", "-m", "web", "--tarball", out); r.code != 0 {
		t.Fatalf("jk image -m web: %s", r)
	}
	web := unpack(t, filepath.Join(out, "web.tar"))
	for _, f := range []string{"usr/share/nginx/html/index.html", "etc/nginx/site.d/api.conf"} {
		if !slices.Contains(web.files, f) {
			t.Errorf("the site's image has no %s: %v", f, web.files)
		}
	}

	// A push; then an agent's build, which is written to a file whatever registry there is.
	if r = e.jk(dir, "-O", "jsonl", "image", "-m", "api", "--registry", reg.host()+"/team", "--tag", "v1"); r.code != 0 {
		t.Fatalf("jk image --registry: %s", r)
	}
	if m, ok := reg.manifest("team/api", "v1"); !ok || sha(m.body) != saidImages(t, r)["api"].Digest {
		t.Errorf("the registry holds another image than the run says (%v): %s", ok, r)
	}
	apiToml := filepath.Join(dir, "api", "jk.toml")
	b, _ := os.ReadFile(apiToml)
	writeFile(t, apiToml, string(b)+"registry = \""+reg.host()+"/agents\"\n")
	c := e.agentMCP(t, dir)
	text, bad := c.tool("build", map[string]any{"kind": "image", "dir": dir, "members": []string{"api"}})
	if bad || !strings.Contains(text, "written to ") || !strings.Contains(text, "sha256:") {
		t.Errorf("an agent's image: %s", text)
	}
	reg.mu.Lock()
	for k := range reg.manifests {
		if strings.HasPrefix(k, "agents/") {
			t.Errorf("an agent's image was pushed: %s", k)
		}
	}
	reg.mu.Unlock()

	// Offline: a held base is enough, one that is not is said.
	if r = e.jk(dir, "--offline", "image", "-m", ".", "--tarball", out); r.code != 0 {
		t.Errorf("offline with the base held: %s", r)
	}
	writeFile(t, apiToml, "name = \"api\"\n\n[image]\nbase = \""+reg.host()+"/e2e/other:1\"\n")
	if r = e.jk(dir, "--offline", "image", "-m", "api", "--tarball", out); r.code == 0 || !strings.Contains(r.String(), "is not held and this run is offline") {
		t.Errorf("offline with a base not held: %s", r)
	}
}

// TestImagePairs is one jk image over a workspace of two backends and two front ends
// (testdata/imagepairs): Go and Java, each with a static front end and with a Node server, as two
// images; and the static front end inside each backend's image. scripts/image-pairs.sh runs the same
// workspace in containers, over the default bases.
func TestImagePairs(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node on PATH")
	}
	e := javaEnv(t)
	reg := newOCIRegistry(t)
	reg.seedBase(t, "e2e/base", "1")
	dir := filepath.Join(t.TempDir(), "pairs")
	copyTree(t, filepath.Join("testdata", "imagepairs"), dir)
	for _, m := range []string{"", "web/site", "web/server", "java/api", "java/shop"} {
		p := filepath.Join(dir, filepath.FromSlash(m), "jk.toml")
		b, _ := os.ReadFile(p)
		writeFile(t, p, string(b)+"\n[image]\nbase = \""+reg.host()+"/e2e/base:1\"\n")
	}
	out := t.TempDir()
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "image", "--tarball", out)
	if r.code != 0 {
		t.Fatalf("jk image: %s", r)
	}
	imgs := map[string]builtImage{}
	for n := range saidImages(t, r) {
		imgs[n] = unpack(t, filepath.Join(out, n+".tar"))
	}
	if got, want := slices.Sorted(maps.Keys(imgs)), []string{"api", "java-api", "java-shop", "server", "shop", "site"}; !slices.Equal(got, want) {
		t.Fatalf("images of %v, want %v: %s", got, want, r)
	}

	// The static front end alone: nginx's files, which hand /api/ to the host "api".
	page, err := os.ReadFile(filepath.Join(imgs["site"].dir, "usr/share/nginx/html/index.html"))
	if err != nil {
		t.Fatal(err)
	}
	proxy, err := os.ReadFile(filepath.Join(imgs["site"].dir, "etc/nginx/site.d/api.conf"))
	if err != nil || !strings.Contains(string(proxy), "proxy_pass http://api:8080") {
		t.Errorf("the site's way to its backend: %v %s", err, proxy)
	}

	java := filepath.Join(jdkHome(), "bin", exe("java"))
	run := func(name string, vars ...string) string {
		img := imgs[name]
		argv := slices.Clone(img.Config.Entrypoint)
		switch argv[0] {
		case "java":
			argv[0] = java
		default:
			if name == "server" {
				argv = []string{node, filepath.Join(img.dir, filepath.FromSlash(argv[len(argv)-1]))}
			} else {
				argv[0] = filepath.Join(img.dir, filepath.FromSlash(argv[0]))
			}
		}
		url, _ := serve(t, img, vars, argv...)
		return url
	}
	for backend, c := range map[string]struct{ api, shop string }{"Go": {"api", "shop"}, "Java": {"java-api", "java-shop"}} {
		if backend == "Go" && (runtime.GOOS != "linux" || runtime.GOARCH != "amd64") {
			continue // the image's program is of linux/amd64
		}
		api := run(c.api)
		if got := answer(t, run("server", "API_URL="+api)+"/"); got != "<p>the shop: hello from "+backend+"</p>\n" {
			t.Errorf("the Node server before the %s backend answers %q", backend, got)
		}
		shop := run(c.shop)
		if got := answer(t, shop+"/"); got != string(page) {
			t.Errorf("the %s backend's own front end: %q", backend, got)
		}
		if got := answer(t, shop+"/api/hello"); got != "hello from "+backend {
			t.Errorf("the %s backend behind its own front end: %q", backend, got)
		}
	}
}

// TestImageLoad: a container engine runs with the environment of the shell that asked for the image,
// not of the one jkd happened to be started from.
func TestImageLoad(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("no node on PATH")
	}
	e := newEnv(t)
	reg := newOCIRegistry(t)
	reg.seedBase(t, "e2e/base", "1")
	dir := imageShop(t, reg.host()+"/e2e/base:1")
	path := ""
	for _, kv := range e.vars {
		if k, v, _ := strings.Cut(kv, "="); strings.EqualFold(k, "PATH") {
			path = v
		}
	}
	// An engine that writes down what it is started with.
	shell := func(host string) (bin string, vars []string) {
		bin = t.TempDir()
		if runtime.GOOS == "windows" {
			writeFile(t, filepath.Join(bin, "docker.cmd"), "@echo off\r\n(echo %DOCKER_HOST%& echo %1 %2)>\"%~dp0said\"\r\ncopy /b \"%~3\" \"%~dp0loaded.tar\" >nul\r\n")
		} else {
			p := filepath.Join(bin, "docker")
			writeFile(t, p, "#!/bin/sh\nd=$(dirname \"$0\")\nprintf '%s\\n' \"$DOCKER_HOST\" \"$1 $2\" > \"$d/said\"\ncp \"$3\" \"$d/loaded.tar\"\n")
			if err := os.Chmod(p, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		return bin, []string{"PATH=" + bin + string(os.PathListSeparator) + path, "DOCKER_HOST=" + host}
	}
	for _, host := range []string{"tcp://first.example:2375", "tcp://second.example:2375"} { // the first starts jkd
		bin, vars := shell(host)
		r := e.runEnv(dir, vars, "-O", "jsonl", "image", "-m", "api")
		if r.code != 0 || saidImages(t, r)["api"].Did != "loaded" {
			t.Fatalf("jk image: %s", r)
		}
		said, _ := os.ReadFile(filepath.Join(bin, "said"))
		if got := strings.Fields(string(said)); !slices.Equal(got, []string{host, "load", "-i"}) {
			t.Errorf("the engine was started with %q, want DOCKER_HOST=%s", said, host)
		}
		if img := unpack(t, filepath.Join(bin, "loaded.tar")); !slices.Contains(img.files, "app/server/index.mjs") {
			t.Errorf("the engine was given %v", img.files)
		}
	}
}
