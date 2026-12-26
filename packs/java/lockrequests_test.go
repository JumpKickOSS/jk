package javapack_test

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/protocol"
)

// TestJavaColdLockRequests locks a small project with nothing on the machine (an empty store and Maven
// repository) against a stand-in for the default repositories, and counts what each host is asked:
// Maven Central and its mirror serve what the test's seed holds, and Google's repository and
// jumpkick.build, which the project has nothing from, are asked nothing.
func TestJavaColdLockRequests(t *testing.T) {
	f := setup(t)
	dir := fixture(t)
	cold := t.TempDir()
	var mu sync.Mutex
	asked := map[string]int{}
	files := map[string]int{}
	online := func(c *pack.Config) {
		c.PackCaches = filepath.Join(cold, "packs")
		c.Fetch = func(_ context.Context, dir string, p protocol.FetchParams) (protocol.FetchResult, error) {
			u, err := url.Parse(p.URL)
			if err != nil {
				return protocol.FetchResult{}, err
			}
			mu.Lock()
			asked[u.Hostname()]++
			files[u.Hostname()+u.Path]++
			mu.Unlock()
			_, rel, ok := strings.Cut(u.Path, "/maven2/")
			if host := u.Hostname(); !ok || host != "repo.maven.apache.org" && host != "maven-central.storage-download.googleapis.com" {
				return protocol.FetchResult{NotFound: true}, nil
			}
			if file, sum := strings.CutSuffix(rel, ".sha1"); sum { // published beside every file; the seed keeps some
				got, err := centralFromSeed(f.stores, dir, file)
				if err != nil || got.NotFound {
					return got, err
				}
				b, err := os.ReadFile(got.Path)
				if err != nil {
					return protocol.FetchResult{}, err
				}
				s := sha1.Sum(b)
				return got, os.WriteFile(got.Path, []byte(hex.EncodeToString(s[:])), 0o644)
			}
			return centralFromSeed(f.stores, dir, rel)
		}
		c.Env = func() []string {
			var out []string
			for _, kv := range f.env() {
				if k, _, _ := strings.Cut(kv, "="); k != "JK_PACK_JAVA_OFFLINE" && k != "JK_STORE_DIR" && k != "JK_M2_LOCAL" && k != "JK_CACHE_DIR" {
					out = append(out, kv)
				}
			}
			return append(out, "JK_STORE_DIR="+filepath.Join(cold, "store"), "JK_M2_LOCAL="+filepath.Join(cold, "m2"), "JK_CACHE_DIR="+filepath.Join(cold, "cache"))
		}
	}
	b := newBuilder(t, f, dir, online)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if _, err := b.m.Plan(ctx, pack.PlanRequest{Verb: "lock", Members: []pack.Member{b.member}, ResolveMode: protocol.ResolveLock, ResolveOnly: true}); err != nil {
		t.Fatalf("lock: %v (asked %v)", err, asked)
	}
	mu.Lock()
	defer mu.Unlock()
	total, twice := 0, 0
	for _, n := range asked {
		total += n
	}
	for file, n := range files {
		if n > 1 {
			twice += n - 1
			t.Logf("asked %d times: %s", n, file)
		}
	}
	t.Logf("a cold lock asks %d requests, %d of them again: %v", total, twice, asked)
	if total == 0 {
		t.Fatal("the lock asked nothing: it was not cold")
	}
	for host := range asked {
		if host == "dl.google.com" || host == "maven.google.com" || host == "jumpkick.build" {
			t.Errorf("%s was asked %d times for a project that uses nothing of it", host, asked[host])
		}
	}
}
