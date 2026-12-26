package mavenpack

import (
	"encoding/xml"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"jumpkick.build/jk/packs/jvmtool"
)

// POM is what the pack reads of a pom.xml, syntactically: no parent is fetched, no profile is
// activated, no property comes from outside the reactor. What it decides from this (the modules,
// the outputs' names, the JDK level, whether a pass may be kept) it decides only where the POM
// says so plainly, and says what it could not know.
type POM struct {
	GroupID    string `xml:"groupId"`
	ArtifactID string `xml:"artifactId"`
	Version    string `xml:"version"`
	Packaging  string `xml:"packaging"`
	Name       string `xml:"name"`
	Parent     struct {
		GroupID      string  `xml:"groupId"`
		ArtifactID   string  `xml:"artifactId"`
		Version      string  `xml:"version"`
		RelativePath *string `xml:"relativePath"`
	} `xml:"parent"`
	Modules     []string    `xml:"modules>module"`
	Properties  propertyMap `xml:"properties"`
	Deps        []coord     `xml:"dependencies>dependency"`
	ManagedDeps []coord     `xml:"dependencyManagement>dependencies>dependency"`
	Build       struct {
		FinalName  string   `xml:"finalName"`
		Plugins    []plugin `xml:"plugins>plugin"`
		Managed    []plugin `xml:"pluginManagement>plugins>plugin"`
		Extensions []coord  `xml:"extensions>extension"`
	} `xml:"build"`
}

// coord is a dependency, extension or plugin coordinate.
type coord struct {
	GroupID    string `xml:"groupId"`
	ArtifactID string `xml:"artifactId"`
	Version    string `xml:"version"`
}

type plugin struct {
	GroupID       string `xml:"groupId"`
	ArtifactID    string `xml:"artifactId"`
	Version       string `xml:"version"`
	Configuration struct {
		Release string `xml:"release"`
		Target  string `xml:"target"`
		Source  string `xml:"source"`
	} `xml:"configuration"`
	Deps []coord `xml:"dependencies>dependency"`
}

// propertyMap is <properties>: element name → text.
type propertyMap map[string]string

func (m *propertyMap) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	*m = propertyMap{}
	for {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			var v string
			if err := d.DecodeElement(&v, &t); err != nil {
				return err
			}
			(*m)[t.Name.Local] = strings.TrimSpace(v)
		case xml.EndElement:
			return nil
		}
	}
}

// readPOM parses dir/pom.xml.
func readPOM(dir string) (*POM, error) { return parsePOM(filepath.Join(dir, "pom.xml")) }

func parsePOM(file string) (*POM, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var p POM
	if err := xml.Unmarshal(b, &p); err != nil {
		return nil, fmt.Errorf("%s: %v", file, err)
	}
	p.trim()
	return &p, nil
}

func (p *POM) trim() {
	for _, s := range []*string{&p.GroupID, &p.ArtifactID, &p.Version, &p.Packaging, &p.Name, &p.Parent.GroupID, &p.Parent.ArtifactID, &p.Parent.Version, &p.Build.FinalName} {
		*s = strings.TrimSpace(*s)
	}
	for i := range p.Modules {
		p.Modules[i] = strings.TrimSpace(p.Modules[i])
	}
	if p.Packaging == "" {
		p.Packaging = "jar"
	}
}

// Module is one project of the reactor: its directory relative to the reactor's root ("." for
// the root) and its POM.
type Module struct {
	Dir string // slash-separated, relative to the root
	POM *POM
}

// Reactor is the root POM and every module its <modules> name, depth first, in declared order.
type Reactor struct {
	Root    string // absolute
	Modules []Module
}

// readReactor reads root/pom.xml and the modules it names, recursively. A module named twice is
// read once; one that leaves the root, or whose POM is missing, is an error, as it is Maven's.
func readReactor(root string) (*Reactor, error) {
	r := &Reactor{Root: root}
	seen := map[string]bool{}
	var walk func(rel string) error
	walk = func(rel string) error {
		if seen[rel] {
			return nil
		}
		seen[rel] = true
		dir := filepath.Join(root, filepath.FromSlash(rel))
		p, err := readPOM(dir)
		if err != nil {
			return err
		}
		r.Modules = append(r.Modules, Module{Dir: rel, POM: p})
		for _, m := range p.Modules {
			m = strings.TrimSuffix(filepath.ToSlash(m), "/pom.xml")
			child := path.Clean(path.Join(rel, m))
			if child == ".." || strings.HasPrefix(child, "../") || path.IsAbs(child) {
				return fmt.Errorf("%s: module %q lies outside the reactor at %s", filepath.Join(dir, "pom.xml"), m, root)
			}
			if err := walk(child); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk("."); err != nil {
		return nil, err
	}
	return r, nil
}

// props is the properties a module's ${…} resolve from: the reactor root's, the parent chain's
// inside the reactor (by directory: each ancestor module), then its own, with project.* and the
// parent's coordinates.
func (r *Reactor) props(m Module) map[string]string {
	out := map[string]string{}
	// Ancestors first, so a module's own value wins.
	var chain []Module
	for _, o := range r.Modules {
		if o.Dir == m.Dir || o.Dir == "." || strings.HasPrefix(m.Dir+"/", o.Dir+"/") {
			chain = append(chain, o)
		}
	}
	slices.SortFunc(chain, func(a, b Module) int { return len(a.Dir) - len(b.Dir) })
	for _, o := range chain {
		for k, v := range o.POM.Properties {
			out[k] = v
		}
	}
	p := m.POM
	out["project.artifactId"] = p.ArtifactID
	out["project.version"] = firstNonEmpty(p.Version, p.Parent.Version)
	out["project.groupId"] = firstNonEmpty(p.GroupID, p.Parent.GroupID)
	out["project.parent.version"] = p.Parent.Version
	out["project.packaging"] = p.Packaging
	return out
}

var propRef = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`\$\{([^}]+)\}`) })

// expand resolves ${…} in s from props, a few levels deep; ok is false when a reference is left
// that the reactor does not define (a parent outside it, a -D on the command line, the
// environment).
func expand(s string, props map[string]string) (string, bool) {
	for range 8 {
		if !strings.Contains(s, "${") {
			return s, true
		}
		missing := false
		s = propRef().ReplaceAllStringFunc(s, func(ref string) string {
			if v, ok := props[ref[2:len(ref)-1]]; ok {
				return v
			}
			missing = true
			return ref
		})
		if missing {
			return s, false
		}
	}
	return s, !strings.Contains(s, "${")
}

func firstNonEmpty(xs ...string) string {
	for _, x := range xs {
		if x != "" {
			return x
		}
	}
	return ""
}

// artifactFile is the file a module's package phase writes under target, when the POM names it
// plainly: <finalName> or artifactId-version, with the packaging's extension. "" when the module
// packages nothing jk can name (pom, an unknown packaging, an unresolved property).
func (r *Reactor) artifactFile(m Module) string {
	ext, ok := map[string]string{"jar": "jar", "war": "war", "ear": "ear", "maven-plugin": "jar", "ejb": "jar", "bundle": "jar"}[m.POM.Packaging]
	if !ok {
		return ""
	}
	props := r.props(m)
	name := m.POM.Build.FinalName
	if name == "" {
		name = "${project.artifactId}-${project.version}"
	}
	name, resolved := expand(name, props)
	if !resolved || name == "" || strings.ContainsAny(name, `/\`) {
		return ""
	}
	return name + "." + ext
}

// javaLevel is the Java release the reactor's POMs ask the compiler for, as a major version
// ("17"): the highest of maven.compiler.release, maven.compiler.target, maven.compiler.source,
// java.version (Spring Boot's) and the compiler plugin's <release>, <target>, <source>, across the
// modules. "" when none says.
func (r *Reactor) javaLevel() string {
	best := 0
	consider := func(v string, props map[string]string) {
		v, ok := expand(strings.TrimSpace(v), props)
		if !ok || v == "" {
			return
		}
		if n := jvmtool.Major(v); n > best {
			best = n
		}
	}
	for _, m := range r.Modules {
		props := r.props(m)
		for _, k := range []string{"maven.compiler.release", "maven.compiler.target", "maven.compiler.source", "java.version"} {
			if v, ok := m.POM.Properties[k]; ok {
				consider(v, props)
			}
		}
		for _, pl := range append(slices.Clone(m.POM.Build.Plugins), m.POM.Build.Managed...) {
			if pl.ArtifactID == "maven-compiler-plugin" {
				for _, v := range []string{pl.Configuration.Release, pl.Configuration.Target, pl.Configuration.Source} {
					consider(v, props)
				}
			}
		}
	}
	if best == 0 {
		return ""
	}
	return strconv.Itoa(best)
}

// impurePlugins read what no key holds (the Git repository, the clock as a version, the machine)
// into what they write: a pass of a build that runs one is never kept.
var impurePlugins = map[string]string{
	"buildnumber-maven-plugin":       "reads the Git or SVN revision",
	"git-commit-id-plugin":           "reads the Git repository",
	"git-commit-id-maven-plugin":     "reads the Git repository",
	"jgitver-maven-plugin":           "reads the Git repository",
	"maven-git-versioning-extension": "reads the Git repository",
}

// androidPlugins mark an Android build.
var androidPlugins = []string{"android-maven-plugin"}

// outsideParent is the POM file, relative to the root, that Maven reads outside the reactor for the
// project at dir (its parent by relativePath, or that one's own), "" for none. Maven takes the file only
// when it is the parent the project names; else the repository's.
func (r *Reactor) outsideParent(dir string, p *POM) string {
	for range 32 {
		if p.Parent.ArtifactID == "" {
			return ""
		}
		at := "../pom.xml"
		if rel := p.Parent.RelativePath; rel != nil {
			if at = filepath.ToSlash(strings.TrimSpace(*rel)); at == "" {
				return ""
			}
		}
		if !path.IsAbs(at) {
			at = path.Join(dir, at)
		}
		file := filepath.FromSlash(at)
		if !filepath.IsAbs(file) {
			file = filepath.Join(r.Root, file)
		}
		if fi, err := os.Stat(file); err == nil && fi.IsDir() {
			at, file = path.Join(at, "pom.xml"), filepath.Join(file, "pom.xml")
		}
		parent, err := parsePOM(file)
		if err != nil || parent.ArtifactID != p.Parent.ArtifactID {
			return ""
		}
		if at == ".." || strings.HasPrefix(at, "../") || path.IsAbs(at) {
			return at
		}
		dir, p = path.Dir(at), parent
	}
	return ""
}

// uncacheable says why a pass of the reactor's build must not be kept, as far as its POMs show:
// a dependency, plugin or parent on a SNAPSHOT or a version range that the reactor does not build
// itself (the local repository's copy can change under the same key), a parent Maven reads from a
// directory outside the reactor, which no input holds, or a plugin that reads what no key holds. ""
// when nothing says so. A parent from a repository is read by Maven, not here: what it declares is
// not seen.
func (r *Reactor) uncacheable() string {
	own := map[string]bool{}
	for _, m := range r.Modules {
		own[m.POM.ArtifactID] = true
	}
	for _, m := range r.Modules {
		props := r.props(m)
		check := func(c coord, what string) string {
			if own[c.ArtifactID] {
				return ""
			}
			v, _ := expand(strings.TrimSpace(c.Version), props)
			switch {
			case strings.HasSuffix(v, "-SNAPSHOT"):
				return fmt.Sprintf("%s %s:%s is a SNAPSHOT (%s) the reactor does not build, and its copy in the local repository can change under the same inputs", what, c.GroupID, c.ArtifactID, v)
			case strings.HasPrefix(v, "[") || strings.HasPrefix(v, "("):
				return fmt.Sprintf("%s %s:%s is a version range (%s), which can resolve to another version under the same inputs", what, c.GroupID, c.ArtifactID, v)
			}
			return ""
		}
		file := path.Join(m.Dir, "pom.xml")
		if p := m.POM.Parent; p.ArtifactID != "" {
			if why := check(coord{p.GroupID, p.ArtifactID, p.Version}, "the parent"); why != "" {
				return file + ": " + why
			}
		}
		if at := r.outsideParent(m.Dir, m.POM); at != "" {
			return fmt.Sprintf("%s: the parent at %s lies outside the reactor, which is not keyed", file, at)
		}
		var deps []coord
		deps = append(append(append(deps, m.POM.Deps...), m.POM.ManagedDeps...), m.POM.Build.Extensions...)
		for _, d := range deps {
			if why := check(d, "dependency"); why != "" {
				return file + ": " + why
			}
		}
		// A plugin runs when <build><plugins> names it; pluginManagement only configures one.
		for _, pl := range m.POM.Build.Plugins {
			if why, ok := impurePlugins[pl.ArtifactID]; ok {
				return fmt.Sprintf("%s: plugin %s %s", file, pl.ArtifactID, why)
			}
		}
		for _, pl := range append(slices.Clone(m.POM.Build.Plugins), m.POM.Build.Managed...) {
			if why := check(coord{pl.GroupID, pl.ArtifactID, pl.Version}, "plugin"); why != "" {
				return file + ": " + why
			}
		}
	}
	return ""
}

// android names the module that builds for Android, or "".
func (r *Reactor) android() string {
	for _, m := range r.Modules {
		if m.POM.Packaging == "apk" || m.POM.Packaging == "aar" || m.POM.Packaging == "aab" {
			return path.Join(m.Dir, "pom.xml")
		}
		for _, pl := range m.POM.Build.Plugins {
			if slices.Contains(androidPlugins, pl.ArtifactID) {
				return path.Join(m.Dir, "pom.xml")
			}
		}
	}
	return ""
}
