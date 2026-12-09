package e2e

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/osfile"
)

// The routes that take a path, in one home and daemon serving a workspace per subtest (each a
// fresh copy of the tiny fixture under a directory of its own).
func TestHTTPConfinement(t *testing.T) {
	e := newEnv(t)
	for _, c := range []struct {
		name string
		run  func(*testing.T, *env)
	}{
		{"history record by id", httpHistoryRecordByID},
		{"job pack sections confined", httpJobPackSectionsConfined},
		{"routes confined to served workspaces", httpRoutesConfinedToServedWorkspaces},
	} {
		t.Run(c.name, func(t *testing.T) { c.run(t, e.sub(t)) })
	}
}

// httpRoutesConfinedToServedWorkspaces: the dashboard's routes that take a directory or a path (`?dir=`, a body's `dir` and file
// fields, a history id's workspace) stay inside the workspaces jkd serves: those it has built or
// opened for the operator, and `[agent] roots`. A sibling (one whose name the workspace's is a
// prefix of), `..`, an absolute path elsewhere and a link inside the workspace that points out are
// each refused with a 403 naming the reason, a relative path (a Windows drive path is one here)
// with a 400, before the daemon reads, builds or writes anything there. A dir inside the
// workspace, or reached through a link that stays inside, still answers.
//
// On Windows: `\` alone and `C:ws` are relative (to the daemon's current drive or its directory
// on C:): 400. The drive's root, another drive, a share (\\host\share, refused without being
// opened) and the sibling's 8.3 short name are outside: 403. The workspace by its short name and by
// its long name is the workspace (the runner's TEMP is C:\Users\RUNNER~1\...).
func httpRoutesConfinedToServedWorkspaces(t *testing.T, e *env) {
	parent := t.TempDir()
	ws := filepath.Join(parent, "ws")
	sib := filepath.Join(parent, "wsx") // ws is a prefix of its name: a text comparison lets it in
	copyTree(t, filepath.Join("testdata", "tiny"), ws)
	copyTree(t, filepath.Join("testdata", "tiny"), sib)
	elsewhere := fixture(t, "tiny")
	if r := e.jk(ws, "build"); r.code != 0 {
		t.Fatalf("jk build: %s", r)
	}
	linked := runtime.GOOS != "windows"
	if linked {
		if err := os.Symlink(elsewhere, filepath.Join(ws, "out")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(ws, "calc"), filepath.Join(ws, "in")); err != nil {
			t.Fatal(err)
		}
	}
	h := e.httpClient(e.status())

	// A test run of the sibling over HTTP, to its end: on 0.70.1 it ran the sibling's tests (code
	// outside every workspace jkd serves), which here leave a file behind.
	marker := filepath.Join(parent, "sibling-tests-ran")
	write(t, filepath.Join(sib, "calc", "marker_test.go"), "package calc\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\n"+
		"func TestMarker(t *testing.T) { _ = os.WriteFile("+strconv.Quote(marker)+", nil, 0o644) }\n")
	resp, body := h.do("POST", "/api/jobs", map[string]any{"verb": "test", "dir": sib}, true)
	t.Logf("POST /api/jobs test in the sibling: %d %s", resp.StatusCode, body)
	if resp.StatusCode == 202 {
		var out struct{ Job int64 }
		_ = json.Unmarshal(body, &out)
		for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
			if _, jb := h.do("GET", "/api/jobs/"+itoa(out.Job), nil, true); strings.Contains(string(jb), `"state":"finished"`) {
				break
			}
		}
	}
	if _, err := os.Stat(marker); err == nil {
		t.Errorf("a test job asked over HTTP ran the sibling's tests")
	}

	type escape struct{ name, path string }
	escapes := []escape{
		{"sibling", sib},
		{"dotdot", ws + string(filepath.Separator) + ".." + string(filepath.Separator) + "wsx"},
		{"elsewhere", elsewhere},
	}
	if runtime.GOOS == "windows" {
		vol := filepath.VolumeName(ws)
		other := "D:"
		if strings.EqualFold(vol, other) {
			other = "E:"
		}
		escapes = append(escapes, escape{"root", vol + `\`}, escape{"other drive", other + strings.TrimPrefix(ws, vol)},
			escape{"share", `\\192.0.2.1\share\ws`})
		if s := shortPath(sib); s != sib {
			escapes = append(escapes, escape{"sibling short name", s})
		}
	} else {
		escapes = append(escapes, escape{"root", "/"})
	}
	if linked {
		escapes = append(escapes, escape{"link-out", filepath.Join(ws, "out")},
			escape{"link-out-dotdot", filepath.Join(ws, "out") + string(filepath.Separator) + ".." + string(filepath.Separator) + filepath.Base(elsewhere)})
	}
	relative := []escape{{"relative", ".." + string(filepath.Separator) + "wsx"}}
	if runtime.GOOS != "windows" {
		// A Windows path is relative on this platform; on Windows the same resolver compares
		// drives and short names through the real path (osfile.Within).
		relative = append(relative, escape{"drive", `D:\elsewhere`}, escape{"short-name", `C:\PROGRA~1`})
	} else {
		// Rooted but not absolute: on the daemon's current drive, or in its directory on that drive.
		relative = append(relative, escape{"rooted", `\`}, escape{"drive-relative", filepath.VolumeName(ws) + "ws"})
	}

	type route struct {
		name string
		req  func(p string) (*http.Response, []byte)
	}
	q := url.QueryEscape
	routes := []route{
		{"GET /api/project", func(p string) (*http.Response, []byte) { return h.do("GET", "/api/project?dir="+q(p), nil, true) }},
		{"GET /api/project/model", func(p string) (*http.Response, []byte) {
			return h.do("GET", "/api/project/model?dir="+q(p), nil, true)
		}},
		{"GET /api/history", func(p string) (*http.Response, []byte) { return h.do("GET", "/api/history?dir="+q(p), nil, true) }},
		{"GET /api/history?before", func(p string) (*http.Response, []byte) {
			return h.do("GET", "/api/history?before="+q("1@"+p), nil, true)
		}},
		{"POST /api/jobs dir", func(p string) (*http.Response, []byte) {
			return h.do("POST", "/api/jobs", map[string]any{"verb": "build", "dir": p}, true)
		}},
		{"POST /api/jobs audit.vex", func(p string) (*http.Response, []byte) {
			return h.do("POST", "/api/jobs", map[string]any{"verb": "audit", "dir": ws,
				"build": map[string]any{"audit": map[string]any{"vex": strings.TrimSuffix(p, string(filepath.Separator)) + string(filepath.Separator) + "vex.json"}}}, true)
		}},
		{"POST /api/jobs targetDir", func(p string) (*http.Response, []byte) {
			return h.do("POST", "/api/jobs", map[string]any{"verb": "build", "dir": ws, "build": map[string]any{"targetDir": p}}, true)
		}},
		{"POST /api/cancel", func(p string) (*http.Response, []byte) {
			return h.do("POST", "/api/cancel", map[string]any{"dir": p}, true)
		}},
	}
	for _, rt := range routes {
		for _, x := range escapes {
			resp, body := rt.req(x.path)
			t.Logf("%s %s: %d %.160s", rt.name, x.name, resp.StatusCode, body)
			want := "outside the workspaces"
			if x.name == "share" {
				want = "network share or a device" // refused before it is opened, saying why
			}
			if resp.StatusCode != 403 || !strings.Contains(string(body), want) {
				t.Errorf("%s with %s (%s): %d %.300s, want 403 saying %q", rt.name, x.name, x.path, resp.StatusCode, body, want)
			}
		}
		for _, x := range relative {
			resp, body := rt.req(x.path)
			t.Logf("%s %s: %d %.160s", rt.name, x.name, resp.StatusCode, body)
			if resp.StatusCode != 400 || !strings.Contains(string(body), "absolute") {
				t.Errorf("%s with %s (%s): %d %.300s, want 400 asking for an absolute path", rt.name, x.name, x.path, resp.StatusCode, body)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(sib, "target")); err == nil {
		t.Errorf("a refused build wrote into the sibling")
	}
	if _, err := os.Stat(filepath.Join(elsewhere, "vex.json")); err == nil {
		t.Errorf("a refused audit wrote its VEX document outside the workspace")
	}

	// Inside: the workspace, a dir in it, a link that stays in it.
	inside := []string{ws, filepath.Join(ws, "calc")}
	if linked {
		inside = append(inside, filepath.Join(ws, "in"))
	}
	if runtime.GOOS == "windows" {
		// The other spelling of the same directory: long if TEMP was short, short if it was long.
		for _, p := range []string{osfile.LongPath(ws), shortPath(ws), shortPath(filepath.Join(ws, "calc"))} {
			if !slices.Contains(inside, p) {
				inside = append(inside, p)
			}
		}
	}
	for _, p := range inside {
		if resp, body := h.do("GET", "/api/project?dir="+q(p), nil, true); resp.StatusCode != 200 {
			t.Errorf("GET /api/project?dir=%s: %d %.300s", p, resp.StatusCode, body)
		}
		if resp, body := h.do("GET", "/api/history?dir="+q(p), nil, true); resp.StatusCode != 200 {
			t.Errorf("GET /api/history?dir=%s: %d %.300s", p, resp.StatusCode, body)
		}
	}
	if resp, body := h.do("GET", "/api/history", nil, true); resp.StatusCode != 200 || !strings.Contains(string(body), `"id":"1@`) {
		t.Errorf("GET /api/history (every workspace): %d %.300s", resp.StatusCode, body)
	}
	if resp, body := h.do("POST", "/api/cancel", map[string]any{"dir": ws}, true); resp.StatusCode != 200 {
		t.Errorf("POST /api/cancel in the workspace: %d %.300s", resp.StatusCode, body)
	}
}
