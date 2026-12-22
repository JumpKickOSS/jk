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
)

// A pack's first use asks the job's JK_RELEASES_URL, else jkd's, else the site the home's
// config.toml names, and no other.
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
		{"jkd's environment over it", urls[daemons], "", daemons},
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
			ctx := pack.WithJobEnv(context.Background(), map[string]string{"JK_RELEASES_URL": c.job})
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
