package pipeline

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/protocol"
)

// A pack's first use asks the JK_RELEASES_URL of the job's or the asker's environment, else the site
// the home's config.toml names, and no other: jkd's own JK_RELEASES_URL, that of the shell that
// happened to start it, chooses no project's site, nor that of a job jkd starts itself (one sent no
// environment runs in jkd's minimal one).
func TestPackPayloadSite(t *testing.T) {
	stub := t.TempDir()
	if err := os.WriteFile(filepath.Join(stub, release.PayloadFile), []byte(`{"pack":"demo","version":"1.2.3","archive":"jk-pack-demo-1.2.3.tar.gz","sha256":"`+strings.Repeat("a", 64)+`","size":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var asked [3]atomic.Int32
	var urls [3]string
	for i := range urls {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			asked[i].Add(1)
			http.NotFound(w, r)
		}))
		defer srv.Close()
		urls[i] = srv.URL
	}
	const homes, daemons, jobs = 0, 1, 2
	for _, c := range []struct {
		name        string
		daemon, job string
		want        int
	}{
		{"the home's", "", "", homes},
		{"the home's, not jkd's environment", urls[daemons], "", homes},
		{"the job's over both", urls[daemons], urls[jobs], jobs},
	} {
		t.Run(c.name, func(t *testing.T) {
			for i := range asked {
				asked[i].Store(0)
			}
			home := t.TempDir()
			if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("[release]\nsite = \""+urls[homes]+"\"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			p, err := New(Config{Home: home, HelperDir: t.TempDir(), InProcess: []InProcessPack{fakeInProcess("built")},
				LookupEnv: func(k string) (string, bool) {
					if k == "JK_RELEASES_URL" && c.daemon != "" {
						return c.daemon, true
					}
					return "", false
				}})
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close(context.Background())
			var sent map[string]string // nil: a job jkd starts itself
			if c.job != "" {
				sent = map[string]string{"JK_RELEASES_URL": c.job}
			}
			ctx := pack.WithJobEnv(context.Background(), newJobEnv(sent, []string{"PATH=/bin", "JK_RELEASES_URL=" + c.daemon}).vars)
			_, err = p.packDir(ctx, &pack.Descriptor{Pack: "demo", Dir: stub}, true)
			if err == nil || !strings.Contains(err.Error(), urls[c.want]+"/1.2.3/") {
				t.Errorf("%v, want it to name %s", err, urls[c.want])
			}
			for i := range asked {
				if n := asked[i].Load(); (n > 0) != (i == c.want) {
					t.Errorf("site %d was asked %d times, want site %d alone asked", i, n, c.want)
				}
			}
		})
	}
}

// A request that is no job (project/*, deps/*, ide/model) and starts a pack's host first fetches the
// pack, from the release site its environment names (jk new, or jk sync in a fresh checkout, is most
// people's first use of a pack), as a job does.
// Offline, by the request's own word or the asker's JK_OFFLINE, none of them asks a site: each says
// how to bring the pack here.
func TestRequestsFetchFromTheAskersSite(t *testing.T) {
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		http.NotFound(w, r)
	}))
	defer srv.Close()
	packs := t.TempDir()
	writeFiles(t, filepath.Join(packs, "demo"), map[string]string{
		"pack.json": `{"pack":"demo","describe":"describe.json","host":{"argv":["x"],"memory":{"defaultBytes":1048576}}}`,
		"describe.json": `{"contract":"` + protocol.ContractVersion + `","pack":"demo","version":"1.2.3","depth":"own","resolution":"none",` +
			`"methods":["project/new","project/templates","project/lint","project/import","project/export","deps/tree","deps/why","deps/outdated","deps/edit","ide/model"],"nativeFiles":[{"pattern":"other.build","role":"import"}]}`,
		release.PayloadFile: `{"pack":"demo","version":"1.2.3","archive":"jk-pack-demo-1.2.3.tar.gz","sha256":"` + strings.Repeat("a", 64) + `","size":1}`,
	})
	home, dir := t.TempDir(), t.TempDir()
	writeFiles(t, dir, map[string]string{"other.build": "x\n"})
	ws := t.TempDir()
	writeFiles(t, ws, map[string]string{"jk.toml": "name = \"app\"\npack = \"demo\"\n"})
	writeFiles(t, home, map[string]string{"config.toml": "[release]\nsite = \"http://127.0.0.1:9\"\n"})
	p, err := New(Config{Home: home, HelperDir: t.TempDir(), Packs: []string{packs}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	env := map[string]string{"JK_RELEASES_URL": srv.URL}
	offline := false
	for _, c := range []struct {
		method string
		call   func(context.Context) error
	}{
		{"project/new", func(ctx context.Context) error {
			_, err := p.ProjectNew(ctx, protocol.NewProjectParams{Target: filepath.Join(dir, "svc"), Env: env, Offline: offline})
			return err
		}},
		{"project/templates", func(ctx context.Context) error {
			_, err := p.ProjectTemplates(ctx, protocol.TemplatesParams{Dir: dir, Env: env, Offline: offline})
			return err
		}},
		{"project/lint", func(ctx context.Context) error {
			_, err := p.ProjectLint(ctx, protocol.TemplateLintParams{Dir: dir, Env: env, Offline: offline})
			return err
		}},
		{"project/import", func(ctx context.Context) error {
			_, err := p.ProjectImport(ctx, protocol.ImportParams{Dir: dir, Env: env, Offline: offline})
			return err
		}},
		{"project/export", func(ctx context.Context) error {
			_, err := p.ProjectExport(ctx, protocol.ExportParams{Dir: ws, Format: "x", Env: env, Offline: offline})
			return err
		}},
		{"deps/tree", func(ctx context.Context) error {
			_, err := p.Deps(ctx, "deps/tree", protocol.DepsParams{Dir: ws, Env: env, Offline: offline})
			return err
		}},
		{"deps/outdated", func(ctx context.Context) error {
			_, err := p.Deps(ctx, "deps/outdated", protocol.DepsParams{Dir: ws, Env: env, Offline: offline})
			return err
		}},
		{"deps/edit", func(ctx context.Context) error {
			_, err := p.DepsEdit(ctx, protocol.DepsEditParams{Dir: ws, Remove: []string{"x"}, Env: env, Offline: offline})
			return err
		}},
		{"deps/sync", func(ctx context.Context) error {
			_, err := p.Sync(ctx, protocol.SyncParams{Dir: ws, Env: env, Offline: offline})
			return err
		}},
		{"deps/sync with sources", func(ctx context.Context) error {
			_, err := p.Sync(ctx, protocol.SyncParams{Dir: ws, Sources: true, Env: env, Offline: offline})
			return err
		}},
		{"ide/model", func(ctx context.Context) error {
			_, err := p.IdeModel(ctx, protocol.IdeModelParams{Dir: ws, Env: env, Offline: offline})
			return err
		}},
	} {
		t.Run(c.method, func(t *testing.T) {
			asked.Store(0)
			if err := c.call(context.Background()); err == nil || !strings.Contains(err.Error(), srv.URL+"/1.2.3/") || asked.Load() == 0 {
				t.Errorf("%v (the asker's site asked %d times), want it to name %s", err, asked.Load(), srv.URL)
			}
			for _, by := range []string{"the request", "JK_OFFLINE"} {
				asked.Store(0)
				if offline = by == "the request"; !offline {
					env["JK_OFFLINE"] = "1"
				}
				err := c.call(context.Background())
				offline = false
				delete(env, "JK_OFFLINE")
				if err == nil || !strings.Contains(err.Error(), "jk pack install demo") || asked.Load() != 0 {
					t.Errorf("offline by %s: %v (the site asked %d times), want how to fetch the pack", by, err, asked.Load())
				}
			}
		})
	}
}
