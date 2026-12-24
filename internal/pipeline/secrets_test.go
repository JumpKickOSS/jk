package pipeline

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/protocol"
)

// A job's secrets are what its workspace declares: the .env names of the root and of each member
// (the job's value when its environment has the name, else the file's), and the [env] names that
// read as credentials, from the job's environment. Undeclared names are not guessed at.
func TestSecretsAreWhatTheWorkspaceDeclares(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"jk.toml":     "name = \"ws\"\n[workspace]\nmembers = [\"app\"]\n[env]\noptional = [\"FOO_TOKEN\", \"FOO_MODE\"]\n",
		".env":        "NEXUS_TOKEN=file-default-value\n",
		"app/jk.toml": "name = \"app\"\n[env]\nrequire = [\"DB_PASSWORD\"]\n",
		"app/.env":    "API_URL=https://api.example/v1\n",
	})
	p, err := New(Config{Home: filepath.Join(root, ".home"), HelperDir: t.TempDir(), InProcess: []InProcessPack{fakeInProcess("built")}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	env := map[string]string{
		"FOO_TOKEN":   "s3cr3tvalue123",
		"FOO_MODE":    "verbose-mode",
		"DB_PASSWORD": "hunter2hunter2",
		"NEXUS_TOKEN": "ci-exported-value",
		"BAR_TOKEN":   "undeclared-token",
	}
	for _, tc := range []struct {
		name string
		job  *daemon.Job
		want []string
	}{
		{"at the root", &daemon.Job{Verb: "test", Dir: root, Request: protocol.SubmitParams{Env: env}},
			[]string{"ci-exported-value", "https://api.example/v1", "hunter2hunter2", "s3cr3tvalue123"}},
		{"in a member", &daemon.Job{Verb: "build", Dir: filepath.Join(root, "app"), Request: protocol.SubmitParams{Env: env}},
			[]string{"ci-exported-value", "https://api.example/v1", "hunter2hunter2", "s3cr3tvalue123"}},
		{"no client environment: the files' values", &daemon.Job{Verb: "build", Dir: root},
			[]string{"file-default-value", "https://api.example/v1"}},
		{"a verb nothing plans", &daemon.Job{Verb: "doctor", Dir: root, Request: protocol.SubmitParams{Env: env}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := p.Secrets(tc.job)
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Errorf("Secrets = %q, want %q", got, tc.want)
			}
		})
	}
}

// What a manifest's settings take from the environment as a credential is secret whichever table
// says it, a member's test environment and a harness's own table alike, before any plan is made.
func TestSecretsOfTheSettingsThatTakeOne(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"jk.toml": "name = \"ws\"\n[workspace]\nmembers = [\"app\"]\n",
		".env":    "FROM_FILE=file-value-7\n",
		"app/jk.toml": "name = \"app\"\n[test]\nenv = [\"PLAIN_NAME\", \"SMTP_PASSWORD\", { API_TOKEN = \"${CI_VALUE}\", KEY_CHECKS = \"${CI_FLAG}\", MODE = \"${CI_MODE}\" }]\n" +
			"[test.suites.it]\nenv = [{ DB_PASSWORD = \"${CI_DB}-${FROM_FILE}\" }]\n",
	})
	p, err := New(Config{Home: filepath.Join(root, ".home"), HelperDir: t.TempDir(), InProcess: []InProcessPack{fakeInProcess("built")}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	got := p.Secrets(&daemon.Job{Verb: "test", Dir: root, Request: protocol.SubmitParams{Env: map[string]string{
		"CI_VALUE": "fake-value-1", "CI_FLAG": "true", "CI_MODE": "plain-mode", "CI_DB": "fake-db-2",
		"PLAIN_NAME": "plain-value", "SMTP_PASSWORD": "fake-smtp-3", "CI_TOKEN": "undeclared-token",
	}}})
	slices.Sort(got)
	got = slices.Compact(got)
	// true is under the length a mask takes (secrets.MinLength): the set drops it, not this list.
	if want := []string{"fake-db-2-file-value-7", "fake-smtp-3", "fake-value-1", "file-value-7", "true"}; !slices.Equal(got, want) {
		t.Errorf("Secrets = %q, want %q", got, want)
	}
}
