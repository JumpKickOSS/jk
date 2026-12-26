package notices

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// npmLicenses is the directory of an npm project that holds the licence texts of the packages it
// ships, <name>@<version>/ each, committed so that the notices need no installed packages.
const npmLicenses = "licenses"

// npmRuntimes are the tools that put a small runtime of their own into a bundle (Vite's module
// preloading, Rolldown's module helpers), so they ship though the lock file has them as tools.
var npmRuntimes = []string{"rolldown", "vite"}

// npmPackage is what the notices read of one entry of a package-lock.json.
type npmPackage struct {
	Version     string
	Resolved    string
	License     string
	Dev         bool
	DevOptional bool
	Link        bool

	name string // the package's, from the entry's path
	at   string // the entry's path, node_modules/<name>
}

func (p npmPackage) dir() string { return p.name + "@" + p.Version }

// npmShipped are the packages an npm project's build may put into what it ships: those the lock
// file does not mark as development only, and npmRuntimes. Sorted by name and version, each once.
func npmShipped(project string) ([]npmPackage, error) {
	file := filepath.Join(project, "package-lock.json")
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var lock struct {
		LockfileVersion int
		Packages        map[string]npmPackage
	}
	if err := json.Unmarshal(b, &lock); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	if lock.LockfileVersion != 3 {
		return nil, fmt.Errorf("%s: lockfileVersion %d, want 3", file, lock.LockfileVersion)
	}
	var out []npmPackage
	for at, p := range lock.Packages {
		_, name, installed := cutLast(at, "node_modules/")
		if !installed || (p.Dev || p.DevOptional) && !slices.Contains(npmRuntimes, name) {
			continue // the project itself, a tool
		}
		if p.Link || p.Version == "" || !fs.ValidPath(name) {
			return nil, fmt.Errorf("%s: %s is no published package", file, at)
		}
		p.name, p.at = name, at
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b npmPackage) int { return strings.Compare(a.dir()+"\x00"+a.at, b.dir()+"\x00"+b.at) })
	return slices.CompactFunc(out, func(a, b npmPackage) bool { return a.dir() == b.dir() }), nil
}

func cutLast(s, sep string) (before, after string, found bool) {
	i := strings.LastIndex(s, sep)
	if i < 0 {
		return s, "", false
	}
	return s[:i], s[i+len(sep):], true
}

// npmTexts are the <name>@<version> directories under the project's licenses/.
func npmTexts(project string) ([]string, error) {
	var out []string
	for _, glob := range []string{"[^@]*@*", "@*/*@*"} {
		ms, err := fs.Glob(os.DirFS(filepath.Join(project, npmLicenses)), glob)
		if err != nil {
			return nil, err
		}
		out = append(out, ms...)
	}
	slices.Sort(out)
	return out, nil
}

// Npm is one component per package the npm project ships (its package-lock.json), with the licence
// the lock file names and the texts under licenses/. A package with no text there, a text of a
// package the lock file does not ship, and a text that is another licence's than the one named
// are errors: SyncNpmTexts brings the texts up to date.
func Npm(project string) ([]Component, error) {
	pkgs, err := npmShipped(project)
	if err != nil {
		return nil, err
	}
	have, err := npmTexts(project)
	if err != nil {
		return nil, err
	}
	var out []Component
	var faults []error
	for _, p := range pkgs {
		i := slices.Index(have, p.dir())
		if i < 0 {
			faults = append(faults, fmt.Errorf("no licence text for %s", p.dir()))
			continue
		}
		have = slices.Delete(have, i, i+1)
		ts, err := ReadTexts(filepath.Join(project, npmLicenses, filepath.FromSlash(p.dir())))
		if err != nil {
			return nil, err
		}
		if id := firstLicense(ts); id == "" || !strings.Contains(p.License, id) {
			faults = append(faults, fmt.Errorf("%s names the licence %q, its text is %q", p.dir(), p.License, id))
			continue
		}
		out = append(out, Component{Name: p.name, Version: p.Version, License: bareChoice(p.License), Source: p.Resolved, Texts: ts})
	}
	for _, d := range have {
		faults = append(faults, fmt.Errorf("%s has a licence text and is not shipped", d))
	}
	if len(faults) > 0 {
		return nil, fmt.Errorf("%s: %w", filepath.Join(project, npmLicenses), errors.Join(faults...))
	}
	return out, nil
}

// bareChoice is a licence expression without the parentheses npm's authors put around a whole choice
// ("(MPL-2.0 OR Apache-2.0)").
func bareChoice(expr string) string {
	if inner, ok := strings.CutPrefix(expr, "("); ok && strings.IndexByte(inner, ')') == len(inner)-1 {
		return inner[:len(inner)-1]
	}
	return expr
}

// firstLicense is the licence the texts open with, their package's own: some go on with those of
// the parts it took from others (@solid-primitives/utils, Vite).
func firstLicense(ts []Text) string {
	for _, t := range ts {
		paragraphs := strings.SplitAfter(strings.ReplaceAll(t.Body, "\r\n", "\n"), "\n\n")
		for i := range paragraphs {
			start := Text{Name: t.Name, Body: strings.Join(paragraphs[:i+1], "")}
			if id := LicenseOf([]Text{start}); id != "" {
				return id
			}
		}
	}
	return ""
}

// SyncNpmTexts makes licenses/ hold the texts of what the npm project ships, and nothing else: a
// missing one is copied from the installed package, which must be the lock file's version.
func SyncNpmTexts(project string) error {
	pkgs, err := npmShipped(project)
	if err != nil {
		return err
	}
	have, err := npmTexts(project)
	if err != nil {
		return err
	}
	for _, d := range have {
		if !slices.ContainsFunc(pkgs, func(p npmPackage) bool { return p.dir() == d }) {
			if err := os.RemoveAll(filepath.Join(project, npmLicenses, filepath.FromSlash(d))); err != nil {
				return err
			}
		}
	}
	for _, p := range pkgs {
		if slices.Contains(have, p.dir()) {
			continue
		}
		from := filepath.Join(project, filepath.FromSlash(p.at))
		var installed struct{ Version string }
		b, err := os.ReadFile(filepath.Join(from, "package.json"))
		if err == nil {
			err = json.Unmarshal(b, &installed)
		}
		if err != nil || installed.Version != p.Version {
			return fmt.Errorf("%s is not installed under %s (found %q): run npm ci there first", p.dir(), project, installed.Version)
		}
		ts, err := ReadTexts(from)
		if err != nil {
			return err
		}
		if len(ts) == 0 {
			return fmt.Errorf("%s ships no licence file", p.dir())
		}
		for _, t := range ts {
			to := filepath.Join(project, npmLicenses, filepath.FromSlash(path.Join(p.dir(), t.Name)))
			if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(to, []byte(strings.ReplaceAll(t.Body, "\r\n", "\n")), 0o644); err != nil {
				return err
			}
		}
	}
	return nil
}
