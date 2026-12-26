package action

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/cas"
)

type pruneFixture struct {
	*fixture
	now time.Time
}

func newPruneFixture(t *testing.T) *pruneFixture {
	now := time.Now().Truncate(time.Second)
	f := newFixture(t, WithClock(func() time.Time { return now }))
	return &pruneFixture{fixture: f, now: now}
}

// entry stores a record for task with one blob output per content, then ages the record and its
// blobs: recordAge since its last use, blobAge since the blobs were stored.
func (p *pruneFixture) entry(task string, recordAge, blobAge time.Duration, contents ...string) *Record {
	p.t.Helper()
	spec := p.spec(task, contents...)
	var r *Record
	var err error
	if len(contents) == 0 {
		r, err = p.cache.StoreVerdict(ctx, spec)
	} else {
		files := map[string]string{}
		for i, c := range contents {
			files[fmt.Sprintf("out%d", i)] = c
		}
		out := p.tree(filepath.Join(p.dir, "trees", task, fmt.Sprint(len(contents), contents[0][:min(4, len(contents[0]))])), files)
		r, err = storeTree(ctx, p.cache, spec, out)
	}
	if err != nil {
		p.t.Fatal(err)
	}
	p.age(p.cache.Local().RecordPath(r.Key), recordAge)
	for d := range r.Blobs() {
		p.age(p.store.Path(d), blobAge)
	}
	return r
}

func (p *pruneFixture) age(path string, by time.Duration) {
	p.t.Helper()
	at := p.now.Add(-by)
	if err := os.Chtimes(path, at, at); err != nil {
		p.t.Fatal(err)
	}
}

func (p *pruneFixture) has(r *Record) bool {
	_, err := os.Stat(p.cache.Local().RecordPath(r.Key))
	return err == nil
}

func (p *pruneFixture) prune(pol Policy) PruneReport {
	p.t.Helper()
	rep, err := p.cache.Prune(ctx, pol)
	if err != nil {
		p.t.Fatal(err)
	}
	return rep
}

const day = 24 * time.Hour

func noWindows() Policy { return Policy{Grace: cas.MinAgeForSweep} }

func TestPruneEvictsTheLeastRecentlyUsedFirstAndStopsAtTheBudget(t *testing.T) {
	p := newPruneFixture(t)
	oldest := p.entry("a@1", 5*day, 5*day, strings.Repeat("a", 1000))
	middle := p.entry("b@1", 4*day, 9*day, strings.Repeat("b", 1000)) // an old blob under a younger key
	newest := p.entry("c@1", 3*day, 3*day, strings.Repeat("c", 1000))
	pol := noWindows()
	pol.Target = p.prune(Policy{DryRun: true}).FinalBytes - 1000
	rep := p.prune(pol)
	if p.has(oldest) || !p.has(middle) || !p.has(newest) {
		t.Fatalf("kept oldest=%v middle=%v newest=%v", p.has(oldest), p.has(middle), p.has(newest))
	}
	if rep.DeletedRecords != 1 || rep.DeletedBlobs != 1 || rep.FinalBytes > pol.Target {
		t.Fatalf("report %+v (budget %d)", rep, pol.Target)
	}
	if p.store.Has(oldest.Outputs["out0"].Blob) {
		t.Fatal("the evicted record's only blob survived")
	}
	if r, _ := p.cache.LastFor(ctx, "a@1"); r != nil {
		t.Fatal("the task pointer survived its key")
	}
	if _, err := os.Stat(p.cache.Local().TaskPath("a@1")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("the pointer file is still there")
	}
}

func TestPruneTakesTheLeastRecentlyUsedWhateverThePointerNames(t *testing.T) {
	p := newPruneFixture(t)
	superseded := p.entry("t@1", 2*day, 2*day, "first build of t")
	current := p.entry("t@1", 3*day, 3*day, "second build of t") // the pointer names it, but it is colder
	pol := noWindows()
	pol.Target = p.prune(Policy{DryRun: true}).FinalBytes - 1
	p.prune(pol)
	if p.has(current) || !p.has(superseded) {
		t.Fatalf("current=%v superseded=%v", p.has(current), p.has(superseded))
	}
}

func TestARecordReadLatelyOutlivesAnUnreadOneOfTheSameAge(t *testing.T) {
	p := newPruneFixture(t)
	read := p.entry("r@1", 10*day, 10*day, "read")
	unread := p.entry("u@1", 10*day, 10*day, "unread")
	if r, _ := p.cache.Lookup(ctx, read.Key, Want{}); r == nil {
		t.Fatal("miss")
	}
	pol := noWindows()
	pol.Target = p.prune(Policy{DryRun: true}).FinalBytes - 1
	p.prune(pol)
	if !p.has(read) || p.has(unread) {
		t.Fatalf("read=%v unread=%v", p.has(read), p.has(unread))
	}
}

func TestPruneKeepsABlobASurvivingRecordStillNames(t *testing.T) {
	p := newPruneFixture(t)
	shared := strings.Repeat("shared", 100)
	gone := p.entry("a@1", 40*day, 40*day, shared, "only a")
	kept := p.entry("b@1", 1*day, 40*day, shared)
	pol := noWindows()
	pol.ActionWindow = 30 * day
	rep := p.prune(pol)
	if p.has(gone) || !p.has(kept) {
		t.Fatal("wrong record went")
	}
	if !p.store.Has(cas.Sum([]byte(shared))) || p.store.Has(cas.Sum([]byte("only a"))) {
		t.Fatal("blob refcount wrong")
	}
	if rep.DeletedBlobs != 1 {
		t.Fatalf("report %+v", rep)
	}
}

func TestAnOldRecordWithAYoungBlobLosesTheRecordAndKeepsTheBlob(t *testing.T) {
	p := newPruneFixture(t)
	r := p.entry("a@1", 40*day, 0, "young blob")
	pol := noWindows()
	pol.ActionWindow = 30 * day
	p.prune(pol)
	if p.has(r) || !p.store.Has(r.Outputs["out0"].Blob) {
		t.Fatal("the record should go and the blob, inside the grace, stay")
	}
}

func TestNothingInsideTheGraceWindowIsTaken(t *testing.T) {
	p := newPruneFixture(t)
	r := p.entry("a@1", cas.MinAgeForSweep/2, cas.MinAgeForSweep/2, strings.Repeat("x", 4000))
	pol := noWindows()
	pol.Target = 1
	rep := p.prune(pol)
	if !p.has(r) || rep.DeletedRecords != 0 || rep.FinalBytes <= pol.Target {
		t.Fatalf("report %+v", rep)
	}
}

func TestUnderBudgetAndUnsetBudgetEvictNothing(t *testing.T) {
	p := newPruneFixture(t)
	r := p.entry("a@1", 10*day, 10*day, "x")
	for _, pol := range []Policy{{Target: 1 << 40}, {}} {
		rep := p.prune(pol)
		if !p.has(r) || rep.DeletedRecords != 0 || rep.FinalBytes == 0 {
			t.Fatalf("report %+v", rep)
		}
	}
}

func TestAnEmptyCachePrunesToAnEmptyReport(t *testing.T) {
	p := newPruneFixture(t)
	if rep := p.prune(DefaultPolicy()); !reflect.DeepEqual(rep, PruneReport{}) {
		t.Fatalf("report %+v", rep)
	}
}

func TestTheActionWindowTakesAColdEntryFarUnderBudget(t *testing.T) {
	p := newPruneFixture(t)
	cold := p.entry("a@1", 31*day, 31*day, "cold")
	warm := p.entry("b@1", 29*day, 31*day, "warm")
	pol := DefaultPolicy()
	pol.Target = 1 << 40
	p.prune(pol)
	if p.has(cold) || !p.has(warm) {
		t.Fatalf("cold=%v warm=%v", p.has(cold), p.has(warm))
	}
}

func TestTheByteBudgetNeverTakesAMemoButItsWindowAndCapDo(t *testing.T) {
	p := newPruneFixture(t)
	memo := p.entry("tests@1", 80*day, 0)
	pol := noWindows()
	pol.Target = 1
	p.prune(pol)
	if !p.has(memo) {
		t.Fatal("the byte budget took a memo")
	}
	pol.MemoWindow = 90 * day
	p.prune(pol)
	if !p.has(memo) {
		t.Fatal("a memo inside its window went")
	}
	ancient := p.entry("tests@2", 91*day, 0)
	p.prune(pol)
	if p.has(ancient) {
		t.Fatal("the memo window kept a stamp nothing asked for in a quarter")
	}

	var memos []*Record
	for i := 0; i < 5; i++ {
		memos = append(memos, p.entry(fmt.Sprintf("m@%d", i), time.Duration(10-i)*day, 0))
	}
	p.prune(Policy{MemoMaxEntries: 3})
	// memo (80 days) and the two coldest of the five go.
	if p.has(memo) || p.has(memos[0]) || p.has(memos[1]) || !p.has(memos[2]) || !p.has(memos[4]) {
		t.Fatal("the memo cap did not trim the coldest first")
	}
}

func TestAVariantAgesLikeAnyRecordAndLeavesThePointer(t *testing.T) {
	p := newPruneFixture(t)
	first := p.entry("v@1", 40*day, 40*day, "v")
	// The same key stored again by another toolchain keeps the first as its variant.
	spec := p.spec("v@1", "v")
	spec.Toolchains = []Toolchain{{Kind: "jdk", Identity: "other/26"}}
	out := p.tree(filepath.Join(p.dir, "v2"), map[string]string{"out0": "v"})
	r, err := storeTree(ctx, p.cache, spec, out)
	if err != nil {
		t.Fatal(err)
	}
	variant := p.cache.Local().VariantPath(first.Key, first.Toolchains)
	fi, err := os.Stat(variant)
	if err != nil {
		t.Fatal("the replaced record was not kept as its toolchain's variant")
	}
	if !fi.ModTime().Equal(p.now.Add(-40 * day)) {
		t.Fatal("the variant lost its last-use time")
	}
	if _, err := os.Stat(p.cache.Local().VariantPath(r.Key, r.Toolchains)); err == nil {
		t.Fatal("the latest record is duplicated as a variant")
	}
	p.age(p.cache.Local().RecordPath(r.Key), 40*day)
	p.age(variant, 1*day)
	pol := noWindows()
	pol.ActionWindow = 30 * day
	p.prune(pol)
	if p.has(r) {
		t.Fatal("the cold latest record stayed")
	}
	if _, err := os.Stat(variant); err != nil {
		t.Fatal("the warm variant went")
	}
	if p.store.Has(r.Outputs["out0"].Blob) == false {
		t.Fatal("a blob the variant names went")
	}
}

func TestJunkRecordsRootTheirBlobsUntilTheGraceThenGo(t *testing.T) {
	p := newPruneFixture(t)
	info, _ := p.store.PutBytes([]byte("named by junk"))
	p.age(p.store.Path(info.Digest), 10*day)
	dir := filepath.Join(p.cache.Local().Root(), "keys", "ab")
	os.MkdirAll(dir, 0o700)
	junk := filepath.Join(dir, "ab"+strings.Repeat("0", 62))
	os.WriteFile(junk, []byte("OUTPUT "+info.Digest.String()+" x\n"), 0o600)
	p.age(junk, time.Minute)
	rep := p.prune(DefaultPolicy())
	if !p.store.Has(info.Digest) || rep.JunkRecords != 0 {
		t.Fatalf("a young junk record's blob was swept: %+v", rep)
	}
	p.age(junk, 2*time.Hour)
	rep = p.prune(DefaultPolicy())
	if rep.JunkRecords != 1 {
		t.Fatalf("report %+v", rep)
	}
	if _, err := os.Stat(junk); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("the junk record stayed")
	}
	rep = p.prune(DefaultPolicy())
	if p.store.Has(info.Digest) || rep.SweptBlobs != 1 {
		t.Fatalf("the orphaned blob was not swept: %+v", rep)
	}
}

func TestTheSweepTakesUnreferencedBlobsAndLeakedTemps(t *testing.T) {
	p := newPruneFixture(t)
	orphan, _ := p.store.PutBytes([]byte("orphan"))
	young, _ := p.store.PutBytes([]byte("young orphan"))
	p.age(p.store.Path(orphan.Digest), 2*time.Hour)
	temp := filepath.Join(p.cache.Local().Root(), "keys", ".put-w-1-x-1.tmp")
	os.WriteFile(temp, []byte("half"), 0o600)
	p.age(temp, 2*time.Hour)
	rep := p.prune(Policy{})
	if p.store.Has(orphan.Digest) || !p.store.Has(young.Digest) || rep.SweptBlobs != 1 || rep.SweptTemps != 1 {
		t.Fatalf("report %+v", rep)
	}
}

func TestADryRunReportsWhatARealRunDoes(t *testing.T) {
	build := func(t *testing.T) *pruneFixture {
		p := newPruneFixture(t)
		p.entry("a@1", 40*day, 40*day, strings.Repeat("a", 500))
		p.entry("b@1", 20*day, 40*day, strings.Repeat("b", 600))
		p.entry("c@1", 2*day, 40*day, strings.Repeat("c", 700), strings.Repeat("a", 500))
		p.entry("m@1", 100*day, 0)
		orphan, _ := p.store.PutBytes([]byte("orphan"))
		p.age(p.store.Path(orphan.Digest), 3*time.Hour)
		return p
	}
	pol := DefaultPolicy()
	pol.Target = 1500
	dry := build(t)
	dpol := pol
	dpol.DryRun = true
	want := dry.prune(dpol)
	if u, _ := dry.store.Usage(); u.Blobs != 4 {
		t.Fatal("the dry run deleted blobs")
	}
	real := build(t)
	got := real.prune(pol)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("dry %+v\nreal %+v", want, got)
	}
}

func TestHeavyOutputs(t *testing.T) {
	big := strings.Repeat("H", 4096)
	heavy := func(window time.Duration, budget int64, isHeavy func(task, kind string) bool) Policy {
		return Policy{Heavy: &HeavyPolicy{Bytes: 4096, Window: window, Budget: budget, IsHeavy: isHeavy}}
	}
	t.Run("a heavy output goes twelve hours after its last use while a small one the same age stays", func(t *testing.T) {
		p := newPruneFixture(t)
		h := p.entry("image@1", 13*time.Hour, 13*time.Hour, big)
		s := p.entry("small@1", 13*time.Hour, 13*time.Hour, "small")
		p.prune(heavy(12*time.Hour, 0, nil))
		if p.has(h) || !p.has(s) {
			t.Fatalf("heavy=%v small=%v", p.has(h), p.has(s))
		}
	})
	t.Run("a pack may mark a record heavy whatever its size", func(t *testing.T) {
		p := newPruneFixture(t)
		r := p.entry("package-fat-jar@1", 13*time.Hour, 13*time.Hour, "tiny")
		p.prune(heavy(12*time.Hour, 0, func(task, kind string) bool { return strings.HasPrefix(task, "package-fat-jar") }))
		if p.has(r) {
			t.Fatal("kept")
		}
	})
	t.Run("a record marked light is never heavy, however large", func(t *testing.T) {
		p := newPruneFixture(t)
		r := p.entry("lib#report@1", 13*time.Hour, 13*time.Hour, big)
		pol := heavy(12*time.Hour, 1, func(string, string) bool { return true })
		pol.Heavy.Light = func(task, kind string) bool { return strings.HasPrefix(task, "lib#report") }
		p.prune(pol)
		if !p.has(r) {
			t.Fatal("evicted")
		}
	})
	t.Run("a zero window takes every heavy output past the grace", func(t *testing.T) {
		p := newPruneFixture(t)
		old := p.entry("a@1", 2*time.Hour, 2*time.Hour, big)
		fresh := p.entry("b@1", 10*time.Minute, 10*time.Minute, big+"b")
		p.prune(heavy(0, 0, nil))
		if p.has(old) || !p.has(fresh) {
			t.Fatalf("old=%v fresh=%v", p.has(old), p.has(fresh))
		}
	})
	t.Run("heavy outputs over their budget go least recently used first", func(t *testing.T) {
		p := newPruneFixture(t)
		a := p.entry("a@1", 5*time.Hour, 5*time.Hour, big+"a")
		b := p.entry("b@1", 4*time.Hour, 4*time.Hour, big+"b")
		c := p.entry("c@1", 3*time.Hour, 3*time.Hour, big+"c")
		p.prune(heavy(12*time.Hour, 2*4097, nil))
		if p.has(a) || !p.has(b) || !p.has(c) {
			t.Fatalf("a=%v b=%v c=%v", p.has(a), p.has(b), p.has(c))
		}
	})
}

func TestARecordRepublishedInsideTheGraceIsNotUnlinked(t *testing.T) {
	p := newPruneFixture(t)
	r := p.entry("a@1", 40*day, 40*day, "republished")
	testHookBeforeEvict = func(path string) { os.Chtimes(path, p.now, p.now) }
	defer func() { testHookBeforeEvict = nil }()
	pol := noWindows()
	pol.ActionWindow = 30 * day
	rep := p.prune(pol)
	if !p.has(r) || rep.DeletedRecords != 0 || !p.store.Has(r.Outputs["out0"].Blob) {
		t.Fatalf("report %+v", rep)
	}
}

func TestASupersededRecordThePointerHasSinceNamedIsKept(t *testing.T) {
	p := newPruneFixture(t)
	old := p.entry("t@1", 40*day, 40*day, "old")
	p.entry("t@1", 1*day, 1*day, "new") // the pointer now names this one
	testHookBeforeEvict = func(string) {
		// A restore of the old record points the task back at it between scan and eviction.
		p.cache.PointAt(old)
	}
	defer func() { testHookBeforeEvict = nil }()
	pol := noWindows()
	pol.ActionWindow = 30 * day
	p.prune(pol)
	if !p.has(old) {
		t.Fatal("a record the pointer was republished onto went")
	}
}

func TestABlobAnotherProcessReusesMidPruneSurvivesTheOldRecord(t *testing.T) {
	p := newPruneFixture(t)
	r := p.entry("a@1", 40*day, 40*day, "reused")
	blob := p.store.Path(r.Outputs["out0"].Blob)
	testHookBeforeEvict = func(string) { os.Chtimes(blob, p.now, p.now) }
	defer func() { testHookBeforeEvict = nil }()
	pol := noWindows()
	pol.ActionWindow = 30 * day
	p.prune(pol)
	if p.has(r) || !p.store.Has(r.Outputs["out0"].Blob) {
		t.Fatal("the record should go and the refreshed blob stay")
	}
}

// A blob only another user of the store names (the gocacheprog index, a laid-down package) is
// held by Policy.Live; without it the sweep takes it past the grace (review C10).
func TestPruneKeepsWhatALiveSetHolds(t *testing.T) {
	p := newPruneFixture(t)
	held, err := p.store.PutBytes([]byte("named by another index"))
	if err != nil {
		t.Fatal(err)
	}
	loose, err := p.store.PutBytes([]byte("named by nobody"))
	if err != nil {
		t.Fatal(err)
	}
	p.age(p.store.Path(held.Digest), 2*day)
	p.age(p.store.Path(loose.Digest), 2*day)
	pol := noWindows()
	pol.Live = []func(context.Context, func(cas.Digest)) error{
		func(_ context.Context, retain func(cas.Digest)) error { retain(held.Digest); return nil },
	}
	rep := p.prune(pol)
	if !p.store.Has(held.Digest) {
		t.Error("a blob a live set holds was swept")
	}
	if p.store.Has(loose.Digest) || rep.SweptBlobs != 1 {
		t.Errorf("the loose blob: kept %v, swept %d", p.store.Has(loose.Digest), rep.SweptBlobs)
	}
	// What only a live set holds counts against the target, which the live set's owner alone
	// may free: the action records go, the held blob stays.
	r := p.entry("task", 2*day, 2*day, "an action's output")
	pol.Target = 1
	big := make([]byte, 1<<20)
	bigInfo, _ := p.store.PutBytes(big)
	p.age(p.store.Path(bigInfo.Digest), 2*day)
	pol.Live = append(pol.Live, func(_ context.Context, retain func(cas.Digest)) error { retain(bigInfo.Digest); return nil })
	rep = p.prune(pol)
	if !p.store.Has(bigInfo.Digest) || rep.FinalBytes < 1<<20 {
		t.Errorf("held bytes were freed or not counted: kept %v, final %d", p.store.Has(bigInfo.Digest), rep.FinalBytes)
	}
	if p.has(r) {
		t.Error("the action record stayed though the store is over its target")
	}
	pol.Target = 0
	pol.Live = append(pol.Live, func(context.Context, func(cas.Digest)) error { return errors.New("unreadable") })
	if _, err := p.cache.Prune(ctx, pol); err == nil {
		t.Error("a live set that cannot be read must stop the prune")
	}
}

// A record of another format is another version's (two versions share a home when CI runs the
// release a project's form chooses): never junk, kept with every blob and read set it spells
// until unused for three days, whatever this version keeps its own for; one of this format that
// does not parse is junk. Without the window (the pass's second sweep) none goes.
func TestRecordsOfAnotherFormatAgeOutAndRootWhatTheySpell(t *testing.T) {
	for _, c := range []struct {
		name      string
		format    string // the FORMAT line, "" for none
		age       time.Duration
		kept      bool
		junk      int
		foreign   int
		blobsStay bool
	}{
		{"another format, used lately", fmt.Sprint("FORMAT ", Format+1), 2 * time.Hour, true, 0, 0, true},
		{"an older format, used within three days", fmt.Sprint("FORMAT ", Format-1), 3*day - time.Minute, true, 0, 0, true},
		{"an older format, unused for three days", fmt.Sprint("FORMAT ", Format-1), 3 * day, false, 0, 1, false},
		{"another format, unused for three days", fmt.Sprint("FORMAT ", Format+1), 3 * day, false, 0, 1, false},
		{"this format, torn", fmt.Sprint("FORMAT ", Format), 2 * time.Hour, false, 1, 0, false},
		{"no format line", "", 2 * time.Hour, false, 1, 0, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := newPruneFixture(t)
			info, _ := p.store.PutBytes([]byte("named by " + c.name))
			p.age(p.store.Path(info.Digest), 100*day)
			reads := strings.Repeat("c", 64)
			readSet := filepath.Join(p.cache.Local().Root(), "reads", reads[:2], reads+".json")
			os.MkdirAll(filepath.Dir(readSet), 0o700)
			os.WriteFile(readSet, []byte("{}"), 0o600)
			p.age(readSet, 100*day)
			dir := filepath.Join(p.cache.Local().Root(), "keys", "ab")
			os.MkdirAll(dir, 0o700)
			rec := filepath.Join(dir, "ab"+strings.Repeat("0", 62))
			body := "TASK t\n"
			if c.format != "" {
				body += c.format + "\n"
			}
			// A line of a format this reader does not know, naming the blob and the read set.
			body += "PRODUCED " + info.Digest.String() + "\nFROM " + reads + "\n"
			os.WriteFile(rec, []byte(body), 0o600)
			p.age(rec, c.age)

			if c.foreign > 0 {
				none := DefaultPolicy()
				none.ForeignWindow = 0
				if rep := p.prune(none); rep.ForeignRecords != 0 || !p.store.Has(info.Digest) {
					t.Fatalf("without the window: %+v", rep)
				}
			}
			rep := p.prune(DefaultPolicy())
			if _, err := os.Stat(rec); (err == nil) != c.kept {
				t.Fatalf("record kept %v, want %v: %+v", err == nil, c.kept, rep)
			}
			if rep.JunkRecords != c.junk || rep.ForeignRecords != c.foreign || (c.kept && rep.SweptBlobs != 0) {
				t.Fatalf("report %+v", rep)
			}
			// The pass after: what the record spelled stays while it does.
			rep = p.prune(DefaultPolicy())
			if p.store.Has(info.Digest) != c.blobsStay {
				t.Fatalf("blob kept %v, want %v: %+v", !c.blobsStay, c.blobsStay, rep)
			}
			if _, err := os.Stat(readSet); (err == nil) != c.blobsStay {
				t.Fatalf("read set kept %v, want %v", err == nil, c.blobsStay)
			}
		})
	}
}
