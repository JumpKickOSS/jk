package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"jumpkick.build/jk/internal/workspace"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/gopack/cacheprog"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/pack"
)

// The retention pass runs (review C10): it keeps every blob another user of the shared store
// still names, takes what is unused past its window and what nobody names, and honours its
// cadence.
func TestMaintainPrunesTheSharedStoreAndKeepsWhatIsLive(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	p, err := New(Config{Home: home, Packs: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	old := time.Now().Add(-40 * 24 * time.Hour)
	age := func(path string, at time.Time) {
		t.Helper()
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	put := func(body string) cas.Digest {
		t.Helper()
		info, err := p.store.PutBytes([]byte(body))
		if err != nil {
			t.Fatal(err)
		}
		age(p.store.Path(info.Digest), old)
		return info.Digest
	}

	// The go command's outputs: one entry in use, one unused for six days.
	srv, err := cacheprog.OpenWith(filepath.Join(home, "cache", "go"), p.store.Root())
	if err != nil {
		t.Fatal(err)
	}
	goPut := func(n int, body string) cas.Digest {
		sum := sha256.Sum256([]byte(body))
		aid := sha256.Sum256([]byte{byte(n)})
		if r := srv.Put(aid[:], sum[:], int64(len(body)), strings.NewReader(body)); r.Err != "" {
			t.Fatal(r.Err)
		}
		age(p.store.Path(cas.Digest(sum)), old)
		return cas.Digest(sum)
	}
	goLive, goStale := goPut(1, "go output in use"), goPut(2, "go output unused")
	staleEntry := sha256.Sum256([]byte{2})
	h := filepath.Join(home, "cache", "go", "index")
	_ = filepath.WalkDir(h, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && filepath.Base(path) == hex.EncodeToString(staleEntry[:]) {
			age(path, time.Now().Add(-6*24*time.Hour))
		}
		return nil
	})

	// Package files: one used lately, one unused for 40 days.
	pkg := func(body string, at time.Time) (cas.Digest, string) {
		d := put(body)
		hx := d.String()
		dir := filepath.Join(home, "cache", "packages", hx[:2], hx)
		if _, err := p.store.Materialize(d, filepath.Join(dir, "x.jar"), cas.MaterializeOptions{Mode: cas.CloneLinkOrCopy}); err != nil {
			t.Fatal(err)
		}
		age(dir, at)
		return d, dir
	}
	pkgLive, _ := pkg("a package in use", time.Now())
	pkgOld, oldDir := pkg("a package unused", old)
	loose := put("nobody names this")

	rep, err := p.Maintain(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Ran || rep.GoTrimmed != 1 || rep.Packages != 1 {
		t.Fatalf("report %+v", rep)
	}
	for name, d := range map[string]cas.Digest{"go output in use": goLive, "package in use": pkgLive} {
		if !p.store.Has(d) {
			t.Errorf("%s: its blob was swept", name)
		}
	}
	for name, d := range map[string]cas.Digest{"unused go output": goStale, "unused package": pkgOld, "loose blob": loose} {
		if p.store.Has(d) {
			t.Errorf("%s: its blob was kept", name)
		}
	}
	if _, err := os.Stat(oldDir); !os.IsNotExist(err) {
		t.Errorf("the unused package directory is still there: %v", err)
	}
	if rep, _ := p.Maintain(context.Background(), false); rep.Ran {
		t.Error("a second pass ran inside the cadence")
	}
	if rep, _ := p.Maintain(context.Background(), true); !rep.Ran {
		t.Error("a forced pass did not run")
	}
}

// TestCacheBudget: the larger budget is doing more, so only a real CI's own variable (ci.Hosted)
// takes it; CI set by hand (a coding agent's verification build) or JENKINS_URL keeps a laptop's.
func TestCacheBudget(t *testing.T) {
	for _, tc := range []struct {
		env  map[string]string
		want int64
	}{
		{nil, 4 << 30},
		{map[string]string{"CI": "true"}, 4 << 30},
		{map[string]string{"CONTINUOUS_INTEGRATION": "true"}, 4 << 30},
		{map[string]string{"JK_MAX_CACHE_SIZE_GB": "0.5", "CI": "1"}, 512 << 20},
		{map[string]string{"CI": "true", "GITHUB_ACTIONS": "true"}, 8 << 30},
		{map[string]string{"TF_BUILD": "True"}, 8 << 30},
		{map[string]string{"CI": "false"}, 4 << 30},
		{map[string]string{"JENKINS_URL": "http://ci/"}, 4 << 30},
		{map[string]string{"CI": "0", "GITLAB_CI": "true"}, 8 << 30},
		{map[string]string{"BUILD_NUMBER": "17"}, 4 << 30},
		{map[string]string{"JK_MAX_CACHE_SIZE_GB": "nonsense"}, 4 << 30},
	} {
		if got := CacheBudget(func(k string) string { return tc.env[k] }); got != tc.want {
			t.Errorf("%v: %d, want %d", tc.env, got, tc.want)
		}
	}
}

// The retention pass removes the output tree a repository without a jk.toml left under the home
// once the repository is gone, and keeps a live one's.
func TestMaintainRemovesOutputTreesOfGoneRepositories(t *testing.T) {
	home, top := t.TempDir(), t.TempDir()
	p, err := New(Config{Home: home, Packs: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	live, gone := filepath.Join(top, "live"), filepath.Join(top, "gone")
	for _, r := range []string{live, gone} {
		if err := os.MkdirAll(r, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(r, "go.mod"), []byte("module x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := workspace.NoteOutputDir(home, r); err != nil {
			t.Fatal(err)
		}
	}
	goneOut := workspace.OutputDir(home, gone)
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}
	rep, err := p.Maintain(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Outputs != 1 {
		t.Errorf("removed %d output trees, want 1", rep.Outputs)
	}
	if _, err := os.Stat(goneOut); !os.IsNotExist(err) {
		t.Errorf("the gone repository's tree is still there: %v", err)
	}
	if _, err := os.Stat(workspace.OutputDir(home, live)); err != nil {
		t.Errorf("the live repository's tree went: %v", err)
	}
}

// graphDirSource is a workspace of Go files at root, for the graph service in a retention test.
type graphDirSource struct{ root string }

func (s graphDirSource) Workspace(ctx context.Context, dir string) (graphsvc.Workspace, error) {
	return graphsvc.Workspace{Root: s.root, Members: []graphsvc.Member{{Dir: ".", Packs: []string{"go"}}}}, nil
}

// The retention pass keeps the fragments the graph service stored in the shared store while a
// workspace's table names them, however old (JK-FC1C5: one pass swept every one); the graph's
// own sweep takes them once no table does.
func TestMaintainKeepsTheGraphsFragments(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	p, err := New(Config{Home: home, Packs: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	root := filepath.Join(t.TempDir(), "ws")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"a.go", "b.go"} {
		if err := os.WriteFile(filepath.Join(root, f), []byte("package p\n\nfunc F"+strings.TrimSuffix(f, ".go")+"() {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	svc := graphsvc.New(graphsvc.Config{StateDir: home, Store: p.store, SweepEvery: -1}, graphDirSource{root})
	defer svc.Close()
	if _, err := svc.Graph(context.Background(), root); err != nil {
		t.Fatal(err)
	}
	var marked []cas.Digest
	if err := graphsvc.MarkedBlobs(context.Background(), home, func(d cas.Digest) { marked = append(marked, d) }); err != nil {
		t.Fatal(err)
	}
	if len(marked) == 0 {
		t.Fatal("the graph stored no fragment in the shared store")
	}
	old := time.Now().Add(-40 * 24 * time.Hour)
	_ = filepath.WalkDir(p.store.Root(), func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			_ = os.Chtimes(path, old, old)
		}
		return nil
	})
	if _, err := p.Maintain(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	for _, d := range marked {
		if !p.store.Has(d) {
			t.Errorf("fragment %s was swept by the retention pass", d)
		}
	}
}

// A graph report kept apart from its action is never heavy, however large: the action's next
// incremental run starts from it (JK-DCG89). An output of the same size in an action's record is.
func TestMaintainNeverTakesAGraphReportAsHeavy(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	p, err := New(Config{Home: home, Packs: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	ctx := context.Background()
	store := func(task, body string) *action.Record {
		t.Helper()
		info, err := p.store.PutBytes([]byte(body))
		if err != nil {
			t.Fatal(err)
		}
		k := action.Key(sha256.Sum256([]byte(task)))
		r, err := p.cache.StoreOutputs(ctx, action.Spec{Key: k, Task: task, Kind: "toy:compile"}, map[string]cas.Digest{"out": info.Digest}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	big := strings.Repeat("facts ", 1000)
	report := store(pack.ReportTask("lib:toy:compile", "graph"), big)
	image := store("lib:toy:image", big+"image")
	old := time.Now().Add(-13 * time.Hour)
	_ = filepath.WalkDir(filepath.Join(home, "cache"), func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			_ = os.Chtimes(path, old, old)
		}
		return nil
	})
	pol := cachePolicy(p.getenv)
	pol.Heavy.Bytes = 1024 // the 32 MiB rule, lowered
	if _, err := p.maintainWith(ctx, pol); err != nil {
		t.Fatal(err)
	}
	if r, _ := p.cache.Lookup(ctx, report.Key, action.Want{LocalOnly: true}); r == nil || !p.store.Has(report.Outputs["out"].Blob) {
		t.Error("the graph report went as heavy")
	}
	if r, _ := p.cache.Lookup(ctx, image.Key, action.Want{LocalOnly: true}); r != nil {
		t.Error("an action's output of the same size was not heavy")
	}
}

// A retention pass runs what OnRetention added first (the graph's expiry); a dry run does not.
func TestMaintainRunsWhatOnRetentionAdded(t *testing.T) {
	p, err := New(Config{Home: filepath.Join(t.TempDir(), "home"), Packs: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	n := 0
	p.OnRetention(func(context.Context) { n++ })
	if _, err := p.Maintain(context.Background(), true); err != nil || n != 1 {
		t.Fatalf("forced pass: %d runs, %v", n, err)
	}
	pol := cachePolicy(p.getenv)
	pol.DryRun = true
	if _, err := p.maintainWith(context.Background(), pol); err != nil || n != 1 {
		t.Errorf("dry run: %d runs, %v", n, err)
	}
}
