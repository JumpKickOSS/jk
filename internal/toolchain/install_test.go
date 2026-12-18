package toolchain

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func toolArchive(t *testing.T, version string) []byte {
	return tarGz(t, dir("tool-"+version+"/"), exe("tool-"+version+"/bin/tool", "tool "+version), file("tool-"+version+"/VERSION", version))
}

func TestInstallVerifiesAndPlaces(t *testing.T) {
	srv := newServer(t)
	data := toolArchive(t, "1.0.0")
	url := srv.put("/tool-1.0.0.tar.gz", data)
	s, _ := newSvc(t, linuxAMD, nil)
	var phases []string
	var mu sync.Mutex
	s.progress = func(p Progress) {
		mu.Lock()
		defer mu.Unlock()
		if len(phases) == 0 || phases[len(phases)-1] != p.Phase {
			phases = append(phases, p.Phase)
		}
	}
	// The tree is made durable whole, marker included, before it takes its install name.
	var synced []string
	s.store.sync = func(dir string) error {
		if _, err := os.Stat(filepath.Join(s.Root(), "tool", "1.0.0")); err == nil {
			t.Error("synced after the tree took its name")
		}
		if _, err := readMarker(dir); err != nil {
			t.Errorf("synced without the marker: %v", err)
		}
		synced = append(synced, dir)
		return nil
	}
	e := Entry{Version: "1.0.0", Platform: linuxAMD, URL: url, SHA256: sha(data), Archive: ArchiveTarGz, StripComponents: 1}
	inst, err := s.Install(context.Background(), "tool", e, InstallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(synced) != 1 {
		t.Errorf("synced %d trees, want 1", len(synced))
	}
	if inst.Token() != "toolchain:tool:1.0.0" || !inst.Managed || inst.SHA256 != sha(data) {
		t.Fatalf("install = %+v", inst)
	}
	if want := filepath.Join(s.Root(), "tool", "1.0.0"); inst.Home != want {
		t.Fatalf("home %s want %s", inst.Home, want)
	}
	if got := readAll(t, filepath.Join(inst.Home, "bin", "tool")); got != "tool 1.0.0" {
		t.Fatal(got)
	}
	m, err := readMarker(inst.Root)
	if err != nil || m.Identity != "1.0.0" || m.URL != url {
		t.Fatalf("marker %+v %v", m, err)
	}
	if !slices.Equal(phases, []string{"download", "verify", "unpack", "installed"}) {
		t.Errorf("phases %v", phases)
	}
	// Installed: no second download.
	if _, err := s.Install(context.Background(), "tool", e, InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	if n := srv.count("/tool-1.0.0.tar.gz"); n != 1 {
		t.Fatalf("%d downloads", n)
	}
	// Scratch is gone.
	for _, d := range []string{stageDir, downloadsDir} {
		entries, _ := os.ReadDir(filepath.Join(s.Root(), d))
		if len(entries) != 0 {
			t.Errorf("%s left %d entries", d, len(entries))
		}
	}
	if fi, err := os.Stat(s.Root()); err == nil && fi.Mode().Perm() != 0o700 && os.PathSeparator == '/' {
		t.Errorf("store root mode %v", fi.Mode())
	}
}

func TestInstallDigestMismatch(t *testing.T) {
	srv := newServer(t)
	url := srv.put("/t.tar.gz", toolArchive(t, "1.0.0"))
	s, _ := newSvc(t, linuxAMD, nil)
	e := Entry{Version: "1.0.0", Platform: linuxAMD, URL: url, SHA256: strings.Repeat("0", 64), Archive: ArchiveTarGz}
	_, err := s.Install(context.Background(), "tool", e, InstallOptions{})
	if !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("err %v", err)
	}
	if n := srv.count("/t.tar.gz"); n != 2 {
		t.Errorf("%d downloads, want 2 (one fresh retry)", n)
	}
	if _, ok := s.Lookup("tool", "1.0.0"); ok {
		t.Error("installed anyway")
	}
	if _, err := os.Stat(filepath.Join(s.Root(), "tool", "1.0.0")); err == nil {
		t.Error("tree exists")
	}
}

func TestInstallConcurrent(t *testing.T) {
	srv := newServer(t)
	data := toolArchive(t, "2.0.0")
	url := srv.put("/t.tar.gz", data)
	s1, _ := newSvc(t, linuxAMD, nil)
	// A second service over the same root stands in for another process: its lock files are
	// separate open files, which flock and LockFileEx treat as separate holders.
	s2, err := New(Config{Sync: noSync, Root: s1.Root(), Platform: linuxAMD})
	if err != nil {
		t.Fatal(err)
	}
	e := Entry{Version: "2.0.0", Platform: linuxAMD, URL: url, SHA256: sha(data), Archive: ArchiveTarGz, StripComponents: 1}
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := range 4 {
		svc := s1
		if i%2 == 1 {
			svc = s2
		}
		wg.Go(func() {
			inst, err := svc.Install(context.Background(), "tool", e, InstallOptions{})
			if err == nil && readAll(t, filepath.Join(inst.Home, "bin", "tool")) != "tool 2.0.0" {
				err = fmt.Errorf("bad tree")
			}
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	if n := srv.count("/t.tar.gz"); n != 1 {
		t.Fatalf("%d downloads, want 1", n)
	}
}

func TestInstallLockWaitHonoursContext(t *testing.T) {
	s, _ := newSvc(t, linuxAMD, nil)
	release, err := s.store.lock(context.Background(), "tool", "9")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err = s.Install(ctx, "tool", Entry{Version: "9", URL: "http://127.0.0.1:1/x", SHA256: strings.Repeat("a", 64), Archive: ArchiveTarGz}, InstallOptions{})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err %v", err)
	}
}

// A waiter that gives up leaves nothing held: once the holder lets go, the lock is free again.
func TestLockWaitGivenUpReleases(t *testing.T) {
	s, _ := newSvc(t, linuxAMD, nil)
	release, err := s.store.lock(context.Background(), "tool", "9")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.store.waiting = cancel
	if _, err := s.store.lock(ctx, "tool", "9"); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
	release()
	time.Sleep(200 * time.Millisecond) // the abandoned wait takes the lock now, ahead of the check
	deadline := time.Now().Add(10 * time.Second)
	for {
		if r, ok := s.store.tryLockNow("tool", "9"); ok {
			r()
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the abandoned wait still holds the lock")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A waiter takes the lock when the holder lets go, not at a poll of its own: it sits blocked in
// the kernel on the lock while the holder has it (Linux lists it as a queued waiter), so the
// release is what wakes it. No wall-clock bound: a starved machine only makes it slower. Off Linux
// the queue is not observable and the test proves only that the waiter gets the lock after the
// release.
func TestLockWaiterWakesOnRelease(t *testing.T) {
	t.Parallel()
	s, _ := newSvc(t, linuxAMD, nil)
	release, err := s.store.lock(context.Background(), "tool", "w")
	if err != nil {
		t.Fatal(err)
	}
	waiting := make(chan struct{})
	s.store.waiting = func() { close(waiting) }
	got := make(chan error, 1)
	go func() {
		r, err := s.store.lock(context.Background(), "tool", "w")
		if err == nil {
			r()
		}
		got <- err
	}()
	<-waiting
	path := filepath.Join(s.Root(), locksDir, "tool", "w.lock")
	if _, known := queuedOnLock(t, path); known {
		// The waiter reaches the kernel's queue on its own goroutine soon after it says it waits;
		// a poller never does. The minute is a liveness bound only, for a mutation to end on.
		never := time.After(time.Minute)
		for {
			if queued, _ := queuedOnLock(t, path); queued {
				break
			}
			select {
			case err := <-got:
				t.Fatalf("the waiter returned (%v) while the lock was held", err)
			case <-never:
				t.Fatal("the waiter never blocked on the lock")
			case <-time.After(time.Millisecond):
			}
		}
	}
	select {
	case err := <-got:
		t.Fatalf("the waiter returned (%v) while the lock was held", err)
	default:
	}
	release()
	if err := <-got; err != nil {
		t.Fatal(err)
	}
}

func TestDownloadResumesWithinOneInstall(t *testing.T) {
	srv := newServer(t)
	data := toolArchive(t, "3.0.0")
	url := srv.put("/t.tar.gz", data)
	srv.fail("/t.tar.gz", fault{cutAfter: len(data) / 2})
	s, c := newSvc(t, linuxAMD, nil)
	e := Entry{Version: "3.0.0", Platform: linuxAMD, URL: url, SHA256: sha(data), SizeBytes: int64(len(data)), Archive: ArchiveTarGz, StripComponents: 1}
	if _, err := s.Install(context.Background(), "tool", e, InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	if srv.count("/t.tar.gz") != 2 || srv.ranges.Load() != 1 {
		t.Fatalf("hits %d ranges %d", srv.count("/t.tar.gz"), srv.ranges.Load())
	}
	if len(c.sleeps()) != 1 {
		t.Errorf("sleeps %v", c.sleeps())
	}
}

func TestDownloadResumesAcrossInstalls(t *testing.T) {
	srv := newServer(t)
	data := toolArchive(t, "4.0.0")
	url := srv.put("/t.tar.gz", data)
	srv.fail("/t.tar.gz", fault{cutAfter: len(data) / 3})
	s, _ := newSvc(t, linuxAMD, nil)
	s.retryPolicy.Attempts = 1 // the first install gives up, leaving its partial
	e := Entry{Version: "4.0.0", Platform: linuxAMD, URL: url, SHA256: sha(data), Archive: ArchiveTarGz, StripComponents: 1}
	if _, err := s.Install(context.Background(), "tool", e, InstallOptions{}); err == nil {
		t.Fatal("interrupted download succeeded")
	}
	part := filepath.Join(s.Root(), downloadsDir, sha(data)+".part")
	fi, err := os.Stat(part)
	if err != nil || fi.Size() != int64(len(data)/3) {
		t.Fatalf("partial: %v %v", fi, err)
	}
	if _, err := s.Install(context.Background(), "tool", e, InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	if srv.ranges.Load() != 1 {
		t.Fatalf("resume did not ask for a range")
	}
}

func TestDownloadServerIgnoresRange(t *testing.T) {
	srv := newServer(t)
	data := toolArchive(t, "5.0.0")
	url := srv.put("/t.tar.gz", data)
	s, _ := newSvc(t, linuxAMD, nil)
	// A partial of the right URL from an earlier run, but the server will send everything.
	dl, _ := s.store.mkdir(downloadsDir)
	part := filepath.Join(dl, sha(data)+".part")
	os.WriteFile(part, data[:10], 0o600)
	s.writeJSON(part+".meta", partMeta{URL: url})
	srv.fail("/t.tar.gz", fault{ignoreRng: true})
	e := Entry{Version: "5.0.0", Platform: linuxAMD, URL: url, SHA256: sha(data), Archive: ArchiveTarGz, StripComponents: 1}
	if _, err := s.Install(context.Background(), "tool", e, InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	// A stale partial whose meta names another URL is discarded, not resumed.
	os.WriteFile(part, []byte("garbage"), 0o600)
	s.writeJSON(part+".meta", partMeta{URL: url + "?old"})
	if _, err := s.download(context.Background(), url, part, 0, nil); err != nil {
		t.Fatal(err)
	}
	if readAll(t, part) != string(data) {
		t.Fatal("stale partial resumed")
	}
}

func TestRetryPolicy(t *testing.T) {
	srv := newServer(t)
	data := toolArchive(t, "6.0.0")
	url := srv.put("/t.tar.gz", data)
	srv.fail("/t.tar.gz", fault{status: 429, retryAfter: "3"}, fault{status: 503})
	s, c := newSvc(t, linuxAMD, nil)
	e := Entry{Version: "6.0.0", Platform: linuxAMD, URL: url, SHA256: sha(data), Archive: ArchiveTarGz, StripComponents: 1}
	if _, err := s.Install(context.Background(), "tool", e, InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := c.sleeps(); !slices.Equal(got, []time.Duration{3 * time.Second, time.Second}) {
		t.Fatalf("sleeps %v", got)
	}

	// A Retry-After longer than the policy allows fails at once.
	srv.put("/u.tar.gz", data)
	srv.fail("/u.tar.gz", fault{status: 429, retryAfter: "3600"})
	e.URL, e.Version = srv.URL+"/u.tar.gz", "6.0.1"
	_, err := s.Install(context.Background(), "tool", e, InstallOptions{})
	if err == nil || !strings.Contains(err.Error(), "wait 1h0m0s") || srv.count("/u.tar.gz") != 1 {
		t.Fatalf("err %v hits %d", err, srv.count("/u.tar.gz"))
	}

	// 404 is not retried.
	e.URL, e.Version = srv.URL+"/missing", "6.0.2"
	if _, err := s.Install(context.Background(), "tool", e, InstallOptions{}); err == nil || srv.count("/missing") != 1 {
		t.Fatalf("404: %v, %d hits", err, srv.count("/missing"))
	}

	// Retry-After as an HTTP date.
	srv.put("/v.tar.gz", data)
	srv.fail("/v.tar.gz", fault{status: 503, retryAfter: c.now().Add(7 * time.Second).UTC().Format(http.TimeFormat)})
	e.URL, e.Version = srv.URL+"/v.tar.gz", "6.0.3"
	before := len(c.sleeps())
	if _, err := s.Install(context.Background(), "tool", e, InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := c.sleeps()[before:]; len(got) != 1 || got[0] != 7*time.Second {
		t.Fatalf("date Retry-After slept %v", got)
	}
}

func TestUnverifiedConsent(t *testing.T) {
	srv := newServer(t)
	data := toolArchive(t, "3.6.3")
	url := srv.put("/m.tar.gz", data)
	s, _ := newSvc(t, linuxAMD, nil)
	e := Entry{Version: "3.6.3", Platform: linuxAMD, URL: url, Archive: ArchiveTarGz, StripComponents: 1}
	if _, err := s.Install(context.Background(), "maven", e, InstallOptions{}); !errors.Is(err, ErrUnverified) {
		t.Fatalf("err %v", err)
	}
	if srv.count("/m.tar.gz") != 0 {
		t.Fatal("downloaded before consent")
	}
	inst, err := s.Install(context.Background(), "maven", e, InstallOptions{AcceptUnverified: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := s.store.accepted("maven", "3.6.3"); got != sha(data) {
		t.Fatalf("accepted record %q", got)
	}
	if m, _ := readMarker(inst.Root); !m.Unverified {
		t.Error("marker does not say unverified")
	}
	// Reinstall verifies against the record, without consent.
	if err := s.Uninstall(context.Background(), "maven", "3.6.3"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Install(context.Background(), "maven", e, InstallOptions{}); err != nil {
		t.Fatalf("reinstall against the record: %v", err)
	}
	s.Uninstall(context.Background(), "maven", "3.6.3")
	srv.put("/m.tar.gz", toolArchive(t, "3.6.3-tampered"))
	if _, err := s.Install(context.Background(), "maven", e, InstallOptions{}); !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("tampered: %v", err)
	}
}

func TestChecksumFileAndSignature(t *testing.T) {
	srv := newServer(t)
	data := toolArchive(t, "24.21.0")
	url := srv.put("/dist/v24.21.0/node-v24.21.0-linux-x64.tar.gz", data)
	sums := fmt.Sprintf("%s  node-v24.21.0-darwin-arm64.tar.gz\n%s  node-v24.21.0-linux-x64.tar.gz\n", strings.Repeat("1", 64), sha(data))
	sumsURL := srv.put("/dist/v24.21.0/SHASUMS256.txt", []byte(sums))
	pub, priv, _ := ed25519.GenerateKey(nil)
	srv.put("/dist/v24.21.0/SHASUMS256.txt.sig", ed25519.Sign(priv, []byte(sums)))
	srv.put("/dist/v24.21.0/bad.sig", []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(priv, []byte("other")))))

	s, _ := newSvc(t, linuxAMD, nil)
	e := Entry{Version: "24.21.0", Platform: linuxAMD, URL: url, ChecksumURL: sumsURL, Archive: ArchiveTarGz, StripComponents: 1,
		Signature: &Signature{Alg: "ed25519", URL: sumsURL + ".sig", PublicKey: base64.StdEncoding.EncodeToString(pub)}}
	inst, err := s.Install(context.Background(), "runtime", e, InstallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if inst.SHA256 != sha(data) {
		t.Fatal(inst.SHA256)
	}
	e.Version = "24.21.1" // a fresh identity, so the install runs again
	e.Signature.URL = srv.URL + "/dist/v24.21.0/bad.sig"
	if _, err := s.Install(context.Background(), "runtime", e, InstallOptions{}); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("bad signature: %v", err)
	}
	// An inline digest that disagrees with the checksum file.
	e.Signature = nil
	e.SHA256 = strings.Repeat("2", 64)
	if _, err := s.Install(context.Background(), "runtime", e, InstallOptions{}); !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("disagreeing digest: %v", err)
	}
	if _, err := findChecksum([]byte(sha(data)+"\n"), "anything"); err != nil {
		t.Errorf("bare digest file: %v", err)
	}
}

func TestInstallRefusesBadTrees(t *testing.T) {
	srv := newServer(t)
	s, _ := newSvc(t, linuxAMD, nil)
	if err := s.Register(Descriptor{Kind: "rt", Inspect: Inspection{Markers: []string{"bin/rt{exe}"}}}); err != nil {
		t.Fatal(err)
	}
	// The archive's own marker file would forge a complete install.
	forged := tarGz(t, file(markerName, `{"kind":"rt"}`), exe("bin/rt", "x"))
	e := Entry{Version: "1", Platform: linuxAMD, URL: srv.put("/f.tgz", forged), SHA256: sha(forged), Archive: ArchiveTarGz}
	if _, err := s.Install(context.Background(), "rt", e, InstallOptions{}); !errors.Is(err, ErrUnsafeArchive) {
		t.Fatalf("forged marker: %v", err)
	}
	// A tree without the descriptor's markers is not an install of the kind.
	empty := tarGz(t, file("README", "x"))
	e = Entry{Version: "2", Platform: linuxAMD, URL: srv.put("/e.tgz", empty), SHA256: sha(empty), Archive: ArchiveTarGz}
	if _, err := s.Install(context.Background(), "rt", e, InstallOptions{}); err == nil || !strings.Contains(err.Error(), "bin/rt") {
		t.Fatalf("missing marker: %v", err)
	}
	// A home subdir that is not there.
	ok := tarGz(t, exe("bin/rt", "x"))
	e = Entry{Version: "3", Platform: linuxAMD, URL: srv.put("/o.tgz", ok), SHA256: sha(ok), Archive: ArchiveTarGz, HomeSubdir: "Contents/Home"}
	if _, err := s.Install(context.Background(), "rt", e, InstallOptions{}); err == nil {
		t.Fatal("missing home subdir accepted")
	}
	if got := s.Managed("rt"); len(got) != 0 {
		t.Fatalf("installed %v", got)
	}
}

func TestUninstallAndGC(t *testing.T) {
	srv := newServer(t)
	s, c := newSvc(t, linuxAMD, nil)
	install := func(v string) Installed {
		data := toolArchive(t, v)
		e := Entry{Version: v, Platform: linuxAMD, URL: srv.put("/"+v, data), SHA256: sha(data), Archive: ArchiveTarGz, StripComponents: 1}
		inst, err := s.Install(context.Background(), "tool", e, InstallOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return inst
	}
	a, b, k := install("1.0.0"), install("2.0.0"), install("3.0.0")
	c.advance(30 * 24 * time.Hour)
	s.Touch(b) // b used recently
	c.advance(40 * 24 * time.Hour)
	// A stale stage and an old partial download.
	os.MkdirAll(filepath.Join(s.Root(), stageDir, "tool-x-old"), 0o700)
	os.WriteFile(filepath.Join(s.Root(), downloadsDir, "old.part"), []byte("x"), 0o600)
	old := c.now().Add(-30 * 24 * time.Hour)
	os.Chtimes(filepath.Join(s.Root(), stageDir, "tool-x-old"), old, old)
	os.Chtimes(filepath.Join(s.Root(), downloadsDir, "old.part"), old, old)

	keep := func(i Installed) bool { return i.Identity == k.Identity }
	dry, err := s.GC(context.Background(), GCOptions{Unused: 60 * 24 * time.Hour, Keep: keep, DryRun: true})
	if err != nil || len(dry.Removed) != 1 || dry.Removed[0].Identity != a.Identity {
		t.Fatalf("dry run %+v %v", dry, err)
	}
	if _, ok := s.Lookup("tool", a.Identity); !ok {
		t.Fatal("dry run removed")
	}
	rep, err := s.GC(context.Background(), GCOptions{Unused: 60 * 24 * time.Hour, Keep: keep})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Removed) != 1 || rep.Removed[0].Identity != "1.0.0" {
		t.Fatalf("removed %+v", rep.Removed)
	}
	if len(rep.Scratch) != 2 {
		t.Errorf("scratch %v", rep.Scratch)
	}
	var left []string
	for _, i := range s.Managed("tool") {
		left = append(left, i.Identity)
	}
	if !slices.Equal(left, []string{"3.0.0", "2.0.0"}) {
		t.Fatalf("left %v", left)
	}
	if err := s.Uninstall(context.Background(), "tool", "2.0.0"); err != nil {
		t.Fatal(err)
	}
	if err := s.Uninstall(context.Background(), "tool", "2.0.0"); !errors.Is(err, ErrNotManaged) {
		t.Fatalf("second uninstall: %v", err)
	}
	if err := s.Uninstall(context.Background(), "tool", "../escape"); err == nil {
		t.Fatal("path identity accepted")
	}
	// A directory without a marker (someone else's) is never removed.
	foreign := filepath.Join(s.Root(), "tool", "9.9.9")
	os.MkdirAll(foreign, 0o755)
	if err := s.Uninstall(context.Background(), "tool", "9.9.9"); !errors.Is(err, ErrNotManaged) {
		t.Fatalf("foreign: %v", err)
	}
	if _, err := os.Stat(foreign); err != nil {
		t.Fatal("foreign dir removed")
	}
}

func TestEnsureTool(t *testing.T) {
	srv := newServer(t)
	data := tarGz(t, exe("protoc/bin/protoc", "protoc"))
	tool := Tool{Kind: "protoc", Version: "29.3", Builds: []Entry{
		{Platform: Platform{OS: "darwin", Arch: "arm64"}, URL: srv.put("/mac", []byte("mac")), SHA256: sha([]byte("mac")), Archive: ArchiveZip},
		{Platform: Platform{OS: "linux", Arch: "amd64"}, URL: srv.put("/linux", data), SHA256: sha(data), Archive: ArchiveTarGz, StripComponents: 1},
	}}
	s, _ := newSvc(t, linuxAMD, nil)
	inst, pin, err := s.EnsureTool(context.Background(), tool, InstallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if inst.Token() != "toolchain:protoc:29.3" || readAll(t, filepath.Join(inst.Home, "bin", "protoc")) != "protoc" {
		t.Fatalf("%+v", inst)
	}
	if len(pin.SHA256) != 2 || pin.SHA256["linux-amd64"] != sha(data) || !pin.Exact {
		t.Fatalf("pin %+v", pin)
	}
	if srv.count("/mac") != 0 {
		t.Error("downloaded another platform's build")
	}
	if _, err := s.VerifyPin(context.Background(), pin); err != nil {
		t.Fatalf("verify: %v", err)
	}
	pin.SHA256["linux-amd64"] = strings.Repeat("f", 64)
	if _, err := s.VerifyPin(context.Background(), pin); !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("verify tampered pin: %v", err)
	}
	win, _ := newSvc(t, Platform{OS: "windows", Arch: "amd64"}, nil)
	if _, _, err := win.EnsureTool(context.Background(), tool, InstallOptions{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no build: %v", err)
	}
}

// Over plain http the checksum file is as open to change as the archive beside it: an archive
// is believed only when the entry's own sha256, a recorded digest, a signature or https vouches
// for it (review C15).
func TestPlainHTTPNeedsSomethingToVouch(t *testing.T) {
	old := plainHTTPAllowed
	plainHTTPAllowed = func(string) bool { return false } // the test server's loopback counts as remote
	t.Cleanup(func() { plainHTTPAllowed = old })
	srv := newServer(t)
	data := toolArchive(t, "1.0.0")
	url := srv.put("/t-1.0.0.tar.gz", data)
	sumsURL := srv.put("/SHASUMS256.txt", []byte(sha(data)+"  t-1.0.0.tar.gz\n"))
	s, _ := newSvc(t, linuxAMD, nil)
	base := Entry{Version: "1.0.0", Platform: linuxAMD, URL: url, Archive: ArchiveTarGz, StripComponents: 1}

	e := base
	e.ChecksumURL = sumsURL
	if _, err := s.Install(context.Background(), "tool", e, InstallOptions{}); !errors.Is(err, ErrInsecure) {
		t.Fatalf("unsigned plain-http checksum: %v", err)
	}
	if _, err := s.Install(context.Background(), "tool", base, InstallOptions{AcceptUnverified: true}); !errors.Is(err, ErrInsecure) {
		t.Fatalf("consent over plain http: %v", err)
	}
	if srv.count("/t-1.0.0.tar.gz") != 0 {
		t.Fatal("downloaded an archive nothing vouched for")
	}
	e = base
	e.SHA256 = sha(data)
	if _, err := s.Install(context.Background(), "tool", e, InstallOptions{}); err != nil {
		t.Fatalf("the entry's own sha256 vouches: %v", err)
	}
}

// An install whose marker this jk does not read (another jk's format sharing the home, or a
// damaged one) is no install: the next install takes its place instead of failing on it.
func TestInstallOverAMarkerItDoesNotRead(t *testing.T) {
	for _, marker := range []string{`{"kind": 7}`, "not json", `{"kind":"tool","identity":"9.9.9"}`} {
		srv := newServer(t)
		data := toolArchive(t, "1.0.0")
		url := srv.put("/tool-1.0.0.tar.gz", data)
		s, _ := newSvc(t, linuxAMD, nil)
		old := filepath.Join(s.Root(), "tool", "1.0.0")
		if err := os.MkdirAll(filepath.Join(old, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(old, markerName), []byte(marker), 0o644); err != nil {
			t.Fatal(err)
		}
		e := Entry{Version: "1.0.0", Platform: linuxAMD, URL: url, SHA256: sha(data), Archive: ArchiveTarGz, StripComponents: 1}
		inst, err := s.Install(context.Background(), "tool", e, InstallOptions{})
		if err != nil {
			t.Fatalf("marker %q: %v", marker, err)
		}
		if got := readAll(t, filepath.Join(inst.Home, "bin", "tool")); got != "tool 1.0.0" {
			t.Fatalf("marker %q: %s", marker, got)
		}
	}
}
