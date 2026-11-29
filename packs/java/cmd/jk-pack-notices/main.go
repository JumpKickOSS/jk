// Command jk-pack-notices writes the Java pack's third-party notices: one entry per jar under
// lib/ and plugins/ (the pack's own jk-* jars excepted, which are this project's), with its
// licence and the licence and notice files the jar carries, and the third-party code the jk jars
// themselves include (licenses.toml [[included]]).
//
//	jk-pack-notices [-pack DIR] [-out FILE] [-check]
//
// A jar's licence comes from, in order: licenses.toml (an entry for its artifact, checked by
// hand against the source it names), its OSGi Bundle-License, the licences its embedded POM
// declares, the licence file it carries. A jar with none of these, or whose licence is none the
// release may ship, fails the run: add it to licenses.toml with a source after checking.
package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	toml "github.com/pelletier/go-toml/v2"

	"jumpkick.build/jk/internal/release/licenses"
	"jumpkick.build/jk/internal/release/notices"
)

// table is licenses.toml.
type table struct {
	Jar []struct {
		Artifact string `toml:"artifact"`
		License  string `toml:"license"`
		Source   string `toml:"source"`
	} `toml:"jar"`
	Included []struct {
		Name    string `toml:"name"`
		Version string `toml:"version"`
		License string `toml:"license"`
		Source  string `toml:"source"`
		In      string `toml:"in"`
		Notice  string `toml:"notice"`
	} `toml:"included"`
}

var jarName = regexp.MustCompile(`^(.+?)-([0-9][^/]*)\.jar$`)

// artifact splits a jar's file name into its artifact and version ("" when unversioned).
func artifact(name string) (string, string) {
	if m := jarName.FindStringSubmatch(name); m != nil {
		return m[1], m[2]
	}
	return strings.TrimSuffix(name, ".jar"), ""
}

type jarFacts struct {
	bundle string   // Bundle-License
	pom    []string // <licenses><license><name> of the embedded POMs
	texts  []notices.Text
	coords string // groupId:artifactId of the first pom.properties
}

var metaLicence = regexp.MustCompile(`(?i)^(meta-inf/)?(licen[cs]e|notice|copying)([-._][^/]*)?$`)

func readJar(path string) (jarFacts, error) {
	var f jarFacts
	z, err := zip.OpenReader(path)
	if err != nil {
		return f, err
	}
	defer z.Close()
	read := func(zf *zip.File) ([]byte, error) {
		r, err := zf.Open()
		if err != nil {
			return nil, err
		}
		defer r.Close()
		return io.ReadAll(io.LimitReader(r, 4<<20))
	}
	for _, zf := range z.File {
		n := zf.Name
		switch {
		case n == "META-INF/MANIFEST.MF":
			b, err := read(zf)
			if err != nil {
				return f, err
			}
			f.bundle = manifestValue(b, "Bundle-License")
		case strings.HasPrefix(n, "META-INF/maven/") && strings.HasSuffix(n, "/pom.xml"):
			b, err := read(zf)
			if err != nil {
				return f, err
			}
			var p struct {
				Licenses []struct {
					Name string `xml:"name"`
					URL  string `xml:"url"`
				} `xml:"licenses>license"`
			}
			if xml.Unmarshal(b, &p) == nil {
				for _, l := range p.Licenses {
					f.pom = append(f.pom, strings.TrimSpace(l.Name), strings.TrimSpace(l.URL))
				}
			}
		case strings.HasPrefix(n, "META-INF/maven/") && strings.HasSuffix(n, "/pom.properties") && f.coords == "":
			b, err := read(zf)
			if err != nil {
				return f, err
			}
			props := map[string]string{}
			for _, l := range strings.Split(string(b), "\n") {
				if k, v, ok := strings.Cut(strings.TrimSpace(l), "="); ok {
					props[k] = v
				}
			}
			if props["groupId"] != "" {
				f.coords = props["groupId"] + ":" + props["artifactId"]
			}
		case metaLicence.MatchString(n):
			b, err := read(zf)
			if err != nil {
				return f, err
			}
			f.texts = append(f.texts, notices.Text{Name: n, Body: string(b)})
		}
	}
	return f, nil
}

// manifestValue is one main attribute of a jar manifest (continuation lines joined).
func manifestValue(mf []byte, key string) string {
	var val strings.Builder
	in := false
	sc := bufio.NewScanner(bytes.NewReader(mf))
	for sc.Scan() {
		l := strings.TrimRight(sc.Text(), "\r")
		switch {
		case in && strings.HasPrefix(l, " "):
			val.WriteString(l[1:])
		case in:
			return strings.TrimSpace(val.String())
		case strings.HasPrefix(l, key+": "):
			in = true
			val.WriteString(strings.TrimPrefix(l, key+": "))
		}
	}
	return strings.TrimSpace(val.String())
}

// licenseOf decides a jar's licence from its facts (the table checked first by the caller).
func licenseOf(f jarFacts) string {
	if id := licenses.Named(f.bundle); f.bundle != "" && id != "" {
		return id
	}
	for _, n := range f.pom {
		if id := licenses.Named(n); id != "" {
			return id
		}
	}
	return notices.LicenseOf(f.texts)
}

func run(pack, out string, check bool) error {
	b, err := os.ReadFile(filepath.Join(pack, "licenses.toml"))
	if err != nil {
		return err
	}
	var t table
	if err := toml.Unmarshal(b, &t); err != nil {
		return fmt.Errorf("licenses.toml: %w", err)
	}
	byArtifact := map[string]int{}
	for i, j := range t.Jar {
		if !licenses.IsKnown(j.License) || j.Source == "" {
			return fmt.Errorf("licenses.toml: %s: a known SPDX licence and a source are required", j.Artifact)
		}
		byArtifact[j.Artifact] = i
	}
	used := map[string]bool{}
	var jars []notices.Component
	var own []string
	for _, sub := range []string{"lib", "plugins"} {
		root := filepath.Join(pack, sub)
		if _, err := os.Stat(root); errors.Is(err, fs.ErrNotExist) {
			if sub == "lib" {
				return fmt.Errorf("%s: no lib/ (run assemble.sh first)", pack)
			}
			continue
		}
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".jar") {
				return err
			}
			name := d.Name()
			a, v := artifact(name)
			if strings.HasPrefix(name, "jk-") {
				own = append(own, name)
				return nil
			}
			f, err := readJar(p)
			if err != nil {
				return fmt.Errorf("%s: %w", p, err)
			}
			c := notices.Component{Name: a, Version: v, Texts: f.texts, Source: f.coords}
			if i, ok := byArtifact[a]; ok {
				c.License, c.Source = t.Jar[i].License, t.Jar[i].Source
				used[a] = true
			} else {
				c.License = licenseOf(f)
			}
			if c.Source == "" {
				c.Source = name
			}
			jars = append(jars, c)
			return nil
		})
		if err != nil {
			return err
		}
	}
	notices.Sort(jars)
	// One entry per artifact and version (a plugin's closure repeats lib's jars).
	var dedup []notices.Component
	for i, c := range jars {
		if i > 0 && c.Name == jars[i-1].Name && c.Version == jars[i-1].Version {
			continue
		}
		dedup = append(dedup, c)
	}
	if err := notices.Check(dedup); err != nil {
		return err
	}
	var inc []notices.Component
	for _, x := range t.Included {
		if !licenses.IsKnown(x.License) || x.Source == "" {
			return fmt.Errorf("licenses.toml: included %s: a known SPDX licence and a source are required", x.Name)
		}
		c := notices.Component{Name: x.Name, Version: x.Version, License: x.License, Source: x.Source}
		if x.Notice != "" {
			c.Texts = []notices.Text{{Name: "in " + x.In, Body: x.Notice}}
		}
		inc = append(inc, c)
	}
	doc := notices.Render("Java pack: third-party notices",
		fmt.Sprintf("The Java pack (packs/java) runs on the jars below. %d jk-* jars are this project's own (Apache-2.0, LICENSE "+
			"and NOTICE at the top of the release). The other jars are each under their own licence, reproduced from the jar where it "+
			"carries one. Generated by `go run ./packs/java/cmd/jk-pack-notices` from the jars in lib/ and plugins/ and from "+
			"packs/java/licenses.toml; do not edit by hand.", len(own)),
		[]notices.Section{
			{Title: "Jars", Components: dedup},
			{Title: "Third-party code inside the jk jars", Components: inc},
		})
	if check {
		old, _ := os.ReadFile(out)
		if !bytes.Equal(old, doc) {
			return fmt.Errorf("%s is out of date: rerun jk-pack-notices", out)
		}
	} else if err := os.WriteFile(out, doc, 0o644); err != nil {
		return err
	}
	var stale []string
	for a := range byArtifact {
		if !used[a] {
			stale = append(stale, a)
		}
	}
	if len(stale) > 0 {
		fmt.Fprintf(os.Stderr, "jk-pack-notices: licenses.toml names artifacts no jar has (kept for other plugin sets): %s\n", strings.Join(stale, ", "))
	}
	return nil
}

func main() {
	pack := flag.String("pack", ".", "the pack directory (lib/, plugins/, licenses.toml)")
	out := flag.String("out", "", "the notices file (default <pack>/THIRD_PARTY_NOTICES.md)")
	check := flag.Bool("check", false, "fail when the file is not what it would be regenerated as")
	flag.Parse()
	if *out == "" {
		*out = filepath.Join(*pack, "THIRD_PARTY_NOTICES.md")
	}
	if err := run(*pack, *out, *check); err != nil {
		fmt.Fprintln(os.Stderr, "jk-pack-notices:", err)
		os.Exit(1)
	}
}
