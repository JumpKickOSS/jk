package action

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/cas"
)

// fakeHolder is a holder whose entries are blobs of the fixture's store, each with own bytes.
type fakeHolder struct {
	name    string
	entries []*fakeEntry
	evicted []string
}

type fakeEntry struct {
	id      string
	used    time.Duration // ago
	bytes   int64
	blobs   []cas.Digest
	refuse  bool // a file in use: Evict fails
	removed bool
}

func (h *fakeHolder) holder(now time.Time) Holder {
	return Holder{Name: h.name, Entries: func(context.Context) ([]HeldEntry, error) {
		var out []HeldEntry
		for _, e := range h.entries {
			if e.removed {
				continue
			}
			e := e
			out = append(out, HeldEntry{Used: now.Add(-e.used), Bytes: e.bytes, Blobs: e.blobs, Evict: func() bool {
				if e.refuse {
					return false
				}
				e.removed = true
				h.evicted = append(h.evicted, e.id)
				return true
			}})
		}
		return out, nil
	}}
}

func (p *pruneFixture) blob(content string, age time.Duration) cas.Digest {
	p.t.Helper()
	info, err := p.store.PutBytes([]byte(content))
	if err != nil {
		p.t.Fatal(err)
	}
	p.age(p.store.Path(info.Digest), age)
	return info.Digest
}

// The target takes tiers in order (heavy records, action records, then each holder as listed),
// least recently used first within each, and stops as soon as everything measured fits.
func TestTargetEvictsTierByTierLeastRecentlyUsedFirst(t *testing.T) {
	const kib = 1024
	order := []string{"heavy", "old", "new", "go:b", "go:a", "pkg:a"}
	for k := 0; k <= len(order); k++ {
		t.Run(fmt.Sprintf("%d over", k), func(t *testing.T) {
			p := newPruneFixture(t)
			heavy := p.entry("heavy@1", 2*time.Hour, 40*day, strings.Repeat("H", 8*kib))
			old := p.entry("old@1", 5*day, 40*day, strings.Repeat("o", 4*kib))
			newer := p.entry("new@1", 3*day, 40*day, strings.Repeat("n", 4*kib))
			goH := &fakeHolder{name: "go", entries: []*fakeEntry{
				{id: "a", used: 2 * day, bytes: 100, blobs: []cas.Digest{p.blob(strings.Repeat("a", 4*kib), 40*day)}},
				{id: "b", used: 4 * day, bytes: 100, blobs: []cas.Digest{p.blob(strings.Repeat("b", 4*kib), 40*day)}},
			}}
			pkgH := &fakeHolder{name: "packages", entries: []*fakeEntry{{id: "a", used: 9 * day, bytes: 4 * kib}}}
			pol := Policy{Grace: cas.MinAgeForSweep, Heavy: &HeavyPolicy{Bytes: 8 * kib, Window: 12 * time.Hour}}
			pol.Holders = []Holder{goH.holder(p.now), pkgH.holder(p.now)}
			// What each victim frees, in the order the target takes them.
			recordCost := func(r *Record, blob int64) int64 {
				fi, err := os.Stat(p.cache.Local().RecordPath(r.Key))
				if err != nil {
					t.Fatal(err)
				}
				pi, err := os.Stat(p.cache.Local().TaskPath(r.Task))
				if err != nil {
					t.Fatal(err)
				}
				return fi.Size() + pi.Size() + blob
			}
			cost := []int64{recordCost(heavy, 8*kib), recordCost(old, 4*kib), recordCost(newer, 4*kib), 100 + 4*kib, 100 + 4*kib, 4 * kib}
			dry := pol
			dry.DryRun = true
			all := p.prune(dry).FinalBytes
			pol.Target = all
			for i := 0; i < k; i++ {
				pol.Target -= cost[i]
			}
			if k > 0 {
				pol.Target += cost[k-1] - 1 // one byte over without the k-th victim
			}
			rep := p.prune(pol)
			var got []string
			for _, r := range []struct {
				id string
				r  *Record
			}{{"heavy", heavy}, {"old", old}, {"new", newer}} {
				if !p.has(r.r) {
					got = append(got, r.id)
				}
			}
			for _, id := range goH.evicted {
				got = append(got, "go:"+id)
			}
			for _, id := range pkgH.evicted {
				got = append(got, "pkg:"+id)
			}
			if want := order[:k]; strings.Join(got, ",") != strings.Join(want, ",") {
				t.Fatalf("evicted %v, want %v (report %+v)", got, want, rep)
			}
			if rep.FinalBytes > pol.Target {
				t.Errorf("final %d over the target %d", rep.FinalBytes, pol.Target)
			}
		})
	}
}

// A blob a record and a holder's entry both hold is counted once, and goes only with the last of
// them.
func TestABlobTwoUsersHoldIsCountedOnceAndGoesWithTheLast(t *testing.T) {
	p := newPruneFixture(t)
	shared := strings.Repeat("s", 8192)
	r := p.entry("t@1", 5*day, 40*day, shared)
	var d cas.Digest
	for b := range r.Blobs() {
		d = b
	}
	h := &fakeHolder{name: "go", entries: []*fakeEntry{{id: "e", used: 4 * day, blobs: []cas.Digest{d}}}}
	pol := Policy{Grace: cas.MinAgeForSweep, Holders: []Holder{h.holder(p.now)}}
	dry := pol
	dry.DryRun = true
	all := p.prune(dry).FinalBytes
	rec, _ := os.Stat(p.cache.Local().RecordPath(r.Key))
	if all >= rec.Size()+2*8192 {
		t.Fatalf("measured %d: the shared blob was counted twice", all)
	}
	// Over by more than the record's own bytes: the record goes and frees only those (the entry
	// still holds the blob), so the entry goes too, and the blob with it.
	ptr, _ := os.Stat(p.cache.Local().TaskPath(r.Task))
	pol.Target = all - rec.Size() - ptr.Size() - 1
	rep := p.prune(pol)
	if p.has(r) || len(h.evicted) != 1 || p.store.Has(d) {
		t.Fatalf("record kept %v, evicted %v, blob kept %v", p.has(r), h.evicted, p.store.Has(d))
	}
	if rep.FinalBytes > pol.Target || rep.Tiers[1].Bytes != rec.Size()+ptr.Size() || rep.Tiers[2].Bytes != 8192 {
		t.Fatalf("the blob's bytes must be freed with the last holder: %+v", rep)
	}
}

// What the grace protects (a running job's writes) and an entry that cannot be removed (a file
// in use on Windows) stay, and the pass goes on to the next.
func TestTargetSparesTheGraceAndAnEntryInUse(t *testing.T) {
	p := newPruneFixture(t)
	fresh := p.entry("fresh@1", 10*time.Minute, 10*time.Minute, strings.Repeat("f", 4096))
	h := &fakeHolder{name: "go", entries: []*fakeEntry{
		{id: "fresh", used: 5 * time.Minute, bytes: 4096},
		{id: "in-use", used: 9 * day, bytes: 4096, refuse: true},
		{id: "old", used: 3 * day, bytes: 4096},
	}}
	rep := p.prune(Policy{Grace: cas.MinAgeForSweep, Target: 1, Holders: []Holder{h.holder(p.now)}})
	if !p.has(fresh) {
		t.Error("a record within the grace was evicted")
	}
	if strings.Join(h.evicted, ",") != "old" {
		t.Errorf("evicted %v, want only the old entry", h.evicted)
	}
	if rep.FinalBytes < 2*4096 {
		t.Errorf("final %d: the spared entries' bytes are still there", rep.FinalBytes)
	}
}

// A blob that cannot be deleted (on Windows, a file someone holds open; here, a directory that
// refuses the unlink) is skipped, never an error: the next pass tries again.
func TestABlobThatCannotBeDeletedIsLeftForTheNextPass(t *testing.T) {
	if os.Getuid() == 0 || runtime.GOOS == "windows" {
		t.Skip("root deletes from a read-only directory; Windows ignores the mode")
	}
	p := newPruneFixture(t)
	stuck := p.blob("held open by someone", 40*day)
	gone := p.blob("deletable", 40*day)
	shard := filepath.Dir(p.store.Path(stuck))
	if filepath.Dir(p.store.Path(gone)) == shard {
		t.Skip("both blobs in one shard")
	}
	if err := os.Chmod(shard, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(shard, 0o700) })
	rep, err := p.cache.Prune(ctx, Policy{Grace: cas.MinAgeForSweep, Target: 1})
	if err != nil {
		t.Fatalf("a blob that could not be deleted failed the pass: %v", err)
	}
	if !p.store.Has(stuck) || p.store.Has(gone) || rep.SweptBlobs != 1 {
		t.Fatalf("stuck kept %v, deletable kept %v, report %+v", p.store.Has(stuck), p.store.Has(gone), rep)
	}
}
