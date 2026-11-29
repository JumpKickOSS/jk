package front

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"

	"jumpkick.build/jk/protocol"
)

func TestReadSettings(t *testing.T) {
	tests := []struct {
		name string
		file string
		env  map[string]string
		want Settings
		bad  bool
	}{
		{name: "nothing", want: Settings{}},
		{name: "disabled in the file", file: "[daemon]\nhttp = false\n", want: Settings{Disabled: true}},
		{name: "port", file: "[daemon]\nhttp-port = 7777\n", want: Settings{Addr: ":7777"}},
		{name: "host and port", file: "[daemon]\nhttp-port = 7777\nhttp-host = \"::1\"\n", want: Settings{Addr: "[::1]:7777"}},
		{name: "env turns it back on", file: "[daemon]\nhttp = false\n", env: map[string]string{"JK_HTTP": "1"}, want: Settings{}},
		{name: "env off and addr", env: map[string]string{"JK_HTTP": "off", "JK_HTTP_ADDR": "127.0.0.1:9000"}, want: Settings{Disabled: true, Addr: "127.0.0.1:9000"}},
		{name: "a file that does not parse", file: "[daemon\n", bad: true, want: Settings{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			if tc.file != "" {
				if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(tc.file), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := ReadSettings(home, func(k string) string { return tc.env[k] })
			if (err != nil) != tc.bad {
				t.Errorf("err %v, want bad=%v", err, tc.bad)
			}
			if got != tc.want {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestHistoryIDs(t *testing.T) {
	for _, tc := range []struct {
		id    string
		build int64
		ws    string
		ok    bool
	}{
		{"3@/w/shop", 3, "/w/shop", true},
		{"12@C:/w/a@b", 12, "C:/w/a@b", true},
		{"3", 0, "", false},
		{"x@/w", 0, "", false},
		{"0@/w", 0, "", false},
	} {
		b, ws, err := parseHistoryID(tc.id)
		if (err == nil) != tc.ok || b != tc.build || ws != tc.ws {
			t.Errorf("parseHistoryID(%q) = %d %q %v", tc.id, b, ws, err)
		}
	}
	raw, err := withID(protocol.RunRecord{Workspace: "/w", BuildNumber: 2, Verb: "build", State: protocol.RunFinished}, historyID(2, "/w"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || m["id"] != "2@/w" || m["verb"] != "build" {
		t.Errorf("withID: %s (%v)", raw, err)
	}
}

func TestJobTracker(t *testing.T) {
	tr := newJobTracker()
	ev := func(typ, body string) { tr.fold(7, "test", typ, json.RawMessage(body)) }
	if _, _, _, _, _, _, _, _, ok := tr.progress(7); ok {
		t.Fatal("an unknown job has progress")
	}
	ev("job-started", `{}`)
	_, step, pct, _, _, _, _, _, ok := tr.progress(7)
	if !ok || step != "" || !math.IsNaN(pct) {
		t.Errorf("started: %q %v %v", step, pct, ok)
	}
	ev("step-started", `{"member":".","step":"go:build"}`)
	ev("step-started", `{"member":".","step":"go:test:calc"}`)
	ev("step-finished", `{"member":".","step":"go:test:calc"}`)
	ev("progress", `{"done":3,"total":4}`)
	ev("hold-started", `{"needBytes":100,"freeBytes":10}`)
	verb, step, pct, held, _, _, need, free, ok := tr.progress(7)
	if !ok || verb != "test" || step != "go:build" || pct != 75 || !held || need != 100 || free != 10 {
		t.Errorf("running: %q %q %v %v %d %d", verb, step, pct, held, need, free)
	}
	ev("step-started", `{"member":"lib","step":"go:vet"}`)
	if _, step, _, _, _, _, _, _, _ = tr.progress(7); step != "lib: go:vet" {
		t.Errorf("two members name the member: %q", step)
	}
	ev("hold-ended", `{"heldMs":500}`)
	if _, _, _, held, _, total, _, _, _ := tr.progress(7); held || total != 500 {
		t.Errorf("hold ended: %v %d", held, total)
	}
	ev("job-finished", `{}`)
	if _, _, _, _, _, _, _, _, ok := tr.progress(7); ok {
		t.Error("a settled job has progress")
	}
	tr.fold(7, "test", "output", json.RawMessage(`not json`)) // untracked types are not read
}
