package pack

import (
	"bytes"
	"context"
	"encoding/gob"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/filesum"
	"jumpkick.build/jk/internal/fstamp"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/internal/trust"
	"jumpkick.build/jk/protocol"
)

// keptWS is planCacheWS with the plan cache and the digest memo kept under a home of its own.
func keptWS(t *testing.T, decl string, opts ...wsOpt) (*ws, string) {
	t.Helper()
	home := t.TempDir()
	return planCacheWS(t, decl, append([]wsOpt{withConfig(func(c *Config) {
		c.PlanCacheDir = filepath.Join(home, "cache", "plan")
		c.DigestDir = filepath.Join(home, "cache", "digests")
	})}, opts...)...)
}

// restart is a daemon's stop and the next one's start: the manager is shut down (its host with
// it, what changed written) and another is made from the same configuration, the toy pack
// registered from the descriptor on disk as it is. meanwhile runs while no daemon runs.
func (w *ws) restart(meanwhile ...func()) {
	w.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), hungAfter)
	defer cancel()
	if err := w.m.Shutdown(ctx); err != nil {
		w.t.Fatal(err)
	}
	for _, f := range meanwhile {
		f()
	}
	w.m = New(w.cfg)
	desc, err := ReadDescriptor(filepath.Join(w.root, "packs", "toy", DescriptorFile))
	if err != nil {
		w.t.Fatal(err)
	}
	if err := w.m.Register(desc); err != nil {
		w.t.Fatal(err)
	}
}

// The manager a restart made is the one shut down when the test ends, its host with it: the
// first's was, and the second's kept running from the test's directories, which Windows then
// could not remove.
func TestRestartedManagerIsShutDownAtTheEnd(t *testing.T) {
	var w *ws
	t.Run("restart", func(t *testing.T) {
		w, _ = keptWS(t, "")
		w.plan(w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "pub fn a\n"}))
		w.restart()
	})
	w.m.mu.Lock()
	closed := w.m.closed
	w.m.mu.Unlock()
	if !closed {
		t.Fatal("the restarted manager was left running when its test ended")
	}
}

func (w *ws) planFile() string {
	return filepath.Join(w.cfg.PlanCacheDir, keepName(w.m.cfg.JkdVersion, w.cfg.WorkspaceRoot, w.m.cfg.OutputRoot))
}

const keptDecl = `{"files":[{"path":"jk.toml"},{"path":"jk-lock.toml","base":"workspace"}]}`

// An answer kept by one daemon is answered by the next without its pack's host (the descriptor
// the host last gave is kept too: the new daemon does not start the host to learn it), unless an
// input moved while no daemon ran, the pack's identity changed, or the file is another
// workspace's, damaged, cut short or of another kind: then it is ignored, the plan asks the host
// without an error, and the file is written again whole.
func TestPlanCacheKeptAcrossDaemons(t *testing.T) {
	defer filesum.SetRacyWindow(0)()
	cases := []struct {
		name string
		// between runs while no daemon runs; reused is whether the next plan comes from the file
		between func(t *testing.T, w *ws)
		reused  bool
	}{
		{"nothing moved", func(*testing.T, *ws) {}, true},
		{"an input's content moved", func(t *testing.T, w *ws) {
			p := filepath.Join(w.cfg.WorkspaceRoot, "lib", "jk.toml")
			fi, _ := os.Stat(p)
			w.write("lib", "jk.toml", "[tox]\n") // the same size, the old modification time
			if err := os.Chtimes(p, fi.ModTime(), fi.ModTime()); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"an input appeared", func(t *testing.T, w *ws) {
			if err := os.WriteFile(filepath.Join(w.cfg.WorkspaceRoot, "jk-lock.toml"), []byte("x\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"the pack's files changed", func(t *testing.T, w *ws) {
			if err := os.WriteFile(filepath.Join(w.root, "packs", "toy", "extra.jar"), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"another workspace's file", func(t *testing.T, w *ws) {
			// Another workspace's entries under this one's name (a copied home): its header names
			// the other root.
			rewriteHeader(t, w.planFile(), func(h *keepHeader) { h.Root += "-other" })
		}, false},
		{"another build of jkd", func(t *testing.T, w *ws) {
			rewriteHeader(t, w.planFile(), func(h *keepHeader) { h.Build = "another" })
		}, false},
		{"another environment", func(t *testing.T, w *ws) {
			rewriteHeader(t, w.planFile(), func(h *keepHeader) { h.Env = "another" })
		}, false},
		{"damaged", func(t *testing.T, w *ws) {
			b, _ := os.ReadFile(w.planFile())
			b[len(b)/2] ^= 0xff
			if err := os.WriteFile(w.planFile(), b, 0o600); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"cut short", func(t *testing.T, w *ws) {
			b, _ := os.ReadFile(w.planFile())
			if err := os.WriteFile(w.planFile(), b[:len(b)/2], 0o600); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"another kind of file", func(t *testing.T, w *ws) {
			if err := os.WriteFile(w.planFile(), []byte(`{"not":"a plan cache"}`), 0o600); err != nil {
				t.Fatal(err)
			}
		}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w, calls := keptWS(t, keptDecl)
			lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "pub fn a\n", "jk.toml": "[toy]\n"})
			if p := w.plan(lib); p.Asked == 0 {
				t.Fatalf("first plan asked nothing")
			}
			if r := w.run(context.Background(), w.plan(lib)); !r.Success {
				t.Fatalf("run: %+v", r.Nodes)
			}
			w.executed()
			w.restart(func() {
				if _, err := os.Stat(w.planFile()); err != nil {
					t.Fatalf("the shutdown kept no file: %v", err)
				}
				c.between(t, w)
			})
			hostCalls(t, calls)
			p, err := w.m.Plan(context.Background(), PlanRequest{Verb: "build", Members: []Member{lib}})
			if err != nil {
				t.Fatalf("the plan after the restart failed: %v", err)
			}
			st := w.m.PlanCacheStats()
			starts := w.m.Status()[0].Starts
			if c.reused {
				if p.Asked != 0 || p.Reused == 0 || st.Loaded == 0 {
					t.Fatalf("plan asked %d reused %d, %d entries loaded; want every answer from the file", p.Asked, p.Reused, st.Loaded)
				}
				if got := hostCalls(t, calls); len(got) != 0 || starts != 0 {
					t.Fatalf("the new daemon asked the host %v (started %d times)", got, starts)
				}
				if r := w.run(context.Background(), p); !r.Success {
					t.Fatalf("run: %+v", r.Nodes)
				}
				if got := w.executed(); len(got) != 0 {
					t.Fatalf("a no-op on the new daemon ran %v", got)
				}
				return
			}
			if p.Asked == 0 {
				t.Fatalf("plan reused %d answers and asked none after %s", p.Reused, c.name)
			}
			// What the plan asked is written whole again, and read by the daemon after.
			w.restart()
			if p := w.plan(lib); p.Asked != 0 || w.m.PlanCacheStats().Loaded == 0 {
				t.Fatalf("after %s and a plan, the next daemon asked %d (loaded %d)", c.name, p.Asked, w.m.PlanCacheStats().Loaded)
			}
		})
	}
}

// rewriteHeader rewrites the header of the plan cache file at path through edit.
func rewriteHeader(t *testing.T, path string, edit func(*keepHeader)) {
	t.Helper()
	var descs []keptDesc
	var entries []keptEntry
	h := readHeader(t, path)
	if ok, _ := readPlans(path, h, func(d keptDesc) { descs = append(descs, d) }, func(keptHome) {}, func(e keptEntry) { entries = append(entries, e) }); !ok {
		t.Fatal("the kept file does not read")
	}
	edit(&h)
	if err := writePlans(path, h, descs, nil, len(entries), func(i int) keptEntry { return entries[i] }); err != nil {
		t.Fatal(err)
	}
}

// readHeader is the header of the kept file at path.
func readHeader(t *testing.T, path string) keepHeader {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var h keepHeader
	if gob.NewDecoder(bytes.NewReader(b[len(planKeepMagic):])).Decode(&h) != nil {
		t.Fatal("the kept file's header does not read")
	}
	return h
}

// An answer that holds a secret of the request's environment is reused in memory and never
// written: the next daemon asks the host for it, the other answers come from the file.
func TestPlanCacheKeepsNoSecret(t *testing.T) {
	const value = "s3cret-value-123"
	t.Run("a credential of the environment", func(t *testing.T) {
		planKeepsNoSecret(t, context.Background(), "API_TOKEN", value)
	})
	// What a credential-named setting takes from a variable of any name.
	t.Run("a value the job declares", func(t *testing.T) {
		planKeepsNoSecret(t, WithSecrets(context.Background(), secrets.New(value)), "CI_VALUE", value)
	})
}

func planKeepsNoSecret(t *testing.T, ctx context.Context, name, value string) {
	t.Helper()
	defer filesum.SetRacyWindow(0)()
	w, calls := keptWS(t, keptDecl, withEnv("JK_TOY_PLANENV="+name))
	lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "pub fn a\n", "jk.toml": "[toy]\n"})
	req := PlanRequest{Verb: "build", Members: []Member{lib}, Env: map[string]string{name: value}}
	plan := func() *Plan {
		p, err := w.m.Plan(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	plan()
	if p := plan(); p.Asked != 0 {
		t.Fatalf("in memory the answer is reused: asked %d", p.Asked)
	}
	w.restart()
	b, err := os.ReadFile(w.planFile())
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte(value)) {
		t.Fatal("the plan cache's file holds the secret")
	}
	hostCalls(t, calls)
	if p := plan(); p.Asked == 0 || p.Reused == 0 {
		t.Fatalf("after the restart: asked %d reused %d; want the plan asked again, the member read reused", p.Asked, p.Reused)
	}
	if got := hostCalls(t, calls); !strings.Contains(strings.Join(got, " "), "plan/actions") {
		t.Fatalf("host calls %v, want plan/actions", got)
	}
}

func TestSecretIn(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("DB_URL=postgres://x:y@h/db\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name   string
		env    map[string]string
		answer string
		want   bool
	}{
		{"no env", nil, `{"a":"s3cret-value"}`, false},
		{"a credential's value in the answer", map[string]string{"API_TOKEN": "s3cret-value"}, `{"label":"compile s3cret-value"}`, true},
		{"a credential's value not in the answer", map[string]string{"API_TOKEN": "s3cret-value"}, `{"label":"compile"}`, false},
		{"jk's own secret", map[string]string{"JK_REPO_CORP_PASSWORD": "hunter22"}, `{"x":"hunter22"}`, true},
		{"a plain variable", map[string]string{"MODE": "release-build"}, `{"x":"release-build"}`, false},
		{"declared by .env", map[string]string{"DB_URL": "postgres://u:p@db/x"}, `{"x":"postgres://u:p@db/x"}`, true},
		{"too short to count", map[string]string{"API_KEY": "abc"}, `{"x":"abc"}`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			params := protocol.PlanParams{Env: c.env}
			if got := secretIn(params, []byte(c.answer), []string{dir}); got != c.want {
				t.Fatalf("secretIn = %v, want %v", got, c.want)
			}
		})
	}
}

// A stamp set read back from the file is the one written, with each device's racy window as it
// was then.
func TestKeptStampsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "a")
	if err := os.WriteFile(f, []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	list := filepath.Join(dir, trust.PluginsFileName) // a trust list others may write, on Unix
	if err := os.WriteFile(list, []byte("plugins = []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(list, 0o666); err != nil {
		t.Fatal(err)
	}
	s := newStampSet(time.Now(), "")
	s.window = -1
	if !s.addFile(list) || (runtime.GOOS != "windows" && s.files[list].untrusted == "") {
		t.Fatalf("the trust list others may write: %+v", s.files[list])
	}
	if !s.addFile(f) || !s.addTree(dir) || !s.addFile(filepath.Join(dir, "absent")) {
		t.Fatal("not stamped")
	}
	ks := keptStampsOf(s)
	path := filepath.Join(t.TempDir(), "kept")
	if err := writePlans(path, keepHeader{}, nil, nil, 1, func(int) keptEntry { return keptEntry{Key: "k", Stamps: ks} }); err != nil {
		t.Fatal(err)
	}
	var back keptStamps
	if ok, _ := readPlans(path, keepHeader{}, func(keptDesc) {}, func(keptHome) {}, func(e keptEntry) { back = *e.Stamps }); !ok {
		t.Fatal("does not read back")
	}
	got := back.set()
	// Just written: inside any device's window, and so it stays once read back (the file was
	// stamped too close to its write to vouch for it, and is read again by content).
	if !got.racy() || !s.racy() {
		t.Fatalf("racy: written %v, read back %v; want both", s.racy(), got.racy())
	}
	if !got.taken.Equal(s.taken) || len(got.files) != len(s.files) || len(got.dirs) != len(s.dirs) {
		t.Fatalf("read back %+v, wrote %+v", got, s)
	}
	for p, fs := range s.files {
		if got.files[p] != fs {
			t.Fatalf("file %s: %+v, want %+v", p, got.files[p], fs)
		}
	}
	st, _, _ := fstamp.Stat(f)
	if got.win(st) != fstamp.WindowFor(st) {
		t.Fatalf("the window read back is %v, want the device's %v", got.win(st), fstamp.WindowFor(st))
	}
	if ok, _ := got.check(); !ok {
		t.Fatal("a set read back does not hold over unmoved files")
	}
}

// forgetDigestMemo is a daemon's start: nothing remembered, no digest file read.
func forgetDigestMemo() {
	filesum.Reset()
	digestKeep.mu.Lock()
	digestKeep.shards = nil
	digestKeep.mu.Unlock()
	digestKeep.on.Store(false)
	digestKeep.dirty.Store(false)
}

// The digest memo outlives the daemon: a digest remembered by one is answered by the next by
// stat, unless the file's stamp moved (then it is read again), and a damaged file is ignored.
func TestDigestMemoKeptAcrossDaemons(t *testing.T) {
	defer filesum.SetRacyWindow(0)()
	cases := []struct {
		name    string
		between func(t *testing.T, w *ws, file string)
		kept    bool // the next daemon holds the digest it had (stale or not)
		byStat  bool // and answers it by stat alone
		racy    bool // hashed inside the file's racy window, so not remembered then
		settled bool // and queued to be settled, its window passed by the shutdown
	}{
		{"nothing moved", func(*testing.T, *ws, string) {}, true, true, false, false},
		{"the file's content moved, size and time kept", func(t *testing.T, _ *ws, file string) {
			fi, _ := os.Stat(file)
			if err := os.WriteFile(file, []byte("pub fn b\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(file, fi.ModTime(), fi.ModTime()); err != nil {
				t.Fatal(err)
			}
		}, true, false, false, false},
		{"the digest file is damaged", func(t *testing.T, w *ws, _ string) {
			p := filepath.Join(w.cfg.DigestDir, keepName(w.m.cfg.JkdVersion, w.cfg.WorkspaceRoot, w.m.cfg.OutputRoot))
			b, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			b[len(b)-1] ^= 0xff
			if err := os.WriteFile(p, b, 0o600); err != nil {
				t.Fatal(err)
			}
		}, false, false, false, false},
		// Still inside its window at the shutdown: nothing vouches for the digest, the next daemon
		// reads the file.
		{"hashed inside its racy window", func(*testing.T, *ws, string) {}, false, false, true, false},
		// An output hashed as it was written, the daemon stopped before the settle pass's timer:
		// the shutdown settles it, so the next daemon answers it by stat.
		{"hashed inside its racy window, settled at the shutdown", func(*testing.T, *ws, string) {}, true, true, true, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			forgetDigestMemo()
			t.Cleanup(forgetDigestMemo)
			w, _ := keptWS(t, "")
			lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "pub fn a\n"})
			file := filepath.Join(lib.Dir, "src", "a.txt")
			w.plan(lib) // reads the digest files (none yet)
			fi, _ := os.Stat(file)
			restore := func() {}
			if c.racy {
				restore = filesum.SetRacyWindow(time.Hour) // the settle pass's timer: an hour away
			}
			defer func() { restore() }()
			want, err := filesum.Sum(file, fi)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := filesum.Load(file); ok == c.racy {
				t.Fatalf("remembered: %v (racy %v)", ok, c.racy)
			}
			if c.settled {
				restore() // the window has passed by the shutdown
				restore = func() {}
			}
			w.restart(func() { // the shutdown writes the digest files
				forgetDigestMemo()
				c.between(t, w, file)
			})
			restore()
			restore = func() {}
			w.plan(lib)
			v, ok := filesum.Load(file)
			if ok != c.kept {
				t.Fatalf("remembered after the restart: %v, want %v", ok, c.kept)
			}
			if ok && v.Digest != want {
				t.Fatalf("kept digest %s, want %s", v.Digest, want)
			}
			body, _ := os.ReadFile(file)
			fi, _ = os.Stat(file)
			if c.byStat && runtime.GOOS != "windows" && os.Getuid() != 0 {
				// Unreadable now: only an answer by stat can give its digest.
				if err := os.Chmod(file, 0); err != nil {
					t.Fatal(err)
				}
				defer os.Chmod(file, 0o644)
			}
			got, err := filesum.Sum(file, fi)
			if err != nil {
				t.Fatalf("the digest was read again: %v", err)
			}
			if real := cas.Sum(body).String(); got != real {
				t.Fatalf("digest %s, the file's content is %s", got, real)
			}
		})
	}
}

// A kept file is read only whole: one cut short, damaged anywhere, of another kind or under
// another header gives nothing, and says a file was there.
func TestKeptFileReadOnlyWhole(t *testing.T) {
	h := keepHeader{Build: "b", Version: "v", Root: "/w"}
	entry := func(i int) keptEntry {
		return keptEntry{Key: fmt.Sprint("k", i), Result: []byte(`{"a":1}`), Used: int64(i)}
	}
	cases := []struct {
		name    string
		damage  func(b []byte) []byte
		want    keepHeader
		ok      bool
		present bool
	}{
		{"whole", func(b []byte) []byte { return b }, h, true, true},
		{"no file", nil, h, false, false},
		{"empty", func([]byte) []byte { return nil }, h, false, true},
		{"cut short by a byte", func(b []byte) []byte { return b[:len(b)-1] }, h, false, true},
		{"cut short to its magic", func(b []byte) []byte { return b[:len(planKeepMagic)] }, h, false, true},
		{"a byte of the body flipped", func(b []byte) []byte { b[len(planKeepMagic)+10] ^= 1; return b }, h, false, true},
		{"a byte of the sum flipped", func(b []byte) []byte { b[len(b)-1] ^= 1; return b }, h, false, true},
		{"another kind", func(b []byte) []byte { copy(b, "jk digest memo\n"); return b }, h, false, true},
		{"another header", func(b []byte) []byte { return b }, keepHeader{Build: "other"}, false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "kept")
			if c.damage != nil {
				if err := writePlans(path, h, []keptDesc{{Pack: "toy", Key: "d"}}, nil, 3, entry); err != nil {
					t.Fatal(err)
				}
				b, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, c.damage(b), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			var descs []keptDesc
			var got []keptEntry
			ok, present := readPlans(path, c.want, func(d keptDesc) { descs = append(descs, d) }, func(keptHome) {}, func(e keptEntry) { got = append(got, e) })
			if ok != c.ok || present != c.present {
				t.Fatalf("ok %v present %v, want %v %v", ok, present, c.ok, c.present)
			}
			if !c.ok && (len(descs) > 0 || len(got) > 0) {
				t.Fatalf("a file not read whole gave %d descriptors and %d entries", len(descs), len(got))
			}
			if c.ok && (len(descs) != 1 || len(got) != 3 || got[2].Key != "k2" || got[2].Used != 2) {
				t.Fatalf("read back %+v %+v", descs, got)
			}
		})
	}
}

// The plan cache's write behind streams its entries to the file: it allocates a fraction of what
// it writes, where encoding the file whole in memory and then writing it took three times its
// size, garbage the daemon's heap carried at the peak of the build the write ran under.
func TestPlanCacheWriteStreams(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plans")
	pm := newPlanMemo()
	pm.keep = &memoKeep{path: path, live: func() []keptDesc { return nil }, after: time.AfterFunc, delay: time.Hour, loaded: true, dirty: true}
	result := bytes.Repeat([]byte("x"), 64<<10)
	for i := range 256 {
		pm.entries[fmt.Sprint("key", i)] = &memoEntry{result: result, used: time.Unix(int64(i), 0)}
	}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	if err := pm.flush(); err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&after)
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Size() < 256*64<<10 {
		t.Fatalf("the file holds %d bytes, want every entry's", fi.Size())
	}
	if alloc := after.TotalAlloc - before.TotalAlloc; alloc > uint64(fi.Size())/4 {
		t.Fatalf("writing a %d KiB file allocated %d KiB, want under a quarter of it", fi.Size()>>10, alloc>>10)
	}
	n := 0
	if ok, _ := readPlans(path, keepHeader{}, func(keptDesc) {}, func(keptHome) {}, func(e keptEntry) {
		if bytes.Equal(e.Result, result) {
			n++
		}
	}); !ok || n != 256 {
		t.Fatalf("read back %d entries (ok %v), want 256", n, ok)
	}
}

// The digest memo's files are written and read a chunk at a time: every digest of a memo that
// spans many chunks comes back, each under the workspace that holds its path, the rest shared.
func TestDigestFileChunks(t *testing.T) {
	forgetDigestMemo()
	t.Cleanup(forgetDigestMemo)
	dir := t.TempDir()
	h := keepHeader{Build: "b", Root: filepath.Join(dir, "w"), Out: filepath.Join(dir, "out")}
	shared := keepHeader{Build: "b"}
	ws, sh := filepath.Join(dir, "ws"), filepath.Join(dir, "shared")
	cases := []struct {
		root string
		n    int
	}{{h.Root, keepChunk*2 + 7}, {h.Out, keepChunk}, {filepath.Join(dir, "elsewhere"), 3}}
	for _, c := range cases {
		for i := range c.n {
			p := filepath.Join(c.root, fmt.Sprint(i))
			filesum.Add(p, filesum.Entry{Stamp: fstamp.Stamp{Size: int64(i)}, Digest: "d" + p})
		}
	}
	for _, s := range []*digestShard{shardFor(ws, h), shardFor(sh, shared)} {
		s.loaded.Store(true)
	}
	digestKeep.dirty.Store(true)
	if err := flushDigests(); err != nil {
		t.Fatal(err)
	}
	forgetDigestMemo()
	for _, s := range []*digestShard{shardFor(ws, h), shardFor(sh, shared)} {
		s.load()
	}
	for _, c := range cases {
		for i := range c.n {
			p := filepath.Join(c.root, fmt.Sprint(i))
			v, ok := filesum.Load(p)
			if !ok || v.Digest != "d"+p || v.Stamp.Size != int64(i) {
				t.Fatalf("%s: read back %v %v", p, v, ok)
			}
		}
	}
	if got, want := filesum.Held(), int64(keepChunk*3+10); got != want {
		t.Fatalf("remembered %d, want %d", got, want)
	}
}

// Two jk versions sharing a home keep a plan cache and digest files each: no name is shared
// between versions, nor between a workspace's file and the shared one.
func TestKeepNamePerVersion(t *testing.T) {
	for _, c := range []struct {
		name string
		a, b [3]string
	}{
		{"another version, one workspace", [3]string{"0.74.0", "/w", "/o"}, [3]string{"0.75.0", "/w", "/o"}},
		{"another version, shared", [3]string{"0.74.0", "", ""}, [3]string{"0.75.0", "", ""}},
		{"one version, another workspace", [3]string{"0.74.0", "/w", "/o"}, [3]string{"0.74.0", "/v", "/o"}},
		{"one version, workspace and shared", [3]string{"0.74.0", "/w", "/o"}, [3]string{"0.74.0", "", ""}},
	} {
		if keepName(c.a[0], c.a[1], c.a[2]) == keepName(c.b[0], c.b[1], c.b[2]) {
			t.Errorf("%s: one name", c.name)
		}
	}
	if keepName("0.74.0", "/w", "/o") != keepName("0.74.0", "/w", "/o") {
		t.Error("a name moved between calls")
	}
}
