package pipeline

import (
	"testing"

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
