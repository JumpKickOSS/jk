package dist

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/release"
)

func TestUpdateIndex(t *testing.T) {
	now := time.Unix(2000, 0)
	prev, err := release.ParseIndex([]byte("issued 1000\nform 0 0.73.1 defunct 2026-12-31\nform 1 0.74.2 live\nform 2 0.80.0 live\n" +
		"release 0.73.1 0 0\nrelease 0.74.1 1 0\nrelease 0.74.2 1 0\nrelease 0.80.0 2 0\nwithdrawn 0.74.0 0.74.1\n"))
	if err != nil {
		t.Fatal(err)
	}
	const forms = "form 0 0.73.1 defunct 2026-12-31\nform 1 0.74.2 live\nform 2 0.80.0 live\n"
	const releases = "release 0.73.1 0 0\nrelease 0.74.1 1 0\nrelease 0.74.2 1 0\nrelease 0.80.0 2 0\n"
	const withdrawn = "withdrawn 0.74.0 0.74.1\n"
	day := time.Date(2027, 1, 14, 0, 0, 0, 0, time.UTC)
	prevDigest := release.IndexDigest(prev.Bytes())
	for _, tc := range []struct {
		name string
		prev *release.Index
		ch   IndexChange
		now  time.Time
		want string // the index's lines after issued, or the error
		err  bool
	}{
		{"first", nil, IndexChange{Version: "0.74.0", Form: 1}, now, "form 1 0.74.0 live\nrelease 0.74.0 1 0\n", false},
		{"newer release of the form", prev, IndexChange{Version: "0.74.3", Form: 1}, now,
			"form 0 0.73.1 defunct 2026-12-31\nform 1 0.74.3 live\nform 2 0.80.0 live\n" + releases[:len(releases)-len("release 0.80.0 2 0\n")] + "release 0.74.3 1 0\nrelease 0.80.0 2 0\n" + withdrawn, false},
		{"the same release again", prev, IndexChange{Version: "0.74.2", Form: 1}, now, forms + releases + withdrawn, false},
		{"a new form", prev, IndexChange{Version: "0.90.0", Form: 3}, now, forms + "form 3 0.90.0 live\n" + releases + "release 0.90.0 3 0\n" + withdrawn, false},
		{"older than the form's newest", prev, IndexChange{Version: "0.73.9", Form: 1}, now, "never moves back", true},
		{"into a defunct form", prev, IndexChange{Version: "0.73.2", Form: 0}, now, "defunct", true},
		{"a withdrawn release", prev, IndexChange{Version: "0.74.0", Form: 1}, now, "withdrawn", true},
		{"a release of another form", prev, IndexChange{Version: "0.80.0", Form: 1}, now, "release of form 2, not 1", true},
		{"withdraw", prev, IndexChange{Withdraw: []release.Withdrawal{{Version: "0.74.1", Successor: "0.74.2"}}}, now,
			forms + releases + withdrawn + "withdrawn 0.74.1 0.74.2\n", false},
		{"withdraw twice", prev, IndexChange{Withdraw: []release.Withdrawal{{Version: "0.74.0", Successor: "0.74.2"}}}, now, "already", true},
		{"withdraw into a cycle", prev, IndexChange{Withdraw: []release.Withdrawal{{Version: "0.74.2", Successor: "0.74.1"}, {Version: "0.74.1", Successor: "0.74.2"}}}, now, "cycle", true},
		{"a successor the index does not name", prev, IndexChange{Withdraw: []release.Withdrawal{{Version: "0.74.2", Successor: "0.74.9"}}}, now, "not a release the index names", true},
		{"a successor of another form", prev, IndexChange{Withdraw: []release.Withdrawal{{Version: "0.74.2", Successor: "0.80.0"}}}, now, "same form", true},
		{"a successor of a defunct form", prev, IndexChange{Withdraw: []release.Withdrawal{{Version: "0.72.0", Successor: "0.73.1"}}}, now, "defunct", true},
		{"tombstone", prev, IndexChange{Defunct: map[int]time.Time{1: day}}, now,
			"form 0 0.73.1 defunct 2026-12-31\nform 1 0.74.2 defunct 2027-01-14\nform 2 0.80.0 live\n" + releases + withdrawn, false},
		{"tombstone twice", prev, IndexChange{Defunct: map[int]time.Time{0: day}}, now, "already", true},
		{"tombstone of no form", prev, IndexChange{Defunct: map[int]time.Time{7: day}}, now, "no form 7", true},
		{"a clock behind the served index", prev, IndexChange{Version: "0.74.3", Form: 1}, time.Unix(1000, 0), "clock", true},
		{"not a version", nil, IndexChange{Version: "latest", Form: 1}, now, "not a version", true},
		{"reads an older form", prev, IndexChange{Version: "0.80.1", Form: 2, ReadsSince: 1}, now,
			"form 0 0.73.1 defunct 2026-12-31\nform 1 0.74.2 live\nform 2 0.80.1 live\n" + releases + "release 0.80.1 2 1\n" + withdrawn, false},
		{"reads a newer form", prev, IndexChange{Version: "0.80.1", Form: 2, ReadsSince: 3}, now, "not a range", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			digest := ""
			if tc.prev != nil {
				digest = prevDigest
			}
			ix, err := UpdateIndex(tc.prev, digest, tc.ch, tc.now)
			if tc.err {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("want an error with %q, got %v", tc.want, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want := "issued " + "2000\n" + tc.want
			if tc.prev != nil {
				want = "issued 2000\nprevious " + prevDigest + "\n" + tc.want
			}
			if got := string(ix.Bytes()); got != want {
				t.Errorf("got\n%s\nwant\n%s", got, want)
			}
		})
	}
}

// VerifyPointers checks LATEST and, when served, the index: signed by a trusted key, not issued in
// the future, naming LATEST's version by a release line, and not withdrawing it.
func TestVerifyPointers(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	keys := release.Keys{pub}
	site := func(t *testing.T, index string, k ed25519.PrivateKey) string {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "0.74.1"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "0.74.1", "SHA256SUMS"), []byte(strings.Repeat("0", 64)+"  x.tar.gz\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := Sign(dir, "0.74.1", priv, true, time.Now()); err != nil {
			t.Fatal(err)
		}
		if index != "" {
			ix, err := release.ParseIndex([]byte(index))
			if err != nil {
				t.Fatal(err)
			}
			if err := WriteIndex(dir, ix, k); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	future := strings.Replace("issued N\n", "N", strconv.FormatInt(time.Now().Add(48*time.Hour).Unix(), 10), 1)
	for _, tc := range []struct {
		name, index string
		key         ed25519.PrivateKey
		err         string
		hasIndex    bool
	}{
		{"no index", "", priv, "", false},
		{"an index", "issued 100\nform 1 0.74.1 live\nrelease 0.74.1 1 1\n", priv, "", true},
		{"no release line for LATEST", "issued 100\nform 1 0.74.0 live\nrelease 0.74.0 1 1\n", priv, "no release line", false},
		{"withdraws LATEST", "issued 100\nwithdrawn 0.74.1 0.74.2\n", priv, "withdraws", false},
		{"another key", "issued 100\n", other, "trusted", false},
		{"from the future", future, priv, "future", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l, ix, err := VerifyPointers(context.Background(), SiteFetcher(site(t, tc.index, tc.key), nil), keys)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("want an error with %q, got %v", tc.err, err)
				}
				return
			}
			if err != nil || l.Version != "0.74.1" || (ix != nil) != tc.hasIndex {
				t.Fatalf("got %+v, %+v, %v", l, ix, err)
			}
		})
	}
}

// A site takes an index only when it was made from the one it serves and is newer, or is that very
// one: two changes signed from the same served index cannot both land, so neither drops the other's.
func TestFollowsServed(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	keys := release.Keys{pub}
	served := t.TempDir()
	ctx := context.Background()
	get := SiteFetcher(served, nil)
	first, err := UpdateIndex(nil, "", IndexChange{Version: "0.74.0", Form: 1}, time.Unix(100, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := FollowsServed(ctx, get, keys, first); err != nil {
		t.Errorf("a first index on a site with none: %v", err)
	}
	if err := WriteIndex(served, first, priv); err != nil {
		t.Fatal(err)
	}
	prev, digest, err := ReadIndex(ctx, get, keys)
	if err != nil || digest != release.IndexDigest(first.Bytes()) {
		t.Fatalf("read back: %v (%s)", err, digest)
	}
	mk := func(ch IndexChange, at int64) *release.Index {
		ix, err := UpdateIndex(prev, digest, ch, time.Unix(at, 0))
		if err != nil {
			t.Fatal(err)
		}
		return ix
	}
	// Two operators sign from the same served index: a release, and a withdrawal.
	publish := mk(IndexChange{Version: "0.74.1", Form: 1}, 101)
	withdraw := mk(IndexChange{Version: "0.74.2", Form: 1}, 102)
	stale := *publish
	stale.Issued = time.Unix(99, 0)
	unchained := *publish
	unchained.Previous = ""
	for _, tc := range []struct {
		name string
		ix   *release.Index
		err  string
	}{
		{"made from the served one", publish, ""},
		{"the served one itself", first, ""},
		{"made from it but older", &stale, "stale index"},
		{"names no previous", &unchained, "another index"},
	} {
		err := FollowsServed(ctx, get, keys, tc.ix)
		if tc.err == "" && err != nil || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.err)
		}
	}
	if err := WriteIndex(served, publish, priv); err != nil {
		t.Fatal(err)
	}
	if err := FollowsServed(ctx, get, keys, withdraw); err == nil || !strings.Contains(err.Error(), "signed meanwhile") {
		t.Errorf("the second change signed from the same index replaced the first: %v", err)
	}
	// A site with no index takes no index made from one.
	if err := FollowsServed(ctx, SiteFetcher(t.TempDir(), nil), keys, publish); err == nil {
		t.Error("an index made from another was taken by a site with none")
	}
}

// A served pair that does not verify (an upload cut between INDEX and INDEX.sig, or INDEX.sig
// alone) is ErrServedUnverified: no index follows it but by the kept copy of the last served
// index that verified, and only an index made from that copy and issued after it.
func TestServedUnverifiedAndKept(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	keys := release.Keys{pub}
	ctx := context.Background()
	first, err := UpdateIndex(nil, "", IndexChange{Version: "0.74.0", Form: 1}, time.Unix(100, 0))
	if err != nil {
		t.Fatal(err)
	}
	kept := first.Bytes()
	keptSig := release.Sign(priv, kept)
	next, err := UpdateIndex(first, release.IndexDigest(kept), IndexChange{Version: "0.74.1", Form: 1}, time.Unix(101, 0))
	if err != nil {
		t.Fatal(err)
	}
	other, err := UpdateIndex(nil, "", IndexChange{Version: "0.74.2", Form: 1}, time.Unix(102, 0))
	if err != nil {
		t.Fatal(err)
	}
	stale, err := UpdateIndex(first, release.IndexDigest(kept), IndexChange{Version: "0.74.1", Form: 1}, time.Unix(100, 0).Add(-time.Second))
	if err == nil {
		t.Fatalf("an index issued before the one it was made from: %s", stale.Bytes())
	}
	for _, tc := range []struct {
		name  string
		files map[string][]byte // under latest/
	}{
		{"INDEX new, INDEX.sig old", map[string][]byte{"INDEX": next.Bytes(), "INDEX.sig": keptSig}},
		{"INDEX.sig alone", map[string][]byte{"INDEX.sig": keptSig}},
		{"INDEX alone", map[string][]byte{"INDEX": kept}},
		{"INDEX garbage, signed", map[string][]byte{"INDEX": []byte("garbage\n"), "INDEX.sig": release.Sign(priv, []byte("garbage\n"))}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			site := t.TempDir()
			if err := os.MkdirAll(filepath.Join(site, "latest"), 0o755); err != nil {
				t.Fatal(err)
			}
			for n, b := range tc.files {
				if err := os.WriteFile(filepath.Join(site, "latest", n), b, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if err := FollowsServed(ctx, SiteFetcher(site, nil), keys, next); !errors.Is(err, ErrServedUnverified) {
				t.Errorf("want ErrServedUnverified, got %v", err)
			}
		})
	}
	for _, tc := range []struct {
		name    string
		kept    []byte
		keptSig []byte
		ix      *release.Index
		err     string
	}{
		{"made from the kept copy", kept, keptSig, next, ""},
		{"the kept copy itself", kept, keptSig, first, ""},
		{"made from another", kept, keptSig, other, "another index"},
		{"a kept copy that does not verify", kept, release.Sign(priv, []byte("x")), next, "the kept index"},
	} {
		err := FollowsKept(tc.kept, tc.keptSig, keys, tc.ix)
		if tc.err == "" && err != nil || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.err)
		}
	}
}
