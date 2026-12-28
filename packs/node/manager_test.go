package nodepack

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/protocol"
)

// fakeExe writes an executable file name under dir/bin and returns the bin directory.
func fakeExe(t *testing.T, dir string, names ...string) string {
	t.Helper()
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(bin, n), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return bin
}

// Each manager's install: the command that installs exactly what its lock names, the marker it
// leaves (jk's own for Bun, through its wrapper), the identity that keys it, and the way its
// scripts are run.
func TestManagerInstalls(t *testing.T) {
	berryLock := "__metadata:\n  version: 8\n"
	cases := []struct {
		name     string
		files    map[string]string
		path     bool   // the manager is on PATH
		home     bool   // the bound Node has corepack
		argv     string // the install's command, words joined
		marker   string
		identity string
		run      string // the build script's command
		err      string
	}{
		{"npm", map[string]string{"package-lock.json": "{}"}, false, false,
			"${toolchain}/bin/npm ci --no-audit --no-fund --prefer-offline", "node_modules/.package-lock.json", "npm", "${toolchain}/bin/npm run build", ""},
		{"pnpm on PATH", map[string]string{"pnpm-lock.yaml": ""}, true, false,
			"BIN/pnpm install --frozen-lockfile --prefer-offline", "node_modules/.modules.yaml", "pnpm 12.31.0", "BIN/pnpm run build", ""},
		{"yarn 1", map[string]string{"yarn.lock": "# yarn lockfile v1\n"}, true, false,
			"BIN/yarn install --frozen-lockfile --prefer-offline --non-interactive", "node_modules/.yarn-integrity", "yarn 12.31.0", "BIN/yarn run build", ""},
		{"yarn berry with pnp", map[string]string{"yarn.lock": berryLock}, true, false,
			"BIN/yarn install --immutable", ".pnp.cjs", "yarn 12.31.0", "BIN/yarn run build", ""},
		{"yarn berry's committed release", map[string]string{"yarn.lock": berryLock, ".yarnrc.yml": "nodeLinker: node-modules\nyarnPath: .yarn/releases/yarn-4.19.0.cjs\n"}, false, false,
			"${toolchain}/bin/node DIR/.yarn/releases/yarn-4.19.0.cjs install --immutable", "node_modules/.yarn-state.yml", "yarnPath .yarn/releases/yarn-4.19.0.cjs", "${toolchain}/bin/node DIR/.yarn/releases/yarn-4.19.0.cjs run build", ""},
		{"bun through jk's wrapper", map[string]string{"bun.lock": ""}, true, false,
			"${toolchain}/bin/node -e SCRIPT node_modules/.jk-bun-install BIN/bun install --frozen-lockfile", "node_modules/.jk-bun-install", "bun 12.31.0", "BIN/bun run build", ""},
		{"pnpm pinned, through corepack", map[string]string{"pnpm-lock.yaml": "", "package.json": `{"packageManager":"pnpm@12.31.0","scripts":{"build":"b"}}`}, false, true,
			"${toolchain}/bin/corepack pnpm install --frozen-lockfile --prefer-offline", "node_modules/.modules.yaml", "pnpm 12.31.0", "${toolchain}/bin/corepack pnpm run build", ""},
		{"pnpm pinned, no corepack", map[string]string{"pnpm-lock.yaml": "", "package.json": `{"packageManager":"pnpm@12.31.0","scripts":{"build":"b"}}`}, false, false,
			"", "", "", "", `pnpm-lock.yaml names pnpm, which is not on PATH, and this Node has no corepack to fetch pnpm 12.31.0 with: install pnpm (https://pnpm.io/installation), or corepack (npm install -g corepack && corepack enable), and run jk again`},
		{"pnpm neither pinned nor there", map[string]string{"pnpm-lock.yaml": ""}, false, false,
			"", "", "", "", `pnpm-lock.yaml names pnpm, which is not on PATH: install pnpm (https://pnpm.io/installation), or pin it in package.json ("packageManager": "pnpm@<version>") for Node's corepack to fetch`},
		{"bun absent", map[string]string{"bun.lock": ""}, false, true,
			"", "", "", "", "bun.lock names bun, which is not on PATH: install Bun (https://bun.sh) and run jk again"},
		{"no lock", map[string]string{"package.json": `{"packageManager":"yarn@1.22.22","scripts":{"build":"b"}}`}, true, false,
			"", "", "", "", "no yarn.lock: run yarn install once and commit the lock"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir, tools := t.TempDir(), t.TempDir()
			files := map[string]string{"package.json": `{"scripts":{"build":"b"}}`}
			for k, v := range c.files {
				files[k] = v
			}
			write(t, dir, files)
			env := map[string]string{"PATH": t.TempDir()}
			bin := ""
			if c.path {
				bin = fakeExe(t, tools, "pnpm", "yarn", "bun")
				env["PATH"] = bin
			}
			home := t.TempDir()
			if c.home {
				fakeExe(t, home, "corepack")
			}
			p := New(Options{})
			p.versions.run = func(string, map[string]string) string { return "12.31.0\n" }
			if _, err := p.memberRead(context.Background(), protocol.MemberReadParams{Member: "web", Dir: dir}); err != nil {
				t.Fatal(err)
			}
			res, err := p.plan(protocol.PlanParams{Verb: "build", Platform: protocol.Platform{OS: "linux", Arch: "amd64"}, Env: env,
				Members:    []protocol.PlanInput{{Member: "web", Dir: dir}},
				Toolchains: []protocol.BoundToolchain{{Member: "web", Toolchain: "toolchain:node:24.21.0", Home: home}}})
			if err != nil {
				t.Fatal(err)
			}
			if c.err != "" {
				if len(res.Actions) != 0 || len(res.Diagnostics) != 1 || res.Diagnostics[0].Severity != protocol.SeverityError || !strings.Contains(res.Diagnostics[0].Message, c.err) {
					t.Fatalf("want the error %q: actions %d, diags %+v", c.err, len(res.Actions), res.Diagnostics)
				}
				return
			}
			norm := func(argv []string) string {
				s := strings.Join(argv, " ")
				s = strings.ReplaceAll(s, bunInstallScript, "SCRIPT")
				if bin != "" {
					s = strings.ReplaceAll(s, bin, "BIN")
				}
				// The job is a Unix one's; on a Windows host the paths the pack joins take its
				// separator.
				return filepath.ToSlash(strings.ReplaceAll(s, dir, "DIR"))
			}
			install, build := res.Actions[0], res.Actions[1]
			if got := norm(install.Run.Exec.Argv); got != c.argv {
				t.Errorf("install %q, want %q", got, c.argv)
			}
			// npm's tree is restored from the cache, judged by its marker; the other managers'
			// trees are their own stores', kept by the marker's digest, and still judged by it
			// (Yarn's Plug'n'Play has no tree: its marker alone).
			if o := install.Outputs[0]; !o.Optional || (o.Store == protocol.StoreMarked) != (c.name == "npm") ||
				(strings.HasPrefix(c.marker, "node_modules/") && (o.Path != "node_modules" || o.Kind != "dir" || o.Marker != c.marker)) ||
				(!strings.HasPrefix(c.marker, "node_modules/") && (o.Path != c.marker || o.Marker != "")) {
				t.Errorf("install output %+v, want the marker %s", o, c.marker)
			}
			if !slices.ContainsFunc(install.Key.Material, func(k protocol.KeyItem) bool { return k.Name == "manager" && *k.Value == c.identity }) {
				t.Errorf("install key %+v, want manager %q", install.Key.Material, c.identity)
			}
			if got := norm(build.Run.Exec.Argv); got != c.run {
				t.Errorf("build %q, want %q", got, c.run)
			}
			if !slices.ContainsFunc(build.Key.Material, func(k protocol.KeyItem) bool { return k.Name == "manager" && *k.Value == c.identity }) {
				t.Errorf("build key %+v, want manager %q", build.Key.Material, c.identity)
			}
		})
	}
}

// The manager the person's shell runs: PATH first, then the managers' own install directories;
// its --version is asked once per executable.
func TestLookManager(t *testing.T) {
	home, tools := t.TempDir(), t.TempDir()
	fakeExe(t, filepath.Join(home, ".bun"), "bun")
	bin := fakeExe(t, tools, "pnpm")
	plat := protocol.Platform{OS: "linux", Arch: "amd64"}
	if got := lookManager("pnpm", map[string]string{"PATH": "relative/dir" + string(filepath.ListSeparator) + bin}, plat); got != filepath.Join(bin, "pnpm") {
		t.Errorf("pnpm: %q", got)
	}
	if got := lookManager("bun", map[string]string{"PATH": bin, "HOME": home}, plat); got != filepath.Join(home, ".bun", "bin", "bun") {
		t.Errorf("bun from ~/.bun/bin: %q", got)
	}
	if got := lookManager("pnpm", map[string]string{"PNPM_HOME": bin}, plat); got != filepath.Join(bin, "pnpm") {
		t.Errorf("pnpm from PNPM_HOME: %q", got)
	}
	if got := lookManager("yarn", map[string]string{"PATH": bin}, plat); got != "" {
		t.Errorf("yarn: %q", got)
	}
	// Windows: the launcher npm installs beside a manager (pnpm.cmd), after an .exe.
	winBin := fakeExe(t, t.TempDir(), "pnpm.cmd", "pnpm")
	if got := lookManager("pnpm", map[string]string{"PATH": winBin}, protocol.Platform{OS: "windows", Arch: "amd64"}); got != filepath.Join(winBin, "pnpm.cmd") {
		t.Errorf("pnpm.cmd on Windows: %q", got)
	}
	asked := 0
	c := versionCache{run: func(string, map[string]string) string { asked++; return "pnpm 12.31.0\n" }}
	for range 3 {
		if v := c.version(filepath.Join(bin, "pnpm"), nil); v != "12.31.0" {
			t.Fatalf("version %q", v)
		}
	}
	if asked != 1 {
		t.Fatalf("--version asked %d times", asked)
	}
}

// A manager that did not answer (a busy machine) is asked again; one that did is not.
func TestVersionCacheForgetsNoAnswer(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "pnpm")
	if err := os.WriteFile(exe, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	answers := []string{"", "12.28.0\n", "13.0.0\n"}
	c := versionCache{run: func(string, map[string]string) string {
		a := answers[0]
		answers = answers[1:]
		return a
	}}
	for i, want := range []string{"", "12.28.0", "12.28.0"} {
		if got := c.version(exe, nil); got != want {
			t.Errorf("ask %d: version %q, want %q", i, got, want)
		}
	}
}

func TestRunAndExecArgs(t *testing.T) {
	cases := []struct {
		m         Manager
		run, exec string
	}{
		{Manager{Name: "npm"}, "run test -- -t x", "exec --no -- vitest related a.ts"},
		{Manager{Name: "pnpm"}, "run test -t x", "exec vitest related a.ts"},
		{Manager{Name: "yarn", Berry: true}, "run test -t x", "run vitest related a.ts"},
		{Manager{Name: "bun"}, "run test -t x", "run vitest related a.ts"},
	}
	for _, c := range cases {
		if got := strings.Join(c.m.runArgs("test", []string{"-t", "x"}), " "); got != c.run {
			t.Errorf("%s run: %q, want %q", c.m.Name, got, c.run)
		}
		if got := strings.Join(c.m.execArgs("vitest", []string{"related", "a.ts"}), " "); got != c.exec {
			t.Errorf("%s exec: %q, want %q", c.m.Name, got, c.exec)
		}
	}
	if got := strings.Join((Manager{Name: "npm"}).runArgs("build", nil), " "); got != "run build" {
		t.Errorf("no extra arguments: %q", got)
	}
}

// TestFindToolWindows: on Windows npm and corepack start as the bound Node with their scripts,
// never through their .cmd launchers (and so never through cmd.exe).
func TestFindToolWindows(t *testing.T) {
	win := protocol.Platform{OS: "windows", Arch: "amd64"}
	withJS := t.TempDir()
	if err := os.MkdirAll(filepath.Join(withJS, "node_modules", "corepack", "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(withJS, "node_modules", "corepack", "dist", "corepack.js"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	launcherOnly := t.TempDir()
	if err := os.WriteFile(filepath.Join(launcherOnly, "corepack.cmd"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		m    Manager
		plat protocol.Platform
		home string
		want string // argv joined; "" when no tool is found
	}{
		{"npm", Manager{Name: "npm"}, win, withJS, "${toolchain}/node.exe ${toolchain}/node_modules/npm/bin/npm-cli.js"},
		{"npm elsewhere", Manager{Name: "npm"}, protocol.Platform{OS: "linux", Arch: "amd64"}, withJS, "${toolchain}/bin/npm"},
		{"pinned pnpm through corepack", Manager{Name: "pnpm", Pin: "12.31.0"}, win, withJS, "${toolchain}/node.exe ${toolchain}/node_modules/corepack/dist/corepack.js pnpm"},
		{"a corepack launcher without its script", Manager{Name: "pnpm", Pin: "12.31.0"}, win, launcherOnly, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			tl, err := findTool(c.m, map[string]string{"PATH": t.TempDir()}, c.plat, c.home, "", &versionCache{})
			got := strings.Join(tl.argv, " ")
			if c.want == "" {
				if err == nil {
					t.Fatalf("got %q, want no tool", got)
				}
				return
			}
			if err != nil || got != c.want {
				t.Fatalf("got %q, %v; want %q", got, err, c.want)
			}
			if c.plat.OS == "windows" && !tl.viaNode {
				t.Error("not marked as started through Node")
			}
		})
	}
}

// TestBunBatchFile: npm installs Bun on Windows as bun.cmd, which Node starts only through the command
// interpreter: the wrapper runs it whatever its directory is called, passes its exit code on and
// writes the marker after a good install only. A bun.exe beside it is still taken first.
func TestBunBatchFile(t *testing.T) {
	win := protocol.Platform{OS: "windows", Arch: "amd64"}
	root := t.TempDir()
	bin := filepath.Join(root, "a b & echo %PATH% (x)")
	write(t, root, map[string]string{filepath.Base(bin) + "/bun.cmd": "@echo %~1 %~2>ran.txt\r\n@exit /b %BUN_EXIT%\r\n"})
	exe := lookManager("bun", map[string]string{"PATH": bin}, win)
	if exe != filepath.Join(bin, "bun.cmd") {
		t.Fatalf("found %q", exe)
	}
	words, err := spawnWords([]string{exe, "install", "--frozen-lockfile"})
	want := `/d /e:on /v:off /s /c ""` + strings.ReplaceAll(exe, "%", "%%cd:~,%") + `" install --frozen-lockfile"`
	if err != nil || len(words) != 1 || words[0] != want {
		t.Fatalf("%q, %v; want %q", words, err, want)
	}
	if words, err := spawnWords([]string{"/x/bun.exe", "install"}); err != nil || !slices.Equal(words, []string{"/x/bun.exe", "install"}) {
		t.Errorf("an executable: %q, %v", words, err)
	}
	if _, err := spawnWords([]string{"/a\nb/bun.cmd", "install"}); err == nil {
		t.Error("a line break in the path is passed on")
	}

	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node on PATH")
	}
	if runtime.GOOS != "windows" { // the interpreter runs on Windows alone; elsewhere there is no SystemRoot
		cmd := exec.Command(node, append([]string{"-e", bunInstallScript, "marker"}, words...)...)
		cmd.Dir, cmd.Env = t.TempDir(), []string{"PATH=" + os.Getenv("PATH")}
		if out, err := cmd.CombinedOutput(); err == nil || !strings.HasPrefix(string(out), "SystemRoot is not set") {
			t.Errorf("without SystemRoot: %v, %s", err, out)
		}
		return
	}
	for _, code := range []string{"3", "0"} {
		dir := t.TempDir()
		cmd := exec.Command(node, append([]string{"-e", bunInstallScript, "node_modules/.jk-bun-install"}, words...)...)
		cmd.Dir, cmd.Env = dir, append(os.Environ(), "BUN_EXIT="+code)
		out, _ := cmd.CombinedOutput()
		if got := strconv.Itoa(cmd.ProcessState.ExitCode()); got != code {
			t.Errorf("exit %s, want %s: %s", got, code, out)
		}
		if ran, _ := os.ReadFile(filepath.Join(dir, "ran.txt")); strings.TrimSpace(string(ran)) != "install --frozen-lockfile" {
			t.Errorf("bun.cmd was given %q: %s", ran, out)
		}
		if marked := osfile.IsFile(filepath.Join(dir, "node_modules", ".jk-bun-install")); marked != (code == "0") {
			t.Errorf("exit %s: marker written %v", code, marked)
		}
	}
}

// TestCorepackManagerForScripts: a manager jk starts through the bound Node's corepack is on the PATH
// of its scripts under its own name (a script that calls "pnpm type-check"), before the person's own
// PATH, and hands its arguments to that corepack; on Windows as a .cmd that starts it with the Node.
func TestCorepackManagerForScripts(t *testing.T) {
	m := Manager{Name: "pnpm", Pin: "12.31.0"}
	cache, person := t.TempDir(), t.TempDir()
	home := t.TempDir()
	write(t, home, map[string]string{"node_modules/corepack/dist/corepack.js": ""})
	fakeExe(t, home, "corepack")
	for _, c := range []struct {
		os, sep string
		path    string // after the shims' directory
		env     map[string]string
	}{
		{"linux", ":", "${toolchain}/bin:" + person, map[string]string{"JK_COREPACK": "${toolchain}/bin/corepack"}},
		{"windows", ";", "${toolchain};" + person, map[string]string{"JK_COREPACK": corepackJS, "JK_COREPACK_NODE": "${toolchain}/node.exe"}},
	} {
		tl, err := findTool(m, map[string]string{"PATH": person}, protocol.Platform{OS: c.os, Arch: "amd64"}, home, cache, &versionCache{})
		if err != nil {
			t.Fatal(err)
		}
		if want := filepath.Join(cache, "corepack", "pnpm") + c.sep + c.path; tl.env["PATH"] != want {
			t.Errorf("%s: PATH %q, want %q", c.os, tl.env["PATH"], want)
		}
		for k, v := range c.env {
			if tl.env[k] != v {
				t.Errorf("%s: %s %q, want %q", c.os, k, tl.env[k], v)
			}
		}
	}
	cmd, err := os.ReadFile(filepath.Join(cache, "corepack", "pnpm", "pnpm.cmd"))
	if err != nil || string(cmd) != "@\"%JK_COREPACK_NODE%\" \"%JK_COREPACK%\" pnpm %*\r\n" {
		t.Errorf("the Windows command %q %v", cmd, err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	said := filepath.Join(t.TempDir(), "corepack")
	if err := os.WriteFile(said, []byte("#!/bin/sh\nfor a; do echo \"<$a>\"; done\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	run := exec.Command("/bin/sh", "-c", `pnpm type-check "a b"`)
	run.Env = []string{"JK_COREPACK=" + said, "PATH=" + filepath.Join(cache, "corepack", "pnpm") + ":/usr/bin:/bin"}
	if out, err := run.CombinedOutput(); err != nil || string(out) != "<pnpm>\n<type-check>\n<a b>\n" {
		t.Errorf("the script's pnpm: %q %v", out, err)
	}
}

// TestNoLockRemedy: the command named makes the lock even where the project's .npmrc turns it off.
func TestNoLockRemedy(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, map[string]string{"package.json": `{"scripts":{"build":"b"}}`, ".npmrc": "package-lock=false\n"})
	res := readAndPlan(t, dir, "", "build", nil, nil)
	if want := "no package-lock.json: run npm install --package-lock once and commit the lock"; len(res.Diagnostics) != 1 || !strings.Contains(res.Diagnostics[0].Message, want) {
		t.Errorf("%+v, want %q", res.Diagnostics, want)
	}
}

// An offline install asks the network nothing, its command's key as the online one's, and what it
// lacks is said as jk's answer whatever the manager advises.
func TestOfflineInstall(t *testing.T) {
	for _, c := range []struct {
		name, lock, text string
		argv, env        string // of the offline command
		says             string // what the manager writes of a package it lacks
	}{
		{"npm", "package-lock.json", "{}", "npm ci --no-audit --no-fund --offline", "", "npm error code ENOTCACHED"},
		{"pnpm", "pnpm-lock.yaml", "", "pnpm install --frozen-lockfile --offline", "", " ERR_PNPM_NO_OFFLINE_TARBALL  A package is missing from the store"},
		{"yarn", "yarn.lock", "# yarn lockfile v1\n", "yarn install --frozen-lockfile --offline --non-interactive", "", `error Error: Can't make a request in offline mode ("https://r.invalid/a.tgz")`},
		{"yarn", "yarn.lock", "__metadata:\n  version: 8\n", "yarn install --immutable", "YARN_ENABLE_NETWORK", "YN0080: a@npm:1.0.0: Request to 'https://r.invalid/a' has been blocked"},
	} {
		dir := t.TempDir()
		write(t, dir, map[string]string{"package.json": `{"scripts":{"build":"b"}}`, c.lock: c.text})
		p := New(Options{})
		p.versions.run = func(string, map[string]string) string { return "12.31.0\n" }
		if _, err := p.memberRead(context.Background(), protocol.MemberReadParams{Member: "web", Dir: dir}); err != nil {
			t.Fatal(err)
		}
		install := func(offline bool) protocol.Action {
			res, err := p.plan(protocol.PlanParams{Verb: "build", Platform: protocol.Platform{OS: "linux", Arch: "amd64"},
				Env: map[string]string{"PATH": fakeExe(t, t.TempDir(), "pnpm", "yarn")}, Request: &protocol.BuildRequest{Offline: offline},
				Members:    []protocol.PlanInput{{Member: "web", Dir: dir}},
				Toolchains: []protocol.BoundToolchain{{Member: "web", Toolchain: "toolchain:node:24.21.0", Home: t.TempDir()}}})
			if err != nil || len(res.Actions) == 0 {
				t.Fatalf("%s: %v %+v", c.name, err, res.Diagnostics)
			}
			return res.Actions[0]
		}
		on, off := install(false), install(true)
		if got := strings.Join(off.Run.Exec.Argv, " "); !strings.HasSuffix(got, c.argv) {
			t.Errorf("%s: %q, want %q", c.name, got, c.argv)
		}
		if off.Run.Exec.Env["COREPACK_ENABLE_NETWORK"] != "0" || c.env != "" && off.Run.Exec.Env[c.env] != "0" {
			t.Errorf("%s: env %v", c.name, off.Run.Exec.Env)
		}
		if on.Run.Exec.Env["COREPACK_ENABLE_NETWORK"] != "" || len(on.Run.Exec.Problems) != 0 {
			t.Errorf("%s: an online install is offline: %+v", c.name, on.Run.Exec)
		}
		if !reflect.DeepEqual(on.Key, off.Key) {
			t.Errorf("%s: keyed %+v online and %+v offline", c.name, on.Key, off.Key)
		}
		if ps := off.Run.Exec.Problems; len(ps) != 1 || !regexp.MustCompile(ps[0].Regexp).MatchString(c.says) || !strings.Contains(ps[0].Message, "jk is offline and ") || !strings.Contains(ps[0].Message, protocol.OnlineOnce) {
			t.Errorf("%s: %+v says nothing of %q", c.name, ps, c.says)
		}
	}
}
