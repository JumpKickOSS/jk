package nodepack

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// PackageJSON is what the pack reads of a package.json.
type PackageJSON struct {
	Name            string            `json:"name"`
	Version         string            `json:"version"`
	Scripts         map[string]string `json:"scripts"`
	Dependencies    map[string]string `json:"dependencies"`
	DevDependencies map[string]string `json:"devDependencies"`
	PackageManager  string            `json:"packageManager"`
	Engines         struct {
		Node string `json:"node"`
	} `json:"engines"`
	Workspaces json.RawMessage `json:"workspaces"`
}

// depends reports whether the package names dep among its dependencies or devDependencies.
func (p *PackageJSON) depends(dep string) bool {
	_, a := p.Dependencies[dep]
	_, b := p.DevDependencies[dep]
	return a || b
}

// Config is the [node] table of a member's jk.toml. version is also the key jkd reads as the
// member's toolchain request; the rest is the pack's.
type Config struct {
	Version any `json:"version,omitempty"`
	// Out is the directory the build writes, relative to the member (default: the framework's).
	Out string `json:"out,omitempty"`
	// Build and Test name the package.json scripts the build and the tests run ("build", "test").
	Build string `json:"build,omitempty"`
	Test  string `json:"test,omitempty"`
	// PackageManager names the manager when no lock file does ("npm").
	PackageManager string `json:"package-manager,omitempty"`
}

// unsupportedKeys are keys of the Java-only jk's [node] table this pack does not act on yet: each
// is a warning, never silence. dir belongs to a JVM module's own table ([java.node]).
var unsupportedKeys = map[string]string{
	"framework":      "the framework is read from the project's files",
	"install":        "the install runs the package manager's frozen install",
	"dev":            "jk dev does not start Node dev servers yet",
	"dev-port":       "jk dev does not start Node dev servers yet",
	"start":          "jk run starts only a server the framework names (Next.js standalone, SvelteKit adapter-node, Nuxt)",
	"classpath-root": "a JVM member takes the static files under static/",
	"webapp-root":    "a war's web content is not taken from a Node member yet",
	"env-prefixes":   "the build is keyed on NODE_ENV and the VITE_, NEXT_PUBLIC_, NUXT_PUBLIC_ and PUBLIC_ variables",
	"inputs":         "the build's inputs are the member's files",
	"steps":          "extra Node steps are not run yet",
	"exports":        "exports are not read yet",
	"skip":           "the front end is always built",
	"workspace":      "a member's Node version is its own or the workspace root's [node] version",
	"dir":            "a front end in a subdirectory is a member of its own",
}

// parseConfig decodes the [node] table: the known keys, a warning per key the pack does not act
// on, an error for any other.
func parseConfig(raw json.RawMessage) (Config, []string, error) {
	var cfg Config
	if len(raw) == 0 {
		return cfg, nil, nil
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(raw, &all); err != nil {
		return cfg, nil, fmt.Errorf("[node]: %v", err)
	}
	known := map[string]bool{"version": true, "out": true, "build": true, "test": true, "package-manager": true}
	var warn []string
	for _, k := range sortedKeys(all) {
		if known[k] {
			continue
		}
		if why, ok := unsupportedKeys[k]; ok {
			warn = append(warn, fmt.Sprintf("[node] %s is not supported by the node pack yet (%s); it is ignored", k, why))
			delete(all, k)
			continue
		}
		return cfg, nil, fmt.Errorf("[node] %s: not a key of the node pack's table (keys: build, out, package-manager, test, version)", k)
	}
	b, _ := json.Marshal(all)
	if err := json.Unmarshal(b, &cfg); err != nil {
		return cfg, nil, fmt.Errorf("[node]: %v", err)
	}
	if cfg.Out != "" && !safeRel(cfg.Out) {
		return cfg, nil, fmt.Errorf("[node] out = %q: a path inside the member", cfg.Out)
	}
	return cfg, warn, nil
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// safeRel reports whether p is a relative slash path that stays inside its base.
func safeRel(p string) bool {
	c := path.Clean(filepath.ToSlash(p))
	return c != "." && c != ".." && !strings.HasPrefix(c, "../") && !path.IsAbs(c) && !filepath.IsAbs(p)
}

// Manager is a package manager and the lock file that chose it.
type Manager struct {
	Name string // npm, pnpm, yarn, bun
	Lock string // the lock file's name; "" when there is none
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

// detectManager is the member's package manager: the lock file's, else packageManager's name,
// else [node] package-manager, else npm.
func detectManager(dir string, pj *PackageJSON, cfg Config) Manager {
	for _, l := range lockFiles {
		if isFile(filepath.Join(dir, l.file)) {
			return Manager{Name: l.manager, Lock: l.file}
		}
	}
	name := cfg.PackageManager
	if name == "" && pj.PackageManager != "" {
		name, _, _ = strings.Cut(pj.PackageManager, "@")
	}
	if name == "" {
		name = "npm"
	}
	return Manager{Name: name}
}

// Output says what a member's build writes and how it is used.
type Output struct {
	// Dir is the directory the build writes, relative to the member.
	Dir string
	// Static is true for files a web server serves as they are (a single-page app's bundle); a
	// JVM member that depends on the member takes them under static/.
	Static bool
	// Entry is the server a build of a server framework writes, relative to the member
	// (".next/standalone/server.js"); jk run starts it on the member's Node.
	Entry string
	// Framework names what decided the shape.
	Framework string
}

// OutputStatic and OutputServer are the build action's output names: what another pack's
// member that depends on this one finds in PlanParams.upstream.
const (
	OutputStatic = "static"
	OutputServer = "server"
)

// Name is the build action's output name.
func (o Output) Name() string {
	if o.Static {
		return OutputStatic
	}
	return OutputServer
}

// detectOutput reads the framework from the project's files, as the Java-only jk did
// (NodeProject.framework and defaults): Angular, Next.js, Nuxt, SvelteKit, Astro, Vite, else a
// plain project writing dist/. [node] out overrides the directory.
func detectOutput(dir string, pj *PackageJSON, cfg Config) Output {
	o := frameworkOutput(dir, pj)
	if cfg.Out != "" {
		o.Dir = path.Clean(filepath.ToSlash(cfg.Out))
	}
	return o
}

func frameworkOutput(dir string, pj *PackageJSON) Output {
	has := func(glob string) string {
		m, _ := filepath.Glob(filepath.Join(dir, glob))
		sort.Strings(m)
		if len(m) == 0 {
			return ""
		}
		return m[0]
	}
	switch {
	case isFile(filepath.Join(dir, "angular.json")) || strings.Contains(pj.Scripts["build"], "ng build"):
		return Output{Dir: angularOut(dir, pj), Static: true, Framework: "angular"}
	case has("next.config.*") != "":
		text, _ := os.ReadFile(has("next.config.*"))
		switch {
		case outputMode.Match(text) && strings.Contains(outputModeValue(text), "export"):
			return Output{Dir: "out", Static: true, Framework: "next"}
		case outputMode.Match(text) && strings.Contains(outputModeValue(text), "standalone"):
			return Output{Dir: ".next", Entry: ".next/standalone/server.js", Framework: "next"}
		}
		return Output{Dir: ".next", Framework: "next"}
	case has("nuxt.config.*") != "":
		return Output{Dir: ".output", Entry: ".output/server/index.mjs", Framework: "nuxt"}
	case pj.depends("@sveltejs/kit"):
		if pj.depends("@sveltejs/adapter-node") {
			return Output{Dir: "build", Entry: "build/index.js", Framework: "sveltekit"}
		}
		return Output{Dir: "build", Static: pj.depends("@sveltejs/adapter-static"), Framework: "sveltekit"}
	case has("astro.config.*") != "":
		return Output{Dir: "dist", Static: true, Framework: "astro"}
	case has("vite.config.*") != "" || pj.depends("vite"):
		return Output{Dir: "dist", Static: true, Framework: "vite"}
	}
	return Output{Dir: "dist", Static: true, Framework: "plain"}
}

var outputMode = regexp.MustCompile(`output\s*:\s*["'\x60]([a-z]+)["'\x60]`)

func outputModeValue(text []byte) string {
	m := outputMode.FindSubmatch(text)
	if m == nil {
		return ""
	}
	return string(m[1])
}

// angularOut is where `ng build` writes the browser bundle: the build target's outputPath (a
// string, or {base, browser}) of the default project, else of the first, else dist/<name>, with
// the application builder's browser/ below it.
func angularOut(dir string, pj *PackageJSON) string {
	var ws struct {
		DefaultProject string `json:"defaultProject"`
		Projects       map[string]struct {
			ProjectType string `json:"projectType"`
			Architect   struct {
				Build struct {
					Builder string `json:"builder"`
					Options struct {
						OutputPath json.RawMessage `json:"outputPath"`
					} `json:"options"`
				} `json:"build"`
			} `json:"architect"`
		} `json:"projects"`
	}
	name := pj.Name
	if b, err := os.ReadFile(filepath.Join(dir, "angular.json")); err == nil && json.Unmarshal(b, &ws) == nil {
		pick := ws.DefaultProject
		if _, ok := ws.Projects[pick]; !ok {
			pick = ""
			for _, k := range sortedKeys(ws.Projects) {
				if ws.Projects[k].ProjectType == "application" || pick == "" {
					pick = k
					if ws.Projects[k].ProjectType == "application" {
						break
					}
				}
			}
		}
		if p, ok := ws.Projects[pick]; ok {
			name = pick
			var s string
			var obj struct{ Base, Browser *string }
			switch raw := p.Architect.Build.Options.OutputPath; {
			case len(raw) > 0 && json.Unmarshal(raw, &s) == nil && s != "":
				if strings.HasSuffix(p.Architect.Build.Builder, ":browser") {
					return path.Clean(s) // the old webpack builder writes no browser/
				}
				return path.Join(path.Clean(s), "browser")
			case len(raw) > 0 && json.Unmarshal(raw, &obj) == nil && obj.Base != nil:
				browser := "browser"
				if obj.Browser != nil {
					browser = *obj.Browser
				}
				return path.Join(path.Clean(*obj.Base), browser)
			}
		}
	}
	if name == "" {
		name = filepath.Base(dir)
	}
	return path.Join("dist", name, "browser")
}

// versionRequest is the Node version a member asks for when its jk.toml writes no [node]
// version: .nvmrc, then .node-version, then package.json engines.node (its first version
// number, a floor), else DefaultMajor. It also names where the request came from.
func versionRequest(dir string, pj *PackageJSON) (string, string) {
	for _, f := range []string{".nvmrc", ".node-version"} {
		if b, err := os.ReadFile(filepath.Join(dir, f)); err == nil {
			if v := versionWord(string(b)); v != "" {
				return v, f
			}
		}
	}
	if m := firstVersion.FindString(pj.Engines.Node); m != "" {
		return m, "package.json engines.node"
	}
	return DefaultMajor, ""
}

// DefaultMajor is the Node line a member that names none builds with (the Java-only jk's
// default): a floor, so any newer install serves.
const DefaultMajor = "24"

var firstVersion = regexp.MustCompile(`\d+(\.\d+){0,2}`)

// versionWord reads a version file's first word: "v24.1.0" → "24.1.0", "24" → "24", "lts/*" or
// "lts/jod" → "lts", "node" (latest) → "".
func versionWord(s string) string {
	f := strings.Fields(s)
	if len(f) == 0 {
		return ""
	}
	w := strings.TrimPrefix(strings.ToLower(f[0]), "v")
	if strings.HasPrefix(w, "lts") {
		return "lts"
	}
	if m := firstVersion.FindString(w); m != "" && strings.HasPrefix(w, m) {
		return m
	}
	return ""
}

// requestString is [node] version as written (24, "24.21.0", "=24.21.0", "lts").
func requestString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case float64:
		return strings.TrimSuffix(fmt.Sprintf("%v", x), ".0")
	case json.Number:
		return x.String()
	}
	return fmt.Sprint(v)
}

func isFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

func readPackageJSON(dir string) (*PackageJSON, error) {
	b, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return nil, err
	}
	var pj PackageJSON
	if err := json.Unmarshal(b, &pj); err != nil {
		return nil, fmt.Errorf("package.json: %v", err)
	}
	return &pj, nil
}
