package pipeline

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/gopack"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// A note says who reads it: jk lock's answer is a result (a person's terminal shows it), a lock
// another verb wrote on its way is operational (agents and -v), and a registry's rate limit is a
// network note (shown to a person when the run failed). Every note keeps its text for agents.
func TestNoteKinds(t *testing.T) {
	cases := []struct {
		name     string
		note     *protocol.Note
		text     string
		wantKind string
	}{
		{"jk lock wrote the lock", lockNote("lock", true, true), "wrote jk-lock.toml", protocol.NoteResult},
		{"jk lock found it current", lockNote("lock", false, true), "jk-lock.toml is up to date", protocol.NoteResult},
		{"jk lock with nothing to lock", lockNote("lock", false, false), "nothing for jk-lock.toml", protocol.NoteResult},
		{"a build wrote the lock", lockNote("build", true, true), "wrote jk-lock.toml", ""},
		{"a test wrote the lock", lockNote("test", true, true), "wrote jk-lock.toml", ""},
	}
	traffic := []protocol.HostTraffic{
		{Host: "repo.example", Requests: 4, RateLimited: 2, Refused: 1, WaitedMs: 1200, CoolingUntil: 1767225600000},
		{Host: "quiet.example", Requests: 9},
	}
	nn := networkNotes(traffic)
	if len(nn) != 1 {
		t.Fatalf("network notes %+v, want one for the host that rate-limited", nn)
	}
	cases = append(cases, struct {
		name     string
		note     *protocol.Note
		text     string
		wantKind string
	}{"a rate limit", nn[0], "repo.example is rate-limiting this network (HTTP 429: 2 refusals, 1 request not sent, 1.2s waited)", protocol.NoteNetwork})
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if !strings.Contains(c.note.Text, c.text) || c.note.Kind != c.wantKind {
				t.Errorf("note %+v, want text with %q and kind %q", c.note, c.text, c.wantKind)
			}
		})
	}
}

// A member the verb was asked for that no pack claims is not built: a warning at the job's level
// naming it and what to write, never a note a person's terminal leaves out.
func TestUnclaimedMemberWarns(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"jk.toml":      "name = \"ws\"\n[workspace]\nmembers = [\"lib\", \"docs\"]\n",
		"lib/go.mod":   "module example.com/lib\n\ngo 1.25\n",
		"lib/x.go":     "package lib\n",
		"docs/jk.toml": "name = \"docs\"\n",
	})
	claims, err := workspace.ClaimsFromDescriptors(nil, gopack.New(gopack.Options{}).Descriptor())
	if err != nil {
		t.Fatal(err)
	}
	w, err := workspace.Load(root, workspace.LoadOptions{Claims: claims})
	if err != nil {
		t.Fatal(err)
	}
	var events []protocol.JobEvent
	members, _, err := packMembers(w, []string{"lib", "docs"}, func(e protocol.JobEvent) { events = append(events, e) })
	if err != nil {
		t.Fatal(err)
	}
	if len(members) != 1 || members[0].ID != "lib" {
		t.Fatalf("members %+v, want lib alone", members)
	}
	if len(events) != 1 {
		t.Fatalf("events %+v, want one warning", events)
	}
	d, ok := events[0].(*protocol.DiagnosticEvent)
	if !ok || d.Member != "" || d.Diagnostic.Severity != protocol.SeverityWarning || d.Diagnostic.Code != "core:unclaimed" ||
		!strings.Contains(d.Diagnostic.Message, "member docs") || !strings.Contains(d.Diagnostic.Message, "pack = ") {
		t.Errorf("event %#v, want a job-level core:unclaimed warning naming docs", events[0])
	}
}

// A fetch on a caller's behalf is reported to whatever ctx carries: in a job, a live Downloads row
// that settles and the start and install notes (for the agent channels); in a request that is
// not a job, daemon/progress from the first download step to done, with no notes; with nothing,
// nothing. A fetch that fails ends failed, and a report never started says nothing.
func TestFetchReport(t *testing.T) {
	cases := []struct {
		name          string
		job, session  bool
		fail, nostart bool
		wantNotes     []string
		wantPhases    []string
		wantRows      bool
	}{
		{name: "in a job", job: true, wantNotes: []string{"fetching x", "installed in /d"}, wantRows: true},
		{name: "a request", session: true, wantPhases: []string{"download", "download", "download", "verify", "unpack", "done"}},
		{name: "a request that fails", session: true, fail: true, wantPhases: []string{"download", "download", "download", "verify", "unpack", "failed"}},
		{name: "found installed", job: true, session: true, nostart: true},
		{name: "no sink", wantNotes: nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var notes []string
			var rows []*protocol.Downloads
			var sent []protocol.ProgressParams
			ctx := context.Background()
			if c.job {
				ctx = pack.WithNotes(ctx, func(s string) { notes = append(notes, s) })
				ctx = pack.WithEvents(ctx, func(e protocol.JobEvent) {
					if d, ok := e.(*protocol.Downloads); ok {
						rows = append(rows, d)
					}
				})
			}
			if c.session {
				ctx = pack.WithProgress(ctx, func(p protocol.ProgressParams) { sent = append(sent, p) })
			}
			r := newFetchReport(ctx, "x-1", "x 1")
			if !c.nostart {
				r.start("https://site/x.tgz", 0, 100, "fetching x")
				r.bytes(50, 100)
				r.bytes(100, 100)
				r.phase("verify")
				r.phase("unpack")
			}
			var err error
			if c.fail {
				err = errors.New("digest")
			}
			r.finish("/d", "installed in /d", err)
			if !slices.Equal(notes, c.wantNotes) {
				t.Errorf("notes %q, want %q", notes, c.wantNotes)
			}
			var phases []string
			for _, p := range sent {
				phases = append(phases, p.Phase)
				if p.ID != "x-1" || p.Title != "x 1" {
					t.Errorf("progress %+v lacks its id and title", p)
				}
			}
			if !slices.Equal(phases, c.wantPhases) {
				t.Errorf("phases %q, want %q", phases, c.wantPhases)
			}
			if len(sent) > 0 {
				if sent[0].Detail != "https://site/x.tgz" || sent[0].Total != 100 {
					t.Errorf("first progress %+v, want the URL and the size", sent[0])
				}
				last := sent[len(sent)-1]
				if !c.fail && (last.Detail != "/d" || last.Done != 100) {
					t.Errorf("last progress %+v, want where it was installed", last)
				}
				if c.fail && last.Detail != "digest" {
					t.Errorf("last progress %+v, want why it failed", last)
				}
			}
			if c.wantRows != (len(rows) > 0) {
				t.Fatalf("downloads %+v, want rows %v", rows, c.wantRows)
			}
			if c.wantRows && rows[len(rows)-1].Settled != 1 {
				t.Errorf("last row %+v, want it settled", rows[len(rows)-1])
			}
		})
	}
}
