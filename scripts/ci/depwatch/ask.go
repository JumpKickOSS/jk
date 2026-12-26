package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// call asks a service and gives its answer, or an error that names it.
func (w *watch) call(method, url string, body []byte) ([]byte, error) {
	req, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "depwatch")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if w.token != "" && strings.HasPrefix(url, w.sites.github+"/") {
		req.Header.Set("Authorization", "Bearer "+w.token)
	}
	res, err := w.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", url, res.Status)
	}
	return io.ReadAll(io.LimitReader(res.Body, 64<<20))
}

func (w *watch) json(method, url string, body, into any) error {
	var sent []byte
	if body != nil {
		var err error
		if sent, err = json.Marshal(body); err != nil {
			return err
		}
	}
	b, err := w.call(method, url, sent)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, into); err != nil {
		return fmt.Errorf("%s: %w", url, err)
	}
	return nil
}

// finding is a package with an advisory.
type finding struct {
	dep   dep
	said  []string // each advisory's id and summary
	fixed []string // the versions that end them, as the advisories name them
}

// osvBatch is the most packages one request to osv.dev may ask about.
const osvBatch = 1000

func (w *watch) advisories(deps []dep) ([]finding, error) {
	type pkg struct {
		Name      string `json:"name"`
		Ecosystem string `json:"ecosystem"`
	}
	type query struct {
		Package pkg    `json:"package"`
		Version string `json:"version"`
	}
	ids := make([][]string, len(deps))
	for from := 0; from < len(deps); from += osvBatch {
		part := deps[from:min(from+osvBatch, len(deps))]
		var ask struct {
			Queries []query `json:"queries"`
		}
		for _, d := range part {
			ask.Queries = append(ask.Queries, query{Package: pkg{Name: d.name, Ecosystem: d.ecosystem}, Version: d.version})
		}
		var got struct {
			Results []struct {
				Vulns []struct{ ID string }
			}
		}
		if err := w.json(http.MethodPost, w.sites.osv+"/v1/querybatch", ask, &got); err != nil {
			return nil, err
		}
		if len(got.Results) != len(part) {
			return nil, fmt.Errorf("osv.dev answered %d of %d packages", len(got.Results), len(part))
		}
		for i, r := range got.Results {
			for _, v := range r.Vulns {
				ids[from+i] = append(ids[from+i], v.ID)
			}
		}
	}
	type advisory struct {
		ID, Summary, Details, Withdrawn string
		Affected                        []struct {
			Package struct{ Name, Ecosystem string }
			Ranges  []struct{ Events []map[string]string }
		}
	}
	about := map[string]*advisory{}
	for _, l := range ids {
		for _, id := range l {
			about[id] = &advisory{}
		}
	}
	names := slices.Sorted(maps.Keys(about))
	if err := eight(len(names), func(i int) error {
		return w.json(http.MethodGet, w.sites.osv+"/v1/vulns/"+url.PathEscape(names[i]), nil, about[names[i]])
	}); err != nil {
		return nil, err
	}
	var out []finding
	for i, d := range deps {
		f := finding{dep: d}
		for _, id := range ids[i] {
			a := about[id]
			if a.Withdrawn != "" {
				continue
			}
			line, _, _ := strings.Cut(cmp.Or(a.Summary, a.Details), "\n")
			f.said = append(f.said, id+" "+strings.ReplaceAll(line, "|", `\|`))
			for _, p := range a.Affected {
				if p.Package.Name != d.name {
					continue
				}
				for _, r := range p.Ranges {
					for _, e := range r.Events {
						// Of the branches an advisory names, the fixes this version can move up to.
						if v := e["fixed"]; v != "" && newer(v, d.version) && !slices.Contains(f.fixed, v) {
							f.fixed = append(f.fixed, v)
						}
					}
				}
			}
		}
		if len(f.said) > 0 {
			out = append(out, f)
		}
	}
	return out, nil
}

// late is a pin behind the latest stable.
type late struct{ from, version, latest, file, held string }

func (w *watch) behind(pins []pin) ([]late, error) {
	latest := make([]string, len(pins))
	if err := eight(len(pins), func(i int) (err error) {
		latest[i], err = w.latest(pins[i].From, pins[i].version)
		return err
	}); err != nil {
		return nil, err
	}
	var out []late
	for i, p := range pins {
		if newer(latest[i], p.version) {
			out = append(out, late{from: p.From, version: p.version, latest: latest[i], file: p.File, held: p.Held})
		}
	}
	slices.SortFunc(out, func(a, b late) int { return cmp.Or(cmp.Compare(a.from, b.from), cmp.Compare(a.file, b.file)) })
	return out, nil
}

// latest is the newest stable version of what from names (pins.toml), for a pin at version.
func (w *watch) latest(from, version string) (string, error) {
	kind, name, _ := strings.Cut(from, ":")
	switch kind {
	case "npm":
		var got struct {
			Tags map[string]string `json:"dist-tags"`
		}
		err := w.json(http.MethodGet, w.sites.npm+"/"+strings.Replace(name, "/", "%2f", 1), nil, &got)
		return got.Tags["latest"], err
	case "github":
		var got struct {
			Tag string `json:"tag_name"`
		}
		err := w.json(http.MethodGet, w.sites.github+"/repos/"+name+"/releases/latest", nil, &got)
		return strings.TrimLeftFunc(got.Tag, func(r rune) bool { return !unicode.IsDigit(r) }), err
	case "gomod":
		var got struct{ Version string }
		// The proxy's spelling of an upper-case letter.
		path := regexp.MustCompile(`[A-Z]`).ReplaceAllStringFunc(name, func(s string) string { return "!" + strings.ToLower(s) })
		err := w.json(http.MethodGet, w.sites.proxy+"/"+path+"/@latest", nil, &got)
		return strings.TrimPrefix(got.Version, "v"), err
	case "go":
		var got []struct{ Version string } // the stable releases, newest first
		if err := w.json(http.MethodGet, w.sites.godev+"/dl/?mode=json", nil, &got); err != nil || len(got) == 0 {
			return "", fmt.Errorf("go.dev names no release: %w", err)
		}
		return strings.TrimPrefix(got[0].Version, "go"), nil
	case "maven", "google":
		base := w.sites.central
		if kind == "google" {
			base = w.sites.google
		}
		group, artifact, _ := strings.Cut(name, ":")
		b, err := w.call(http.MethodGet, base+"/"+strings.ReplaceAll(group, ".", "/")+"/"+artifact+"/maven-metadata.xml", nil)
		if err != nil {
			return "", err
		}
		var got struct {
			Versions []string `xml:"versioning>versions>version"`
		}
		if err := xml.Unmarshal(b, &got); err != nil {
			return "", fmt.Errorf("%s: %w", name, err)
		}
		return newestLike(version, got.Versions), nil
	}
	return "", fmt.Errorf("%s: a pin comes from maven, google, npm, github, gomod or go", from)
}

// newestLike is the newest of versions that is a release as version is: with what follows its
// numbers the same (nothing, .Final, -jre), which leaves out every release candidate. A repository's
// metadata names the last upload, which may be an older line's.
func newestLike(version string, versions []string) string {
	_, like := numbers(version)
	best := version
	for _, v := range versions {
		n, rest := numbers(v)
		if rest == like && len(n) > 0 && n[0] < 1000 && newer(v, best) { // 1000: a date, from before the project had versions
			best = v
		}
	}
	return best
}

var leading = regexp.MustCompile(`^\d+(\.\d+)*`)

func numbers(v string) (n []int, rest string) {
	head := leading.FindString(v)
	if head != "" {
		for _, s := range strings.Split(head, ".") {
			i, err := strconv.Atoi(s)
			if err != nil {
				return nil, v
			}
			n = append(n, i)
		}
	}
	return n, v[len(head):]
}

// newer reports whether a's numbers are above b's.
func newer(a, b string) bool {
	x, _ := numbers(a)
	y, _ := numbers(b)
	for i := range max(len(x), len(y)) {
		var p, q int
		if i < len(x) {
			p = x[i]
		}
		if i < len(y) {
			q = y[i]
		}
		if p != q {
			return p > q
		}
	}
	return false
}
