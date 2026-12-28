package pipeline

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// A job's secrets are what its workspace declares: the .env names of the root and of each member
// (the job's value when its environment has the name, else the file's) and the [env] names that read as
// credentials, from the job's environment. An address under a plain name is none, nor is what is
// undeclared.
func TestSecretsAreWhatTheWorkspaceDeclares(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"jk.toml":     "name = \"ws\"\n[workspace]\nmembers = [\"app\"]\n[env]\noptional = [\"FOO_TOKEN\", \"FOO_MODE\"]\n",
		".env":        "NEXUS_TOKEN=file-default-value\n",
		"app/jk.toml": "name = \"app\"\n[env]\nrequire = [\"DB_PASSWORD\"]\n",
		"app/.env":    "API_URL=https://api.example/v1\nAPP_SECRET=member-value\n",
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
			[]string{"ci-exported-value", "hunter2hunter2", "member-value", "s3cr3tvalue123"}},
		{"in a member", &daemon.Job{Verb: "build", Dir: filepath.Join(root, "app"), Request: protocol.SubmitParams{Env: env}},
			[]string{"ci-exported-value", "hunter2hunter2", "member-value", "s3cr3tvalue123"}},
		{"no client environment: the files' values", &daemon.Job{Verb: "build", Dir: root},
			[]string{"file-default-value", "member-value"}},
		{"a verb nothing plans", &daemon.Job{Verb: "doctor", Dir: root, Request: protocol.SubmitParams{Env: env}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.want == nil {
				if n := p.Secrets(tc.job).Len(); n != 0 {
					t.Errorf("%d secrets", n)
				}
				return
			}
			got, _ := declaredBy(t, p, tc.job)
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Errorf("Secrets = %q, want %q", got, tc.want)
			}
		})
	}
}

// The login in a proxy's URL is the job's secret, whatever the verb, and the variable a credential.
func TestSecretsOfAProxysLogin(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"jk.toml": "name = \"ws\"\n"})
	p, err := New(Config{Home: filepath.Join(root, ".home"), HelperDir: t.TempDir(), InProcess: []InProcessPack{fakeInProcess("built")}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	env := map[string]string{"HTTPS_PROXY": "http://ann:proxy-word@proxy:3128", "HTTP_PROXY": "http://proxy:3128"}
	for _, verb := range []string{"build", "doctor"} {
		set := p.Secrets(&daemon.Job{Verb: verb, Dir: root, Request: protocol.SubmitParams{Env: env}})
		if got := set.String("through http://ann:proxy-word@proxy:3128"); strings.Contains(got, "proxy-word") {
			t.Errorf("%s says %q", verb, got)
		}
		if !set.Credential("HTTPS_PROXY") || set.Credential("HTTP_PROXY") {
			t.Errorf("%s: credentials: HTTPS_PROXY %v, HTTP_PROXY %v", verb, set.Credential("HTTPS_PROXY"), set.Credential("HTTP_PROXY"))
		}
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
	got, _ := declaredBy(t, p, &daemon.Job{Verb: "test", Dir: root, Request: protocol.SubmitParams{Env: map[string]string{
		"CI_VALUE": "fake-value-1", "CI_FLAG": "true", "CI_MODE": "plain-mode", "CI_DB": "fake-db-2",
		"PLAIN_NAME": "plain-value", "SMTP_PASSWORD": "fake-smtp-3", "CI_TOKEN": "undeclared-token",
	}}})
	slices.Sort(got)
	got = slices.Compact(got)
	// true is under the length a mask takes (secrets.MinLength): the set drops it, not this list.
	if want := []string{"fake-db-2", "fake-db-2-file-value-7", "fake-smtp-3", "fake-value-1", "file-value-7", "true"}; !slices.Equal(got, want) {
		t.Errorf("Secrets = %q, want %q", got, want)
	}
}

// declaredBy is what the workspace of j's directory declares secret against j's environment.
func declaredBy(t *testing.T, p *Pipeline, j *daemon.Job) (values, vars []string) {
	t.Helper()
	e, _, err := p.workspace(j.Dir)
	if err != nil {
		t.Fatal(err)
	}
	w, _ := e.current()
	return p.declaredSecrets(w, j.Given, newJobEnv(j.Request.Env, p.cfg.Env()).lookup)
}

// An included project's credentials are the job's as the workspace's own are: those of its members,
// and of its own root's jk.toml and .env, which no member need be. The variables are known by name,
// whichever module's manifest or .env file says so and whether or not they are set.
func TestSecretsOfAnIncludedProject(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "ws")
	writeFiles(t, base, map[string]string{
		"ws/jk.toml":       "name = \"ws\"\n[workspace]\nmembers = [\"app\", \"lib\"]\n",
		"ws/.env":          "ROOT_FILE=x\n",
		"ws/app/jk.toml":   "name = \"app\"\n[test]\nenv = [{ API_TOKEN = \"${CI_VALUE}\", MODE = \"${CI_MODE}\", KEY_FILE = \"${HOME}/k\" }]\n",
		"ws/lib/jk.toml":   "name = \"lib\"\n",
		"ws/lib/.env":      "LIB_FILE=y\n",
		"inc/jk.toml":      "name = \"inc\"\n[workspace]\nmembers = [\"core\"]\n[test]\nenv = [{ DB_PASSWORD = \"${INC_ROOT}\" }]\n",
		"inc/.env":         "INC_FILE=fake-file-3\n",
		"inc/core/jk.toml": "name = \"core\"\n[test]\nenv = [{ API_TOKEN = \"${INC_CORE}-${INC_FILE}\" }]\n",
	})
	p, err := New(Config{Home: filepath.Join(base, ".home"), HelperDir: t.TempDir(), InProcess: []InProcessPack{fakeInProcess("built")}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	w, err := workspace.Load(root, workspace.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"INC_ROOT": "fake-root-1", "INC_CORE": "fake-core-2"}
	lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	sorted := func(s []string) []string { slices.Sort(s); return slices.Compact(s) }
	own := []string{"CI_VALUE", "LIB_FILE", "ROOT_FILE"}
	if _, vars := p.declaredSecrets(w, "", lookup); !slices.Equal(sorted(vars), own) {
		t.Errorf("the workspace's own: %q, want %q", vars, own)
	}
	if w, err = w.Include([]protocol.Include{{Name: "inc", Dir: filepath.Join(base, "inc")}}, workspace.LoadOptions{}); err != nil {
		t.Fatal(err)
	}
	// A question asked outside a job that widens to it holds them too.
	own1, err := workspace.Load(root, workspace.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, grow := p.questionSecrets(context.Background(), own1, root, env)
	if held := pack.SecretsOf(ctx); held.In("fake-root-1") {
		t.Error("held before it is known")
	} else if grow(w); !held.In("fake-root-1") {
		t.Error("the question does not hold what the project it widened to declares")
	}
	values, vars := p.declaredSecrets(w, "", lookup)
	if want := sorted(append(own, "INC_CORE", "INC_FILE", "INC_ROOT")); !slices.Equal(sorted(vars), want) {
		t.Errorf("with the included project: %q, want %q", vars, want)
	}
	for _, want := range []string{"fake-root-1", "fake-core-2", "fake-file-3", "fake-core-2-fake-file-3"} {
		if !slices.Contains(values, want) {
			t.Errorf("values %q lack %s", values, want)
		}
	}
}

// A manifest edited while the job waited for its workspace is the one the job reads its secrets
// from, as its packs plan from it.
func TestSecretsOfAManifestEditedWhileTheJobWaited(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"jk.toml": "name = \"app\"\n"})
	p, err := New(Config{Home: filepath.Join(root, ".home"), HelperDir: t.TempDir(), InProcess: []InProcessPack{fakeInProcess("built")}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	job := &daemon.Job{Verb: "test", Dir: root, Request: protocol.SubmitParams{Env: map[string]string{"CI_VALUE": "fake-value-1"}}}
	held := p.Secrets(job)
	e, _, err := p.workspace(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.run.Lock(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := p.runVerbOnce(pack.WithSecrets(context.Background(), held), job, "test", protocol.BuildRequest{}, false, func(protocol.JobEvent) {})
		done <- err
	}()
	time.Sleep(50 * time.Millisecond) // the job has read the workspace and waits
	writeFiles(t, root, map[string]string{"jk.toml": "name = \"app\"\n[test]\nenv = [{ API_TOKEN = \"${CI_VALUE}\" }]\n"})
	e.run.Unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := held.String("fake-value-1"); got != secrets.Mask || !held.Credential("CI_VALUE") {
		t.Errorf("the edit's credential is not held: %q", got)
	}
}

// A credential-named setting that says a file under the home makes that file's path a secret and
// not the home, whose value stands in every path of the output; nor does a variable of any name
// that holds the workspace's, the home's or jk's directory, or one above, as the job was given it or
// resolved.
func TestSecretsAreNoDirectoryOfTheJob(t *testing.T) {
	t.Run("as they are", func(t *testing.T) { noDirectoryOfTheJob(t, t.TempDir()) })
	t.Run("through a link", func(t *testing.T) {
		base := t.TempDir()
		if err := os.Mkdir(filepath.Join(base, "real"), 0o755); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(base, "link")
		if err := os.Symlink(filepath.Join(base, "real"), link); err != nil {
			t.Skipf("no links here: %v", err)
		}
		noDirectoryOfTheJob(t, link)
	})
}

func noDirectoryOfTheJob(t *testing.T, base string) {
	root, home := filepath.Join(base, "someone", "ws"), filepath.Join(base, "someone")
	writeFiles(t, root, map[string]string{
		"jk.toml": "name = \"app\"\n[test]\nenv = [{ SHARED_CREDENTIALS_FILE = \"${HOME}/.aws/test\", KEY_ROOT = \"${CI_DIR}\", KEY_BASE = \"${CI_BASE}\", CACHE_KEY = \"v1-${CI_REL}\" }]\n",
		".env":    "PROJECT=" + filepath.ToSlash(root) + "\n",
	})
	p, err := New(Config{Home: filepath.Join(home, "jkhome"), HelperDir: t.TempDir(), InProcess: []InProcessPack{fakeInProcess("built")}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	got, _ := declaredBy(t, p, &daemon.Job{Verb: "test", Dir: root, Given: root, Request: protocol.SubmitParams{Env: map[string]string{
		"HOME": home, "CI_DIR": root, "CI_BASE": base, "CI_REL": "2026.12.1",
	}}})
	if want := []string{home + "/.aws/test"}; !slices.Equal(got, want) {
		t.Errorf("Secrets = %q, want %q", got, want)
	}
	set := secrets.New(got...)
	for _, dir := range []string{root, osfile.RealPath(root)} {
		diag := filepath.Join(dir, "src", "A.java")
		if out := set.String(diag + " 2026.12.1"); out != diag+" 2026.12.1" {
			t.Errorf("a file of the workspace reads %q", out)
		}
	}
}

// A member's directory is no secret through the link the job was given either; through another link,
// which nothing looks up, it is.
func TestSecretsAreNoMembersDirectory(t *testing.T) {
	base := osfile.RealPath(t.TempDir())
	writeFiles(t, base, map[string]string{
		"ws/jk.toml":     "name = \"ws\"\n[workspace]\nmembers = [\"app\"]\n",
		"ws/app/jk.toml": "name = \"app\"\n[test]\nenv = [{ KEY_A = \"${CI_A}\", KEY_B = \"${CI_B}\" }]\n",
	})
	given, other := filepath.Join(base, "given"), filepath.Join(base, "other")
	for _, link := range []string{given, other} {
		if err := os.Symlink(filepath.Join(base, "ws"), link); err != nil {
			t.Skipf("no links here: %v", err)
		}
	}
	p, err := New(Config{Home: filepath.Join(base, ".home"), HelperDir: t.TempDir(), InProcess: []InProcessPack{fakeInProcess("built")}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	got, _ := declaredBy(t, p, &daemon.Job{Verb: "test", Dir: given, Given: given, Request: protocol.SubmitParams{Env: map[string]string{
		"CI_A": filepath.Join(given, "app"), "CI_B": filepath.Join(other, "app"),
	}}})
	if want := []string{filepath.Join(other, "app")}; !slices.Equal(slices.Compact(got), want) {
		t.Errorf("Secrets = %q, want %q", got, want)
	}
}

// A read of the members through their packs, by a lock job, an edit or a question of what a change
// reaches, holds what an included project declares secret before a pack is asked about that project.
func TestSecretsOfAProjectAReadIncludes(t *testing.T) {
	base := t.TempDir()
	writeFiles(t, base, map[string]string{
		"ws/jk.toml":  "name = \"ws\"\n",
		"ws/a.incl":   "",
		"inc/jk.toml": "name = \"inc\"\n[test]\nenv = [{ API_TOKEN = \"${CI_VALUE}\" }]\n",
		"inc/a.incl":  "",
	})
	held := secrets.New()
	var asked []string
	host := &includingHost{d: protocol.Descriptor{Pack: "incl", Version: "1", Contract: protocol.ContractVersion, Depth: protocol.DepthIntercept, Resolution: "none",
		NativeFiles: []protocol.NativeFile{{Pattern: "a.incl", Role: "marker"}}, Methods: []string{"member/read"}}}
	host.read = func(p protocol.MemberReadParams) (r protocol.MemberReadResult) {
		asked = append(asked, p.Member)
		if p.Member == "." {
			r.Includes = []protocol.Include{{Name: "inc", Dir: filepath.Join(base, "inc")}}
		} else if !held.In("fake-value-1") {
			t.Errorf("%s is asked about before its credential is held", p.Member)
		}
		return r
	}
	p, err := New(Config{Home: filepath.Join(base, ".home"), HelperDir: t.TempDir(), InProcess: []InProcessPack{{Descriptor: host.d, New: func() InProcessHost { return host }}}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	e, _, err := p.workspace(filepath.Join(base, "ws"))
	if err != nil {
		t.Fatal(err)
	}
	lookup := func(k string) (string, bool) { return "fake-value-1", k == "CI_VALUE" }
	grow := func(w *workspace.Workspace) { held.Add(p.declaredSecrets(w, "", lookup)) }
	if _, _, unread := p.readMembers(pack.WithSecrets(context.Background(), held), e, grow); len(unread) != 0 || !slices.Equal(asked, []string{".", ".", "@inc"}) && !slices.Equal(asked, []string{".", "@inc"}) {
		t.Fatalf("asked about %v, not read: %v", asked, unread)
	}
	// Read already, another job's or question's set takes in the project all the same.
	held = secrets.New()
	if p.readMembers(context.Background(), e, grow); !held.In("fake-value-1") {
		t.Error("a second read's set does not hold the included project's credential")
	}
}

// includingHost is an in-process host that answers member/read with read.
type includingHost struct {
	d    protocol.Descriptor
	read func(protocol.MemberReadParams) protocol.MemberReadResult
	more func(*rpc.Mux) // the methods it answers besides
	mu   sync.Mutex
	conn *rpc.Conn // jkd, once it serves
}

// jkd is the connection to jkd of the host that serves.
func (h *includingHost) jkd() *rpc.Conn {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.conn
}

func (h *includingHost) Serve(ctx context.Context, rwc io.ReadWriteCloser) error {
	mux := rpc.NewMux()
	mux.Register("pack/describe", rpc.Typed(func(context.Context, protocol.DescribeParams) (protocol.Descriptor, error) { return h.d, nil }))
	mux.Register("pack/shutdown", rpc.Typed(func(context.Context, json.RawMessage) (struct{}, error) { return struct{}{}, nil }))
	mux.Register("member/read", rpc.Typed(func(_ context.Context, p protocol.MemberReadParams) (protocol.MemberReadResult, error) {
		return h.read(p), nil
	}))
	if h.more != nil {
		h.more(mux)
	}
	// jkd may ask before NewConn has returned here.
	h.mu.Lock()
	conn := rpc.NewConn(rwc, rwc, rpc.Options{Handler: mux})
	h.conn = conn
	h.mu.Unlock()
	select {
	case <-conn.Done():
	case <-ctx.Done():
	}
	return nil
}
