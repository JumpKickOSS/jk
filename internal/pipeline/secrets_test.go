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
