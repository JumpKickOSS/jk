package pipeline

import (
	"strings"
	"testing"

	"jumpkick.build/jk/internal/gopack"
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
		{"jk lock wrote the lock", lockNote("lock", true), "wrote jk-lock.toml", protocol.NoteResult},
		{"jk lock found it current", lockNote("lock", false), "jk-lock.toml is up to date", protocol.NoteResult},
		{"a build wrote the lock", lockNote("build", true), "wrote jk-lock.toml", ""},
		{"a test wrote the lock", lockNote("test", true), "wrote jk-lock.toml", ""},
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

// A pack payload's download is a live Downloads row in a job (a person's terminal draws it), and
// notes a quarter of the way outside one (a request with notes only).
func TestPayloadProgress(t *testing.T) {
	cases := []struct {
		name      string
		inJob     bool
		wantNotes int
		wantRows  bool
	}{
		{"in a job", true, 0, true},
		{"outside a job", false, 5, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var notes []string
			var downloads []*protocol.Downloads
			var emit func(protocol.JobEvent)
			if c.inJob {
				emit = func(e protocol.JobEvent) {
					if d, ok := e.(*protocol.Downloads); ok {
						downloads = append(downloads, d)
					}
				}
			}
			progress := payloadProgress(emit, func(s string) { notes = append(notes, s) }, "pack.tar.gz")
			for _, done := range []int64{0, 25, 50, 75, 100} {
				progress(done, 100)
			}
			if len(notes) != c.wantNotes {
				t.Errorf("notes %q, want %d", notes, c.wantNotes)
			}
			if c.wantRows != (len(downloads) > 0) {
				t.Fatalf("downloads %+v, want rows %v", downloads, c.wantRows)
			}
			if c.wantRows {
				if last := downloads[len(downloads)-1]; last.Settled != 1 {
					t.Errorf("last row %+v, want it settled", last)
				}
			}
		})
	}
}
