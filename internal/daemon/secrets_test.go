package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/protocol"
)

// journalAt records every job in one workspace of a real journal.
type journalAt struct {
	j  *journal.Journal
	ws string
}

func (a journalAt) NextJob(after int64) (int64, error) { return a.j.NextJob(after) }

func (a journalAt) Begin(j *Job) (Recording, error) {
	return a.j.Begin(journal.Meta{Workspace: a.ws, Dir: j.Dir, Verb: j.Verb, Origin: j.Origin})
}

// A job's secrets are masked in every place its output is kept or sent: the client's stream, the
// observers (the dashboard's feed), the replay log, the outcome, and the journal's transcript,
// record and results file.
func TestJobSecretsAreMaskedEverywhere(t *testing.T) {
	const secret = "s3cr3tvalue123"
	root := t.TempDir()
	jr, err := journal.Open(filepath.Join(root, "journal"), journal.Options{})
	if err != nil {
		t.Fatal(err)
	}
	ws := filepath.ToSlash(filepath.Join(root, "ws"))
	var mu sync.Mutex
	var observed []string
	h := startDaemon(t, func(c *Config) {
		c.Journal = journalAt{jr, ws}
		c.Secrets = func(j *Job) *secrets.Set { return secrets.New(j.Request.Env["FOO_TOKEN"]) }
		c.Runner = RunnerFunc(func(ctx context.Context, j *Job, emit func(protocol.JobEvent)) (protocol.JobOutcome, error) {
			ref := protocol.StepRef{Member: protocol.RootMember, Step: "s1"}
			emit(&protocol.Plan{Weight: 1, Members: []protocol.PlanMember{{Member: protocol.RootMember, Name: "app", Weight: 1,
				Steps: []protocol.PlanStep{{Step: "s1", Kind: "core:test"}}}}})
			emit(&protocol.MemberStarted{Member: protocol.RootMember})
			emit(&protocol.StepStarted{StepRef: ref, Kind: "core:test", Ticks: 1})
			emit(&protocol.Output{Member: ref.Member, Step: ref.Step, Stream: "stdout", Line: "FOO_TOKEN=" + secret})
			emit(&protocol.Note{Text: "using " + secret})
			emit(&protocol.DiagnosticEvent{Member: protocol.RootMember, Step: "s1", Diagnostic: protocol.Diagnostic{
				Severity: protocol.SeverityError, Message: "login with " + secret + " refused", Stack: "at login(" + secret + ")"}})
			emit(&protocol.StepFinished{StepRef: ref, Status: "failed", Label: "token " + secret})
			emit(&protocol.MemberFinished{Member: protocol.RootMember, Status: "failed"})
			return protocol.JobOutcome{Status: protocol.JobFailed, Errors: 1}, errors.New("auth " + secret + " expired")
		})
	})
	h.d.Observe(func(_ *Job, _ string, raw json.RawMessage) {
		mu.Lock()
		observed = append(observed, string(raw))
		mu.Unlock()
	})
	c := h.dial()
	out := call[protocol.JobOutcome](t, c, "job/submit", protocol.SubmitParams{Origin: "t", Verb: "build", Dir: ws,
		Env: map[string]string{"FOO_TOKEN": secret, "PATH": "/bin"}})
	if out.Error == nil || !strings.Contains(out.Error.Message, "auth *** expired") {
		t.Errorf("outcome error %+v", out.Error)
	}
	if b, _ := json.Marshal(out); strings.Contains(string(b), secret) {
		t.Errorf("the submit's answer holds the secret: %s", b)
	}
	evs := c.events(out.Job)
	checkStream(t, evs, "t")
	var masked int
	for _, e := range evs {
		b, _ := json.Marshal(e)
		if strings.Contains(string(b), secret) {
			t.Errorf("client event holds the secret: %s", b)
		}
		if o, ok := e.(*protocol.Output); ok && o.Line == "FOO_TOKEN=***" {
			masked++
		}
	}
	if masked != 1 {
		t.Errorf("the output line did not reach the client masked (%d)", masked)
	}
	mu.Lock()
	for _, raw := range observed {
		if strings.Contains(raw, secret) {
			t.Errorf("observed frame holds the secret: %s", raw)
		}
	}
	mu.Unlock()
	raws, _ := h.d.Job(out.Job).Events(0, 0)
	for _, raw := range raws {
		if strings.Contains(string(raw), secret) {
			t.Errorf("replay log holds the secret: %s", raw)
		}
	}

	var started *protocol.JobStarted
	for _, e := range evs {
		if s, ok := e.(*protocol.JobStarted); ok {
			started = s
		}
	}
	if started == nil || started.DetailsPath == "" {
		t.Fatalf("the job was not recorded: %+v", started)
	}
	runDir := filepath.Dir(started.DetailsPath)
	for _, f := range []string{journal.DetailsFile, journal.RecordFile, journal.ResultsFile} {
		b, err := os.ReadFile(filepath.Join(runDir, f))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), secret) {
			t.Errorf("%s holds the secret:\n%s", f, b)
		}
		if f == journal.DetailsFile && !strings.Contains(string(b), "FOO_TOKEN=***") {
			t.Errorf("%s lacks the masked line:\n%s", f, b)
		}
	}
}
