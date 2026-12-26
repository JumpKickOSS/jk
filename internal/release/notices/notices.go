// Package notices writes the third-party notices a release ships: one entry per component that
// lands in a release archive (each Go module linked into a shipped binary, the Go toolchain's
// standard library and runtime, each npm package of the dashboard, and whatever a pack lists of its own),
// with its SPDX licence and the licence and notice texts it carries, verbatim.
//
// A component whose licence cannot be named is an error, never a guess (Unknown).
package notices

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/release/licenses"
)

// Text is one licence or notice file of a component.
type Text struct {
	Name string
	Body string
}

// Component is one third-party component of a release.
type Component struct {
	Name    string
	Version string
	License string // SPDX; "" when unknown
	Source  string // where it comes from (a module path, a URL)
	Texts   []Text
}

// Unknown is the error for components whose licence could not be named.
type Unknown struct{ Names []string }

func (u *Unknown) Error() string {
	return "no known licence for: " + strings.Join(u.Names, ", ") +
		" (add the component to the overrides with its SPDX id and a source, or remove it)"
}

// Check is an *Unknown naming every component with no known licence, or nil.
func Check(cs []Component) error {
	var bad []string
	for _, c := range cs {
		if !licenses.IsKnown(c.License) {
			bad = append(bad, c.Name+"@"+c.Version)
		}
	}
	if len(bad) > 0 {
		return &Unknown{Names: bad}
	}
	return nil
}

// licenceFile matches the names of the files a component's licence and notices live in.
var licenceFile = regexp.MustCompile(`(?i)^(licen[cs]e|copying|notice|third_party_notices|patents|ofl)([-._].*)?$`)

// ReadTexts reads the licence and notice files at the top of dir, and those in its LICENSES
// or licenses directory, sorted by name.
func ReadTexts(dir string) ([]Text, error) {
	var out []Text
	add := func(d, prefix string) error {
		es, err := os.ReadDir(d)
		if err != nil {
			return err
		}
		for _, e := range es {
			if e.IsDir() || !licenceFile.MatchString(e.Name()) && prefix == "" {
				continue
			}
			b, err := os.ReadFile(filepath.Join(d, e.Name()))
			if err != nil {
				return err
			}
			out = append(out, Text{Name: prefix + e.Name(), Body: string(b)})
		}
		return nil
	}
	if err := add(dir, ""); err != nil {
		return nil, err
	}
	// The directories as listed, not stat'ed by name: on a case-insensitive file system (Windows,
	// macOS) a stat of LICENSES finds licenses/, and its files were read twice under two names.
	es, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range es {
		if sub := e.Name(); e.IsDir() && (sub == "LICENSES" || sub == "licenses") {
			if err := add(filepath.Join(dir, sub), sub+"/"); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// LicenseOf names the licence of a component from its texts: the first top-level licence file
// (LICENSE, COPYING) that classifies.
func LicenseOf(ts []Text) string {
	for _, t := range ts {
		n := strings.ToLower(t.Name)
		if strings.HasPrefix(n, "licenses/") {
			continue // the licences of a component's parts, not its own
		}
		n = path.Base(n)
		if strings.HasPrefix(n, "notice") || strings.HasPrefix(n, "third_party") || strings.HasPrefix(n, "patents") {
			continue
		}
		if id := licenses.Classify(t.Body); id != "" {
			return id
		}
	}
	return ""
}

// goModule is the part of `go list -json` this package reads.
type goPackage struct {
	Standard bool
	Module   *struct {
		Path    string
		Version string
		Dir     string
		Main    bool
		Replace *struct {
			Path    string
			Version string
			Dir     string
		}
	}
}

// Platforms are the GOOS/GOARCH pairs a release builds for.
var Platforms = [][2]string{{"linux", "amd64"}, {"linux", "arm64"}, {"darwin", "amd64"}, {"darwin", "arm64"},
	{"windows", "amd64"}, {"windows", "arm64"}}

// GoModules is one component per module that any of pkgs links on any platform (the main
// module excluded), and one for the Go distribution (its standard library and runtime are in
// every binary), read with `go list -deps` in root.
func GoModules(root string, pkgs []string) ([]Component, error) {
	type key struct{ path, version string }
	mods := map[key]string{}
	for _, p := range Platforms {
		cmd := proc.Command("go", append([]string{"list", "-deps", "-json=Standard,Module"}, pkgs...)...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GOOS="+p[0], "GOARCH="+p[1], "CGO_ENABLED=0", "GOFLAGS=-mod=mod")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("go list for %s/%s: %v: %s", p[0], p[1], err, stderr.String())
		}
		dec := json.NewDecoder(bytes.NewReader(out))
		for {
			var gp goPackage
			if err := dec.Decode(&gp); errors.Is(err, io.EOF) {
				break
			} else if err != nil {
				return nil, err
			}
			if gp.Standard || gp.Module == nil || gp.Module.Main {
				continue
			}
			m := gp.Module
			path, version, dir := m.Path, m.Version, m.Dir
			if r := m.Replace; r != nil {
				path, version, dir = r.Path, r.Version, r.Dir
			}
			mods[key{path, version}] = dir
		}
	}
	var out []Component
	for k, dir := range mods {
		ts, err := ReadTexts(dir)
		if err != nil {
			return nil, err
		}
		out = append(out, Component{Name: k.path, Version: k.version, License: LicenseOf(ts),
			Source: "https://pkg.go.dev/" + k.path + "@" + k.version, Texts: ts})
	}
	goroot, version, err := goDist(root)
	if err != nil {
		return nil, err
	}
	ts, err := goTexts(goroot)
	if err != nil {
		return nil, err
	}
	out = append(out, Component{Name: "The Go programming language (standard library and runtime)", Version: version,
		License: LicenseOf(ts), Source: "https://go.dev", Texts: ts})
	Sort(out)
	return out, nil
}

// goTexts is the licence and notice files of the Go distribution at goroot. A package manager may
// move its LICENSE out of GOROOT (Homebrew keeps GOROOT in <prefix>/libexec and the licence in
// <prefix>): when goroot's own files name no licence, those of the directory above are added.
func goTexts(goroot string) ([]Text, error) {
	ts, err := ReadTexts(goroot)
	if err != nil || LicenseOf(ts) != "" {
		return ts, err
	}
	up, err := ReadTexts(filepath.Dir(goroot))
	if err != nil || LicenseOf(up) == "" {
		return ts, nil
	}
	return append(up, ts...), nil
}

func goDist(root string) (goroot, version string, err error) {
	cmd := proc.Command("go", "env", "GOROOT", "GOVERSION")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		return "", "", fmt.Errorf("go env: %v", err)
	}
	f := goEnvLines(string(out))
	if len(f) != 2 {
		return "", "", fmt.Errorf("go env printed %q", out)
	}
	version = strings.TrimPrefix(f[1], "go")
	if b, err := os.ReadFile(filepath.Join(root, "go.mod")); err == nil {
		if v := releaseGo(string(b)); v != "" {
			version = v
		}
	}
	return f[0], version, nil
}

// goEnvLines is `go env` output of several keys, one value per line: a GOROOT may hold a space
// (C:\Program Files\Go), which a split on spaces broke on a Windows desktop (JK-JX8T4).
func goEnvLines(out string) []string {
	return strings.Split(strings.TrimSpace(strings.ReplaceAll(out, "\r\n", "\n")), "\n")
}

// releaseGo is the Go release a go.mod pins exactly, which is the one the release builds with
// (setup-go reads go.mod): its toolchain line, else a go line naming a patch release ("1.27.3");
// "" when it names only a language version ("1.27"). The notices name that Go and not the one this
// machine has: a newer patch release here (Homebrew's, or the one jk installs) links the same
// licence texts but is not what the archives carry, and the checked-in file must not depend on it.
func releaseGo(gomod string) string {
	var goLine string
	for _, l := range strings.Split(gomod, "\n") {
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		switch f[0] {
		case "toolchain":
			return strings.TrimPrefix(f[1], "go")
		case "go":
			goLine = f[1]
		}
	}
	if strings.Count(goLine, ".") >= 2 {
		return goLine
	}
	return ""
}

// vendorRow is one row of a vendor directory's README.md table: name | version | licence | source.
type vendorRow struct{ name, version, license, source string }

var vendorRowRE = regexp.MustCompile(`^\|\s*([^|]+?)\s*\|\s*([0-9][^|]*?)\s*\|\s*([^|]+?)\s*\|\s*(\S+)\s*\|$`)

func vendorRows(dir string) []vendorRow {
	b, err := os.ReadFile(filepath.Join(dir, "README.md"))
	if err != nil {
		return nil
	}
	var out []vendorRow
	for _, l := range strings.Split(string(b), "\n") {
		if m := vendorRowRE.FindStringSubmatch(strings.TrimSpace(l)); m != nil {
			out = append(out, vendorRow{m[1], m[2], m[3], m[4]})
		}
	}
	return out
}

// Vendored is one component per directory of dir named <name>-<version> (a vendored asset with
// its licence files beside it). Where dir's README.md has a table row for it (name | version |
// licence | source; the name may be the package's, "@scope/name"), the row's name, licence and
// source are taken: the row is where a licence the files alone do not show is written down (a
// bundle under two licences).
func Vendored(dir, source string) ([]Component, error) {
	es, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	rows := vendorRows(dir)
	var out []Component
	nameVersion := regexp.MustCompile(`^(.+)-(v?[0-9][0-9A-Za-z.+-]*)$`)
	for _, e := range es {
		if !e.IsDir() {
			continue
		}
		m := nameVersion.FindStringSubmatch(e.Name())
		if m == nil {
			return nil, fmt.Errorf("%s: a vendored directory is named <name>-<version>", filepath.Join(dir, e.Name()))
		}
		ts, err := ReadTexts(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		c := Component{Name: m[1], Version: m[2], License: LicenseOf(ts), Source: source, Texts: ts}
		var hit []vendorRow
		for _, r := range rows {
			flat := strings.ReplaceAll(strings.TrimPrefix(r.name, "@"), "/", "-")
			if r.version == m[2] && strings.Contains(flat, m[1]) {
				hit = append(hit, r)
			}
		}
		switch len(hit) {
		case 1:
			c.Name, c.License, c.Source = hit[0].name, hit[0].license, hit[0].source
		case 0:
			if len(rows) > 0 {
				return nil, fmt.Errorf("%s: no row in %s/README.md", e.Name(), dir)
			}
		default:
			return nil, fmt.Errorf("%s: %d rows in %s/README.md match it", e.Name(), len(hit), dir)
		}
		out = append(out, c)
	}
	Sort(out)
	return out, nil
}

// Sort orders components by name, then version.
func Sort(cs []Component) {
	sort.Slice(cs, func(i, j int) bool {
		if cs[i].Name != cs[j].Name {
			return cs[i].Name < cs[j].Name
		}
		return cs[i].Version < cs[j].Version
	})
}

// Section is one titled group of components.
type Section struct {
	Title      string
	Intro      string
	Components []Component
}

// Render writes the notices file: a table of every component, then each component's texts.
// The same licence text shared by several components is written once and referred to.
func Render(title, intro string, sections []Section) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n%s\n\n", title, strings.TrimSpace(intro))
	for _, s := range sections {
		fmt.Fprintf(&b, "## %s\n\n", s.Title)
		if s.Intro != "" {
			fmt.Fprintf(&b, "%s\n\n", strings.TrimSpace(s.Intro))
		}
		b.WriteString("| Component | Version | Licence | Source |\n|---|---|---|---|\n")
		for _, c := range s.Components {
			fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", c.Name, c.Version, c.License, c.Source)
		}
		b.WriteString("\n")
	}
	b.WriteString("## Licence and notice texts\n\n")
	seen := map[string]string{} // text body to the first component@file that carried it
	for _, s := range sections {
		for _, c := range s.Components {
			fmt.Fprintf(&b, "### %s %s\n\n", c.Name, c.Version)
			if len(c.Texts) == 0 {
				fmt.Fprintf(&b, "Licensed under %s; the component ships no licence file of its own: the SPDX text applies (https://spdx.org/licenses/%s.html).\n\n", c.License, c.License)
			}
			for _, t := range c.Texts {
				body := strings.TrimSpace(strings.ReplaceAll(t.Body, "\r\n", "\n"))
				if first, ok := seen[body]; ok {
					fmt.Fprintf(&b, "`%s`: the same text as %s.\n\n", t.Name, first)
					continue
				}
				seen[body] = c.Name + " " + c.Version + " `" + t.Name + "`"
				fence := "```"
				for strings.Contains(body, fence) {
					fence += "`"
				}
				fmt.Fprintf(&b, "`%s`:\n\n%s text\n%s\n%s\n\n", t.Name, fence, body, fence)
			}
		}
	}
	return []byte(strings.TrimRight(b.String(), "\n") + "\n")
}

// Names are the component names of cs, for messages.
func Names(cs []Component) []string {
	var n []string
	for _, c := range cs {
		n = append(n, c.Name)
	}
	return slices.Compact(n)
}
