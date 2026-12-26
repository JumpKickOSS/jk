package pack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/action/httpcache"
	"jumpkick.build/jk/internal/action/httpcache/cachetest"
	"jumpkick.build/jk/internal/cas"
)

// lockTree writes dir's node_modules as the lock's version v installs it: 60 packages of 20 small
// files, package changed another text at each version.
func lockTree(t *testing.T, dir string, changed int, v string) {
	t.Helper()
	body := strings.Repeat("module.exports = 1\n", 400)
	for i := range 1200 {
		text := fmt.Sprintf("// %d\n%s", i, body[:200+i*37%7000])
		if i/20 == changed {
			text += "// " + v + "\n"
		}
		writeTestFile(t, filepath.Join(dir, "node_modules", fmt.Sprintf("p%03d", i/20), fmt.Sprintf("m%04d.js", i)), text, 0o644)
	}
	writeTestFile(t, filepath.Join(dir, "node_modules", ".package-lock.json"), v, 0o644)
	writeTestFile(t, filepath.Join(dir, "package-lock.json"), v, 0o644)
}

func (r *markedRig) record(pa *PlannedAction) *action.Record {
	r.t.Helper()
	rec, ok := r.cache.Restorable(context.Background(), mustKey(r.t, r, pa), action.Want{})
	if !ok {
		r.t.Fatal("no record")
	}
	return rec
}

// TestBundlesPrunedWithTheirRecords: a bundle lives as long as a record names it. When an old
// lock's record goes, the bundles only it named go with it and the ones a newer lock shares stay,
// so that lock's tree still comes back whole; when the last goes, nothing of either is left.
func TestBundlesPrunedWithTheirRecords(t *testing.T) {
	r := newMarkedRig(t)
	ctx := context.Background()
	a, b := r.checkout("a"), r.checkout("b")
	lockTree(t, a, 30, "one")
	lockTree(t, b, 30, "two")
	pa, pb := r.install(a, nil), r.install(b, nil)
	r.store(pa)
	r.store(pb)
	ra, rb := r.record(pa), r.record(pb)
	want := snapshot(t, filepath.Join(b, "node_modules"))

	// a was last used forty days ago, b today; every blob was stored then.
	now := time.Now()
	old := now.Add(-40 * 24 * time.Hour)
	if err := r.cas.Walk(func(i cas.Info) error { return os.Chtimes(r.cas.Path(i.Digest), old, old) }); err != nil {
		t.Fatal(err)
	}
	keys := filepath.Join(r.root, "home", "ac", "keys")
	age := func(rec *action.Record, at time.Time) {
		if err := filepath.WalkDir(keys, func(p string, de fs.DirEntry, err error) error {
			if err == nil && !de.IsDir() && strings.HasPrefix(de.Name(), rec.Key.String()) {
				return os.Chtimes(p, at, at)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	age(ra, old)
	policy := action.Policy{ActionWindow: 30 * 24 * time.Hour}
	if _, err := r.cache.Prune(ctx, policy); err != nil {
		t.Fatal(err)
	}
	gone, shared := 0, 0
	kept := rb.Blobs()
	for d := range ra.Blobs() {
		_, both := kept[d]
		if both != r.cas.Has(d) {
			t.Errorf("blob %s: shared %v, stored %v", d, both, r.cas.Has(d))
		}
		if both {
			shared++
		} else {
			gone++
		}
	}
	if gone == 0 || shared < 3 {
		t.Errorf("%d blobs went with the old lock, %d are shared", gone, shared)
	}
	again := r.checkout("again")
	writeTestFile(t, filepath.Join(again, "package-lock.json"), "two", 0o644)
	if !r.check(r.install(again, nil)) {
		t.Fatal("the newer lock's tree no longer comes back")
	}
	sameSnapshot(t, "after the prune", snapshot(t, filepath.Join(again, "node_modules")), want)

	age(rb, old)
	if _, err := r.cache.Prune(ctx, policy); err != nil {
		t.Fatal(err)
	}
	if u, err := r.cas.Usage(); err != nil || u.Blobs != 0 {
		t.Errorf("%d blobs left when no record names one: %v", u.Blobs, err)
	}
}

// TestBundlesThroughTheRemote: a kept tree reaches a machine with an empty cache through the shared
// one, its bundles, index and shape with it, and nothing sent names a path of the machine that made
// it.
func TestBundlesThroughTheRemote(t *testing.T) {
	srv := cachetest.New()
	defer srv.Close()
	machine := func() *markedRig {
		b, err := httpcache.New(httpcache.Config{URL: srv.URL, Write: true, Version: "test"})
		if err != nil {
			t.Fatal(err)
		}
		return newMarkedRig(t, action.WithRemote(b), action.WithUploads(action.Namespaces{"node": true}))
	}
	one, two := machine(), machine()
	first := one.checkout("first")
	npmTree(t, first)
	pa := one.install(first, nil)
	_, _ = one.store(pa)
	rec := one.record(pa)
	if err := one.cache.Upload(context.Background(), rec, action.Namespaces{"node": true}); err != nil {
		t.Fatal(err)
	}
	if srv.Records() != 1 || srv.Blobs() != len(rec.Blobs()) {
		t.Fatalf("%d records and %d blobs on the service, want 1 and %d", srv.Records(), srv.Blobs(), len(rec.Blobs()))
	}
	texts := map[string]string{"the record": srv.Record(rec.Key.String())}
	for name, out := range rec.Outputs {
		if strings.HasPrefix(name, recIndex) || strings.HasPrefix(name, recLinks) {
			b, err := one.cache.ReadBlob(out.Blob)
			if err != nil {
				t.Fatal(err)
			}
			texts[name] = string(b)
		}
	}
	if len(texts) != 3 {
		t.Fatalf("the record's own texts: %d", len(texts))
	}
	for what, text := range texts {
		for _, p := range []string{one.root, filepath.ToSlash(one.root), jsonText(one.root)} {
			if text == "" || strings.Contains(text, p) {
				t.Errorf("%s names a path of the machine that made it, or is empty:\n%s", what, text)
			}
		}
	}
	other := two.checkout("elsewhere")
	if !two.check(two.install(other, nil)) {
		t.Fatal("the other machine missed")
	}
	sameSnapshot(t, "through the service", snapshot(t, filepath.Join(other, "node_modules")), snapshot(t, filepath.Join(first, "node_modules")))
}

func jsonText(s string) string {
	b, _ := json.Marshal(s)
	return strings.Trim(string(b), `"`)
}

// TestCraftedIndexWritesNothingOutside: an index from elsewhere that names a file out of the
// output, or through a link, or disagrees with its bundle, restores nothing and writes nothing
// anywhere.
func TestCraftedIndexWritesNothingOutside(t *testing.T) {
	const data = "bytes!"
	for name, index := range map[string]string{
		"a parent":           "2 6\n3 - ../../escaped\n3 - ok.js\n",
		"a parent inside":    "2 6\n3 - a/../../escaped\n3 - ok.js\n",
		"absolute":           "2 6\n3 - /escaped\n3 - ok.js\n",
		"a drive":            "2 6\n3 - C:/escaped\n3 - ok.js\n",
		"a backslash":        "2 6\n3 - ..\\escaped\n3 - ok.js\n",
		"a longer file":      "2 6\n5 - a.js\n3 - ok.js\n",
		"a longer bundle":    "2 9\n6 - a.js\n3 - ok.js\n",
		"a bundle too many":  "2 6\n3 - a.js\n3 - ok.js\n1 1\n1 - b.js\n",
		"one path two cases": "2 6\n3 - A.js\n3 - a.js\n",
		"cut short":          "2 6\n3 - a.js\n",
	} {
		t.Run(name, func(t *testing.T) {
			r := newMarkedRig(t)
			pa := r.install(r.checkout("first"), nil)
			p, err := r.m.Executor(&Plan{}, RunOptions{}).prepare(context.Background(), pa)
			if err != nil {
				t.Fatal(err)
			}
			blobs := map[string]cas.Digest{}
			for n, text := range map[string]string{recIndex + "modules": index, bundleName("modules", 0): data} {
				if blobs[n], err = r.cache.PutBytes([]byte(text)); err != nil {
					t.Fatal(err)
				}
			}
			spec := p.spec
			spec.Derived = map[string]string{"content:modules": strings.Repeat("a", 64), "marker:modules": strings.Repeat("b", 64)}
			if _, err := r.cache.StoreMixed(context.Background(), spec, nil, blobs); err != nil {
				t.Fatal(err)
			}
			before := snapshot(t, r.root)
			if r.check(pa) {
				t.Fatal("hit")
			}
			for p := range snapshot(t, r.root) {
				if _, ok := before[p]; !ok && !strings.HasPrefix(p, "home/") {
					t.Errorf("%s was written", p)
				}
			}
			if _, err := os.Lstat(pa.outputPath(pa.Outputs[0])); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("node_modules is there: %v", err)
			}
		})
	}
}
