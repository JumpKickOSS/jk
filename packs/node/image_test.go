package nodepack

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/pack/packtest"
	"jumpkick.build/jk/protocol"
)

type imageJob struct {
	files     map[string]string
	tables    string
	set       protocol.ImageSettings
	node      string // the bound Node's version
	platform  protocol.Platform
	home      string
	env       map[string]string
	member    string                     // below dir; "" for dir itself
	workspace []protocol.WorkspaceMember // dirs relative to dir
}

func planNodeImage(t *testing.T, dir string, j imageJob) protocol.PlanResult {
	t.Helper()
	write(t, dir, j.files)
	p := New(Options{Index: StaticIndex{}})
	if j.node == "" {
		j.node = "24.21.0"
	}
	if j.platform.OS == "" {
		j.platform = protocol.Platform{OS: "linux", Arch: "amd64"}
	}
	if len(j.set.Platforms) == 0 {
		j.set.Platforms = []string{"linux/amd64"}
	}
	id, at := "web", dir
	if j.member != "" {
		id, at = j.member, filepath.Join(dir, filepath.FromSlash(j.member))
	}
	in := protocol.PlanParams{Root: dir, Verb: "image", Platform: j.platform, Env: j.env}
	ws := slices.Clone(j.workspace)
	for i := range ws {
		ws[i].Dir = filepath.Join(dir, filepath.FromSlash(ws[i].Dir))
	}
	read := func(id, at string, set *protocol.ImageSettings) {
		if _, err := p.memberRead(context.Background(), protocol.MemberReadParams{Root: dir, Member: id, Dir: at, Name: path.Base(id), Tables: json.RawMessage(j.tables), Workspace: ws}); err != nil {
			t.Fatal(err)
		}
		in.Members = append(in.Members, protocol.PlanInput{Member: id, Dir: at, Image: set})
		in.Toolchains = append(in.Toolchains, protocol.BoundToolchain{Member: id, Toolchain: "toolchain:node:" + j.node, Home: j.home})
	}
	for _, w := range ws {
		if w.Member != id {
			read(w.Member, w.Dir, nil)
		}
	}
	read(id, at, &j.set)
	res, err := p.plan(in)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func said(res protocol.PlanResult) string {
	var out []string
	for _, d := range res.Diagnostics {
		if d.Severity == protocol.SeverityError {
			out = append(out, d.Message)
		}
	}
	return strings.Join(out, "\n")
}

const lockV3 = `{"name":"web","lockfileVersion":3,"packages":{}}`

func TestImagePlans(t *testing.T) {
	pkg := func(rest string) string {
		return `{"name":"web","scripts":{"build":"x build"}` + rest + `}`
	}
	asked := protocol.ImageSettings{Asked: true}
	for _, c := range []struct {
		name  string
		job   imageJob
		base  string // "" for no image
		entry string
		says  string
	}{
		{"vite", imageJob{files: map[string]string{"package.json": pkg(""), "vite.config.ts": "", "index.html": ""}}, staticBase, "", ""},
		{"angular", imageJob{files: map[string]string{"package.json": pkg(""), "angular.json": "{}"}}, staticBase, "", ""},
		{"next export", imageJob{files: map[string]string{"package.json": pkg(""), "next.config.mjs": `export default { output: "export" }`}}, staticBase, "", ""},
		{"sveltekit static", imageJob{files: map[string]string{"package.json": pkg(`,"devDependencies":{"@sveltejs/kit":"2","@sveltejs/adapter-static":"3"}`)}}, staticBase, "", ""},
		{"a Vite library only offers its files", imageJob{files: map[string]string{"package.json": pkg(""), "vite.config.ts": ""}}, "", "", ""},
		{"and is refused when asked", imageJob{files: map[string]string{"package.json": pkg(""), "vite.config.ts": ""}, set: asked}, "", "", "which is no site"},
		{"next standalone", imageJob{files: map[string]string{"package.json": pkg(""), "next.config.mjs": `export default { output: "standalone" }`}}, serverBase, "/nodejs/bin/node /app/server.js", ""},
		{"next with no server", imageJob{files: map[string]string{"package.json": pkg(""), "next.config.mjs": `export default {}`}}, "", "", `output: "standalone"`},
		{"nuxt", imageJob{files: map[string]string{"package.json": pkg(""), "nuxt.config.ts": ""}}, serverBase, "/nodejs/bin/node /app/server/index.mjs", ""},
		{"sveltekit", imageJob{files: map[string]string{"package.json": pkg(`,"devDependencies":{"@sveltejs/kit":"2","@sveltejs/adapter-node":"5"}`)}}, serverBase, "/nodejs/bin/node /app/build/index.js", ""},
		{"sveltekit adapter-auto", imageJob{files: map[string]string{"package.json": pkg(`,"devDependencies":{"@sveltejs/kit":"2","@sveltejs/adapter-auto":"5"}`)}}, "", "", "adapter-node"},
		{"an odd Node line", imageJob{files: map[string]string{"package.json": pkg(""), "nuxt.config.ts": ""}, node: "25.2.0"}, slimBase, "node /app/server/index.mjs", ""},
		{"a base of the project's own", imageJob{files: map[string]string{"package.json": pkg(""), "nuxt.config.ts": ""}, set: protocol.ImageSettings{Base: "docker.io/library/node:24-alpine"}}, serverBase, "node /app/server/index.mjs", ""},
		{"a platform Node has none for", imageJob{files: map[string]string{"package.json": pkg(""), "nuxt.config.ts": ""}, set: protocol.ImageSettings{Platforms: []string{"linux/riscv64"}}}, "", "", "not linux/riscv64"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if _, ok := c.job.files["package-lock.json"]; !ok {
				c.job.files["package-lock.json"] = lockV3
			}
			c.job.home = t.TempDir()
			res := planNodeImage(t, t.TempDir(), c.job)
			if got := said(res); c.says == "" && got != "" || !strings.Contains(got, c.says) {
				t.Fatalf("says %q, want %q", got, c.says)
			}
			var img protocol.ImagePlan
			if len(res.Images) > 0 {
				img = res.Images[0]
			}
			if img.Base != c.base || strings.Join(img.Entrypoint, " ") != c.entry {
				t.Fatalf("base %q, entrypoint %v", img.Base, img.Entrypoint)
			}
			switch {
			case c.base == staticBase:
				if !img.Rides || img.Output == nil || !img.Layers[1].Entries[0].Served || !slices.Equal(img.Ports, []int{8080}) {
					t.Errorf("static image %+v", img)
				}
			case c.base != "":
				if img.User != "65532" || img.Env["NODE_ENV"] != "production" || img.Env["HOSTNAME"] != "0.0.0.0" || img.Env["PORT"] != "3000" || !slices.Equal(img.Ports, []int{3000}) || img.Vars["node-major-version"] == "" {
					t.Errorf("server image %+v", img)
				}
			}
		})
	}
}

// The person's musl base and another platform reach the layout and the install.
func TestServerImageTargets(t *testing.T) {
	files := map[string]string{"package-lock.json": lockV3,
		"package.json": `{"name":"web","scripts":{"build":"x"},"dependencies":{"a":"1"},"devDependencies":{"@sveltejs/kit":"2","@sveltejs/adapter-node":"5"}}`}
	res := planNodeImage(t, t.TempDir(), imageJob{files: files, home: "/n", set: protocol.ImageSettings{Base: "node:24-alpine", Platforms: []string{"linux/amd64", "linux/arm64"}}})
	if said(res) != "" || len(res.Images) != 1 || len(res.Images[0].Layers) != 4 {
		t.Fatalf("%s %+v", said(res), res.Images)
	}
	argv := strings.Join(action(res, "web:node:image:linux-arm64").Run.Exec.Argv, " ")
	if strings.Contains(imageScript, "${") {
		t.Error("image.js holds a ${, which jkd takes for a substitution of its own")
	}
	if !strings.Contains(argv, "ci --omit=dev") || !strings.HasSuffix(argv, "--ignore-scripts --os=linux --cpu=arm64 --libc=musl") {
		t.Errorf("install: %s", argv[strings.LastIndex(argv, "-- "):])
	}
	// The same machine as the image's: the packages' own scripts run.
	res = planNodeImage(t, t.TempDir(), imageJob{files: files, home: "/n"})
	if argv := action(res, "web:node:image:linux-amd64").Run.Exec.Argv; slices.Contains(argv, "--ignore-scripts") {
		t.Error("an install for this machine runs no script")
	}
}

// npmRegistry serves packages from memory, as npm's registry does.
type npmRegistry struct {
	srv  *httptest.Server
	docs map[string]map[string]any
	tars map[string][]byte
}

func newNpmRegistry(t *testing.T) *npmRegistry {
	r := &npmRegistry{docs: map[string]map[string]any{}, tars: map[string][]byte{}}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		name := strings.TrimPrefix(q.URL.Path, "/")
		if b, ok := r.tars[name]; ok {
			_, _ = w.Write(b)
			return
		}
		doc, ok := r.docs[name]
		if !ok {
			http.NotFound(w, q)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(doc)
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *npmRegistry) add(t *testing.T, name string, manifest map[string]any, files map[string]string) {
	t.Helper()
	m := map[string]any{"name": name, "version": "1.0.0"}
	for k, v := range manifest {
		m[k] = v
	}
	mb, _ := json.Marshal(m)
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	all := map[string]string{"package.json": string(mb), "index.js": "module.exports = " + fmt.Sprintf("%q", name) + ";\n"}
	for k, v := range files {
		all[k] = v
	}
	for _, f := range slices.Sorted(maps.Keys(all)) {
		_ = tw.WriteHeader(&tar.Header{Name: "package/" + f, Mode: 0o644, Size: int64(len(all[f])), Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte(all[f]))
	}
	_, _ = tw.Close(), gz.Close()
	file := "tar/" + strings.ReplaceAll(strings.TrimPrefix(name, "@"), "/", "-") + ".tgz"
	r.tars[file] = buf.Bytes()
	sum := sha512.Sum512(buf.Bytes())
	v := map[string]any{"dist": map[string]any{"tarball": r.srv.URL + "/" + file, "integrity": "sha512-" + base64.StdEncoding.EncodeToString(sum[:])}}
	for k, x := range m {
		v[k] = x
	}
	r.docs[name] = map[string]any{"name": name, "dist-tags": map[string]string{"latest": "1.0.0"}, "versions": map[string]any{"1.0.0": v}}
}

// elf is the head of a native module of a machine and C library.
func elf(arch, libc string) string {
	b := make([]byte, 64)
	copy(b, "\x7fELF")
	b[18] = map[string]byte{"x64": 62, "arm64": 183}[arch]
	return string(b) + map[string]string{"glibc": "libc.so.6", "musl": "libc.musl-x86_64.so.1"}[libc]
}

// native is a registry with a package whose native module comes from a package per platform, as
// sharp's do, one that is compiled, and one that ships another platform's module alone.
func native(t *testing.T) *npmRegistry {
	r := newNpmRegistry(t)
	opt := map[string]string{}
	for _, p := range [][3]string{{"linux", "x64", "glibc"}, {"linux", "x64", "musl"}, {"linux", "arm64", "glibc"}, {"darwin", "arm64", ""}, {"win32", "x64", ""}} {
		name, m := "@nat/"+p[0]+p[2]+"-"+p[1], map[string]any{"os": []string{p[0]}, "cpu": []string{p[1]}}
		body := "MZ other"
		if p[0] == "linux" {
			m["libc"], body = []string{p[2]}, elf(p[1], p[2])
		}
		opt[name] = "1.0.0"
		r.add(t, name, m, map[string]string{"lib/nat.node": body})
	}
	r.add(t, "nat", map[string]any{"optionalDependencies": opt}, nil)
	r.add(t, "plain", nil, nil)
	r.add(t, "devonly", nil, nil)
	r.add(t, "compiled", map[string]any{"gypfile": false}, map[string]string{"binding.gyp": "{}"})
	r.add(t, "foreign", nil, map[string]string{"foreign.node": "MZ"})
	return r
}

// nodeHome is the Node on PATH, or the test is skipped.
func nodeHome(t *testing.T) (home, version string) {
	t.Helper()
	exe, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node on PATH")
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	home = filepath.Dir(exe)
	npm := filepath.Join(home, "node_modules", "npm", "bin", "npm-cli.js")
	if runtime.GOOS != "windows" {
		home = filepath.Dir(home)
		npm = filepath.Join(home, "bin", "npm")
	}
	if !osfile.IsFile(npm) {
		t.Skip("no npm beside node")
	}
	out, err := exec.Command(exe, "--version").Output()
	if err != nil {
		t.Skip(err)
	}
	return home, strings.TrimPrefix(strings.TrimSpace(string(out)), "v")
}

// npmEnv keeps npm off the machine's own cache and settings, and off the network.
func npmEnv(t *testing.T, r *npmRegistry) []string {
	home := t.TempDir()
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		k, _, _ := strings.Cut(strings.ToLower(kv), "=")
		return strings.HasPrefix(k, "npm_config_") || k == "node_env"
	})
	return append(env, "HOME="+home, "USERPROFILE="+home, "npm_config_cache="+filepath.Join(home, "cache"), "npm_config_userconfig="+filepath.Join(home, ".npmrc"),
		"npm_config_registry="+r.srv.URL+"/", "npm_config_update_notifier=false", "npm_config_logs_max=0", "NO_PROXY=127.0.0.1")
}

func run(t *testing.T, env []string, dir string, argv ...string) (string, error) {
	t.Helper()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = dir, env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func npmArgv(home string, args ...string) []string {
	if runtime.GOOS == "windows" {
		return append([]string{filepath.Join(home, "node.exe"), filepath.Join(home, "node_modules", "npm", "bin", "npm-cli.js")}, args...)
	}
	return append([]string{filepath.Join(home, "bin", "npm")}, args...)
}

// layOut runs the action that lays a server out, as jkd would, and answers where and what it said.
func layOut(t *testing.T, env []string, home, dir string, a *protocol.Action, built string) (string, string, error) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "image")
	var argv []string
	for _, s := range a.Run.Exec.Argv {
		argv = append(argv, filepath.FromSlash(strings.NewReplacer("${toolchain}", home, "${input:built}", built, "${output:image}", out).Replace(s)))
		if strings.Contains(s, "\n") || strings.HasPrefix(s, "{") {
			argv[len(argv)-1] = s
		}
	}
	log, err := run(t, env, dir, argv...)
	return out, log, err
}

func isThere(t *testing.T, out string, want map[string]bool) {
	t.Helper()
	for f, ok := range want {
		if _, err := os.Lstat(filepath.Join(out, filepath.FromSlash(f))); (err == nil) != ok {
			t.Errorf("%s: there %v, want %v", f, err == nil, ok)
		}
	}
}

func hostPlatform() protocol.Platform {
	return protocol.Platform{OS: runtime.GOOS, Arch: runtime.GOARCH}
}

// A SvelteKit server's image holds a production install for its platform: no development
// dependency, the platform's native packages, and the packages apart from the application.
func TestImageProductionInstall(t *testing.T) {
	home, version := nodeHome(t)
	r := native(t)
	env := npmEnv(t, r)
	for _, c := range []struct {
		platform, deps string
		base           string
		want           map[string]bool
		says           string
	}{
		{"linux/amd64", `"nat":"1.0.0","plain":"1.0.0"`, "", map[string]bool{"deps/node_modules/nat": true, "deps/node_modules/plain": true, "deps/node_modules/devonly": false,
			"deps/node_modules/@nat/linuxglibc-x64": true, "deps/node_modules/@nat/linuxglibc-arm64": false, "app/build/index.js": true, "app/package.json": true, "app/node_modules": false, "work": false}, ""},
		{"linux/arm64", `"nat":"1.0.0"`, "", map[string]bool{"deps/node_modules/@nat/linuxglibc-arm64": true, "deps/node_modules/@nat/linuxglibc-x64": false}, ""},
		{"linux/amd64", `"nat":"1.0.0"`, "node:24-alpine", map[string]bool{"deps/node_modules/@nat/linuxmusl-x64": true, "deps/node_modules/@nat/linuxglibc-x64": false}, ""},
		{"linux/arm64", `"foreign":"1.0.0"`, "", nil, "foreign: its native module is not built for linux/arm64"},
	} {
		t.Run(c.platform+" "+c.deps+c.base, func(t *testing.T) {
			dir := t.TempDir()
			files := map[string]string{"build/index.js": "server", "package.json": `{"name":"web","version":"1.0.0","scripts":{"build":"x"},"dependencies":{` + c.deps + `},"devDependencies":{"devonly":"1.0.0"}}`}
			write(t, dir, files)
			if out, err := run(t, env, dir, npmArgv(home, "install", "--package-lock-only", "--no-audit", "--no-fund")...); err != nil {
				t.Fatalf("npm: %v\n%s", err, out)
			}
			// The lock is made with the registry's packages alone; the framework is named after.
			res := planSvelte(t, dir, home, version, c.base, c.platform)
			out, log, err := layOut(t, env, home, dir, res, filepath.Join(dir, "build"))
			if c.says != "" {
				if err == nil || !strings.Contains(log, c.says) {
					t.Fatalf("want a refusal with %q, got %v\n%s", c.says, err, log)
				}
				return
			}
			if err != nil {
				t.Fatalf("%v\n%s", err, log)
			}
			isThere(t, out, c.want)
		})
	}
	// Only another platform's image cannot compile: said by name.
	other := "linux/arm64"
	if runtime.GOARCH == "arm64" {
		other = "linux/amd64"
	}
	dir := t.TempDir()
	write(t, dir, map[string]string{"build/index.js": "", "package.json": `{"name":"web","version":"1.0.0","scripts":{"build":"x"},"dependencies":{"compiled":"1.0.0"}}`})
	if out, err := run(t, env, dir, npmArgv(home, "install", "--package-lock-only")...); err != nil {
		t.Fatalf("npm: %v\n%s", err, out)
	}
	if _, log, err := layOut(t, env, home, dir, planSvelte(t, dir, home, version, "", other), filepath.Join(dir, "build")); err == nil || !strings.Contains(log, "compiled: its native module is compiled when it is installed") {
		t.Fatalf("an uncompiled module: %v\n%s", err, log)
	}
}

// planSvelte plans dir's image as a SvelteKit server's, whose kit is not in the lock.
func planSvelte(t *testing.T, dir, home, version, base, platform string) *protocol.Action {
	t.Helper()
	m := &member{id: "web", dir: dir, label: "web", installer: "web", out: Output{Dir: "build", Entry: "build/index.js", Framework: "sveltekit"}}
	pj, err := readPackageJSON(dir)
	if err != nil {
		t.Fatal(err)
	}
	m.pj, m.manager = pj, detectManager(dir, pj, Config{})
	plat := hostPlatform()
	pc := &planCtx{root: dir, plat: plat, tokens: map[string]string{"web": "toolchain:node:" + version}, homes: map[string]string{"web": home}}
	pm, err := findTool(m.manager, nil, plat, home, &versionCache{})
	if err != nil {
		t.Fatal(err)
	}
	acts, _, err := imageOf(m, pc, pm, protocol.Action{ID: "web:node:build"}, protocol.ImageSettings{Base: base, Platforms: []string{platform}})
	if err != nil {
		t.Fatal(err)
	}
	return &acts[0]
}

// A Next.js server traced on another platform gets that platform's packages swapped for the image's,
// from the lock's versions, and its files where the server looks for them.
func TestImageNextLayout(t *testing.T) {
	home, version := nodeHome(t)
	r := native(t)
	env := npmEnv(t, r)
	natManifest, _ := json.Marshal(map[string]any{"name": "nat", "version": "1.0.0", "optionalDependencies": map[string]string{
		"@nat/darwin-arm64": "1.0.0", "@nat/linuxglibc-arm64": "1.0.0", "@nat/linuxglibc-x64": "1.0.0", "@nat/linuxmusl-x64": "1.0.0"}})
	server := func(at string) map[string]string {
		return map[string]string{
			at + "server.js": "", "node_modules/nat/package.json": string(natManifest), "node_modules/nat/index.js": "",
			"node_modules/@nat/darwin-arm64/package.json": `{"name":"@nat/darwin-arm64","version":"1.0.0"}`, "node_modules/@nat/darwin-arm64/lib/nat.node": "Mach-O",
		}
	}
	for _, c := range []struct {
		name, member, at string
		want             map[string]bool
	}{
		{"alone", "", "", map[string]bool{"app/server.js": true, "app/.next/static/a.js": true, "app/public/icon.svg": true, "app/node_modules": false, "deps/node_modules/nat": true,
			"deps/node_modules/@nat/darwin-arm64": false, "deps/node_modules/@nat/linuxglibc-arm64": true, "work": false}},
		{"in a workspace", "apps/web", "apps/web/", map[string]bool{"app/server.js": true, "app/apps/web/server.js": true, "app/apps/web/.next/static/a.js": true, "app/apps/web/public/icon.svg": true, "deps/node_modules/@nat/linuxglibc-arm64": true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, filepath.FromSlash(c.member))
			built := filepath.Join(dir, ".next")
			write(t, built, map[string]string{"static/a.js": ""})
			write(t, filepath.Join(built, "standalone"), server(c.at))
			write(t, dir, map[string]string{"public/icon.svg": ""})
			res := planNodeImage(t, dir, imageJob{home: home, node: version, platform: hostPlatform(), set: protocol.ImageSettings{Platforms: []string{"linux/arm64"}},
				files: map[string]string{"package.json": `{"name":"web","scripts":{"build":"x"}}`, "package-lock.json": lockV3, "next.config.mjs": `export default { output: "standalone" }`}})
			if said(res) != "" {
				t.Fatal(said(res))
			}
			out, log, err := layOut(t, env, home, dir, action(res, "web:node:image:linux-arm64"), built)
			if err != nil {
				t.Fatalf("%v\n%s", err, log)
			}
			isThere(t, out, c.want)
			if !strings.Contains(log, "@nat/darwin-arm64: replaced by") {
				t.Errorf("says nothing of the swap: %s", log)
			}
		})
	}
}

// Each input of the layout moves its key: the build, the lock and settings an install reads, the
// image's platform and C library, and the person's own settings.
func TestServerImageKeys(t *testing.T) {
	files := map[string]string{"package-lock.json": lockV3, "build/index.js": "1", ".npmrc": "",
		"package.json": `{"name":"web","scripts":{"build":"x"},"dependencies":{"a":"1"},"devDependencies":{"@sveltejs/kit":"2","@sveltejs/adapter-node":"5"}}`}
	home := t.TempDir()
	keys := func(edit map[string]string, set protocol.ImageSettings, env map[string]string) map[string]string {
		dir := filepath.Join(t.TempDir(), "web")
		write(t, dir, files)
		e := map[string]string{"HOME": home}
		for k, v := range env {
			e[k] = v
		}
		res := planNodeImage(t, dir, imageJob{files: edit, home: "/n", set: set, env: e})
		if said(res) != "" {
			t.Fatal(said(res))
		}
		return packtest.Keyed{Root: dir, Dir: dir, Env: e}.KeyItems(t, *action(res, "web:node:image:linux-amd64"))["web:node:image:linux-amd64"]
	}
	base := keys(nil, protocol.ImageSettings{}, nil)
	same := func(k map[string]string) bool { return fmt.Sprint(base) == fmt.Sprint(k) }
	if !same(keys(map[string]string{"src/app.ts": "x"}, protocol.ImageSettings{Asked: true}, map[string]string{"npm_config_loglevel": "silent"})) {
		t.Error("a source (the build's input, not the layout's) or a quiet setting moved it")
	}
	for name, k := range map[string]map[string]string{
		"the lock":          keys(map[string]string{"package-lock.json": lockV3 + "\n"}, protocol.ImageSettings{}, nil),
		"a setting":         keys(map[string]string{".npmrc": "legacy-peer-deps=true"}, protocol.ImageSettings{}, nil),
		"a musl base":       keys(nil, protocol.ImageSettings{Base: "node:24-alpine"}, nil),
		"an npm variable":   keys(nil, protocol.ImageSettings{}, map[string]string{"npm_config_registry": "http://x/"}),
		"the person's file": keys(nil, protocol.ImageSettings{}, map[string]string{"npm_config_userconfig": writeTemp(t, "legacy-peer-deps=true")}),
	} {
		if same(k) {
			t.Errorf("%s did not move the key", name)
		}
	}
}

func writeTemp(t *testing.T, text string) string {
	p := filepath.Join(t.TempDir(), "npmrc")
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// On Windows a manager npm installed is a batch file: the image's script starts it through the command
// interpreter (spawnWords), as an install does.
func TestImageInstallsWithABatchFile(t *testing.T) {
	win := protocol.Platform{OS: "windows", Arch: "amd64"}
	for name, lock := range map[string]string{"pnpm": "pnpm-lock.yaml", "yarn": "yarn.lock", "bun": "bun.lock"} {
		t.Run(name, func(t *testing.T) {
			dir, bin := t.TempDir(), filepath.Join(t.TempDir(), "a b & c")
			write(t, dir, map[string]string{lock: "", "build/index.js": "", "package.json": `{"name":"web","scripts":{"build":"x"},"dependencies":{"plain":"1.0.0"}}`})
			write(t, bin, map[string]string{name + ".cmd": "@if not %~1==install exit /b 3\r\n@mkdir node_modules\\plain\r\n@echo {}>node_modules\\plain\\package.json\r\n"})
			pj, err := readPackageJSON(dir)
			if err != nil {
				t.Fatal(err)
			}
			m := &member{id: "web", dir: dir, label: "web", installer: "web", out: Output{Dir: "build", Entry: "build/index.js", Framework: "sveltekit"}, pj: pj, manager: detectManager(dir, pj, Config{})}
			home, _ := nodeHome(t)
			pm, err := findTool(m.manager, map[string]string{"PATH": bin}, win, home, &versionCache{run: func(string, map[string]string) string { return "1.0.0" }})
			if err != nil {
				t.Fatal(err)
			}
			pc := &planCtx{root: dir, plat: win, tokens: map[string]string{"web": "toolchain:node:24.21.0"}, homes: map[string]string{"web": home}}
			acts, _, err := imageOf(m, pc, pm, protocol.Action{ID: "web:node:build"}, protocol.ImageSettings{Platforms: []string{"linux/amd64"}})
			if err != nil {
				t.Fatal(err)
			}
			argv := acts[0].Run.Exec.Argv
			if slices.Contains(argv, "install") {
				t.Errorf("Node is to start the batch file itself: %q", argv[len(argv)-3:])
			}
			if last := argv[len(argv)-1]; !strings.HasPrefix(last, `/d /e:on /v:off /s /c ""`+filepath.Join(bin, name+".cmd")+`" install `) {
				t.Errorf("its line: %q", last)
			}
			if runtime.GOOS != "windows" { // planned for Windows, whose node is node.exe: run with this one
				argv[0] = "${toolchain}/bin/node"
				if _, log, err := layOut(t, []string{"PATH=" + os.Getenv("PATH")}, home, dir, &acts[0], filepath.Join(dir, "build")); err == nil || !strings.Contains(log, "SystemRoot is not set") {
					t.Errorf("without SystemRoot: %v\n%s", err, log)
				}
				return
			}
			out, log, err := layOut(t, os.Environ(), home, dir, &acts[0], filepath.Join(dir, "build"))
			if err != nil {
				t.Fatalf("%v\n%s", err, log)
			}
			isThere(t, out, map[string]bool{"deps/node_modules/plain": true, "app/build/index.js": true})
		})
	}
}
