package nodepack

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/fstamp"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/packsdk"
	"jumpkick.build/jk/protocol"
)

// PackageJSON is what the pack reads of a package.json.
type PackageJSON struct {
	Name            string            `json:"name"`
	Version         string            `json:"version"`
	Scripts         map[string]string `json:"scripts"`
	Dependencies    map[string]string `json:"dependencies"`
	DevDependencies map[string]string `json:"devDependencies"`
	// PeerDependencies and OptionalDependencies name workspace siblings too.
	PeerDependencies     map[string]string `json:"peerDependencies"`
	OptionalDependencies map[string]string `json:"optionalDependencies"`
	PackageManager       string            `json:"packageManager"`
	Engines              struct {
		Node string `json:"node"`
	} `json:"engines"`
	Workspaces json.RawMessage `json:"workspaces"`
	// The package's entries: what an importer of it reads (member.entersSources).
	Main    json.RawMessage `json:"main"`
	Module  json.RawMessage `json:"module"`
	Types   json.RawMessage `json:"types"`
	Typings json.RawMessage `json:"typings"`
	Browser json.RawMessage `json:"browser"`
	Exports json.RawMessage `json:"exports"`
	// Imports are its own names for files, for itself alone.
	Imports json.RawMessage `json:"imports"`
	// Bin and Directories.Bin are the package's executables: an install links them into
	// node_modules/.bin and makes the files themselves executable.
	Bin         json.RawMessage `json:"bin"`
	Directories struct {
		Bin string `json:"bin"`
	} `json:"directories"`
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
	// Build and Test name the package.json scripts the build and the tests run: "build", and "test" or
	// test:unit (testScript).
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
	"env-prefixes":   "the build is keyed on every variable of your environment",
	"inputs":         "the build's inputs are the member's files",
	"steps":          "extra Node steps are not run yet",
	"exports":        "exports are not read yet",
	"skip":           "the front end is always built",
	"workspace":      "a member's Node version is its own or the workspace root's [node] version",
	"dir":            "a front end in a subdirectory is a member of its own",
}

// codeConfig is the diagnostic of a [node] table the pack cannot take.
const codeConfig = "node:config"

// configKeys are the keys of the [node] table.
var configKeys = []string{"version", "out", "build", "test", "package-manager"}

// parseConfig decodes the [node] table: the known keys, a warning per key the pack does not act
// on, an error for any other.
func parseConfig(raw json.RawMessage) (Config, []string, *protocol.Diagnostic) {
	var cfg Config
	if len(raw) == 0 {
		return cfg, nil, nil
	}
	fail := func(key, format string, args ...any) (Config, []string, *protocol.Diagnostic) {
		return cfg, nil, &protocol.Diagnostic{Severity: protocol.SeverityError, Message: fmt.Sprintf(format, args...), Code: codeConfig, ManifestKey: key}
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(raw, &all); err != nil {
		return fail(PackName, "[node]: %v", err)
	}
	var warn []string
	for _, k := range slices.Sorted(maps.Keys(all)) {
		if slices.Contains(configKeys, k) {
			continue
		}
		if why, ok := unsupportedKeys[k]; ok {
			warn = append(warn, fmt.Sprintf("[node] %s is not supported by the node pack yet (%s); it is ignored", k, why))
			delete(all, k)
			continue
		}
		d := packsdk.UnknownKey(codeConfig, PackName, k, configKeys)
		return cfg, nil, &d
	}
	b, _ := json.Marshal(all)
	if err := json.Unmarshal(b, &cfg); err != nil {
		return fail(PackName, "[node]: %v", err)
	}
	if cfg.Out != "" && !safeRel(cfg.Out) {
		return fail(PackName+".out", "[node] out = %q: a path inside the member", cfg.Out)
	}
	return cfg, warn, nil
}

// safeRel reports whether p is a relative slash path that stays inside its base.
func safeRel(p string) bool {
	c := path.Clean(filepath.ToSlash(p))
	return c != "." && c != ".." && !strings.HasPrefix(c, "../") && !path.IsAbs(c) && !filepath.IsAbs(p)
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

// scratch is what the framework's build keeps for itself in its output: next build's compiler
// cache, tens of megabytes that no server reads and that every build would store.
func (o Output) scratch() []string {
	if o.Framework == "next" && o.Dir == ".next" {
		return []string{"cache"}
	}
	return nil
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
	case osfile.IsFile(filepath.Join(dir, "angular.json")) || strings.Contains(pj.Scripts["build"], "ng build"):
		return Output{Dir: angularOut(dir, pj), Static: true, Framework: "angular"}
	case has("next.config.*") != "":
		text, _ := os.ReadFile(has("next.config.*"))
		switch {
		case outputMode().Match(text) && strings.Contains(outputModeValue(text), "export"):
			return Output{Dir: "out", Static: true, Framework: "next"}
		case outputMode().Match(text) && strings.Contains(outputModeValue(text), "standalone"):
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
	// With no script of its own, the root's builds it, as its files say.
	if script, ok := pj.Scripts["build"]; !ok || scriptRuns(script, "tsc") {
		if out := tsconfigOutDir(dir); out != "" {
			return Output{Dir: out, Static: true, Framework: "tsc"}
		}
		if out := entryOutput(pj); !ok && out != "" {
			return Output{Dir: out, Static: true, Framework: "plain"}
		}
	}
	return Output{Dir: "dist", Static: true, Framework: "plain"}
}

// tsconfigOutDir is the compilerOptions.outDir of tsconfig.json, or of what it extends, member-relative
// and clean; "" when it names none, one outside the member, or writes nothing.
func tsconfigOutDir(dir string) string {
	s := settingsOf(filepath.Join(dir, "tsconfig.json"), nil)
	if rel, ok := relIn(dir, s.outDir); ok && !s.noEmit && s.outDir != "" && safeRel(rel) {
		return rel
	}
	return ""
}

// stripJSONC turns JSON with comments and trailing commas (a tsconfig.json) into JSON: comments
// go first, then a comma before a closing bracket.
func stripJSONC(b []byte) []byte {
	return jsoncPass(jsoncPass(b, true), false)
}

// jsoncPass copies b without its comments (comments) or without its trailing commas, leaving
// strings as they are.
func jsoncPass(b []byte, comments bool) []byte {
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); i++ {
		c := b[i]
		switch {
		case c == '"':
			j := i + 1
			for ; j < len(b) && b[j] != '"'; j++ {
				if b[j] == '\\' {
					j++
				}
			}
			j = min(j, len(b)-1)
			out = append(out, b[i:j+1]...)
			i = j
		case comments && c == '/' && i+1 < len(b) && b[i+1] == '/':
			for i < len(b) && b[i] != '\n' {
				i++
			}
			if i < len(b) {
				out = append(out, '\n')
			}
		case comments && c == '/' && i+1 < len(b) && b[i+1] == '*':
			i += 2
			for i+1 < len(b) && (b[i] != '*' || b[i+1] != '/') {
				i++
			}
			i++
		case !comments && c == ',':
			j := i + 1
			for j < len(b) && (b[j] == ' ' || b[j] == '\t' || b[j] == '\n' || b[j] == '\r') {
				j++
			}
			if j < len(b) && (b[j] == '}' || b[j] == ']') {
				continue
			}
			out = append(out, c)
		default:
			out = append(out, c)
		}
	}
	return out
}

var outputMode = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`output\s*:\s*["'\x60]([a-z]+)["'\x60]`) })

func outputModeValue(text []byte) string {
	m := outputMode().FindSubmatch(text)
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
			for _, k := range slices.Sorted(maps.Keys(ws.Projects)) {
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
	if m := firstVersion().FindString(pj.Engines.Node); m != "" {
		return m, "package.json engines.node"
	}
	return DefaultMajor, ""
}

// DefaultMajor is the Node line a member that names none builds with (the Java-only jk's
// default): a floor, so any newer install serves.
const DefaultMajor = "24"

var firstVersion = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`\d+(\.\d+){0,2}`) })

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
	if m := firstVersion().FindString(w); m != "" && strings.HasPrefix(w, m) {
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

// packageFiles remembers the package.json files read while their stamps hold: reading each member
// of a workspace asks for every other member's (placeInWorkspace), and each job reads them all
// again. Bounded at packageFilesMax, past which it starts again.
var packageFiles struct {
	sync.Mutex
	m map[string]packageFile
}

const packageFilesMax = 20_000

type packageFile struct {
	stamp fstamp.Stamp
	pj    *PackageJSON
	err   error
}

// A manifestError is a package.json that is no package's: why, and where when that is known.
type manifestError struct {
	line, col int // from 1; 0 when not known
	why       string
}

func (e *manifestError) Error() string { return "package.json: " + e.why }

// badPackageJSON is err, which reading b gave, with its place in b.
func badPackageJSON(b []byte, err error) error {
	out := &manifestError{why: err.Error()}
	at := int64(0)
	var syntax *json.SyntaxError
	var typed *json.UnmarshalTypeError
	switch {
	case errors.As(err, &syntax):
		at = syntax.Offset
	case errors.As(err, &typed):
		at, out.why = typed.Offset, fmt.Sprintf("%q holds a JSON %s, which it cannot", typed.Field, typed.Value)
	}
	if at > 0 && at <= int64(len(b)) {
		before := b[:at-1] // the offset is past the byte that is wrong
		out.line, out.col = 1+bytes.Count(before, []byte("\n")), len(before)-bytes.LastIndexByte(before, '\n')
	}
	return out
}

// packageJSONProblem is the diagnostic of dir's package.json that could not be read.
func packageJSONProblem(dir string, err error) protocol.Diagnostic {
	d := protocol.Diagnostic{Severity: protocol.SeverityError, Code: "node:package", Message: err.Error(), Location: &protocol.Location{File: filepath.Join(dir, filePackageJSON)}}
	if bad := (*manifestError)(nil); errors.As(err, &bad) {
		d.Location.Line, d.Location.Col = bad.line, bad.col
	}
	return d
}

// readPackageJSON is dir's package.json. The answer is shared: a caller changes nothing in it.
func readPackageJSON(dir string) (*PackageJSON, error) {
	file := filepath.Join(dir, filePackageJSON)
	taken := time.Now()
	st, _, err := fstamp.Stat(file)
	if err != nil {
		return nil, err
	}
	packageFiles.Lock()
	f, ok := packageFiles.m[file]
	packageFiles.Unlock()
	if ok && f.stamp == st {
		return f.pj, f.err
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	f = packageFile{stamp: st, pj: &PackageJSON{}}
	if err := json.Unmarshal(b, f.pj); err != nil {
		f.pj, f.err = nil, badPackageJSON(b, err)
	}
	if !st.RacyNow(taken) {
		packageFiles.Lock()
		if packageFiles.m == nil || len(packageFiles.m) >= packageFilesMax {
			packageFiles.m = map[string]packageFile{}
		}
		packageFiles.m[file] = f
		packageFiles.Unlock()
	}
	return f.pj, f.err
}
