package pack

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/protocol"
)

// said is every text the run's diagnostics and test results gave.
func (w *ws) said() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var b strings.Builder
	for _, e := range w.events {
		switch ev := e.(type) {
		case *protocol.DiagnosticEvent:
			b.WriteString(ev.Diagnostic.Message + "\n")
		case *protocol.TestCase:
			b.WriteString(ev.Result.Test.Case + "\n")
		}
	}
	return b.String()
}

// A result kept in one checkout answers another, and what it said then names the checkout it is said
// in: in the replay, and in the report on disk. The store holds neither's directory.
func TestAReplayedReportNamesThePresentCheckout(t *testing.T) {
	const kept = `pass Box/in @here@/A.x`
	for _, tc := range []struct {
		name, table, step, report string
		files                     map[string]string
		in                        string // the directory @here@ is, under the checkout
	}{
		{"a captured stream", `{"lint":"warn @here@/src/A.x:3: old\nwarn (see @here@)"}`, "lib:toy:lint", "target/lib/lint.log", nil, "lib"},
		{"a worker's report directory", `{"tests":"` + kept + `"}`, "lib:toy:test", "target/lib/reports/report.txt", nil, "target/lib"},
		{"a report jk reads itself", `{"liveTests":"` + kept + `"}`, "lib:toy:live", "target/lib/live.jsonl", nil, "target/lib"},
		{"a tool's own report", `{"kept":true}`, "lib:toy:kept", "lib/build/reports/report.txt", map[string]string{"src/tests.txt": kept + "\n"}, "lib"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"src/a.txt": "x\n"}
			for f, b := range tc.files {
				files[f] = b
			}
			one := newWS(t, []string{"toy"})
			// The second's name starts with the first's: one is no spelling of the other.
			two := one.checkout("ws-two", "toy")
			run := func(w *ws, want sched.Status) {
				t.Helper()
				lib := w.member("lib", "toy", tc.table, files)
				w.reset()
				r, _ := w.runX(w.plan(lib), RunOptions{})
				if got := r.Nodes[tc.step].Status; got != want {
					t.Fatalf("%s: %v, want %v (%v)", w.dir, got, want, r.Nodes[tc.step].Err)
				}
				b, err := os.ReadFile(filepath.Join(w.root, w.dir, filepath.FromSlash(tc.report)))
				if err != nil {
					t.Fatal(err)
				}
				here := filepath.Join(w.root, w.dir, filepath.FromSlash(tc.in))
				onDisk := strings.ReplaceAll(string(b), `\\`, `\`)
				for what, text := range map[string]string{"the replay": w.said(), "the report": onDisk} {
					if !strings.Contains(text, here) {
						t.Errorf("%s: %s does not name %s: %q", w.dir, what, here, text)
					}
					for _, o := range []*ws{one, two} {
						if other := filepath.Join(o.root, o.dir) + string(filepath.Separator); o != w && strings.Contains(text, other) {
							t.Errorf("%s: %s names %s: %q", w.dir, what, other, text)
						}
					}
					if strings.ContainsRune(text, rootMark) {
						t.Errorf("%s: %s holds a mark: %q", w.dir, what, text)
					}
				}
			}
			run(one, sched.Succeeded)
			if in := holds(t, filepath.Join(one.root, ".cache", "cas"), filepath.Join(one.root, one.dir)); in != nil {
				t.Errorf("the store names the checkout in %s", in)
			}
			run(two, sched.CachedHit)
			run(two, sched.CachedHit) // its report is on disk, and is the one the record holds
			run(one, sched.CachedHit)

			// The first's output tree copied over the second's is none of the second's.
			report := filepath.FromSlash(tc.report)
			b, err := os.ReadFile(filepath.Join(one.root, one.dir, report))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(two.root, two.dir, report), b, 0o600); err != nil {
				t.Fatal(err)
			}
			run(two, sched.CachedHit)
		})
	}
}

// Why a test action's last run was not kept is told to every checkout of its inputs.
func TestWhyALastRunWasNotKeptNamesThePresentCheckout(t *testing.T) {
	one := newWS(t, []string{"toy"})
	two := one.checkout("two", "toy")
	key := action.Key{1}
	for _, w := range []*ws{one, two} {
		x := w.m.Executor(&Plan{}, RunOptions{})
		x.noteLastRun(t.Context(), &PlannedAction{}, &prepared{stable: action.Spec{Key: key}}, action.LastRun{Why: "a test read " + filepath.Join(w.root, w.dir, "f") + ", which changed"})
		lr, _ := w.cache.LastRun(key)
		if strings.Contains(lr.Why, w.root) {
			t.Errorf("kept as %q", lr.Why)
		}
		for _, o := range []*ws{one, two} {
			if got, want := string(local([]byte(lr.Why), o.m.here.plain)), filepath.Join(o.root, o.dir, "f"); !strings.Contains(got, want) {
				t.Errorf("read as %q, want %s", got, want)
			}
		}
	}
}

func TestSpellingsOfACheckout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the paths are Unix's")
	}
	one, two := newCheckout("/w/a & b/c1", "/w/a & b/c1/target"), newCheckout("/srv/two", "/out/two")
	app := newCheckout("/app", "/app/target")
	split := newCheckout("/w/src", "/w/out/x")
	for _, tc := range []struct {
		from     *checkout
		in, want string // want: as two reads what from kept of in
	}{
		{one, "warn /w/a & b/c1/A.java:1 and /w/a & b/c1.", "warn /srv/two/A.java:1 and /srv/two."},
		{one, "/w/a & b/c10/A /w/a & b/c1.old /w/a & b/c1-x", "/w/a & b/c10/A /w/a & b/c1.old /w/a & b/c1-x"},
		{one, "at file:/w/a%20&%20b/c1/A.kt file:///w/a%20&%20b/c1/B.kt", "at file:/srv/two/A.kt file:///srv/two/B.kt"},
		{one, `<case file="/w/a &amp; b/c1/A"/>`, `<case file="/srv/two/A"/>`},
		{one, `{"m":"x\n/w/a & b/c1/A","n":"/w/a \u0026 b/c1/B"}`, `{"m":"x\n/srv/two/A","n":"/srv/two/B"}`},
		{app, "/app/A -> lib/app/B /opt/app/C http://app/D (/app)", "/srv/two/A -> lib/app/B /opt/app/C http://app/D (/srv/two)"},
		{app, `{"m":"x\n/app/A","u":"file:///app/B"}`, `{"m":"x\n/srv/two/A","u":"file:///srv/two/B"}`},
		{split, "/w/src/A /w/out/x/gen/B", "/srv/two/A /out/two/gen/B"},
		{newCheckout("/", "/target"), "/usr/lib/x", "/usr/lib/x"},
	} {
		as := tc.from.spellings([]byte(tc.in))
		mid := portable([]byte(tc.in), as)
		if back := string(local(mid, as)); back != tc.in {
			t.Errorf("%q came back as %q", tc.in, back)
		}
		if got := string(local(mid, two.spellings([]byte(tc.in)))); got != tc.want {
			t.Errorf("%q\n kept as %q\n read as %q\n want    %q", tc.in, mid, got, tc.want)
		}
	}
}
