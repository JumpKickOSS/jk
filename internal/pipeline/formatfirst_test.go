package pipeline

import (
	"context"
	"os/exec"
	"testing"

	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/protocol"
)

// TestJobOnCI: the format pass checks under any CI the job's environment names, CI or a
// well-known CI's own variable, by ci.Detect's truthiness.
func TestJobOnCI(t *testing.T) {
	for _, c := range []struct {
		env  map[string]string
		want bool
	}{
		{nil, false},
		{map[string]string{"CI": ""}, false},
		{map[string]string{"CI": "0"}, false},
		{map[string]string{"CI": "false"}, false},
		{map[string]string{"CI": "No"}, false},
		{map[string]string{"CI": "off"}, false},
		{map[string]string{"CI": "true"}, true},
		{map[string]string{"CI": "1"}, true},
		{map[string]string{"CI": "github"}, true},
		{map[string]string{"JENKINS_URL": "http://ci/"}, true},
		{map[string]string{"TF_BUILD": "True"}, true},
		{map[string]string{"CI": "false", "GITHUB_ACTIONS": "true"}, true},
		{map[string]string{"BUILD_NUMBER": "17"}, false},
	} {
		if got := jobOnCI(c.env); got != c.want {
			t.Errorf("%v: %v, want %v", c.env, got, c.want)
		}
	}
}

// TestAFailedFormatPassFailsTheVerb: [format] enforce's pass ahead of jk guard. Rewriting (outside
// CI), a failed pass (offline, the formatter not in the store) still lets the guard's rules judge
// the tree, and the job fails: a failed step fails the verb. Checking (CI), it stops the guard.
func TestAFailedFormatPassFailsTheVerb(t *testing.T) {
	ok := protocol.JobOutcome{Status: protocol.JobSucceeded, ExitCode: protocol.ExitOK}
	failed := protocol.JobOutcome{Status: protocol.JobFailed, ExitCode: protocol.ExitFailed, Errors: 1}
	for _, c := range []struct {
		name          string
		check         bool
		format, guard protocol.JobOutcome
		wantRan       bool
		want          protocol.JobStatus
		wantExit      int
		wantErrors    int
	}{
		{"rewrite: format failed, rules pass", false, failed, ok, true, protocol.JobFailed, protocol.ExitFailed, 1},
		{"rewrite: both failed", false, failed, protocol.JobOutcome{Status: protocol.JobFailed, ExitCode: protocol.ExitFailed, Errors: 2}, true, protocol.JobFailed, protocol.ExitFailed, 3},
		{"rewrite: format passed", false, ok, ok, true, protocol.JobSucceeded, protocol.ExitOK, 0},
		{"check: format failed stops the guard", true, failed, ok, false, protocol.JobFailed, protocol.ExitFailed, 1},
		{"check: format passed", true, ok, ok, true, protocol.JobSucceeded, protocol.ExitOK, 0},
		{"format failed without an exit code", false, protocol.JobOutcome{Status: protocol.JobFailed}, ok, true, protocol.JobFailed, protocol.ExitFailed, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			ran := false
			got, err := afterFormat(c.check, c.format, nil, func() (protocol.JobOutcome, error) {
				ran = true
				return c.guard, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if ran != c.wantRan {
				t.Errorf("the guard ran: %v, want %v", ran, c.wantRan)
			}
			if got.Status != c.want || got.ExitCode != c.wantExit || got.Errors != c.wantErrors {
				t.Errorf("outcome %s exit %d errors %d, want %s exit %d errors %d", got.Status, got.ExitCode, got.Errors, c.want, c.wantExit, c.wantErrors)
			}
		})
	}
}

// The pass before jk guard only checks at a release's checkout, whose sources stay as the tag has
// them, and rewrites elsewhere; the same rule tells the AGENTS.md refresh (AtRelease).
func TestFormatFirstOnlyChecksAtARelease(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"jk.toml": "name = \"app\"\nversion = \"1.2.0\"\n\n[format]\nenforce = true\n"})
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	git("add", "-A")
	git("commit", "-q", "-m", "Start")
	p, err := New(Config{Home: t.TempDir(), Packs: []string{}, LookupEnv: func(string) (string, bool) { return "", false }})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	is := func(where string, want bool) {
		t.Helper()
		check, ok := p.formatsFirst(context.Background(), &daemon.Job{Verb: "guard", Dir: root}, &protocol.BuildRequest{})
		if at := p.AtRelease(context.Background(), root); !ok || check != want || at != want {
			t.Errorf("%s: formats first %v, only checks %v, at a release %v; want %v", where, ok, check, at, want)
		}
	}
	is("off the tag", false)
	git("tag", "v1.2.0")
	is("at the tag", true)
	writeFiles(t, root, map[string]string{"new.txt": "x"})
	is("at the tag, the tree changed", false)
}
