package pack

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/action/httpcache"
	"jumpkick.build/jk/internal/action/httpcache/cachetest"
	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/protocol"
)

// withRemote gives the workspace's cache a remote tier at url (its runs upload when write, as a
// job that may upload does: action.Uploading; the toy namespace known), as the daemon's remote
// settings would.
func withRemote(url string, write bool) wsOpt {
	return func(w *ws, cfg *Config) {
		b, err := httpcache.New(httpcache.Config{URL: url, Write: write, Version: "test"})
		if err != nil {
			w.t.Fatal(err)
		}
		store, err := cas.Open(filepath.Join(w.root, ".cache", "cas"))
		if err != nil {
			w.t.Fatal(err)
		}
		c, err := action.New(filepath.Join(w.root, ".cache", "actions"), store, action.WithRemote(b),
			action.WithUploads(action.Namespaces{"toy": true}), action.WithLogger(func(f string, a ...any) { w.t.Logf("cache: "+f, a...) }))
		if err != nil {
			w.t.Fatal(err)
		}
		w.cache, cfg.Cache, w.uploads = c, c, write
	}
}

// remoteHome is a home of its own (cache, workspace at its own path) on the shared service, whose
// toy runs report reading TOY_READ, lib/data/golden.txt and its directory's listing.
func remoteHome(t *testing.T, srv *cachetest.Server, write bool, golden string) (*ws, *Plan) {
	t.Helper()
	w := newWS(t, []string{"toy"}, withRemote(srv.URL, write))
	lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "pub fn a\n", "data/golden.txt": golden})
	data := filepath.Join(w.root, "ws", "lib", "data")
	w.extra = append(w.extra, "JK_TOY_READS=env:TOY_READ,file:"+filepath.Join(data, "golden.txt")+",dir:"+data)
	return w, w.plan(lib)
}

func flushUploads(t *testing.T, c *action.Cache) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), hungAfter)
	defer cancel()
	if err := c.FlushUploads(ctx); err != nil {
		t.Fatal(err)
	}
}

// TestReadKeyedResultsShareThroughTheRemote: a result kept under the key its reads give reaches
// another machine. Home A runs, keeps its read set and result, and uploads both (the read set as
// a slot record of the stable key); home B, its workspace elsewhere and its cache empty, fetches
// the read set, values it with its own environment and files, and replays A's result when they
// match; it runs when one read differs (the variable, the file's content). The service holds no
// value of the variable, no path of either machine, and B asks for the read sets in the stable
// key's own lookup.
func TestReadKeyedResultsShareThroughTheRemote(t *testing.T) {
	srv := cachetest.New()
	defer srv.Close()
	srv.Seed, srv.SeedID = []byte(strings.Repeat("team seed ", 4)), "s1"
	const step = "lib:toy:compile"
	a, pa := remoteHome(t, srv, true, "one\n")
	if r := a.runWith(pa, map[string]string{"TOY_READ": "s3cr3t-ish"}); !r.Success || statuses(r)[step] != "succeeded" {
		t.Fatalf("home A: %v", statuses(r))
	}
	flushUploads(t, a.cache)
	sets := 0
	for _, k := range srv.RecordKeys() {
		text := srv.Record(k)
		if strings.Contains(text, "s3cr3t-ish") || strings.Contains(text, a.root) || strings.Contains(text, action.EnvDigest("s3cr3t-ish")) {
			t.Fatalf("the service holds a value or a path of home A:\n%s", text)
		}
		if strings.Contains(text, "WRITES read-set") {
			sets++
			if !strings.Contains(text, "TOY_READ") || !strings.Contains(text, "lib/data/golden.txt") {
				t.Errorf("the read set lacks a name:\n%s", text)
			}
		}
	}
	if sets != 1 || srv.Records() < 2 {
		t.Fatalf("the service holds %d records, %d read sets; want the result and one read set", srv.Records(), sets)
	}

	b, pb := remoteHome(t, srv, false, "one\n")
	lookups := srv.Count("records/lookup")
	r := b.runWith(pb, map[string]string{"TOY_READ": "s3cr3t-ish"})
	if !r.Success || statuses(r)[step] != "cache-hit" {
		t.Fatalf("home B, same reads: %v, want a replay of A's result", statuses(r))
	}
	// The stable key's lookup (with its slots), then the candidate keys': two lookups.
	if n := srv.Count("records/lookup") - lookups; n > 2 {
		t.Errorf("home B asked the service %d times for one action", n)
	}
	if got := b.out("lib", "out/all.txt"); got != "pub fn a\n" {
		t.Errorf("home B's restored output %q", got)
	}
	if r := b.runWith(pb, map[string]string{"TOY_READ": "s3cr3t-ish"}); statuses(r)[step] != "cache-hit" {
		t.Errorf("home B again: %v", statuses(r))
	}
	if r := b.runWith(pb, map[string]string{"TOY_READ": "other"}); !r.Success || statuses(r)[step] != "succeeded" {
		t.Errorf("home B, another value of the variable read: %v, want a run", statuses(r))
	}

	c, pc := remoteHome(t, srv, false, "two\n")
	if r := c.runWith(pc, map[string]string{"TOY_READ": "s3cr3t-ish"}); !r.Success || statuses(r)[step] != "succeeded" {
		t.Errorf("home C, another content of the file read: %v, want a run", statuses(r))
	}
}

// TestTamperedRemoteReadSetsAndResultsAreRefused: what a home takes from the service is checked:
// a read set altered to name a path outside the workspace or a credential's variable is refused
// (the home would otherwise key a lookup on them), one altered to leave a name out leads to a key
// nobody stored under, and a result whose blob no longer matches its digest is not restored. Each
// home runs the action instead.
func TestTamperedRemoteReadSetsAndResultsAreRefused(t *testing.T) {
	srv := cachetest.New()
	defer srv.Close()
	srv.Seed, srv.SeedID = []byte(strings.Repeat("team seed ", 4)), "s1"
	const step = "lib:toy:compile"
	env := map[string]string{"TOY_READ": "a", "API_TOKEN": "t0ken"}
	a, pa := remoteHome(t, srv, true, "one\n")
	if r := a.runWith(pa, env); !r.Success {
		t.Fatalf("home A: %v", statuses(r))
	}
	flushUploads(t, a.cache)
	slot := ""
	for _, k := range srv.RecordKeys() {
		if strings.Contains(srv.Record(k), "WRITES read-set") {
			slot = k
		}
	}
	if slot == "" {
		t.Fatal("no read set was shared")
	}
	original := srv.Record(slot)
	for _, tc := range []struct{ what, from, to string }{
		{"a path outside the workspace", `"lib/data/golden.txt"`, `"../../../etc/hostname"`},
		{"an absolute path", `"lib/data/golden.txt"`, `"/etc/hostname"`},
		{"a credential's variable", `"TOY_READ"`, `"API_TOKEN"`},
		{"a name left out", `"env":["TOY_READ"],`, ``},
	} {
		tampered := strings.Replace(original, tc.from, tc.to, 1)
		if tampered == original {
			t.Fatalf("%s: nothing replaced in\n%s", tc.what, original)
		}
		srv.SetRecord(slot, tampered)
		h, ph := remoteHome(t, srv, false, "one\n")
		if r := h.runWith(ph, env); !r.Success || statuses(r)[step] != "succeeded" {
			t.Errorf("%s: %v, want a run", tc.what, statuses(r))
		}
	}
	srv.SetRecord(slot, original)
	for _, hash := range srv.BlobHashes() {
		srv.SetBlob(hash, []byte("not what the record names\n"))
	}
	h, ph := remoteHome(t, srv, false, "one\n")
	if r := h.runWith(ph, env); !r.Success || statuses(r)[step] != "succeeded" {
		t.Errorf("a result whose blobs were altered: %v, want a run", statuses(r))
	}
	if got := h.out("lib", "out/all.txt"); got != "pub fn a\n" {
		t.Errorf("the output after the refused result: %q", got)
	}
}

// A run that reads a credential's variable, a file outside the workspace, or (with no key seed)
// any variable set in its job keeps its result on this machine: neither the read set nor the
// result is uploaded. Under a seed, a credential's variable still stays.
func TestReadsOfSecretsOrOutsideStayHome(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, reads := range []string{"env:DB_PASSWORD", "file:" + outside, "env:TOY_READ"} {
		srv := cachetest.New()
		if reads != "env:TOY_READ" {
			srv.Seed, srv.SeedID = []byte(strings.Repeat("team seed ", 4)), "s1"
		}
		w := newWS(t, []string{"toy"}, withRemote(srv.URL, true))
		lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "pub fn a\n"})
		w.extra = append(w.extra, "JK_TOY_READS="+reads)
		if r := w.runWith(w.plan(lib), map[string]string{"DB_PASSWORD": "pw", "TOY_READ": "a"}); !r.Success {
			t.Fatalf("%s: %v", reads, statuses(r))
		}
		flushUploads(t, w.cache)
		for _, k := range srv.RecordKeys() {
			if text := srv.Record(k); strings.Contains(text, "READS ") || strings.Contains(text, "read-set") {
				t.Errorf("%s: uploaded\n%s", reads, text)
			}
		}
		srv.Close()
	}
}

// Key material and an env input that hold one of the job's secrets enter the record as a digest,
// and the result stays on this machine, seed or none: neither the record nor its key's lookup
// reaches the service. The same run without the secret declared is shared, value and all.
func TestAKeyThatHoldsASecretStaysHome(t *testing.T) {
	const secret = "fake-value-91"
	for _, declared := range []bool{true, false} {
		srv := cachetest.New()
		srv.Seed, srv.SeedID = []byte(strings.Repeat("team seed ", 4)), "s1"
		w := newWS(t, []string{"toy"}, withRemote(srv.URL, true))
		lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "pub fn a\n"})
		p := w.plan(lib)
		text := "API_TOKEN=" + secret + "\n"
		for _, pa := range p.Actions {
			pa.Key.Material = append(pa.Key.Material, protocol.KeyItem{Name: "env", Value: &text})
		}
		ctx := action.Uploading(context.Background(), w.uploads)
		held := secrets.New()
		if declared {
			held.Add([]string{secret}, nil)
		}
		for _, want := range []string{"succeeded", "cache-hit"} {
			r, err := w.m.Run(ctx, w.s, "job", p, RunOptions{Sink: w, Secrets: held}, nil, sched.KeepGoing)
			if err != nil || !r.Success || statuses(r)["lib:toy:compile"] != want {
				t.Fatalf("declared %v: %v %v, want %s", declared, err, statuses(r), want)
			}
		}
		flushUploads(t, w.cache)
		if declared && (srv.Records() != 0 || srv.Count("records/lookup") != 0) {
			t.Errorf("the service holds %d records and answered %d lookups, want none", srv.Records(), srv.Count("records/lookup"))
		}
		if !declared && srv.Records() == 0 {
			t.Error("nothing was shared without a secret: the test shows nothing")
		}
		inRecord := false
		_ = filepath.WalkDir(filepath.Join(w.root, ".cache", "actions"), func(f string, d os.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				b, _ := os.ReadFile(f)
				inRecord = inRecord || strings.Contains(string(b), secret)
			}
			return nil
		})
		if inRecord == declared {
			t.Errorf("declared %v: a local record holds the value: %v", declared, inRecord)
		}
		srv.Close()
	}
}

// With no key seed a read set whose variables are all unset in the job holds no value: it and its
// result are shared, and a second home with the variable unset replays it.
func TestUnsetReadsShareWithoutASeed(t *testing.T) {
	srv := cachetest.New()
	defer srv.Close()
	a, pa := remoteHome(t, srv, true, "one\n")
	if r := a.runWith(pa, map[string]string{}); !r.Success {
		t.Fatalf("home A: %v", statuses(r))
	}
	flushUploads(t, a.cache)
	b, pb := remoteHome(t, srv, false, "one\n")
	if r := b.runWith(pb, map[string]string{}); statuses(r)["lib:toy:compile"] != "cache-hit" {
		t.Errorf("home B, the variable unset too: %v", statuses(r))
	}
}
