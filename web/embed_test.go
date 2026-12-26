package web

import (
	"crypto/sha512"
	"encoding/base64"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path"
	"regexp"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/httpapi/static"
)

func TestTreeHoldsTheShell(t *testing.T) {
	for _, name := range []string{"index.html", "app.js", "api.js", "protocol.js", "wire.js", "fold.js", "style.css", "sw.js", "manifest.webmanifest"} {
		if _, err := fs.Stat(Static(), name); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Every module index.html and the scripts import must be in the tree: a missing one is a blank
// dashboard.
func TestImportsResolve(t *testing.T) {
	imp := regexp.MustCompile(`(?m)^\s*(?:import|export)\s[^'"]*?from\s+'(\./[^']+)'|import\('(\./[^']+)'\)`)
	err := fs.WalkDir(Static(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".js") || strings.HasPrefix(p, "vendor/") {
			return err
		}
		b, _ := fs.ReadFile(Static(), p)
		for _, m := range imp.FindAllStringSubmatch(string(b), -1) {
			spec := m[1] + m[2]
			if _, err := fs.Stat(Static(), strings.TrimPrefix(spec, "./")); err != nil {
				t.Errorf("%s imports %s, which is not in the tree", p, spec)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// docHosts are the hosts a shell file may name in a URL: documentation links the user follows and
// XML namespaces. Nothing the dashboard loads comes from another origin (vendor/README.md).
var docHosts = map[string]bool{"github.com": true, "www.w3.org": true}

// The dashboard works offline: no shell file outside vendor/ names a URL on another host, so no
// script, stylesheet, font or worker can come from one.
func TestShellNamesNoOtherOrigin(t *testing.T) {
	url := regexp.MustCompile(`(?i)\bhttps?://([a-z0-9.-]+)`)
	scanned := 0
	err := fs.WalkDir(Static(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasPrefix(p, "vendor/") {
			return err
		}
		switch path.Ext(p) {
		case ".html", ".js", ".mjs", ".css", ".svg", ".webmanifest", ".json":
		default:
			return nil
		}
		scanned++
		b, _ := fs.ReadFile(Static(), p)
		for _, m := range url.FindAllStringSubmatch(string(b), -1) {
			if !docHosts[strings.ToLower(m[1])] {
				t.Errorf("%s names %s, another origin", p, m[0])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if scanned < 10 {
		t.Fatalf("scanned only %d files: the walk is broken", scanned)
	}
}

// Every vendored library sits in vendor/<name>-<version>/ with its licence, and vendor/README.md
// lists its version (the third-party notice is built from that table).
func TestVendorDirsCarryLicences(t *testing.T) {
	readme, err := fs.ReadFile(Static(), "vendor/README.md")
	if err != nil {
		t.Fatal(err)
	}
	dirName := regexp.MustCompile(`^([a-z0-9-]+?)-([0-9]+\.[0-9]+\.[0-9]+)$`)
	licence := regexp.MustCompile(`^(LICEN[CS]E|COPYING|OFL)`)
	entries, err := fs.ReadDir(Static(), "vendor")
	if err != nil {
		t.Fatal(err)
	}
	dirs := 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dirs++
		m := dirName.FindStringSubmatch(e.Name())
		if m == nil {
			t.Errorf("vendor/%s is not <name>-<version>", e.Name())
			continue
		}
		files, _ := fs.ReadDir(Static(), "vendor/"+e.Name())
		found := false
		for _, f := range files {
			found = found || (!f.IsDir() && licence.MatchString(f.Name()))
		}
		if !found {
			t.Errorf("vendor/%s has no licence file", e.Name())
		}
		if !strings.Contains(string(readme), "| "+m[2]+" |") {
			t.Errorf("vendor/README.md lists no version %s for vendor/%s", m[2], e.Name())
		}
	}
	if dirs < 9 {
		t.Fatalf("found only %d vendor directories", dirs)
	}
}

// Every subresource-integrity pin matches the vendored bytes it names: a stale hash is a blank pane.
func TestIntegrityPinsMatchTheFiles(t *testing.T) {
	type pin struct{ from, file, want string }
	var pins []pin
	html, _ := fs.ReadFile(Static(), "index.html")
	for _, m := range regexp.MustCompile(`<script src="([^"]+)"\s+integrity="([^"]+)"`).FindAllStringSubmatch(string(html), -1) {
		pins = append(pins, pin{"index.html", m[1], m[2]})
	}
	js, _ := fs.ReadFile(Static(), "monaco.js")
	base := regexp.MustCompile(`const MONACO_BASE = new URL\('\./([^']+)'`).FindStringSubmatch(string(js))
	if base == nil {
		t.Fatal("monaco.js: no MONACO_BASE")
	}
	src := `src: (?:new URL\('\./([^']+)', import\.meta\.url\)\.href|` + "`\\$\\{MONACO_BASE\\}/([^`]+)`" + `),\s*integrity: '([^']+)'`
	for _, m := range regexp.MustCompile(src).FindAllStringSubmatch(string(js), -1) {
		file := m[1]
		if m[2] != "" {
			file = base[1] + "/" + m[2]
		}
		pins = append(pins, pin{"monaco.js", file, m[3]})
	}
	if len(pins) < 4 {
		t.Fatalf("found only %v: the scan is broken", pins)
	}
	for _, p := range pins {
		b, err := fs.ReadFile(Static(), p.file)
		if err != nil {
			t.Errorf("%s pins %s, which is not in the tree", p.from, p.file)
			continue
		}
		sum := sha512.Sum384(b)
		if got := "sha384-" + base64.StdEncoding.EncodeToString(sum[:]); got != p.want {
			t.Errorf("%s pins %s at %s; the file is %s", p.from, p.file, p.want, got)
		}
	}
}

func TestServedThroughStatic(t *testing.T) {
	h := static.New(Static(), static.Policy)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `<div id="app"`) {
		t.Fatalf("shell: %d", rec.Code)
	}
	if rec.Header().Get("Content-Security-Policy") != static.Policy {
		t.Fatal("shell without its policy")
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/protocol.js", nil))
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "text/javascript; charset=utf-8" {
		t.Fatalf("module: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
}

// The application as this package was compiled: not built (a .gitkeep alone, a clone with no Node),
// or whole, every file its page names being there under the path jkd serves it at.
func TestAppIsWholeOrAbsent(t *testing.T) {
	page, err := fs.ReadFile(App(), "index.html")
	if err != nil {
		es, err := fs.ReadDir(App(), ".")
		if err != nil || len(es) != 1 || es[0].Name() != ".gitkeep" {
			t.Fatalf("no index.html among %v (%v): half a build", es, err)
		}
		return
	}
	refs := regexp.MustCompile(`(?:src|href)="([^"]+)"`).FindAllStringSubmatch(string(page), -1)
	if len(refs) < 2 {
		t.Fatalf("the page names %v: want its script and its stylesheet", refs)
	}
	for _, r := range refs {
		name, ok := strings.CutPrefix(r[1], "/next/")
		if !ok {
			t.Errorf("the page names %s, outside /next/", r[1])
		} else if _, err := fs.Stat(App(), name); err != nil {
			t.Errorf("the page names %s: %v", r[1], err)
		}
	}
}
