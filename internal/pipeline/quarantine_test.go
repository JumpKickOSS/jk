package pipeline

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/quarantine"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// A run's test names come with the secrets masked, so a password that is a common word ("postgres")
// changes the name of a class that has it: the class stays in quarantine, and no other joins it.
func TestQuarantineHoldsAMaskedName(t *testing.T) {
	held := secrets.New("postgres")
	holds := maskedHolds(quarantine.Quarantine{Entries: []quarantine.Entry{
		{Container: "com.acme.postgres.StoreTest", Member: "db"}, {Container: "com.acme.WebTest"},
	}}, held)
	for _, tc := range []struct {
		member, container string
		want              bool
	}{
		{"db", "com.acme.postgres.StoreTest", true},
		{"web", "com.acme.postgres.StoreTest", false},
		{"db", "com.acme.postgres.OtherTest", false},
		{"web", "com.acme.WebTest", true},
	} {
		if got := holds(tc.member, held.String(tc.container)); got != tc.want {
			t.Errorf("%s %s: held %v, want %v", tc.member, tc.container, got, tc.want)
		}
	}
}

// A flaky class whose name holds a secret is known under the masked name alone, which jkd cannot write
// down: the run asks for it by hand, at the job's level, where a person sees it (the member's own lines
// are settled by then), and no more once it is there.
func TestAMaskedNameIsQuarantinedByHand(t *testing.T) {
	root := t.TempDir()
	j, err := journal.Open(filepath.Join(t.TempDir(), "journal"), journal.Options{})
	if err != nil {
		t.Fatal(err)
	}
	rec, err := j.Begin(journal.Meta{Workspace: root, Dir: root, Verb: "test", Trigger: "cli"})
	if err != nil {
		t.Fatal(err)
	}
	for i, e := range []protocol.JobEvent{&protocol.JobStarted{Verb: "test", Dir: root},
		&protocol.TestContainer{StepRef: protocol.StepRef{Member: "app", Step: "test"}, Result: protocol.TestContainerResult{Container: []string{"com.***.FlakyTest"}, Tests: 1, PassedOnRerun: true}},
		&protocol.JobFinished{Outcome: protocol.JobOutcome{Job: 1, Status: protocol.JobSucceeded}}} {
		rec.Consume(protocol.Stamp(e, 1, int64(i+1)))
	}
	if err := rec.Close(); err != nil {
		t.Fatal(err)
	}
	w := &workspace.Workspace{Root: root}
	said := func() (out []*protocol.DiagnosticEvent) {
		r := &run{w: w, emit: func(e protocol.JobEvent) { out = append(out, e.(*protocol.DiagnosticEvent)) }}
		r.quarantineFlaky(w, j, []pack.TestRerun{{Member: "app", Container: "com.***.FlakyTest"}}, secrets.New("petshop"), time.Now())
		return out
	}
	if got := said(); len(got) != 1 || got[0].Member != "" || !strings.Contains(got[0].Diagnostic.Message, "quarantine it by hand") {
		t.Errorf("said %+v", got)
	}
	if _, err := quarantine.Add(root, "app", "com.petshop.FlakyTest", "by hand", time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := said(); len(got) != 0 {
		t.Errorf("quarantined by hand, it is said again: %+v", got[0].Diagnostic)
	}
}

// jk flaky names a test as the workspace's runs do, with what its .env files hold secret masked.
func TestShownTests(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "ws")
	writeFiles(t, root, map[string]string{"jk.toml": "name = \"shop\"\n", ".env": "DB_PASSWORD=petshop\n"})
	p, err := New(Config{Home: filepath.Join(base, "home"), Packs: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	if got := p.ShownTests(root)("com.petshop.FlakyTest"); got != "com.***.FlakyTest" {
		t.Errorf("shown as %s", got)
	}
}
