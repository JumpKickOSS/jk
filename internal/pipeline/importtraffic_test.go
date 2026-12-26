package pipeline

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// An import says what it asked of each registry, as a job's outcome does, and that a host rate-limited
// it: in its notes, or among its issues (which a person sees) when it stopped.
func TestAnImportSaysItsTraffic(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/limited" {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte("x"))
	}))
	defer srv.Close()
	host := &includingHost{d: protocol.Descriptor{Pack: "demo", Version: "1", Contract: protocol.ContractVersion, Depth: protocol.DepthIntercept, Resolution: "none",
		NativeFiles: []protocol.NativeFile{{Pattern: "other.build", Role: "import"}}, Methods: []string{"project/import"}}}
	path, exit := "", 0
	host.more = func(mux *rpc.Mux) {
		mux.Register("project/import", rpc.Typed(func(ctx context.Context, p protocol.ImportParams) (protocol.ImportResult, error) {
			var got protocol.FetchResult
			_ = host.jkd().Call(ctx, "fetch/get", protocol.FetchParams{URL: srv.URL + path}, &got)
			return protocol.ImportResult{Exit: exit}, nil
		}))
	}
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"other.build": "x\n"})
	p, err := New(Config{Home: t.TempDir(), HelperDir: t.TempDir(), InProcess: []InProcessPack{{Descriptor: host.d, New: func() InProcessHost { return host }}}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	for _, c := range []struct {
		path          string
		exit          int
		limited       int64
		notes, issues int
	}{{"/ok", 0, 0, 0, 0}, {"/limited", 1, 1, 0, 1}, {"/limited", 0, 0, 1, 0}} {
		path, exit = c.path, c.exit
		r, err := p.ProjectImport(context.Background(), protocol.ImportParams{Dir: dir, Out: filepath.Join(t.TempDir(), "jk.toml")})
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Network) != 1 || r.Network[0].Host != hostOf(t, srv.URL) || r.Network[0].RateLimited != c.limited {
			t.Errorf("%+v: network %+v", c, r.Network)
		}
		if len(r.Notes) != c.notes || len(r.Issues) != c.issues || !strings.Contains(strings.Join(append(r.Notes, r.Issues...), ""), strings.Repeat("is rate-limiting this network", c.notes+c.issues)) {
			t.Errorf("%+v: notes %q, issues %q", c, r.Notes, r.Issues)
		}
	}
}
