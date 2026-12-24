package action

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func flush(t *testing.T, c *Cache) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := c.FlushUploads(ctx); err != nil {
		t.Fatal(err)
	}
}

func readSetStrings(sets [][]byte) []string {
	var out []string
	for _, s := range sets {
		out = append(out, string(s))
	}
	return out
}

// A read set offered to the remote tier lands in the stable key's first free slot, once: an equal
// set offered again takes no second slot, another takes the next, and a slot another writer took
// first (slots are written once) is passed over. A second machine reads them back in slot order;
// with every slot taken a further set is not shared.
func TestReadSetsShareThroughWriteOnceSlots(t *testing.T) {
	remote := newMemRemote()
	remote.once = true
	a := newFixture(t, WithRemote(remote), WithUploads(Namespaces{"java": true}))
	k := a.spec("t@1").Key
	up := Uploading(context.Background(), true)
	other, err := a.cache.readSetRecord(ReadSetSlot(k, 1), k, []byte(`{"env":["THEIRS"]}`))
	if err != nil {
		t.Fatal(err)
	}
	a.cache.ShareReadSet(up, k, []byte(`{"env": ["A"]}`))
	flush(t, a.cache)
	remote.records[ReadSetSlot(k, 1)] = other // another machine's, written between
	a.cache.ShareReadSet(up, k, []byte(`{"env":["A"]}`))
	a.cache.ShareReadSet(up, k, []byte(`{"env":["B"]}`))
	flush(t, a.cache)

	b := newFixture(t, WithRemote(remote))
	got := readSetStrings(b.cache.RemoteReadSets(context.Background(), k))
	want := []string{`{"env":["A"]}`, `{"env":["THEIRS"]}`, `{"env":["B"]}`}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("remote read sets %v, want %v", got, want)
	}
	for i := 3; i < MaxReadSets; i++ {
		a.cache.ShareReadSet(up, k, []byte(fmt.Sprintf(`{"env":["N%d"]}`, i)))
	}
	flush(t, a.cache)
	a.cache.ShareReadSet(up, k, []byte(`{"env":["LATE"]}`))
	flush(t, a.cache)
	if got := b.cache.RemoteReadSets(context.Background(), k); len(got) != MaxReadSets || bytes.Contains(bytes.Join(got, nil), []byte("LATE")) {
		t.Fatalf("a full key's sets: %v", readSetStrings(got))
	}
	if len(remote.records) != MaxReadSets {
		t.Fatalf("the store holds %d records", len(remote.records))
	}
}

// A slot whose record is not a read set of the key asked for is refused, each counted: one that
// does not parse, one moved from another slot (its KEY), one naming another stable key, a result
// record put in a slot, and a set too large. A read-set record is never taken for a result.
func TestTamperedRemoteReadSetsAreRefused(t *testing.T) {
	remote := newMemRemote()
	b := newFixture(t, WithRemote(remote))
	k, k2 := b.spec("t@1").Key, b.spec("t@2").Key
	put := func(slot int, text []byte) { remote.records[ReadSetSlot(k, slot)] = text }
	good, _ := b.cache.readSetRecord(ReadSetSlot(k, 0), k, []byte(`{"env":["A"]}`))
	put(0, good)
	put(1, []byte("TASK read-set\nKEY nonsense\n"))
	put(2, good) // slot 0's record in slot 2
	ofOther, _ := b.cache.readSetRecord(ReadSetSlot(k, 3), k2, []byte(`{"env":["A"]}`))
	put(3, ofOther)
	result := &Record{Task: "t@1", Key: ReadSetSlot(k, 4), Kind: "java:test", Writes: WritesVerdict, Wall: -1,
		Inputs: map[string]string{readSetInput: `{"env":["A"]}`}}
	text, _ := result.MarshalText()
	put(4, text)
	big, _ := b.cache.readSetRecord(ReadSetSlot(k, 5), k, []byte(`{"env":["`+strings.Repeat("X", MaxSharedReadSet)+`"]}`))
	put(5, big)
	got := b.cache.RemoteReadSets(context.Background(), k)
	if len(got) != 1 || string(got[0]) != `{"env":["A"]}` {
		t.Fatalf("read sets %v", readSetStrings(got))
	}
	if st := b.cache.Stats(); st.Refused != 5 {
		t.Errorf("refused %d slots, want 5", st.Refused)
	}
	if _, ok := b.cache.Restorable(context.Background(), ReadSetSlot(k, 0), Want{}); ok {
		t.Error("a read-set record was taken for a result")
	}
}

// The remote lookup of a stable key answers its read-set slots too: the read-set lookup that
// follows a miss costs no round trip of its own, and one with nothing before it costs one.
func TestReadSetSlotsRideTheStableKeysLookup(t *testing.T) {
	remote := newMemRemote()
	b := newFixture(t, WithRemote(remote))
	k := b.spec("t@1").Key
	good, _ := b.cache.readSetRecord(ReadSetSlot(k, 0), k, []byte(`{"env":["A"]}`))
	remote.records[ReadSetSlot(k, 0)] = good
	if _, ok := b.cache.Restorable(context.Background(), k, Want{}); ok {
		t.Fatal("a hit on a key the store lacks")
	}
	asked := remote.asked
	if got := b.cache.RemoteReadSets(context.Background(), k); len(got) != 1 || remote.asked != asked {
		t.Fatalf("%d sets after %d more lookups", len(got), remote.asked-asked)
	}
	if got := b.cache.RemoteReadSets(context.Background(), k); len(got) != 1 || remote.asked != asked+1 {
		t.Fatalf("a read-set lookup on its own: %d sets, %d lookups", len(got), remote.asked-asked)
	}
}

// RestorableAmong asks the remote tier once for every candidate key and takes the first it holds,
// by the candidates' order; this disk's records come first.
func TestRestorableAmongAsksOnce(t *testing.T) {
	remote := newMemRemote()
	known := Namespaces{"java": true}
	a := newFixture(t, WithRemote(remote))
	s1, s2, s3 := a.spec("t@1", "1"), a.spec("t@1", "2"), a.spec("t@1", "3")
	for _, s := range []Spec{s2, s3} {
		r, err := a.cache.StoreVerdict(ctx, s)
		if err != nil {
			t.Fatal(err)
		}
		if err := a.cache.Upload(ctx, r, known); err != nil {
			t.Fatal(err)
		}
	}
	b := newFixture(t, WithRemote(remote))
	asked := remote.asked
	r, i := b.cache.RestorableAmong(ctx, []Key{s1.Key, s3.Key, s2.Key}, Want{})
	if r == nil || i != 1 || r.Key != s3.Key || remote.asked != asked+1 {
		t.Fatalf("got %v at %d after %d lookups", r, i, remote.asked-asked)
	}
	// s3 is kept here now (a verdict names no blob): the next asks nobody.
	if r, i := b.cache.RestorableAmong(ctx, []Key{s1.Key, s3.Key}, Want{}); r == nil || i != 1 || remote.asked != asked+1 {
		t.Fatalf("local: %v at %d, %d lookups", r, i, remote.asked-asked)
	}
	if r, i := b.cache.RestorableAmong(ctx, []Key{s1.Key}, Want{LocalOnly: true}); r != nil || i != -1 || remote.asked != asked+1 {
		t.Fatalf("local only asked the remote: %v %d", r, i)
	}
}

// A stable key's read-set file goes with the last record stored over it (READS), once past the
// grace; one a record still names stays, and so does one younger than the grace.
func TestReadSetFilesGoWithTheirRecords(t *testing.T) {
	p := newPruneFixture(t)
	stable := p.spec("t@1")
	keep := p.spec("t@2")
	young := p.spec("t@3")
	readsFile := func(s Spec) string { return p.cache.local.readSetsPath(s.Key) }
	for _, s := range []Spec{stable, keep, young} {
		if err := p.cache.AddReadSet(s.Key, []byte(`{"env":["A"]}`)); err != nil {
			t.Fatal(err)
		}
	}
	r1, err := p.cache.StoreVerdict(ctx, stable.WithReads(nil, map[string]string{"A": EnvDigest("1")}))
	if err != nil {
		t.Fatal(err)
	}
	r2, err := p.cache.StoreVerdict(ctx, keep.WithReads(nil, map[string]string{"A": EnvDigest("1")}))
	if err != nil {
		t.Fatal(err)
	}
	if r1.ReadsOf != stable.Key {
		t.Fatalf("the record names %s, want the stable key", r1.ReadsOf)
	}
	text, _ := os.ReadFile(p.cache.Local().RecordPath(r1.Key))
	if !bytes.Contains(text, []byte("READS "+stable.Key.String())) {
		t.Fatalf("no READS line:\n%s", text)
	}
	p.age(p.cache.Local().RecordPath(r1.Key), 40*day)
	p.age(p.cache.Local().RecordPath(r2.Key), time.Hour)
	for _, s := range []Spec{stable, keep} {
		p.age(readsFile(s), 40*day)
	}
	rep := p.prune(Policy{ActionWindow: 30 * day, MemoWindow: 30 * day, Grace: time.Minute})
	if p.has(r1) || !p.has(r2) {
		t.Fatalf("records: expired kept %v, live gone %v", p.has(r1), !p.has(r2))
	}
	exists := func(path string) bool { _, err := os.Stat(path); return err == nil }
	if exists(readsFile(stable)) || !exists(readsFile(keep)) || !exists(readsFile(young)) || rep.ReadSets != 1 {
		t.Fatalf("read-set files: expired %v, live %v, young %v; report %d", exists(readsFile(stable)), exists(readsFile(keep)), exists(readsFile(young)), rep.ReadSets)
	}

}

// seededRemote is a memRemote that issues a key seed.
type seededRemote struct {
	*memRemote
	id    string
	seed  []byte
	err   error
	asked int
}

func (s *seededRemote) KeySeed(context.Context) (string, []byte, error) {
	s.asked++
	return s.id, s.seed, s.err
}

// A variable's value enters a key under the seed: alike for two caches of one team (the team's
// seed, or the one the store issues), unlike its plain digest, and unlike under another seed. With
// no remote tier, a store that issues none, a short team seed or off, there is none. The issued
// seed is asked once per issuedKeep; a failure is asked again a minute later, the seed
// issued before holding until then, unless the service refused this client.
func TestKeySeeds(t *testing.T) {
	seed := []byte(strings.Repeat("s", 32))
	now := time.Now()
	clock := WithClock(func() time.Time { return now })
	issued := &seededRemote{memRemote: newMemRemote(), id: "1", seed: seed}
	a := newFixture(t, WithRemote(issued), clock)
	b := newFixture(t, WithRemote(&seededRemote{memRemote: newMemRemote(), id: "1", seed: seed}))
	sa, sb := a.cache.EnvSeal(ctx), b.cache.EnvSeal(ctx)
	if sa == nil || sa.Seal("V", "x") != sb.Seal("V", "x") || sa.Seal("V", "x") == EnvDigest("x") || sa.Seal("V", "x") == sa.Seal("W", "x") {
		t.Fatalf("issued seals: %v %v", sa.Seal("V", "x"), sb.Seal("V", "x"))
	}
	if !strings.HasPrefix(sa.Seal("V", "x"), "hmac:") || strings.Contains(fmt.Sprint(sa), "s") && fmt.Sprint(sa) != "EnvSeal[withheld]" {
		t.Errorf("seal %q prints %v", sa.Seal("V", "x"), sa)
	}
	a.cache.EnvSeal(ctx)
	if issued.asked != 1 {
		t.Errorf("the issued seed was asked %d times", issued.asked)
	}
	now = now.Add(issuedKeep + time.Second)
	a.cache.EnvSeal(ctx)
	if issued.asked != 2 {
		t.Errorf("an issued seed past its keep was not asked again (%d)", issued.asked)
	}
	// Out of reach, the seed issued before still holds: no key over a value moves.
	outage := &seededRemote{memRemote: newMemRemote(), id: "1", seed: seed}
	o := newFixture(t, WithRemote(outage), clock)
	was := o.cache.EnvSeal(ctx).Seal("V", "x")
	outage.err, now = ErrUnavailable, now.Add(issuedKeep+time.Second)
	if s := o.cache.EnvSeal(ctx); outage.asked != 2 || s.Seal("V", "x") != was {
		t.Errorf("with the service out of reach the seal is %v (asked %d)", s, outage.asked)
	}
	// Refused, this client may no longer use it.
	outage.err, now = fmt.Errorf("%w: 401", ErrSeedRefused), now.Add(time.Minute+time.Second)
	if s := o.cache.EnvSeal(ctx); outage.asked != 3 || s != nil {
		t.Errorf("a client the service refuses keeps the seal %v (asked %d)", s, outage.asked)
	}
	team := newFixture(t, WithRemote(issued), WithKeySeed([]byte("a team seed, long enough"), false))
	if st := team.cache.EnvSeal(ctx); st == nil || st.Seal("V", "x") == sa.Seal("V", "x") || issued.asked != 2 {
		t.Errorf("the team's seed: %v (issued asked %d)", st, issued.asked)
	}
	failing := &seededRemote{memRemote: newMemRemote(), err: ErrUnavailable}
	f := newFixture(t, WithRemote(failing), clock)
	f.cache.EnvSeal(ctx)
	f.cache.EnvSeal(ctx)
	now = now.Add(time.Minute + time.Second)
	f.cache.EnvSeal(ctx)
	if failing.asked != 2 {
		t.Errorf("a failing seed request asked %d times, want 2 (once, then a minute later)", failing.asked)
	}
	for name, c := range map[string]*Cache{
		"no remote":    newFixture(t).cache,
		"none issued":  newFixture(t, WithRemote(&seededRemote{memRemote: newMemRemote()})).cache,
		"not a seeder": newFixture(t, WithRemote(newMemRemote())).cache,
		"short":        newFixture(t, WithRemote(newMemRemote()), WithKeySeed([]byte("short"), false)).cache,
		"off":          newFixture(t, WithRemote(issued), WithKeySeed(nil, true)).cache,
	} {
		if s := c.EnvSeal(ctx); s != nil || s.Seal("V", "x") != EnvDigest("x") {
			t.Errorf("%s: a seal %v", name, s)
		}
	}
}

// Whether a store uploads is its context's answer (Uploading: a job's own); a context without one
// uploads nothing (deny by default): neither the records nor the read sets.
func TestUploadingIsTheContexts(t *testing.T) {
	for _, c := range []struct {
		name string
		ctx  func(context.Context) context.Context
		want bool
	}{
		{"no answer", func(ctx context.Context) context.Context { return ctx }, false},
		{"a job's no", func(ctx context.Context) context.Context { return Uploading(ctx, false) }, false},
		{"a job's yes", func(ctx context.Context) context.Context { return Uploading(ctx, true) }, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			remote := newMemRemote()
			a := newFixture(t, WithRemote(remote), WithUploads(Namespaces{"java": true}))
			ctx := c.ctx(context.Background())
			spec := a.spec("up@1")
			out := a.tree(filepath.Join(a.dir, "out"), map[string]string{"A.class": "a"})
			if _, err := storeTree(ctx, a.cache, spec, out); err != nil {
				t.Fatal(err)
			}
			a.cache.ShareReadSet(ctx, spec.Key, []byte(`{"env":["A"]}`))
			flush(t, a.cache)
			remote.mu.Lock()
			n := len(remote.records)
			remote.mu.Unlock()
			if got := n > 0; got != c.want {
				t.Errorf("uploaded %d records, want uploads %v", n, c.want)
			}
			if c.want && n != 2 {
				t.Errorf("uploaded %d records, want the result and its read set", n)
			}
		})
	}
}
