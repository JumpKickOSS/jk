package nodepack

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/protocol"
)

// Manager is a package manager and the lock file that chose it, as one install root uses it.
type Manager struct {
	Name string // npm, pnpm, yarn, bun
	Lock string // the lock file's name; "" when there is none
	// Berry: Yarn 2 or later (its lock file starts with __metadata), whose install flags and
	// layout differ from Yarn 1's.
	Berry bool
	// Linker is Berry's nodeLinker (.yarnrc.yml): "pnp" (its default), "node-modules" or "pnpm".
	Linker string
	// YarnPath is Berry's yarnPath (.yarnrc.yml): the project's own committed release of Yarn,
	// run with Node, which the person's yarn would run too.
	YarnPath string
	// Pin is the version package.json's packageManager names for this manager ("" when it
	// names none or another manager).
	Pin string
	// Unknown is the manager packageManager names that jk does not drive, "" for none.
	Unknown string
	// Dir is the install root's directory.
	Dir string
}

// lockFiles are the lock files by manager, in the order a directory is searched.
var lockFiles = []struct{ file, manager string }{
	{"pnpm-lock.yaml", "pnpm"},
	{"yarn.lock", "yarn"},
	{"bun.lock", "bun"},
	{"bun.lockb", "bun"},
	{"package-lock.json", "npm"},
	{"npm-shrinkwrap.json", "npm"},
}

// managers are the package managers the pack drives.
var managers = []string{"npm", "pnpm", "yarn", "bun"}

// detectManager is the package manager of the install root dir: the lock file's, else
// packageManager's name, else [node] package-manager, else npm.
func detectManager(dir string, pj *PackageJSON, cfg Config) Manager {
	m := Manager{Dir: dir}
	for _, l := range lockFiles {
		if osfile.IsFile(filepath.Join(dir, l.file)) {
			m.Name, m.Lock = l.manager, l.file
			break
		}
	}
	pinName, pinVersion := "", ""
	if pj.PackageManager != "" {
		pinName, pinVersion, _ = strings.Cut(pj.PackageManager, "@")
		pinVersion, _, _ = strings.Cut(pinVersion, "+") // the integrity hash corepack checks
	}
	if m.Name == "" {
		m.Name = cfg.PackageManager
		if m.Name == "" {
			m.Name = pinName
		}
		if m.Name == "" {
			m.Name = "npm"
		}
	}
	if pinName == m.Name {
		m.Pin = pinVersion
	}
	if pinName != "" && !slices.Contains(managers, pinName) {
		m.Unknown = pinName
	}
	if m.Name == "yarn" {
		m.Berry = berryLock(filepath.Join(dir, "yarn.lock")) || (m.Lock == "" && m.Pin != "" && !strings.HasPrefix(m.Pin, "1."))
		if m.Berry {
			rc := readYarnrc(filepath.Join(dir, ".yarnrc.yml"))
			m.Linker, m.YarnPath = rc["nodeLinker"], rc["yarnPath"]
			if m.Linker == "" {
				m.Linker = "pnp"
			}
		}
	}
	return m
}

// instead is the manager to name in place of an Unknown one: the lock file's, else npm.
func (m Manager) instead() string {
	if m.Lock == "" {
		return "npm"
	}
	return m.Name
}

// berryLock reports whether a yarn.lock is Yarn 2 or later's (its __metadata block).
func berryLock(p string) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for i := 0; i < 20 && s.Scan(); i++ {
		if strings.HasPrefix(s.Text(), "__metadata:") {
			return true
		}
	}
	return false
}

// readYarnrc reads the top-level scalar keys of a .yarnrc.yml (key: value), unquoted.
func readYarnrc(p string) map[string]string {
	out := map[string]string{}
	b, err := os.ReadFile(p)
	if err != nil {
		return out
	}
	for _, l := range strings.Split(string(b), "\n") {
		if l == "" || l[0] == ' ' || l[0] == '\t' || l[0] == '#' {
			continue
		}
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		out[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
	}
	return out
}

// installMarker is the file the manager's install writes that says what it installed, relative
// to the install root: jkd keeps only its digest (store digest), so a deleted or replaced install
// is a miss and the install runs, while the builds' own writes below node_modules (a
// tsbuildinfo, a bundler's cache) leave it current. Bun writes none of its own: jk's wrapper
// writes one after a good install (bunInstallScript).
func (m Manager) installMarker() string {
	switch m.Name {
	case "pnpm":
		return "node_modules/.modules.yaml"
	case "yarn":
		switch {
		case !m.Berry:
			return "node_modules/.yarn-integrity"
		case m.Linker == "pnp":
			return ".pnp.cjs"
		default:
			return "node_modules/.yarn-state.yml"
		}
	case "bun":
		return "node_modules/.jk-bun-install"
	}
	return "node_modules/.package-lock.json"
}

// installArgs are the manager's install of exactly what the lock file names.
func (m Manager) installArgs() []string {
	switch m.Name {
	case "pnpm":
		return []string{"install", "--frozen-lockfile", "--prefer-offline"}
	case "yarn":
		if m.Berry {
			return []string{"install", "--immutable"}
		}
		return []string{"install", "--frozen-lockfile", "--prefer-offline", "--non-interactive"}
	case "bun":
		return []string{"install", "--frozen-lockfile"}
	}
	return []string{"ci", "--no-audit", "--no-fund", "--prefer-offline"}
}

// offline makes args, the install's, and env those of an install that asks the network nothing and
// says so of what it lacks: jk's own offline runs. Bun has no such setting.
func (m Manager) offline(args []string, env map[string]string) ([]string, map[string]string) {
	args, env = slices.Clone(args), maps.Clone(env)
	if env == nil {
		env = map[string]string{}
	}
	env["COREPACK_ENABLE_NETWORK"] = "0"
	if m.Name == "yarn" && m.Berry {
		env["YARN_ENABLE_NETWORK"] = "0"
	}
	for i, a := range args {
		if a == "--prefer-offline" {
			args[i] = "--offline"
		}
	}
	return args, env
}

// offlineMiss matches what the managers and corepack say of a package they may not fetch.
const offlineMiss = `ENOTCACHED|ERR_PNPM_NO_OFFLINE_|Can't make a request in offline mode|YN0080|Network access disabled by the environment`

// installConfig are the files beside the lock that change what an install writes: the
// managers' settings, pnpm's workspace file and hooks, patches.
var installConfig = []string{".npmrc", ".yarnrc", ".yarnrc.yml", "pnpm-workspace.yaml", ".pnpmfile.cjs", "bunfig.toml", "patches/**", ".yarn/patches/**", ".yarn/releases/**", ".yarn/plugins/**"}

// pmTool is how the manager is started: its command's first words, what it adds to the
// environment, and its identity in action keys.
type pmTool struct {
	argv     []string
	env      map[string]string
	identity string
	viaNode  bool // argv starts with the bound Node (a yarnPath release, corepack, Bun's wrapper)
}

// On Windows npm and corepack run as the bound Node with their scripts, which is what their .cmd
// launchers run (and what bin/npm and bin/corepack link to elsewhere): no command interpreter
// between jk and the manager, so an argument reaches it whatever it holds, and one Node start
// fewer per run (npm.cmd starts Node once to ask for the global prefix before the real run).
const (
	npmCLI     = "${toolchain}/node_modules/npm/bin/npm-cli.js"
	corepackJS = "${toolchain}/node_modules/corepack/dist/corepack.js"
)

// toolError is why a manager cannot be started, with the whole remedy.
type toolError struct{ msg string }

func (e *toolError) Error() string { return e.msg }

// corepackShims are the commands a script finds a corepack-run manager under, by file name: the
// manager's own name, handed to the bound Node's corepack (JK_COREPACK, and on Windows the Node
// that runs it), as a shell where the manager is installed has it. A script calls its manager by name.
func corepackShims(name string) map[string]string {
	return map[string]string{
		name:          "#!/bin/sh\nexec \"$JK_COREPACK\" " + name + " \"$@\"\n",
		name + ".cmd": "@\"%JK_COREPACK_NODE%\" \"%JK_COREPACK%\" " + name + " %*\r\n",
	}
}

// corepackEnv is the environment of a manager started through corepack: its shims, written below
// cacheDir, stand first on PATH ("" for no cache directory: none), then the bound Node.
func corepackEnv(name, cacheDir string, env map[string]string, plat protocol.Platform) (map[string]string, error) {
	out := map[string]string{"COREPACK_ENABLE_DOWNLOAD_PROMPT": "0", "COREPACK_ENABLE_STRICT": "0"}
	if cacheDir == "" {
		return out, nil
	}
	dir := filepath.Join(cacheDir, "corepack", name)
	for f, body := range corepackShims(name) {
		if b, err := os.ReadFile(filepath.Join(dir, f)); err == nil && string(b) == body {
			continue
		}
		if err := cas.WriteFileAtomic(filepath.Join(dir, f), []byte(body), 0o755); err != nil {
			return nil, err
		}
	}
	bin, sep := "${toolchain}/bin", ":"
	out["JK_COREPACK"] = "${toolchain}/bin/corepack"
	if plat.OS == "windows" {
		bin, sep = "${toolchain}", ";"
		out["JK_COREPACK_NODE"], out["JK_COREPACK"] = tool(plat, "node"), corepackJS
	}
	out["PATH"] = strings.Join([]string{dir, bin, env["PATH"]}, sep)
	return out, nil
}

// findTool is how the install root's manager is started: npm from the bound Node; Yarn from the
// project's yarnPath release; else the manager the person's shell runs (PATH, then the
// managers' own install directories); else, when packageManager pins it and the bound Node has
// corepack, through corepack. nodeHome is the bound Node's home, cacheDir where the pack may write.
func findTool(m Manager, env map[string]string, plat protocol.Platform, nodeHome, cacheDir string, versions *versionCache) (pmTool, error) {
	if m.Name == "npm" {
		if plat.OS == "windows" {
			return pmTool{argv: []string{tool(plat, "node"), npmCLI}, identity: "npm", viaNode: true}, nil
		}
		return pmTool{argv: []string{tool(plat, "npm")}, identity: "npm"}, nil
	}
	if m.YarnPath != "" {
		release := m.YarnPath
		if !filepath.IsAbs(release) {
			release = filepath.Join(m.Dir, filepath.FromSlash(release))
		}
		return pmTool{argv: []string{tool(plat, "node"), release}, identity: "yarnPath " + m.YarnPath, viaNode: true}, nil
	}
	if exe := lookManager(m.Name, env, plat); exe != "" {
		v := versions.version(exe, env)
		if v == "" {
			return pmTool{}, &toolError{fmt.Sprintf("%s --version did not answer a version; reinstall %s, or pin it in package.json (\"packageManager\": \"%s@<version>\") for Node's corepack to run", exe, m.Name, m.Name)}
		}
		return pmTool{argv: []string{exe}, identity: m.Name + " " + v}, nil
	}
	if m.Pin != "" && m.Name != "bun" && corepack(nodeHome, plat) {
		cenv, err := corepackEnv(m.Name, cacheDir, env, plat)
		if err != nil {
			return pmTool{}, fmt.Errorf("%s's command for its scripts could not be written: %w", m.Name, err)
		}
		t := pmTool{argv: []string{"${toolchain}/bin/corepack", m.Name}, identity: m.Name + " " + m.Pin, env: cenv}
		if plat.OS == "windows" {
			t.argv, t.viaNode = []string{tool(plat, "node"), corepackJS, m.Name}, true
		}
		return t, nil
	}
	install := map[string]string{
		"pnpm": "install pnpm (https://pnpm.io/installation)",
		"yarn": "install Yarn (https://yarnpkg.com/getting-started/install)",
		"bun":  "install Bun (https://bun.sh)",
	}[m.Name]
	why := m.Name + " is named by package.json's packageManager"
	if m.Lock != "" {
		why = m.Lock + " names " + m.Name
	}
	if m.Name == "bun" {
		return pmTool{}, &toolError{fmt.Sprintf("%s, which is not on PATH: %s and run jk again", why, install)}
	}
	if m.Pin != "" { // Node has shipped without corepack since 25
		return pmTool{}, &toolError{fmt.Sprintf("%s, which is not on PATH, and this Node has no corepack to fetch %s %s with: %s, or corepack (npm install -g corepack && corepack enable), and run jk again", why, m.Name, m.Pin, install)}
	}
	return pmTool{}, &toolError{fmt.Sprintf("%s, which is not on PATH: %s, or pin it in package.json (\"packageManager\": \"%s@<version>\") for Node's corepack to fetch", why, install, m.Name)}
}

// lookManager is the manager's executable the person's shell runs: the first on PATH, else in
// the manager's own install directory (PNPM_HOME, BUN_INSTALL, ~/.bun/bin); "" when none.
func lookManager(name string, env map[string]string, plat protocol.Platform) string {
	exts := []string{""}
	if plat.OS == "windows" {
		exts = []string{".exe", ".cmd"}
	}
	dirs := filepath.SplitList(env["PATH"])
	home := env["HOME"]
	if plat.OS == "windows" && env["USERPROFILE"] != "" {
		home = env["USERPROFILE"]
	}
	switch name {
	case "pnpm":
		dirs = append(dirs, env["PNPM_HOME"])
	case "bun":
		if env["BUN_INSTALL"] != "" {
			dirs = append(dirs, filepath.Join(env["BUN_INSTALL"], "bin"))
		}
		if home != "" {
			dirs = append(dirs, filepath.Join(home, ".bun", "bin"))
		}
	}
	for _, d := range dirs {
		if d == "" || !filepath.IsAbs(d) {
			continue
		}
		for _, x := range exts {
			if p := filepath.Join(d, name+x); osfile.IsFile(p) {
				return p
			}
		}
	}
	return ""
}

// corepack reports whether the Node at home ships corepack.
func corepack(home string, plat protocol.Platform) bool {
	if home == "" {
		return false
	}
	if plat.OS == "windows" {
		return osfile.IsFile(filepath.Join(home, filepath.FromSlash(strings.TrimPrefix(corepackJS, "${toolchain}/"))))
	}
	return osfile.IsFile(filepath.Join(home, "bin", "corepack"))
}

// versionCache remembers what an executable's --version answered, by its path, size and time.
type versionCache struct {
	mu   sync.Mutex
	seen map[string]string
	// run answers exe --version (nil: runs it).
	run func(exe string, env map[string]string) string
}

var versionWordRE = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`\d+\.\d+\.\d+[0-9A-Za-z.+-]*`) })

func (c *versionCache) version(exe string, env map[string]string) string {
	fi, err := os.Stat(exe)
	if err != nil {
		return ""
	}
	key := fmt.Sprintf("%s\x00%d\x00%d", exe, fi.Size(), fi.ModTime().UnixNano())
	c.mu.Lock()
	v, ok := c.seen[key]
	c.mu.Unlock()
	if ok {
		return v
	}
	run := c.run
	if run == nil {
		run = runVersion
	}
	v = versionWordRE().FindString(run(exe, env))
	if v == "" {
		return "" // it ran out of time, or did not start: nothing about it to remember
	}
	c.mu.Lock()
	if c.seen == nil {
		c.seen = map[string]string{}
	}
	c.seen[key] = v
	c.mu.Unlock()
	return v
}

// runVersion runs exe --version in the job's environment (PATH, so a manager that is a Node
// script finds Node) in an empty directory, so no project's packageManager redirects it.
func runVersion(exe string, env map[string]string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("", "jk-node-version-")
	if err != nil {
		return ""
	}
	defer os.RemoveAll(dir)
	cmd := proc.CommandContext(ctx, exe, "--version")
	proc.In(cmd, dir)
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cmd.Env = append(cmd.Env, "COREPACK_ENABLE_STRICT=0", "COREPACK_ENABLE_DOWNLOAD_PROMPT=0")
	var out bytes.Buffer
	cmd.Stdout = &out
	if proc.RunGroup(cmd) != nil {
		return ""
	}
	return out.String()
}

// runArgs runs a package.json script with extra arguments, as the manager takes them.
func (m Manager) runArgs(script string, extra []string) []string {
	argv := []string{"run", script}
	if len(extra) == 0 {
		return argv
	}
	if m.Name == "npm" {
		argv = append(argv, "--")
	}
	return append(argv, extra...)
}

// execArgs runs an installed package's executable (node_modules/.bin, or Yarn's PnP map).
func (m Manager) execArgs(bin string, args []string) []string {
	switch m.Name {
	case "npm":
		return append([]string{"exec", "--no", "--", bin}, args...)
	case "pnpm":
		return append([]string{"exec", bin}, args...)
	}
	return append([]string{"run", bin}, args...)
}

// spawnWords is a manager's command as the scripts here that start one from Node take it
// (bunInstallScript, image.js). Node starts no batch file (npm's bun.cmd, pnpm.cmd), so one is a single
// word: the command interpreter's arguments, quoted by jkd's own rules for a batch file.
func spawnWords(argv []string) ([]string, error) {
	if !proc.IsBatch(argv[0]) {
		return argv, nil
	}
	line, err := proc.BatchCommandLine("cmd.exe", argv[0], argv[1:])
	if err != nil {
		return nil, err
	}
	return []string{strings.TrimPrefix(line, `"cmd.exe" `)}, nil // Node writes the program's name itself
}

// bunInstallScript runs Bun's install and, when it succeeds, writes the install marker Bun does
// not write itself: a fresh value each install, so another tree in its place is a miss. It takes
// Bun's command as spawnWords gives it.
const bunInstallScript = `const cp = require("child_process"), fs = require("fs");
const [marker, bun, ...args] = process.argv.slice(1);
if (!args.length && !process.env.SystemRoot) { console.error("SystemRoot is not set, so cmd.exe is not found to run Bun: " + bun); process.exit(1); }
const r = args.length ? cp.spawnSync(bun, args, { stdio: "inherit" })
  : cp.spawnSync(process.env.SystemRoot + "\\System32\\cmd.exe", [bun], { stdio: "inherit", windowsVerbatimArguments: true });
if (r.error) { console.error(r.error.message); process.exit(1); }
if (r.status === 0) { fs.mkdirSync(require("path").dirname(marker), { recursive: true }); fs.writeFileSync(marker, Date.now() + " " + process.pid + "\n"); }
process.exit(r.status === null ? 1 : r.status);`
