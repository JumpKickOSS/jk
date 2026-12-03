package httpapi

import (
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/protocol"
)

// langKeys is a pack "lang" declaring a switch and a path key, as the daemon's PackPaths hands the
// packs' declarations to pack.ConfinedRequestPaths.
func langKeys(sections any, at string) ([]NamedPath, error) {
	paths, err := pack.ConfinedRequestPaths(sections, at, func(p string) ([]protocol.RequestKeyDecl, bool) {
		if p != "lang" {
			return nil, false
		}
		return []protocol.RequestKeyDecl{{Key: "fast", Kind: protocol.RequestKeyValue}, {Key: "out", Kind: protocol.RequestKeyPath}}, true
	})
	if err != nil {
		return nil, &Error{Code: CodeInvalidParams, Message: err.Error()}
	}
	var out []NamedPath
	for _, p := range paths {
		out = append(out, NamedPath{p.Name, p.Value})
	}
	return out, nil
}

// confineTo is an Options.Confine over one workspace, by real path as the daemon's is.
func confineTo(ws string) func(string) error {
	return func(p string) error {
		if osfile.Within(ws, p) {
			return nil
		}
		return &Error{Code: CodeAuth, Message: "refused: " + p + " is outside the workspaces"}
	}
}

// Every route that takes a path, every way out: refused before the backend hears of it, by the one
// layer (confined), and a path inside reaches the backend.
func TestConfinedRoutes(t *testing.T) {
	parent := t.TempDir()
	ws := filepath.Join(parent, "ws")
	sib := filepath.Join(parent, "wsx")
	elsewhere := t.TempDir()
	for _, d := range []string{filepath.Join(ws, "sub"), sib} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	sep := string(filepath.Separator)
	outside := map[string]string{
		"sibling":   sib,
		"dotdot":    ws + sep + ".." + sep + "wsx",
		"elsewhere": elsewhere,
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(elsewhere, filepath.Join(ws, "out")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(ws, "sub"), filepath.Join(ws, "in")); err != nil {
			t.Fatal(err)
		}
		outside["link-out"] = filepath.Join(ws, "out")
		outside["link-out-new-file"] = filepath.Join(ws, "out", "new")
		// Cleaned it is ws/x; the kernel follows out first and lands beside elsewhere.
		outside["link-dotdot"] = filepath.Join(ws, "out") + sep + ".." + sep + filepath.Base(elsewhere)
	} else {
		outside["other-drive"] = otherDrive(ws)
	}
	_, ts, f := testServer(t, func(o *Options) { o.Confine = confineTo(ws); o.PackPaths = langKeys })
	q := url.QueryEscape
	js := strconv.Quote
	type send struct{ method, path, body string }
	routes := map[string]func(p string) send{
		"project":        func(p string) send { return send{"GET", "/api/project?dir=" + q(p), ""} },
		"project twice":  func(p string) send { return send{"GET", "/api/project?dir=" + q(ws) + "&dir=" + q(p), ""} },
		"history":        func(p string) send { return send{"GET", "/api/history?dir=" + q(p), ""} },
		"history before": func(p string) send { return send{"GET", "/api/history?before=" + q("1@"+p), ""} },
		"record":         func(p string) send { return send{"GET", "/api/history/" + url.PathEscape("1@"+p), ""} },
		"details":        func(p string) send { return send{"GET", "/api/history/" + url.PathEscape("1@"+p) + "/details", ""} },
		"submit dir":     func(p string) send { return send{"POST", "/api/jobs", `{"verb":"build","dir":` + js(p) + `}`} },
		"submit DIR":     func(p string) send { return send{"POST", "/api/jobs", `{"verb":"build","DIR":` + js(p) + `}`} },
		"submit dir twice": func(p string) send {
			return send{"POST", "/api/jobs", `{"verb":"build","dir":` + js(ws) + `,"Dir":` + js(p) + `}`}
		},
		"submit vex": func(p string) send {
			return send{"POST", "/api/jobs", `{"verb":"audit","dir":` + js(ws) + `,"Build":{"AUDIT":{"vex":` + js(p+sep+"vex.json") + `}}}`}
		},
		"submit tarball": func(p string) send {
			return send{"POST", "/api/jobs", `{"verb":"build","dir":` + js(ws) + `,"build":{"image":{"tarball":` + js(p) + `}}}`}
		},
		"submit targetDir": func(p string) send {
			return send{"POST", "/api/jobs", `{"verb":"build","dir":` + js(ws) + `,"build":{"targetDir":` + js(p) + `}}`}
		},
		"submit cacheDir": func(p string) send {
			return send{"POST", "/api/jobs", `{"verb":"build","dir":` + js(ws) + `,"build":{"cacheDir":` + js(p) + `}}`}
		},
		"submit packs path": func(p string) send {
			return send{"POST", "/api/jobs", `{"verb":"build","dir":` + js(ws) + `,"build":{"packs":{"lang":{"fast":true,"out":` + js(p) + `}}}}`}
		},
		"submit packs OUT list": func(p string) send {
			return send{"POST", "/api/jobs", `{"verb":"build","dir":` + js(ws) + `,"BUILD":{"Packs":{"lang":{"OUT":[` + js(ws) + `,` + js(p) + `]}}}}`}
		},
		"cancel": func(p string) send { return send{"POST", "/api/cancel", `{"dir":` + js(p) + `}`} },
	}
	for rname, mk := range routes {
		for xname, p := range outside {
			s := mk(p)
			f.calls = nil
			resp := req(t, ts, s.method, s.path, s.body, nil)
			body := readAll(t, resp)
			if resp.StatusCode != 403 || !strings.Contains(body, "outside the workspaces") {
				t.Errorf("%s, %s (%s): %d %s", rname, xname, p, resp.StatusCode, body)
			}
			if len(f.calls) > 0 {
				t.Errorf("%s, %s: the backend heard of it: %v", rname, xname, f.calls)
			}
		}
		s := mk("relative" + sep + "dir")
		resp := req(t, ts, s.method, s.path, s.body, nil)
		if body := readAll(t, resp); resp.StatusCode != 400 || !strings.Contains(body, "not an absolute path") {
			t.Errorf("%s, a relative path: %d %s", rname, resp.StatusCode, body)
		}
	}

	inside := []string{ws, filepath.Join(ws, "sub"), filepath.Join(ws, "sub", "not-yet")}
	if runtime.GOOS != "windows" {
		inside = append(inside, filepath.Join(ws, "in"))
	}
	for _, p := range inside {
		for _, s := range []send{routes["project"](p), routes["submit dir"](p), routes["submit vex"](p), routes["cancel"](p), routes["history"](p),
			routes["submit packs path"](p), routes["record"](p), routes["details"](p)} {
			f.calls = nil
			resp := req(t, ts, s.method, s.path, s.body, nil)
			if body := readAll(t, resp); resp.StatusCode >= 300 || len(f.calls) == 0 {
				t.Errorf("%s %s inside (%s): %d %s (calls %v)", s.method, s.path, p, resp.StatusCode, body, f.calls)
			}
		}
	}
}

// A job's build.packs is opaque to the core: a key its pack does not declare, a section of a pack
// that is not loaded, or any section when the daemon gave no PackPaths, is a 400 naming it before
// the backend hears of it; declared switches pass.
func TestConfinedPackSections(t *testing.T) {
	ws := t.TempDir()
	js := strconv.Quote
	job := func(packs string) string {
		return `{"verb":"test","dir":` + js(ws) + `,"build":{"packs":` + packs + `}}`
	}
	_, ts, f := testServer(t, func(o *Options) { o.Confine = confineTo(ws); o.PackPaths = langKeys })
	for packs, want := range map[string]string{
		`{"lang":{"testFlags":["-coverprofile=/x"]}}`: "build.packs.lang.testFlags is not a key",
		`{"lang":{"Fast":true,"TESTFLAGS":[]}}`:       "build.packs.lang.TESTFLAGS is not a key",
		`{"other":{"fast":true}}`:                     "no pack named other",
		`{"lang":["-race"]}`:                          "build.packs.lang is not an object",
		`["lang"]`:                                    "build.packs is not an object",
		`{"lang":{"out":7}}`:                          "build.packs.lang.out is a path",
	} {
		f.calls = nil
		resp := req(t, ts, "POST", "/api/jobs", job(packs), nil)
		if body := readAll(t, resp); resp.StatusCode != 400 || !strings.Contains(body, want) || len(f.calls) > 0 {
			t.Errorf("%s: %d %s (calls %v), want 400 with %q", packs, resp.StatusCode, body, f.calls, want)
		}
	}
	for _, packs := range []string{`{"lang":{"FAST":true}}`, `{"lang":null}`, `null`, `{}`} {
		resp := req(t, ts, "POST", "/api/jobs", job(packs), nil)
		if body := readAll(t, resp); resp.StatusCode != 202 {
			t.Errorf("%s: %d %s, want 202", packs, resp.StatusCode, body)
		}
	}
	_, ts, f = testServer(t, func(o *Options) { o.Confine = confineTo(ws) })
	resp := req(t, ts, "POST", "/api/jobs", job(`{"lang":{"fast":true}}`), nil)
	if body := readAll(t, resp); resp.StatusCode != 400 || !strings.Contains(body, "build.packs is not taken") || len(f.calls) > 0 {
		t.Errorf("no PackPaths: %d %s", resp.StatusCode, body)
	}
}

// The check reads a body for its paths and hands the route the same bytes, or the same error:
// a body over the cap is still a 413, one that is not JSON still the route's 400, and a route that
// names no path is not touched.
func TestConfinedBodyPassesThrough(t *testing.T) {
	ws := t.TempDir()
	_, ts, f := testServer(t, func(o *Options) { o.Confine = confineTo(ws); o.MaxBodyBytes = 1024 })
	resp := req(t, ts, "POST", "/api/jobs", `{"verb":"build","dir":`+strconv.Quote(ws)+`,"x":"`+strings.Repeat("x", 2048)+`"}`, nil)
	if body := readAll(t, resp); resp.StatusCode != 413 || !strings.Contains(body, `"maxBytes":1024`) {
		t.Errorf("over the cap: %d %s", resp.StatusCode, body)
	}
	resp = req(t, ts, "POST", "/api/jobs", `[1]`, nil)
	if body := readAll(t, resp); resp.StatusCode != 400 || !strings.Contains(body, "JSON object") {
		t.Errorf("not an object: %d %s", resp.StatusCode, body)
	}
	resp = req(t, ts, "POST", "/api/jobs", `{"verb":"build","dir":`+strconv.Quote(ws)+`,"build":{"members":["app"]}}`, nil)
	if body := readAll(t, resp); resp.StatusCode != 202 || f.param("submit")["build"] == nil {
		t.Errorf("inside, body intact: %d %s %v", resp.StatusCode, body, f.param("submit"))
	}
	if resp := req(t, ts, "GET", "/api/config", "", nil); resp.StatusCode != 200 {
		t.Errorf("config: %d", resp.StatusCode)
	}
}

// otherDrive names a directory on a drive other than p's (Windows).
func otherDrive(p string) string {
	if strings.EqualFold(filepath.VolumeName(p), "D:") {
		return `E:\elsewhere`
	}
	return `D:\elsewhere`
}
