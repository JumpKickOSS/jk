package journal

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/protocol"
)

var update = flag.Bool("update", false, "rewrite the golden files")

// base is the wall clock a test stream starts at; every event arrives at base + 100 + its T.
const base int64 = 1767225600000

type fakeClock struct {
	mu sync.Mutex
	t  int64
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.UnixMilli(c.t)
}

func (c *fakeClock) Set(ms int64) {
	c.mu.Lock()
	c.t = ms
	c.mu.Unlock()
}

// loadStream reads a stream of job events: testdata/<name>.jsonl (one event per line), or, for a
// name starting "conformance:", the jkd job/event lines of a protocol conformance transcript.
func loadStream(t testing.TB, name string) []protocol.JobEvent {
	t.Helper()
	path := filepath.Join("testdata", name+".jsonl")
	conformance := strings.HasPrefix(name, "conformance:")
	if conformance {
		path = filepath.Join("..", "..", "protocol", "conformance", strings.TrimPrefix(name, "conformance:")+".jsonl")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []protocol.JobEvent
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		raw := sc.Bytes()
		if conformance {
			var line struct {
				From string `json:"from"`
				Msg  struct {
					Method string          `json:"method"`
					Params json.RawMessage `json:"params"`
				} `json:"msg"`
			}
			if err := json.Unmarshal(raw, &line); err != nil {
				t.Fatal(err)
			}
			if line.From != "jkd" || line.Msg.Method != protocol.MethodJobEvent {
				continue
			}
			raw = line.Msg.Params
		}
		e, err := protocol.DecodeJobEvent(raw)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		out = append(out, e)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

const testWorkspace = "/contract/ws"

func testMeta(tmp string) Meta {
	return Meta{
		Workspace:     testWorkspace,
		Verb:          "build",
		Trigger:       "cli",
		Version:       "9.9.9",
		Commit:        "abc1234",
		LatestResults: filepath.Join(tmp, "ws", "target", ResultsFile),
	}
}

func openTest(t testing.TB, opts Options) (*Journal, *fakeClock, string) {
	t.Helper()
	tmp := t.TempDir()
	clk := &fakeClock{t: base}
	if opts.Now == nil {
		opts.Now = clk.Now
	}
	j, err := Open(filepath.Join(tmp, "journal"), opts)
	if err != nil {
		t.Fatal(err)
	}
	return j, clk, tmp
}

// feed plays events into a recorder, setting the clock to when each arrived.
func feed(clk *fakeClock, r *Recorder, events []protocol.JobEvent) {
	for _, e := range events {
		if e.EventType() == protocol.EvJobQueued {
			clk.Set(base)
		} else {
			clk.Set(base + 100 + e.Header().T)
		}
		r.Consume(e)
	}
}

// scrub takes the test's temporary directory out of a golden, and the token estimate with it:
// the estimate counts the file's paths, whose length varies with the temporary directory's name
// (TestTokensLineSizesTheWholeFile checks the arithmetic). The test's workspace keeps the
// goldens' spelling on every host, though a record names it in the host's separators
// (\contract\ws on Windows).
func scrub(s, tmp string) string {
	if ws := filepath.Clean(testWorkspace); ws != testWorkspace {
		s = strings.ReplaceAll(s, strings.ReplaceAll(ws, `\`, `\\`), testWorkspace) // as JSON escapes it
		s = strings.ReplaceAll(s, ws, testWorkspace)
	}
	s = strings.ReplaceAll(s, filepath.ToSlash(tmp), "<tmp>")
	s = strings.ReplaceAll(s, tmp, "<tmp>")
	return tokensRE.ReplaceAllString(s, tokensLabel+"<n>")
}

var tokensRE = regexp.MustCompile(tokensLabel + `[0-9]+`)

// slashTmp spells a results file's paths under the test's directory with forward slashes, so its
// golden holds on every host though the file names them in the host's separators.
func slashTmp(s string) string {
	return tmpPathRE.ReplaceAllStringFunc(s, func(p string) string { return strings.ReplaceAll(p, `\`, "/") })
}

var tmpPathRE = regexp.MustCompile("<tmp>[^`\\s]*")

func golden(t *testing.T, name string, got string) {
	t.Helper()
	path := filepath.Join("testdata", "golden", name)
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update to create)", err)
	}
	if string(want) != got {
		t.Errorf("%s differs from the golden file (run with -update after checking):\n--- want\n%s\n--- got\n%s", name, want, got)
	}
}

func TestGoldenStreams(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, stream string
		meta         func(*Meta)
	}{
		{"build-stream", "conformance:build-stream", func(m *Meta) {
			m.Origin = "c1"
			m.Request = &protocol.BuildRequest{Workers: 2, Tests: &protocol.TestSelection{Failures: "fail"}}
		}},
		{"compile-failure", "compile-failure", nil},
		{"test-failures", "test-failures", func(m *Meta) {
			m.Verb, m.Trigger, m.Session = "test", "mcp", "claude-code 3f9a"
		}},
		{"cancelled", "cancelled", func(m *Meta) { m.Verb = "test" }},
		{"keep-going", "keep-going", func(m *Meta) { m.Request = &protocol.BuildRequest{KeepGoing: true} }},
		{"all-cached", "all-cached", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			j, clk, tmp := openTest(t, Options{})
			meta := testMeta(tmp)
			if tc.meta != nil {
				tc.meta(&meta)
			}
			r, err := j.Begin(meta)
			if err != nil {
				t.Fatal(err)
			}
			feed(clk, r, loadStream(t, tc.stream))
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}
			rec, err := j.Get(meta.Workspace, r.BuildNumber())
			if err != nil {
				t.Fatal(err)
			}
			if rec.State != StateFinished {
				t.Fatalf("state %s", rec.State)
			}
			rb, _ := json.MarshalIndent(rec, "", "  ")
			golden(t, tc.name+".record.json", scrub(string(rb), tmp)+"\n")

			md, err := j.Results(meta.Workspace, r.BuildNumber())
			if err != nil {
				t.Fatal(err)
			}
			golden(t, tc.name+".results.md", slashTmp(scrub(string(md), tmp)))
			latest, err := os.ReadFile(meta.LatestResults)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.HasPrefix(latest, []byte(bom)) || string(latest[len(bom):]) != string(md) {
				t.Error("the latest copy is not the run's results file with a byte-order mark")
			}
			// The details transcript is every event, exactly as consumed, but the passed and
			// skipped cases (tests.jsonl holds them).
			page, err := j.Details(meta.Workspace, r.BuildNumber(), DetailsQuery{Types: []string{"*"}, Tail: MaxDetailsTail, MaxBytes: 1 << 20})
			if err != nil {
				t.Fatal(err)
			}
			want := 0
			for _, e := range loadStream(t, tc.stream) {
				if c, ok := e.(*protocol.TestCase); !ok || c.Result.Outcome == protocol.TestFailed || c.Result.Outcome == protocol.TestAborted {
					want++
				}
			}
			if page.Count != want || len(page.Events) != want {
				t.Errorf("details: %d events (%d returned), want %d", page.Count, len(page.Events), want)
			}
		})
	}
}
