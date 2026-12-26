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
)

// script is a script or catalog as Gradle reads it.
type script struct {
	path string // relative to the build's root
	text string // comments removed
	dir  string // the directory its relative paths are relative to: its project's, root-relative
	root string // its build's own root, root-relative: buildSrc and an included build have one of their own
}

// evaluated are the scripts Gradle runs for the build, as far as the scripts name them plainly: those
// readBuild read, each one an apply from names in the tree, and those of the builds in the tree that
// are included. leaves says why the build reads files outside its root, which the action's inputs do not hold,
// or may: a path the scripts do not write out. "" when nothing says so.
func (b *Build) evaluated() (scripts []script, leaves string) {
	var queue []script
	seen := map[string]bool{}
	add := func(s script) {
		if !seen[s.path] {
			seen[s.path] = true
			queue = append(queue, s)
		}
	}
	for _, p := range b.order {
		s := script{path: p, text: b.scripts[p], dir: path.Dir(p), root: "."}
		if strings.HasPrefix(p, "buildSrc/") {
			s.root = "buildSrc"
		}
		add(s)
	}
	for len(queue) > 0 {
		s := queue[0]
		queue = queue[1:]
		scripts = append(scripts, s)
		if strings.HasSuffix(s.path, ".toml") {
			continue
		}
		applied, included, why := b.leaves(s)
		if why != "" && leaves == "" {
			leaves = s.path + ": " + why
		}
		for _, p := range applied {
			if raw, err := os.ReadFile(filepath.Join(b.Root, filepath.FromSlash(p))); err == nil {
				add(script{path: p, text: stripComments(string(raw)), dir: s.dir, root: s.root})
			}
		}
		for _, d := range included {
			dir := filepath.Join(b.Root, filepath.FromSlash(d))
			if firstFile(dir, settingsNames) == "" {
				continue
			}
			inc, err := readBuild(dir)
			if err != nil {
				continue // Gradle says why
			}
			for _, p := range inc.order {
				add(script{path: path.Join(d, p), text: inc.scripts[p], dir: path.Join(d, path.Dir(p)), root: d})
			}
		}
	}
	return scripts, leaves
}

var (
	includeBuildRe = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`\bincludeBuild\b\s*\(?\s*`) })
	includeFlatRe  = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`\bincludeFlat\b`) })
	// applyFromRe is a script applied by path: apply from: 'x', apply(from = "x"), apply { from("x") }
	// and apply(mapOf("from" to "x")).
	applyFromRe = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`\bapply\s*(?:\(\s*)?from\s*[:=]\s*|\bapply\s*\{\s*from\s*\(?\s*|\bapply\s*\(\s*mapOf\s*\(\s*["']from["']\s+to\s+`)
	})
	// projectDirRe is a project's directory set (settings), not a variable of that name.
	projectDirRe = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`\.projectDir\s*=\s*([^=\s])`) })
	literalRe    = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`"([^"\n]*)"|'([^'\n]*)'`) })
	// pathArgRe is a path as a script writes one: a string, alone or in a call that makes a file of it.
	pathArgRe = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^(?:(?:(rootProject|settings)\s*\.\s*)?(?:project\s*\.\s*)?(?:file|uri)\s*\(\s*|(?:new\s+)?File\s*\(\s*(?:([\w.]+)\s*,\s*)?|(rootDir|settingsDir|rootProject\.projectDir)\s*\.\s*resolve\s*\(\s*)?(?:"([^"\n]*)"|'([^'\n]*)')\s*([+/.]?)`)
	})
	// rootVars and dirVars are how a script names its build's root and its project's directory.
	rootVars = []string{"rootDir", "rootProject.projectDir", "rootProject.rootDir", "project.rootDir", "settingsDir", "settings.settingsDir", "settings.rootDir", "rootProject.layout.projectDirectory", "layout.settingsDirectory"}
	dirVars  = []string{"projectDir", "project.projectDir", "layout.projectDirectory"}
)

// leaves reads what s applies and includes by path, root-relative, and why it leaves the build's root.
func (b *Build) leaves(s script) (applied, included []string, why string) {
	say := func(format string, args ...any) {
		if why == "" {
			why = fmt.Sprintf(format, args...)
		}
	}
	if includeFlatRe().MatchString(s.text) {
		say("includeFlat names projects beside the build's root, which are not keyed")
	}
	// named is the path written after each match of re, when it is one in the tree.
	named := func(re *regexp.Regexp, what string) (in []string) {
		for _, loc := range re.FindAllStringIndex(s.text, -1) {
			at, lit := b.pathAt(s, s.text[loc[1]:])
			switch {
			case strings.Contains(lit, "://"):
				say("%s %s, which is fetched and not keyed", what, lit)
			case at == "":
				say("%s a path jk cannot read from the script, which may lie outside the build", what)
			case leavesRoot(at):
				say("%s %s, outside the build, which is not keyed", what, lit)
			default:
				in = append(in, at)
			}
		}
		return in
	}
	included = named(includeBuildRe(), "includeBuild names")
	applied = named(applyFromRe(), "apply from names")
	for _, loc := range projectDirRe().FindAllStringSubmatchIndex(s.text, -1) {
		at, lit := b.pathAt(s, s.text[loc[2]:])
		switch {
		case at == "" && plainBelow(lit):
			// "modules/$name": whatever the name, below the build's root.
		case at == "":
			say("a projectDir is a path jk cannot read from the script, which may lie outside the build")
		case leavesRoot(at):
			say("a projectDir is %s, outside the build, which is not keyed", lit)
		}
	}
	// Any other path the script writes: a source directory, a file dependency, a version file.
	for _, m := range literalRe().FindAllStringSubmatch(s.text, -1) {
		lit := m[1] + m[2]
		if !hasUp(lit) {
			continue
		}
		if at := b.resolve(s, s.dir, lit); at != "" && leavesRoot(at) {
			say("it names %s, outside the build, which is not keyed", lit)
		}
	}
	return applied, included, why
}

// pathAt reads the path the text begins with, root-relative ("" when it is not written out), and the
// string it is written as.
func (b *Build) pathAt(s script, text string) (at, literal string) {
	m := pathArgRe().FindStringSubmatch(text)
	if m == nil {
		return "", ""
	}
	literal = m[4] + m[5]
	if m[6] != "" {
		return "", "" // a part of a longer expression
	}
	base := s.dir
	if m[1] != "" || m[3] != "" {
		base = s.root
	}
	switch v := m[2]; {
	case v == "":
	case slices.Contains(rootVars, v):
		base = s.root
	case !slices.Contains(dirVars, v):
		return "", literal
	}
	return b.resolve(s, base, literal), literal
}

// resolve is the path lit names from base, root-relative; "" when it holds a value jk does not know,
// or is a URL.
func (b *Build) resolve(s script, base, lit string) string {
	for _, known := range []struct {
		from string
		vars []string
	}{{s.root, rootVars}, {s.dir, dirVars}} {
		for _, v := range known.vars {
			for _, ref := range []string{"${" + v + "}", "$" + v} {
				if rest, ok := strings.CutPrefix(lit, ref); ok && (rest == "" || rest[0] == '/') {
					return b.resolve(s, known.from, "./"+rest)
				}
			}
		}
	}
	if strings.Contains(lit, "$") || strings.Contains(lit, "://") {
		return ""
	}
	lit = strings.TrimPrefix(strings.ReplaceAll(lit, `\\`, "/"), "file:")
	if path.IsAbs(lit) || filepath.IsAbs(filepath.FromSlash(lit)) {
		rel, err := filepath.Rel(b.Root, filepath.FromSlash(lit))
		if err != nil {
			return ".."
		}
		return filepath.ToSlash(rel)
	}
	return path.Join(base, lit)
}

func leavesRoot(rel string) bool { return rel == ".." || strings.HasPrefix(rel, "../") }

// hasUp reports whether a path goes up a directory.
func hasUp(lit string) bool {
	return slices.Contains(strings.Split(strings.ReplaceAll(lit, `\\`, "/"), "/"), "..")
}

// plainBelow reports whether lit, which holds a value jk does not know, begins with a directory written
// out and never goes up.
func plainBelow(lit string) bool {
	first, _, more := strings.Cut(lit, "/")
	return more && first != "" && !strings.Contains(first, "$") && !hasUp(lit)
}
