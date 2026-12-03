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
)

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
	_, ts, f := testServer(t, func(o *Options) { o.Confine = confineTo(ws) })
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
		for _, s := range []send{routes["project"](p), routes["submit dir"](p), routes["submit vex"](p), routes["cancel"](p), routes["history"](p)} {
			f.calls = nil
			resp := req(t, ts, s.method, s.path, s.body, nil)
			if body := readAll(t, resp); resp.StatusCode >= 300 || len(f.calls) == 0 {
				t.Errorf("%s %s inside (%s): %d %s (calls %v)", s.method, s.path, p, resp.StatusCode, body, f.calls)
			}
		}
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
