package gradlepack

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/packs/jvmtool"
)

// Build is what the pack reads of a Gradle build, syntactically: the settings script's included
// projects and the build scripts' text, never by running Gradle. What it decides from this (the
// projects whose outputs it names, the JDK level, whether a pass may be kept, what it refuses) it
// decides only where the scripts say so plainly. A project directory set in a script
// (projectDir = …) is not followed, and a plugin applied from a convention plugin and a script's
// computed values are not seen.
type Build struct {
	// Root is the build's root: the directory of its settings script, else the member's own.
	Root string
	// Dir is the member's directory: Root, or a project directory inside it.
	Dir string
	// Settings is the settings script's name in Root ("settings.gradle.kts"); "" when there is
	// none.
	Settings string
	// Name is rootProject.name, when the settings script sets it plainly.
	Name string
	// Projects are the build's projects inside Dir: the root project, then each one the settings
	// script includes, in order, Dir-relative.
	Projects []Project
	// scripts are the build's script and catalog texts by Root-relative path, comments removed.
	scripts map[string]string
	order   []string
}

// Project is one project of the build.
type Project struct {
	// Path is Gradle's project path (":", ":core", ":libs:util").
	Path string
	// Dir is its directory relative to the member's directory ("." for the member's own).
	Dir string
}

// settingsNames and buildNames are the script names Gradle reads, the Kotlin DSL's first.
var (
	settingsNames = []string{"settings.gradle.kts", "settings.gradle"}
	buildNames    = []string{"build.gradle.kts", "build.gradle"}
)

func firstFile(dir string, names []string) string {
	for _, n := range names {
		if osfile.IsFile(filepath.Join(dir, n)) {
			return n
		}
	}
	return ""
}

// readBuild reads the build that dir is in: the settings script of dir or, when dir has none, of
// the nearest ancestor that has one (Gradle's own search: dir is then one project of that build),
// the included projects, and every project's build script, buildSrc's and the version catalog.
func readBuild(dir string) (*Build, error) {
	dir = filepath.Clean(dir)
	b := &Build{Root: dir, Dir: dir, scripts: map[string]string{}}
	if s := firstFile(dir, settingsNames); s != "" {
		b.Settings = s
	} else {
		for d := filepath.Dir(dir); d != filepath.Dir(d); d = filepath.Dir(d) {
			if s := firstFile(d, settingsNames); s != "" {
				b.Root, b.Settings = d, s
				break
			}
		}
	}
	all := []Project{{Path: ":", Dir: "."}}
	if b.Settings != "" {
		text, err := b.read(b.Settings)
		if err != nil {
			return nil, err
		}
		b.Name = rootName(text)
		for _, p := range includes(text) {
			p = ":" + strings.Trim(p, ":")
			if slices.ContainsFunc(all, func(o Project) bool { return o.Path == p }) {
				continue
			}
			rel := strings.ReplaceAll(strings.TrimPrefix(p, ":"), ":", "/")
			if strings.Contains(rel, "..") {
				return nil, fmt.Errorf("%s: project %s leaves the build", filepath.Join(b.Root, b.Settings), p)
			}
			all = append(all, Project{Path: p, Dir: rel})
		}
	}
	// The member's projects: those inside its directory, named relative to it.
	sub, _ := filepath.Rel(b.Root, b.Dir)
	sub = filepath.ToSlash(sub)
	for _, p := range all {
		switch {
		case sub == ".":
			b.Projects = append(b.Projects, p)
		case p.Dir == sub:
			b.Projects = append(b.Projects, Project{Path: p.Path, Dir: "."})
		case strings.HasPrefix(p.Dir, sub+"/"):
			b.Projects = append(b.Projects, Project{Path: p.Path, Dir: strings.TrimPrefix(p.Dir, sub+"/")})
		}
	}
	if len(b.Projects) == 0 {
		// A directory the settings script does not include: Gradle builds it as the project
		// whose directory it is, by its path from the root.
		b.Projects = []Project{{Path: ":" + strings.ReplaceAll(sub, "/", ":"), Dir: "."}}
	}
	for _, p := range all {
		if s := firstFile(filepath.Join(b.Root, filepath.FromSlash(p.Dir)), buildNames); s != "" {
			if _, err := b.read(path.Join(p.Dir, s)); err != nil {
				return nil, err
			}
		}
	}
	for _, extra := range []string{"buildSrc/build.gradle.kts", "buildSrc/build.gradle", "buildSrc/settings.gradle.kts", "buildSrc/settings.gradle", "gradle/libs.versions.toml"} {
		if osfile.IsFile(filepath.Join(b.Root, filepath.FromSlash(extra))) {
			if _, err := b.read(extra); err != nil {
				return nil, err
			}
		}
	}
	return b, nil
}

// read reads a Root-relative script into scripts, comments removed.
func (b *Build) read(rel string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(b.Root, filepath.FromSlash(rel)))
	if err != nil {
		return "", err
	}
	text := string(raw)
	if strings.HasSuffix(rel, ".toml") {
		text = stripHashComments(text)
	} else {
		text = stripComments(text)
	}
	b.scripts[path.Clean(rel)] = text
	b.order = append(b.order, path.Clean(rel))
	return text, nil
}

// stripComments removes // and /* */ comments from a Groovy or Kotlin script, leaving string
// literals (a URL's "//") whole.
func stripComments(s string) string {
	var out strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"' || c == '\'':
			j := i + 1
			for j < len(s) && s[j] != c && s[j] != '\n' {
				if s[j] == '\\' {
					j++
				}
				j++
			}
			if j >= len(s) {
				j = len(s) - 1
			}
			out.WriteString(s[i : j+1])
			i = j
		case c == '/' && i+1 < len(s) && s[i+1] == '/':
			for i < len(s) && s[i] != '\n' {
				i++
			}
			if i < len(s) {
				out.WriteByte('\n')
			}
		case c == '/' && i+1 < len(s) && s[i+1] == '*':
			end := strings.Index(s[i+2:], "*/")
			if end < 0 {
				return out.String()
			}
			out.WriteString(strings.Repeat("\n", strings.Count(s[i:i+2+end+2], "\n")))
			i += 2 + end + 1
		default:
			out.WriteByte(c)
		}
	}
	return out.String()
}

// stripHashComments removes TOML's # comments outside strings.
func stripHashComments(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		inStr := byte(0)
		for j := 0; j < len(l); j++ {
			switch c := l[j]; {
			case inStr != 0 && c == inStr:
				inStr = 0
			case inStr == 0 && (c == '"' || c == '\''):
				inStr = c
			case inStr == 0 && c == '#':
				lines[i] = l[:j]
				j = len(l)
			}
		}
	}
	return strings.Join(lines, "\n")
}

var (
	includeRe  = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`(?m)(?:^|[\s;{(])include\s*\(?`) })
	stringRe   = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^\s*,?\s*(?:"([^"\n]*)"|'([^'\n]*)')`) })
	rootNameRe = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`rootProject\.name\s*=\s*["']([^"'\n]+)["']`) })
)

// includes are the project paths a settings script's include statements name, in order:
// include 'a', 'b:c' and include("a", "b") over several lines alike.
func includes(text string) []string {
	var out []string
	for _, loc := range includeRe().FindAllStringIndex(text, -1) {
		rest := text[loc[1]:]
		for {
			m := stringRe().FindStringSubmatchIndex(rest)
			if m == nil {
				break
			}
			v := ""
			if m[2] >= 0 {
				v = rest[m[2]:m[3]]
			} else {
				v = rest[m[4]:m[5]]
			}
			if v != "" && !strings.ContainsAny(v, "$") {
				out = append(out, v)
			}
			rest = rest[m[1]:]
		}
	}
	return out
}

func rootName(text string) string {
	if m := rootNameRe().FindStringSubmatch(text); m != nil {
		return strings.TrimSpace(m[1])
	}
	return ""
}

// find searches every script read, in reading order, for the first match of re; it returns
// the script's Root-relative path and the match.
func (b *Build) find(re *regexp.Regexp) (string, []string) {
	for _, p := range b.order {
		if m := re.FindStringSubmatch(b.scripts[p]); m != nil {
			return p, m
		}
	}
	return "", nil
}

// androidRe marks an Android build: the Android Gradle plugin's ids, or its artifact on a
// script's class path.
var androidRe = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`["'](com\.android\.(?:application|library|test|dynamic-feature|asset-pack|kotlin\.multiplatform\.library|tools\.build:gradle[^"']*))["']`)
})

// android names the script that applies the Android Gradle plugin and the plugin, or "".
func (b *Build) android() (string, string) {
	f, m := b.find(androidRe())
	if m == nil {
		return "", ""
	}
	return f, m[1]
}

// scanRe marks a build that can publish a build scan: the Develocity plugin (and its earlier
// names, Gradle Enterprise and build scan) applied in a settings or build script, or on its
// class path.
var scanRe = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`["'](com\.gradle\.(?:develocity|enterprise|build-scan|common-custom-user-data-gradle-plugin)|com\.gradle:(?:develocity|gradle-enterprise|build-scan)-gradle-plugin[^"']*)["']`)
})

// buildScan names the script that applies a plugin that can publish a build scan and the plugin,
// or "".
func (b *Build) buildScan() (string, string) {
	f, m := b.find(scanRe())
	if m == nil {
		return "", ""
	}
	return f, m[1]
}

// levelRes find the Java level a script asks for: options.release, sourceCompatibility,
// targetCompatibility, a JavaVersion constant, a toolchain's language version and Kotlin's
// jvmToolchain.
var levelRes = sync.OnceValue(func() []*regexp.Regexp {
	return []*regexp.Regexp{
		regexp.MustCompile(`\brelease(?:\.set)?\s*[=(]\s*["']?(\d+(?:\.\d+)?)`),
		regexp.MustCompile(`\b(?:source|target)Compatibility\s*=\s*["']?(\d+(?:\.\d+)?)`),
		regexp.MustCompile(`JavaVersion\.VERSION_(\d+(?:_\d+)?)`),
		regexp.MustCompile(`JavaLanguageVersion\.of\(\s*["']?(\d+)`),
		regexp.MustCompile(`\bjvmToolchain\(\s*(\d+)`),
	}
})

// javaLevel is the highest Java level the build's scripts ask for, as a major version; "" when
// none says.
func (b *Build) javaLevel() string {
	best := 0
	for _, p := range b.order {
		for _, re := range levelRes() {
			for _, m := range re.FindAllStringSubmatch(b.scripts[p], -1) {
				if n := jvmtool.Major(strings.ReplaceAll(m[1], "_", ".")); n > best {
					best = n
				}
			}
		}
	}
	if best == 0 {
		return ""
	}
	return fmt.Sprint(best)
}

var wrapperURLRe = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`(?m)^\s*distributionUrl\s*=.*gradle-(\d+(?:\.\d+)*)[^/]*-(?:bin|all)\.zip\s*$`)
})

// wrapperVersion is the Gradle version the wrapper's properties pin, or "".
func wrapperVersion(root string) string {
	b, err := os.ReadFile(filepath.Join(root, "gradle", "wrapper", "gradle-wrapper.properties"))
	if err != nil {
		return ""
	}
	if m := wrapperURLRe().FindStringSubmatch(string(b)); m != nil {
		return m[1]
	}
	return ""
}

// impurePlugins read what no key holds (the Git repository) into what they write: a pass of a
// build that applies one is never kept.
var impurePlugins = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`["'](com\.palantir\.git-version|org\.ajoberstar\.grgit|org\.ajoberstar\.reckon|pl\.allegro\.tech\.build\.axion-release|com\.gorylenko\.gradle-git-properties|me\.qoomon\.git-versioning|net\.nemerosa\.versioning)["']`)
})

var (
	// coordRe is a module coordinate in a string: group:name:version.
	coordRe = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`["']([\w.\-]+):([\w.\-]+):([^"'@:\s]+)(?::[^"'\s]*)?(?:@\w+)?["']`)
	})
	// pluginVersionRe is a plugin's version in a plugins block: id 'x' version 'v', id("x") version "v".
	pluginVersionRe = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`\bid\s*\(?\s*["']([^"'\n]+)["']\s*\)?\s+version\s*\(?\s*["']([^"'\n]+)["']`)
	})
	// catalogVersionRe is a version in the version catalog: a [versions] entry, version = …,
	// or a rich version's strictly, require and prefer.
	catalogVersionRe = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?m)^\s*([\w.\-]+)\s*=\s*["']([^"'\n]+)["']|\b(?:version|strictly|require|prefer)\s*=\s*["']([^"'\n]+)["']|["']([\w.\-]+):([\w.\-]+):([^"'\n]+)["']`)
	})
)

// dynamic says why a version can resolve to another module under the same build files: a
// dynamic version, latest.*, a range or a SNAPSHOT; "" when it cannot.
func dynamic(v string) string {
	v = strings.TrimSpace(v)
	switch {
	case strings.HasSuffix(v, "+"):
		return "a dynamic version (" + v + ")"
	case strings.HasPrefix(v, "latest."):
		return "a dynamic version (" + v + ")"
	case strings.HasSuffix(v, "-SNAPSHOT"):
		return "a SNAPSHOT (" + v + ")"
	case (strings.HasPrefix(v, "[") || strings.HasPrefix(v, "(") || strings.HasPrefix(v, "]")) && strings.Contains(v, ","):
		return "a version range (" + v + ")"
	}
	return ""
}

// uncacheable says why a pass of the build must not be kept, as far as its scripts and version
// catalog show: a dependency or plugin on a dynamic version, a range or a SNAPSHOT (Gradle's cache
// can serve another module under the same inputs), a plugin that reads the Git repository, or a build,
// script or path outside the build's root, whose content no input holds (evaluated).
// "" when nothing says so. A project of the build is never a SNAPSHOT from outside it: projects
// depend on each other through project(…), which names no version.
func (b *Build) uncacheable() string {
	scripts, leaves := b.evaluated()
	if leaves != "" {
		return leaves
	}
	for _, s := range scripts {
		p, text := s.path, s.text
		if strings.HasSuffix(p, ".toml") {
			for _, m := range catalogVersionRe().FindAllStringSubmatch(text, -1) {
				for _, v := range []string{m[2], m[3], m[6]} {
					if why := dynamic(v); why != "" {
						return fmt.Sprintf("%s: %s", p, why)
					}
				}
			}
			continue
		}
		if m := impurePlugins().FindStringSubmatch(text); m != nil {
			return fmt.Sprintf("%s: plugin %s reads the Git repository", p, m[1])
		}
		for _, m := range coordRe().FindAllStringSubmatch(text, -1) {
			if why := dynamic(m[3]); why != "" {
				return fmt.Sprintf("%s: %s:%s is %s", p, m[1], m[2], why)
			}
		}
		for _, m := range pluginVersionRe().FindAllStringSubmatch(text, -1) {
			if why := dynamic(m[2]); why != "" {
				return fmt.Sprintf("%s: plugin %s is %s", p, m[1], why)
			}
		}
	}
	return ""
}
