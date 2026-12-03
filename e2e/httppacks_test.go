package e2e

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A job's build.packs is each pack's own section, opaque to the core. Over HTTP a key in it is
// taken only when the pack declares it (its descriptor's requestKeys): a path key is held to the
// served workspaces like every other path a route takes, and an undeclared key is refused with a
// 400 naming it before anything runs. The Go pack's testFlags (go test's own flags, among them
// -coverprofile, -outputdir and -exec, which write or run where they say) is declared by nobody:
// on main before this, `-coverprofile=<outside>` wrote the profile outside every workspace.
func TestHTTPJobPackSectionsConfined(t *testing.T) {
	e := newEnv(t)
	parent := t.TempDir()
	ws := filepath.Join(parent, "ws")
	copyTree(t, filepath.Join("testdata", "tiny"), ws)
	outside := t.TempDir()
	if r := e.jk(ws, "build"); r.code != 0 {
		t.Fatalf("jk build: %s", r)
	}
	h := e.httpClient(e.status())
	wait := func(body []byte) {
		var out struct{ Job int64 }
		_ = json.Unmarshal(body, &out)
		if out.Job == 0 {
			return
		}
		for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
			if _, jb := h.do("GET", "/api/jobs/"+itoa(out.Job), nil, true); strings.Contains(string(jb), `"state":"finished"`) {
				return
			}
		}
		t.Fatalf("job %d did not finish", out.Job)
	}
	job := func(section map[string]any) (*http.Response, []byte) {
		resp, body := h.do("POST", "/api/jobs", map[string]any{"verb": "test", "dir": ws,
			"build": map[string]any{"packs": map[string]any{"go": section}}}, true)
		if resp.StatusCode == 202 {
			wait(body)
		}
		return resp, body
	}

	profile := filepath.Join(outside, "cover.out")
	for _, spelled := range []string{"testFlags", "TESTFLAGS"} { // encoding/json fills a field in any case
		resp, body := job(map[string]any{spelled: []string{"-coverprofile=" + profile}})
		t.Logf("%s -coverprofile outside: %d %s", spelled, resp.StatusCode, body)
		if _, err := os.Stat(profile); err == nil {
			t.Fatalf("a test job asked over HTTP wrote %s, outside every workspace jkd serves", profile)
		}
		if resp.StatusCode != 400 || !strings.Contains(string(body), "build.packs.go."+spelled) {
			t.Errorf("%s: %d %s, want 400 naming build.packs.go.%s", spelled, resp.StatusCode, body, spelled)
		}
	}
	for name, packs := range map[string]map[string]any{
		"unknown pack": {"nosuchpack": map[string]any{"x": 1}},
		"not an object": {"go": []string{"-race"}},
	} {
		resp, body := h.do("POST", "/api/jobs", map[string]any{"verb": "test", "dir": ws, "build": map[string]any{"packs": packs}}, true)
		t.Logf("%s: %d %s", name, resp.StatusCode, body)
		if resp.StatusCode != 400 || !strings.Contains(string(body), "build.packs") {
			t.Errorf("%s: %d %s, want 400 naming build.packs", name, resp.StatusCode, body)
		}
	}
	// What the pack declares still runs.
	if resp, body := job(map[string]any{"race": false, "short": true}); resp.StatusCode != 202 {
		t.Errorf("declared keys race and short: %d %s, want 202", resp.StatusCode, body)
	}
}

// GET /api/history/{id} and /details take the id GET /api/history gives each record,
// "<build>@<workspace>" (the page escapes it with encodeURIComponent, so the workspace's
// separators arrive as %2F), and keep the workspace inside it confined: another workspace is 403,
// a malformed id 400.
func TestHTTPHistoryRecordByID(t *testing.T) {
	e := newEnv(t)
	parent := t.TempDir()
	ws := filepath.Join(parent, "ws")
	copyTree(t, filepath.Join("testdata", "tiny"), ws)
	if r := e.jk(ws, "build"); r.code != 0 {
		t.Fatalf("jk build: %s", r)
	}
	h := e.httpClient(e.status())
	resp, body := h.do("GET", "/api/history?dir="+url.QueryEscape(ws), nil, true)
	var recs []struct{ ID string }
	if resp.StatusCode != 200 || json.Unmarshal(body, &recs) != nil || len(recs) == 0 {
		t.Fatalf("GET /api/history: %d %.300s", resp.StatusCode, body)
	}
	id := recs[0].ID
	esc := url.PathEscape(id) // "/" as %2F, as the page's encodeURIComponent spells it
	if resp, body := h.do("GET", "/api/history/"+esc, nil, true); resp.StatusCode != 200 || !strings.Contains(string(body), `"id":`+mustJSON(id)) {
		t.Errorf("GET /api/history/%s: %d %.300s", esc, resp.StatusCode, body)
	}
	if resp, body := h.do("GET", "/api/history/"+esc+"/details", nil, true); resp.StatusCode != 200 && resp.StatusCode != 404 {
		t.Errorf("GET /api/history/%s/details: %d %.300s", esc, resp.StatusCode, body)
	} else {
		t.Logf("details: %d %.120s", resp.StatusCode, body)
	}
	other := url.PathEscape("1@" + t.TempDir())
	if resp, body := h.do("GET", "/api/history/"+other, nil, true); resp.StatusCode != 403 || !strings.Contains(string(body), "outside the workspaces") {
		t.Errorf("GET /api/history/%s: %d %.300s, want 403", other, resp.StatusCode, body)
	}
	for _, bad := range []string{"r1", "x@" + ws, "0@" + ws, "1@relative", "1@"} {
		if resp, body := h.do("GET", "/api/history/"+url.PathEscape(bad), nil, true); resp.StatusCode != 400 {
			t.Errorf("GET /api/history/%s: %d %.300s, want 400", bad, resp.StatusCode, body)
		}
	}
}

func mustJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
