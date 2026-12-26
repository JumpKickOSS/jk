package e2e

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// httpJobPackSections: a job's build.packs is each pack's own section, opaque to the core, and
// reaches the pack as sent: the Go pack's testFlags (go test's own flags) writes the profile it names.
func httpJobPackSections(t *testing.T, e *env) {
	ws := fixture(t, "tiny")
	if r := e.jk(ws, "build"); r.code != 0 {
		t.Fatalf("jk build: %s", r)
	}
	h := e.httpClient(e.status())
	profile := filepath.Join(t.TempDir(), "cover.out")
	resp, body := h.do("POST", "/api/jobs", map[string]any{"verb": "test", "dir": ws,
		"build": map[string]any{"packs": map[string]any{"go": map[string]any{"testFlags": []string{"-coverprofile=" + profile}}}}}, true)
	if resp.StatusCode != 202 {
		t.Fatalf("test with testFlags: %d %s", resp.StatusCode, body)
	}
	// The stream ends once the job has: until then its processes run in the project, which goes
	// with this test.
	var out protocol.JobOutcome
	if err := json.Unmarshal(body, &out); err != nil || out.Job == 0 {
		t.Fatalf("no job in %s (%v)", body, err)
	}
	if _, events := h.do("GET", "/api/jobs/"+itoa(out.Job)+"/events", nil, true); !strings.Contains(string(events), "event: job-finished") {
		t.Fatalf("job %d did not finish: %s", out.Job, events)
	}
	if _, err := os.Stat(profile); err != nil {
		t.Fatalf("no profile: %v", err)
	}
}

// httpHistoryRecordByID: GET /api/history/{id} and /details take the id GET /api/history gives each record,
// "<build>@<workspace>" (the page escapes it with encodeURIComponent, so the workspace's
// separators arrive as %2F): one with no such record is 404, a malformed id 400.
func httpHistoryRecordByID(t *testing.T, e *env) {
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
	if resp, body := h.do("GET", "/api/history/"+esc+"/details?types=job-started", nil, true); resp.StatusCode != 200 || !strings.Contains(string(body), `"type":"job-started"`) {
		t.Errorf("GET /api/history/%s/details: %d %.300s", esc, resp.StatusCode, body)
	}
	other := url.PathEscape("99@" + ws)
	if resp, body := h.do("GET", "/api/history/"+other, nil, true); resp.StatusCode != 404 {
		t.Errorf("GET /api/history/%s: %d %.300s, want 404", other, resp.StatusCode, body)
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
