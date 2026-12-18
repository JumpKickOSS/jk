package front

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graphsvc"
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
		{name: "the agent table", file: "[agent]\nconfine = false\nconfirm-outward = false\nhttp-verbs = [\"build\", \"install\"]\nroots = [\"/w/shared\"]\n",
			want: Settings{Agent: AgentPolicy{Unconfined: true, Unconfirmed: true, JobVerbs: []string{"build", "install"}, Roots: []string{abs("/w/shared")}}}},
		{name: "the agent table's defaults", file: "[agent]\nconfine = true\n", want: Settings{}},
		{name: "a refactoring's test limit", file: "[agent]\ncheck-limit = \"3m\"\n", want: Settings{Agent: AgentPolicy{CheckLimit: 3 * time.Minute}}},
		{name: "a bad test limit is reported and ignored", file: "[agent]\ncheck-limit = \"soon\"\n", bad: true, want: Settings{}},
		{name: "graph settings in the file", file: "[daemon]\ngraph-memory = \"512MiB\"\ngraph-ttl = \"5m\"\ngraph-max-loaded = 3\n",
			want: Settings{Graph: GraphSettings{MemoryBytes: 512 << 20, TTL: 5 * time.Minute, MaxLoaded: 3, MaxSet: true}}},
		{name: "graph memory as a share, bytes as a number", file: "[daemon]\ngraph-memory = \"25%\"\n",
			want: Settings{Graph: GraphSettings{MemoryShare: 0.25}}},
		{name: "graph memory in bytes", file: "[daemon]\ngraph-memory = 268435456\n", want: Settings{Graph: GraphSettings{MemoryBytes: 256 << 20}}},
		{name: "graph memory off, ttl off, none kept", file: "[daemon]\ngraph-memory = \"off\"\ngraph-ttl = \"off\"\ngraph-max-loaded = 0\n",
			want: Settings{Graph: GraphSettings{MemoryOff: true, TTL: -1, MaxSet: true}}},
		{name: "the variables override the file", file: "[daemon]\ngraph-memory = \"512MiB\"\ngraph-ttl = \"5m\"\n",
			env:  map[string]string{GraphMemoryEnv: "40%", GraphTTLEnv: "30s", GraphMaxLoadedEnv: "2"},
			want: Settings{Graph: GraphSettings{MemoryShare: 0.4, TTL: 30 * time.Second, MaxLoaded: 2, MaxSet: true}}},
		{name: "a bad graph value is reported and ignored", file: "[daemon]\ngraph-memory = \"lots\"\ngraph-max-loaded = -1\n", bad: true, want: Settings{}},
		{name: "a bad graph variable is reported and ignored", env: map[string]string{GraphTTLEnv: "soon", GraphMemoryEnv: "150%"}, bad: true, want: Settings{}},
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
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

// The graph settings become the service's budget, cap and TTL: a size as is, a share (default
// half) of the daemon's memory limit, off; a count, 0 for none kept between requests, unset none.
func TestGraphServiceConfig(t *testing.T) {
	const limit = 2 << 30
	for _, tc := range []struct {
		name      string
		g         GraphSettings
		limit     int64
		budget    int64
		maxLoaded int
		ttl       time.Duration
	}{
		{"defaults: half the limit, no count", GraphSettings{}, limit, limit / 2, 0, 0},
		{"a share", GraphSettings{MemoryShare: 0.25}, limit, limit / 4, 0, 0},
		{"a size wins over the limit", GraphSettings{MemoryBytes: 300 << 20}, limit, 300 << 20, 0, 0},
		{"off", GraphSettings{MemoryOff: true}, limit, 0, 0, 0},
		{"no limit known: no budget", GraphSettings{}, 0, 0, 0, 0},
		{"a size with no limit known", GraphSettings{MemoryBytes: 300 << 20}, 0, 300 << 20, 0, 0},
		{"a count", GraphSettings{MaxLoaded: 3, MaxSet: true}, limit, limit / 2, 3, 0},
		{"0: none between requests", GraphSettings{MaxSet: true}, limit, limit / 2, graphsvc.PerRequest, 0},
		{"a ttl", GraphSettings{TTL: time.Minute}, limit, limit / 2, 0, time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, m, ttl := tc.g.ServiceConfig(tc.limit)
			if b != tc.budget || m != tc.maxLoaded || ttl != tc.ttl {
				t.Errorf("budget %d, max %d, ttl %v; want %d, %d, %v", b, m, ttl, tc.budget, tc.maxLoaded, tc.ttl)
			}
		})
	}
}

func abs(p string) string {
	a, err := filepath.Abs(p)
	if err != nil {
		panic(err)
	}
	return a
}

func TestAgentPolicyOutward(t *testing.T) {
	for _, tc := range []struct {
		policy AgentPolicy
		verb   string
		dryRun bool
		want   bool
	}{
		{AgentPolicy{}, "build", false, false},
		{AgentPolicy{}, "test", false, false},
		{AgentPolicy{}, "install", false, true},
		{AgentPolicy{}, "image", false, true},
		{AgentPolicy{}, "uninstall", false, true},
		{AgentPolicy{}, "publish", false, true},
		{AgentPolicy{}, "publish", true, false},
		{AgentPolicy{Unconfirmed: true}, "publish", false, false},
		{AgentPolicy{Unconfirmed: true}, "install", false, false},
	} {
		if got := tc.policy.outward(tc.verb, tc.dryRun); got != tc.want {
			t.Errorf("%+v.outward(%s, dry run %v) = %v, want %v", tc.policy, tc.verb, tc.dryRun, got, tc.want)
		}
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
	// A Windows workspace carries backslashes and a drive colon: the id must survive the JSON round
	// trip and parse back to the same workspace, on every platform.
	for _, ws := range []string{"/w", `C:\w\ws`, `\\srv\share\a@b`} {
		raw, err := withID(protocol.RunRecord{Workspace: ws, BuildNumber: 2, Verb: "build", State: protocol.RunFinished}, historyID(2, ws))
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil || m["id"] != "2@"+ws || m["verb"] != "build" {
			t.Errorf("withID(%q): %s (%v)", ws, raw, err)
			continue
		}
		b, back, err := parseHistoryID(m["id"].(string))
		if err != nil || b != 2 || back != ws {
			t.Errorf("parseHistoryID(%q) = %d %q %v", m["id"], b, back, err)
		}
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

// A job asked over HTTP names neither its environment nor the audit's advisory source.
func TestFromHTTPDropsEnvAndAuditSource(t *testing.T) {
	var p protocol.SubmitParams
	if err := json.Unmarshal([]byte(`{"verb":"audit","dir":"/w","ENV":{"A":"1"},"Build":{"audit":{"SOURCE":"http://elsewhere.invalid","severity":"high"}}}`), &p); err != nil {
		t.Fatal(err)
	}
	fromHTTP(&p)
	if p.Env != nil || p.Build.Audit.Source != "" || p.Build.Audit.Severity != "high" {
		t.Errorf("%+v %+v", p.Env, p.Build.Audit)
	}
}
