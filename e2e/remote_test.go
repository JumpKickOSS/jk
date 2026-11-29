package e2e

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"jumpkick.build/jk/internal/action/httpcache/cachetest"
)

// TestRemoteCache shares one remote cache service between two jk homes: the first builds and
// uploads in the background (and on stopping); the second, with an empty cache of its own, builds
// the same tree from the service's records and blobs, running nothing that is cached there. The
// service wants a token, which the homes send from JK_CACHE_REMOTE_TOKEN.
func TestRemoteCache(t *testing.T) {
	srv := cachetest.New()
	defer srv.Close()
	srv.Token = "tok"
	srv.DirectMin = 4096 // the linked program goes through a signed URL
	dir := fixture(t, "duo")

	a := newEnv(t)
	a.vars = append(a.vars, "JK_CACHE_REMOTE="+srv.URL, "JK_CACHE_REMOTE_WRITE=1", "JK_CACHE_REMOTE_TOKEN=tok")
	if r := a.jk(dir, "build", "-S"); r.code != 0 {
		t.Fatalf("build in the first home: %s", r)
	}
	a.stopDaemon() // flushes the uploads
	deadline := time.Now().Add(30 * time.Second)
	for srv.Records() == 0 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if srv.Records() == 0 {
		t.Fatalf("nothing was uploaded: %v", srv.Calls)
	}
	t.Logf("uploaded %d records, %d blobs; calls %v", srv.Records(), srv.Blobs(), srv.Calls)
	if err := os.RemoveAll(filepath.Join(dir, "target")); err != nil {
		t.Fatal(err)
	}

	b := newEnv(t)
	b.vars = append(b.vars, "JK_CACHE_REMOTE="+srv.URL, "JK_CACHE_REMOTE_TOKEN=tok")
	r := b.jk(dir, "-O", "jsonl", "build", "-S")
	if r.code != 0 {
		t.Fatalf("build in the second home: %s", r)
	}
	ran, hit := 0, 0
	for step, st := range stepStatuses(t, r.stdout) {
		switch st {
		case "cached":
			hit++
		case "succeeded":
			ran++
			t.Logf("ran %s", step)
		}
	}
	if hit == 0 {
		t.Fatalf("the second home took nothing from the remote cache (ran %d):\n%s", ran, r.stdout)
	}
	if ran > 0 {
		t.Errorf("the second home ran %d steps the first had cached", ran)
	}
	if !dirExists(filepath.Join(dir, "target", "app")) {
		t.Fatalf("the outputs were not restored")
	}
	before := srv.Records()
	b.stopDaemon()
	if srv.Records() != before {
		t.Errorf("a read-only home uploaded: %d records, then %d", before, srv.Records())
	}
}
