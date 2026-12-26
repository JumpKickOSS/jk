package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

const (
	goMod    = "go.mod"
	javaTree = "packs/java/jvm"
	javaLock = javaTree + "/jk-lock.toml"
	webLock  = "web/package-lock.json"
	// The site's deploy tool: it runs on the maintainer's machine and is in nothing shipped.
	hostingLock = "scripts/release/hosting/package-lock.json"
)

func (w *watch) read(file string) ([]byte, error) {
	return os.ReadFile(filepath.Join(w.root, filepath.FromSlash(file)))
}

// packages are every package the tree locks.
func (w *watch) packages() ([]dep, error) {
	deps, err := w.goModules()
	if err != nil {
		return nil, err
	}
	java, err := w.javaPackages()
	if err != nil {
		return nil, err
	}
	deps = append(deps, java...)
	for lock, ships := range map[string]bool{webLock: true, hostingLock: false} {
		npm, err := w.npmPackages(lock, ships)
		if err != nil {
			return nil, err
		}
		deps = append(deps, npm...)
	}
	return sortDeps(deps), nil
}

var goRequire = regexp.MustCompile(`(?m)^(?:require )?\s*([a-z0-9.-]+\.[a-z]+/\S+) v(\S+)`)

func (w *watch) goModules() ([]dep, error) {
	b, err := w.read(goMod)
	if err != nil {
		return nil, err
	}
	var out []dep
	for _, m := range goRequire.FindAllStringSubmatch(string(b), -1) {
		out = append(out, dep{ecosystem: "Go", name: m[1], version: m[2], file: goMod})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s names no module", goMod)
	}
	return out, nil
}

func (w *watch) javaPackages() ([]dep, error) {
	b, err := w.read(javaLock)
	if err != nil {
		return nil, err
	}
	var lock struct {
		Pack struct {
			Java struct {
				Artifact []struct {
					Name    string              `toml:"name"`
					Version string              `toml:"version"`
					Members map[string][]string `toml:"members"`
				} `toml:"artifact"`
			} `toml:"java"`
		} `toml:"pack"`
	}
	if err := toml.Unmarshal(b, &lock); err != nil {
		return nil, fmt.Errorf("%s: %w", javaLock, err)
	}
	at := map[string]int{} // one package may be locked as several artifacts (a classifier each)
	var out []dep
	for _, a := range lock.Pack.Java.Artifact {
		p := strings.Split(a.Name, ":")
		if len(p) < 2 || a.Version == "" {
			return nil, fmt.Errorf("%s: an artifact with no name or version: %+v", javaLock, a)
		}
		d := dep{ecosystem: "Maven", name: p[0] + ":" + p[1], version: a.Version, file: javaLock}
		for _, scopes := range a.Members {
			d.shipped = d.shipped || slices.Contains(scopes, "main")
		}
		key := d.name + "@" + d.version
		if i, ok := at[key]; ok {
			out[i].shipped = out[i].shipped || d.shipped
			continue
		}
		at[key] = len(out)
		out = append(out, d)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s locks no artifact", javaLock)
	}
	return out, nil
}

func (w *watch) npmPackages(file string, ships bool) ([]dep, error) {
	b, err := w.read(file)
	if err != nil {
		return nil, err
	}
	var lock struct {
		Packages map[string]struct {
			Name, Version string
			Dev, Link     bool
		}
	}
	if err := json.Unmarshal(b, &lock); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	seen := map[dep]bool{}
	for at, p := range lock.Packages {
		if at == "" || p.Link {
			continue
		}
		name := p.Name // an alias's own
		if name == "" {
			name = at[strings.LastIndex(at, "node_modules/")+len("node_modules/"):]
		}
		seen[dep{ecosystem: "npm", name: name, version: p.Version, file: file, shipped: ships && !p.Dev}] = true
	}
	out := slices.Collect(maps.Keys(seen))
	if len(out) == 0 {
		return nil, fmt.Errorf("%s locks no package", file)
	}
	return out, nil
}

// pin is a version the tree names, and where its latest is asked for (pins.toml says how).
type pin struct {
	File    string `toml:"file"`
	Match   string `toml:"match"`
	From    string `toml:"from"`
	Held    string `toml:"held"`
	version string
}

const pinsFile = "scripts/ci/depwatch/pins.toml"

var usesAction = regexp.MustCompile(`uses: ([\w-]+/[\w-]+)[^\s@]*@[0-9a-f]{40} # v(\S+)`)

// pins are the versions compared: pins.toml's, the workflows' actions, and what the manifests
// declare (not what those bring).
func (w *watch) pins() ([]pin, error) {
	b, err := w.read(pinsFile)
	if err != nil {
		return nil, err
	}
	var file struct {
		Pin []pin `toml:"pin"`
	}
	if err := toml.Unmarshal(b, &file); err != nil {
		return nil, fmt.Errorf("%s: %w", pinsFile, err)
	}
	out := file.Pin
	for i, p := range out {
		b, err := w.read(p.File)
		if err != nil {
			return nil, err
		}
		re, err := regexp.Compile(p.Match)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", pinsFile, err)
		}
		m := re.FindSubmatch(b)
		if len(m) != 2 {
			return nil, fmt.Errorf("%s: %s has nothing like %s", pinsFile, p.File, p.Match)
		}
		out[i].version = string(m[1])
	}
	seen := map[string]bool{}
	add := func(p pin) {
		if key := p.From + "@" + p.version; !seen[key] {
			seen[key] = true
			out = append(out, p)
		}
	}
	err = filepath.WalkDir(filepath.Join(w.root, ".github"), func(p string, d os.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(p, ".yml") {
			return err
		}
		b, err := os.ReadFile(p)
		rel, _ := filepath.Rel(w.root, p)
		for _, m := range usesAction.FindAllStringSubmatch(string(b), -1) {
			add(pin{File: filepath.ToSlash(rel), From: "github:" + m[1], version: m[2]})
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	mods, err := w.goModules()
	if err != nil {
		return nil, err
	}
	for _, m := range mods {
		add(pin{File: goMod, From: "gomod:" + m.name, version: m.version})
	}
	java, err := w.javaDeclared()
	if err != nil {
		return nil, err
	}
	for _, p := range java {
		add(p)
	}
	for _, f := range []string{"web/package.json", "scripts/release/hosting/package.json"} {
		b, err := w.read(f)
		if err != nil {
			return nil, err
		}
		var m struct{ Dependencies, DevDependencies map[string]string }
		if err := json.Unmarshal(b, &m); err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		for _, deps := range []map[string]string{m.Dependencies, m.DevDependencies} {
			for _, name := range slices.Sorted(maps.Keys(deps)) {
				p := pin{File: f, From: "npm:" + name, version: deps[name]}
				if alias, ok := strings.CutPrefix(p.version, "npm:"); ok {
					i := strings.LastIndex(alias, "@")
					p = pin{File: f, From: "npm:" + alias[:i], version: alias[i+1:], Held: "beside the latest, as " + name}
				}
				add(p)
			}
		}
	}
	return out, nil
}

// javaDeclared are the versions the Java tree's manifests declare, by the packages the lock says
// their names mean.
func (w *watch) javaDeclared() ([]pin, error) {
	locked, err := w.javaPackages()
	if err != nil {
		return nil, err
	}
	byName := map[string]string{} // artifact@version -> group:artifact
	for _, d := range locked {
		byName[d.name[strings.Index(d.name, ":")+1:]+"@"+d.version] = d.name
	}
	files, err := filepath.Glob(filepath.Join(w.root, filepath.FromSlash(javaTree), "*", "*", "jk.toml"))
	if err != nil {
		return nil, err
	}
	var out []pin
	for _, f := range append(files, filepath.Join(w.root, filepath.FromSlash(javaTree), "jk.toml")) {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		var m struct {
			Java map[string]any `toml:"java"`
		}
		if err := toml.Unmarshal(b, &m); err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		rel, _ := filepath.Rel(w.root, f)
		for _, table := range slices.Sorted(maps.Keys(m.Java)) {
			deps, ok := m.Java[table].(map[string]any)
			if !ok || !strings.HasSuffix(table, "dependencies") {
				continue
			}
			for _, name := range slices.Sorted(maps.Keys(deps)) {
				var ga, version string
				switch d := deps[name].(type) {
				case string:
					ga, version = byName[name+"@"+d], d
				case map[string]any:
					group, _ := d["group"].(string)
					artifact, _ := d["name"].(string)
					version, _ = d["version"].(string)
					if artifact == "" {
						artifact = name
					}
					ga = group + ":" + artifact
					if group == "" {
						ga = byName[artifact+"@"+version]
					}
				}
				if version != "" && ga != "" {
					out = append(out, pin{File: filepath.ToSlash(rel), From: "maven:" + ga, version: version})
				}
			}
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s: no manifest declares a version", javaTree)
	}
	return out, nil
}
