package cas

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func newStore(t *testing.T, opts ...Option) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "cas"), opts...)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// stagingFiles lists every staging file left anywhere under root.
func stagingFiles(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	filepath.WalkDir(root, func(p string, de fs.DirEntry, err error) error {
		if err == nil && !de.IsDir() && isStaging(de.Name()) {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func TestDigestParseAndFormat(t *testing.T) {
	abc := Sum([]byte("abc"))
	const abcHex = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	tests := []struct {
		in      string
		want    Digest
		wantErr bool
	}{
		{in: abcHex, want: abc},
		{in: strings.ToUpper(abcHex), want: abc},
		{in: abcHex[:63], wantErr: true},
		{in: abcHex + "0", wantErr: true},
		{in: "../" + abcHex[3:], wantErr: true},
		{in: strings.Repeat("g", 64), wantErr: true},
		{in: "", wantErr: true},
	}
	for _, tt := range tests {
		got, err := ParseDigest(tt.in)
		if tt.wantErr {
			if !errors.Is(err, ErrBadDigest) {
				t.Errorf("ParseDigest(%q) err = %v, want ErrBadDigest", tt.in, err)
			}
			if IsDigest(tt.in) {
				t.Errorf("IsDigest(%q) = true", tt.in)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Errorf("ParseDigest(%q) = %v, %v", tt.in, got, err)
		}
		if got.String() != abcHex {
			t.Errorf("String() = %s, want lowercase %s", got, abcHex)
		}
	}
	var d Digest
	if err := d.UnmarshalText([]byte(abcHex)); err != nil || d != abc {
		t.Fatalf("UnmarshalText: %v %v", d, err)
	}
	if !(Digest{}).IsZero() || abc.IsZero() {
		t.Fatal("IsZero")
	}
}

func TestPathLayoutIsTwoTwoThenRest(t *testing.T) {
	s := newStore(t)
	d := Sum([]byte("hello"))
	h := d.String()
	want := filepath.Join(s.Root(), "sha256", h[:2], h[2:4], h[4:])
	if got := s.Path(d); got != want {
		t.Fatalf("Path = %s, want %s", got, want)
	}
	back, ok := s.DigestOf(want)
	if !ok || back != d {
		t.Fatalf("DigestOf(Path) = %v %v", back, ok)
	}
	for _, p := range []string{
		filepath.Join(s.Root(), "sha256", h[:2], h[4:]),
		filepath.Join(s.Root(), "sha256", h[:2], h[2:4], ".put-x.tmp"),
		filepath.Join(s.Root(), "other", h[:2], h[2:4], h[4:]),
	} {
		if _, ok := s.DigestOf(p); ok {
			t.Errorf("DigestOf(%s) fits the layout", p)
		}
	}
}

func TestPutThenReadRoundTripAndIdempotence(t *testing.T) {
	s := newStore(t)
	payloads := [][]byte{nil, []byte("x"), bytes.Repeat([]byte("abc"), 100_000)}
	for _, p := range payloads {
		viaBytes, err := s.PutBytes(p)
		if err != nil {
			t.Fatal(err)
		}
		viaStream, err := s.Put(bytes.NewReader(p))
		if err != nil {
			t.Fatal(err)
		}
		again, err := s.PutBytes(p)
		if err != nil {
			t.Fatal(err)
		}
		if viaBytes.Digest != Sum(p) || viaStream.Digest != viaBytes.Digest || again.Digest != viaBytes.Digest {
			t.Fatalf("digests differ: %v %v %v", viaBytes.Digest, viaStream.Digest, again.Digest)
		}
		if viaStream.Size != int64(len(p)) {
			t.Fatalf("size = %d, want %d", viaStream.Size, len(p))
		}
		got, err := s.ReadAll(viaBytes.Digest)
		if err != nil || !bytes.Equal(got, p) {
			t.Fatalf("ReadAll: %v", err)
		}
		if !s.Has(viaBytes.Digest) {
			t.Fatal("Has = false after put")
		}
	}
	if left := stagingFiles(t, s.Root()); len(left) != 0 {
		t.Fatalf("staging left behind: %v", left)
	}
	u, err := s.Usage()
	if err != nil || u.Blobs != int64(len(payloads)) {
		t.Fatalf("Usage = %+v, %v", u, err)
	}
}

func TestEveryWriterStagesUnderTheShaTreeAndLeavesNothing(t *testing.T) {
	s := newStore(t)
	src := filepath.Join(t.TempDir(), "src.bin")
	writeFile(t, src, bytes.Repeat([]byte{7}, CloneMinBytes+5))
	small := filepath.Join(t.TempDir(), "small.bin")
	writeFile(t, small, []byte("small"))
	if _, err := s.Put(strings.NewReader("stream")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutFile(src); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutFile(small); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutFileTrusted(small, Sum([]byte("small"))); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(s.Root())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "sha256" {
		t.Fatalf("root holds %v, want only sha256/", entries)
	}
	if left := stagingFiles(t, s.Root()); len(left) != 0 {
		t.Fatalf("staging left behind: %v", left)
	}
}

func TestPutFileNeverSharesStorageWithSource(t *testing.T) {
	s := newStore(t)
	for _, size := range []int{10, CloneMinBytes + 1} {
		src := filepath.Join(t.TempDir(), "out.bin")
		writeFile(t, src, bytes.Repeat([]byte{1}, size))
		info, err := s.PutFile(src)
		if err != nil {
			t.Fatal(err)
		}
		a, _ := os.Stat(src)
		b, _ := os.Stat(s.Path(info.Digest))
		if os.SameFile(a, b) {
			t.Fatal("blob is a hard link to its source")
		}
		// An in-place rewrite of the source leaves the blob as stored.
		if err := os.WriteFile(src, []byte("rewritten"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := s.Verify(info.Digest); err != nil {
			t.Fatalf("blob changed with its source: %v", err)
		}
	}
}

func TestPutFileOfASourceRewrittenDuringThePutStoresTheCopyUnderItsOwnHash(t *testing.T) {
	s := newStore(t)
	src := filepath.Join(t.TempDir(), "racy.txt")
	writeFile(t, src, []byte("before"))
	testHookStaged = func() { os.WriteFile(src, []byte("after, and longer"), 0o644) }
	defer func() { testHookStaged = nil }()
	info, err := s.PutFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if info.Digest != Sum([]byte("before")) {
		t.Fatalf("stored under %s, want the hash of the bytes copied", info.Digest)
	}
	if err := s.Verify(info.Digest); err != nil {
		t.Fatal(err)
	}
}

func TestPutFileOfAStoredBlobReturnsItAndLeavesNoStaging(t *testing.T) {
	s := newStore(t)
	src := filepath.Join(t.TempDir(), "a")
	writeFile(t, src, []byte("same"))
	first, err := s.PutFile(src)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.PutFile(src)
	if err != nil || second.Digest != first.Digest {
		t.Fatalf("second put: %v %v", second, err)
	}
	if left := stagingFiles(t, s.Root()); len(left) != 0 {
		t.Fatalf("staging left behind: %v", left)
	}
}

func TestReadDetectsCorruption(t *testing.T) {
	s := newStore(t)
	info, err := s.PutBytes([]byte("pristine"))
	if err != nil {
		t.Fatal(err)
	}
	corrupt(t, s, info.Digest, []byte("tampered"))
	if _, err := s.ReadAll(info.Digest); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("ReadAll err = %v, want ErrCorrupt", err)
	}
	if err := s.Verify(info.Digest); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("Verify err = %v, want ErrCorrupt", err)
	}
	r, err := s.OpenVerified(info.Digest)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := io.ReadAll(r); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("OpenVerified read err = %v, want ErrCorrupt", err)
	}
}

func corrupt(t *testing.T, s *Store, d Digest, data []byte) {
	t.Helper()
	p := s.Path(d)
	if err := os.Chmod(p, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMissingBlob(t *testing.T) {
	s := newStore(t)
	d := Sum([]byte("never stored"))
	if s.Has(d) {
		t.Fatal("Has")
	}
	if _, err := s.Stat(d); !errors.Is(err, ErrNotFound) || !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Stat err = %v", err)
	}
	if _, err := s.ReadAll(d); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ReadAll err = %v", err)
	}
	if _, err := s.Open(d); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Open err = %v", err)
	}
	if err := s.Delete(d); err != nil {
		t.Fatalf("Delete of absent blob: %v", err)
	}
	if _, ok := s.Reuse(d); ok {
		t.Fatal("Reuse found an absent blob")
	}
}

func TestPutVerified(t *testing.T) {
	data := []byte("payload from another machine")
	tests := []struct {
		name    string
		want    Digest
		reader  io.Reader
		wantErr bool
	}{
		{name: "bytes that hash to the asked digest are stored under it", want: Sum(data), reader: bytes.NewReader(data)},
		{name: "a read of no bytes mid-stream is not the end", want: Sum(data), reader: &stutterReader{data: data}},
		{name: "bytes that hash elsewhere are refused and leave nothing", want: Sum([]byte("other")), reader: bytes.NewReader(data), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newStore(t)
			info, err := s.PutVerified(tt.reader, tt.want)
			if tt.wantErr {
				var mm *MismatchError
				if !errors.As(err, &mm) || mm.Got != Sum(data) || mm.Size != int64(len(data)) {
					t.Fatalf("err = %v, want MismatchError", err)
				}
				if u, _ := s.Usage(); u.Blobs != 0 {
					t.Fatalf("a refused blob was stored: %+v", u)
				}
				if left := stagingFiles(t, s.Root()); len(left) != 0 {
					t.Fatalf("staging left behind: %v", left)
				}
				return
			}
			if err != nil || info.Digest != tt.want || info.Size != int64(len(data)) {
				t.Fatalf("PutVerified = %+v, %v", info, err)
			}
		})
	}
}

// stutterReader yields one byte at a time with an empty read between each.
type stutterReader struct {
	data  []byte
	empty bool
}

func (r *stutterReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	r.empty = !r.empty
	if r.empty {
		return 0, nil
	}
	p[0] = r.data[0]
	r.data = r.data[1:]
	return 1, nil
}

func TestReuseRefresh(t *testing.T) {
	now := time.Now()
	clock := func() time.Time { return now }
	tests := []struct {
		name        string
		age         time.Duration
		wantRefresh bool
	}{
		{name: "a store hit refreshes a blob older than the window", age: ReuseRefresh + time.Minute, wantRefresh: true},
		{name: "within the window a store hit writes nothing", age: ReuseRefresh - time.Minute},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newStore(t, WithClock(clock))
			info, err := s.PutBytes([]byte("reused"))
			if err != nil {
				t.Fatal(err)
			}
			old := now.Add(-tt.age).Truncate(time.Second)
			if err := os.Chtimes(s.Path(info.Digest), old, old); err != nil {
				t.Fatal(err)
			}
			if _, err := s.PutBytes([]byte("reused")); err != nil {
				t.Fatal(err)
			}
			fi, _ := os.Stat(s.Path(info.Digest))
			refreshed := !fi.ModTime().Equal(old)
			if refreshed != tt.wantRefresh {
				t.Fatalf("refreshed = %v (mtime %v, old %v)", refreshed, fi.ModTime(), old)
			}
		})
	}
}

func TestConcurrentPutsOfOneBlobLandOnceAndLeaveNoStaging(t *testing.T) {
	s := newStore(t)
	payload := bytes.Repeat([]byte("concurrent"), 10_000)
	src := filepath.Join(t.TempDir(), "src")
	writeFile(t, src, payload)
	var wg sync.WaitGroup
	errs := make(chan error, 48)
	for i := 0; i < 16; i++ {
		wg.Add(3)
		go func() { defer wg.Done(); _, err := s.PutFile(src); errs <- err }()
		go func() { defer wg.Done(); _, err := s.Put(bytes.NewReader(payload)); errs <- err }()
		go func() { defer wg.Done(); _, err := s.PutFileTrusted(src, Sum(payload)); errs <- err }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if u, _ := s.Usage(); u.Blobs != 1 {
		t.Fatalf("blobs = %d, want 1", u.Blobs)
	}
	if err := s.Verify(Sum(payload)); err != nil {
		t.Fatal(err)
	}
	if left := stagingFiles(t, s.Root()); len(left) != 0 {
		t.Fatalf("staging left behind: %v", left)
	}
}

// TestConcurrentProcesses runs several copies of this test binary putting the same and distinct
// blobs into one store at once.
func TestConcurrentProcesses(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns processes")
	}
	root := filepath.Join(t.TempDir(), "cas")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	const procs = 6
	var cmds []*exec.Cmd
	for i := 0; i < procs; i++ {
		cmd := exec.Command(exe, "-test.run=^TestHelperProcessPut$")
		cmd.Env = append(os.Environ(), "JKD_CAS_HELPER_ROOT="+root, fmt.Sprintf("JKD_CAS_HELPER_ID=%d", i))
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		cmds = append(cmds, cmd)
	}
	for _, c := range cmds {
		if err := c.Wait(); err != nil {
			t.Fatalf("helper: %v", err)
		}
	}
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	u, err := s.Usage()
	if err != nil {
		t.Fatal(err)
	}
	// 50 shared blobs plus 50 of each process's own.
	if want := int64(50 + 50*procs); u.Blobs != want {
		t.Fatalf("blobs = %d, want %d", u.Blobs, want)
	}
	err = s.Walk(func(i Info) error { return s.Verify(i.Digest) })
	if err != nil {
		t.Fatal(err)
	}
	if left := stagingFiles(t, root); len(left) != 0 {
		t.Fatalf("staging left behind: %v", left)
	}
}

func TestHelperProcessPut(t *testing.T) {
	root := os.Getenv("JKD_CAS_HELPER_ROOT")
	if root == "" {
		t.Skip("helper process only")
	}
	id := os.Getenv("JKD_CAS_HELPER_ID")
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 50; i++ {
		if _, err := s.PutBytes([]byte(fmt.Sprintf("shared-%d", i))); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Put(strings.NewReader(fmt.Sprintf("own-%s-%d", id, i))); err != nil {
			t.Fatal(err)
		}
	}
}

func TestOwnerOnlyPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes")
	}
	root := filepath.Join(t.TempDir(), "cas")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	info, err := s.PutBytes([]byte("secret-ish"))
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{root, filepath.Join(root, "sha256"), filepath.Dir(s.Path(info.Digest))} {
		fi, _ := os.Stat(dir)
		if fi.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s is %v, want owner-only", dir, fi.Mode().Perm())
		}
	}
	fi, _ := os.Stat(s.Path(info.Digest))
	if fi.Mode().Perm() != 0o400 {
		t.Errorf("blob is %v, want 0400", fi.Mode().Perm())
	}
}

func TestStagingFilesAreNeverMistakenForBlobs(t *testing.T) {
	now := time.Now()
	s := newStore(t, WithClock(func() time.Time { return now }))
	d := Sum([]byte("x"))
	h := d.String()
	shard := filepath.Join(s.Root(), "sha256", h[:2], h[2:4])
	leaked := filepath.Join(shard, ".put-"+h+"-1-a-1.tmp")
	writeFile(t, leaked, []byte("half a blob"))
	old := now.Add(-2 * MinAgeForSweep)
	os.Chtimes(leaked, old, old)
	foreign := filepath.Join(s.Root(), "sha256", "README")
	writeFile(t, foreign, []byte("not ours"))
	os.Chtimes(foreign, old, old)

	if s.Has(d) {
		t.Fatal("a staging file reads as the blob")
	}
	if u, _ := s.Usage(); u.Blobs != 0 {
		t.Fatalf("Walk counted %d blobs", u.Blobs)
	}
	rep, err := s.Sweep(func(Digest) bool { return false }, false)
	if err != nil || rep.Deleted != 0 {
		t.Fatalf("Sweep = %+v, %v", rep, err)
	}
	n, _, err := s.SweepTemps(false)
	if err != nil || n != 1 {
		t.Fatalf("SweepTemps = %d, %v", n, err)
	}
	if _, err := os.Stat(leaked); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("the leaked staging file survived")
	}
	if _, err := os.Stat(foreign); err != nil {
		t.Fatal("a file that does not fit the layout was swept")
	}
}

func TestSweep(t *testing.T) {
	now := time.Now()
	old := now.Add(-2 * MinAgeForSweep)
	tests := []struct {
		name        string
		mtime       time.Time
		live        bool
		dryRun      bool
		touchInLive bool
		wantDeleted bool
	}{
		{name: "an unreferenced blob is swept", mtime: old, wantDeleted: true},
		{name: "a referenced blob is kept", mtime: old, live: true},
		{name: "the minimum age protects a freshly written blob", mtime: now.Add(-MinAgeForSweep / 2)},
		{name: "a blob written after the sweep began is kept", mtime: now.Add(time.Minute)},
		{name: "a dry run reports without deleting", mtime: old, dryRun: true},
		{name: "a blob reused after the walk chose it survives", mtime: old, touchInLive: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newStore(t, WithClock(func() time.Time { return now }))
			info, err := s.PutBytes([]byte(tt.name))
			if err != nil {
				t.Fatal(err)
			}
			p := s.Path(info.Digest)
			os.Chtimes(p, tt.mtime, tt.mtime)
			rep, err := s.Sweep(func(d Digest) bool {
				if tt.touchInLive {
					os.Chtimes(p, now, now)
				}
				return tt.live
			}, tt.dryRun)
			if err != nil {
				t.Fatal(err)
			}
			_, gone := rep.DeletedDigests[info.Digest]
			if tt.dryRun {
				if !gone || rep.Deleted != 1 || !s.Has(info.Digest) {
					t.Fatalf("dry run: report %+v, still there %v", rep, s.Has(info.Digest))
				}
				return
			}
			if gone != tt.wantDeleted || s.Has(info.Digest) == tt.wantDeleted {
				t.Fatalf("deleted = %v (report %+v), want %v", gone, rep, tt.wantDeleted)
			}
			if tt.wantDeleted && rep.FreedBytes != int64(len(tt.name)) {
				t.Fatalf("freed %d", rep.FreedBytes)
			}
		})
	}
}

func TestWriteFileAtomic(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sub", "record")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	stop := make(chan struct{})
	bad := make(chan string, 1)
	a := bytes.Repeat([]byte("a"), 64<<10)
	b := bytes.Repeat([]byte("b"), 32<<10)
	if err := WriteFileAtomic(p, a, 0o600); err != nil {
		t.Fatal(err)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			got, err := os.ReadFile(p)
			if err != nil {
				if runtime.GOOS == "windows" {
					continue
				}
				bad <- err.Error()
				return
			}
			if !bytes.Equal(got, a) && !bytes.Equal(got, b) {
				bad <- fmt.Sprintf("torn read of %d bytes", len(got))
				return
			}
		}
	}()
	for i := 0; i < 200; i++ {
		data := a
		if i%2 == 0 {
			data = b
		}
		if err := WriteFileAtomic(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	wg.Wait()
	select {
	case msg := <-bad:
		t.Fatal(msg)
	default:
	}
	if left := stagingFiles(t, dir); len(left) != 0 {
		t.Fatalf("staging left behind: %v", left)
	}
	if runtime.GOOS != "windows" {
		fi, _ := os.Stat(p)
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("mode %v", fi.Mode().Perm())
		}
	}
}

// A staged write ends with the mode asked for, replacing a file of another mode: on Windows that is
// the read-only attribute alone (chmodCreated sets it only for a mode without the owner's write).
func TestWriteFileAtomicSetsTheMode(t *testing.T) {
	for _, tc := range []struct {
		name       string
		perm, prev os.FileMode // prev 0: no file before
	}{
		{"owner-only", 0o600, 0},
		{"shared", 0o644, 0},
		{"read-only", 0o400, 0},
		{"read-only over writable", 0o444, 0o600},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "f")
			if tc.prev != 0 {
				if err := WriteFileAtomic(p, []byte("old"), tc.prev); err != nil {
					t.Fatal(err)
				}
			}
			if err := WriteFileAtomic(p, []byte("new"), tc.perm); err != nil {
				t.Fatal(err)
			}
			fi, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			want := tc.perm
			if runtime.GOOS == "windows" {
				want = 0o666 // os.Stat's mode there: 0666, 0444 when read-only
				if tc.perm&0o200 == 0 {
					want = 0o444
				}
			}
			if got := fi.Mode().Perm(); got != want {
				t.Fatalf("mode %v, want %v", got, want)
			}
			if b, _ := os.ReadFile(p); string(b) != "new" {
				t.Fatalf("content %q", b)
			}
		})
	}
}

// WriteFileAtomicExisting writes like WriteFileAtomic into a directory that exists, and leaves a
// missing one missing; WriteFileAtomic makes it.
func TestWriteFileAtomicExistingMakesNoDirectory(t *testing.T) {
	for _, c := range []struct {
		name     string
		write    func(string, []byte, os.FileMode) error
		exists   bool
		wantFile bool
	}{
		{"existing, there", WriteFileAtomicExisting, true, true},
		{"existing, gone", WriteFileAtomicExisting, false, false},
		{"atomic, gone", WriteFileAtomic, false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "target")
			if c.exists {
				if err := os.Mkdir(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			p := filepath.Join(dir, "f.md")
			err := c.write(p, []byte("x"), 0o644)
			got, rerr := os.ReadFile(p)
			if c.wantFile && (err != nil || rerr != nil || string(got) != "x") {
				t.Errorf("write: %v, read %q: %v", err, got, rerr)
			}
			if !c.wantFile {
				if !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("write into a missing directory: %v, want not exist", err)
				}
				if _, err := os.Stat(dir); !os.IsNotExist(err) {
					t.Errorf("the directory was made again (%v)", err)
				}
			}
		})
	}
}

// A small file is staged in its blob's own folder, not in one every lane shares, and one whose blob
// is there writes nothing; a file that grows while it is read is not taken for whole.
func TestPutFileSmallStagesInItsFolder(t *testing.T) {
	s := newStore(t)
	src := filepath.Join(t.TempDir(), "small")
	writeFile(t, src, []byte("small"))
	d := Sum([]byte("small"))
	var shared []string
	testHookStaged = func() {
		es, _ := os.ReadDir(filepath.Dir(filepath.Dir(filepath.Dir(s.Path(d)))))
		for _, e := range es {
			if IsStaging(e.Name()) {
				shared = append(shared, e.Name())
			}
		}
	}
	defer func() { testHookStaged = nil }()
	for range 2 {
		if info, err := s.PutFile(src); err != nil || info.Digest != d {
			t.Fatalf("%+v, %v", info, err)
		}
	}
	if len(shared) != 0 || s.Written() != 5 {
		t.Errorf("staged in the shared folder: %v; %d bytes written for one blob of 5 put twice", shared, s.Written())
	}

	grown := bytes.Repeat([]byte{9}, CloneMinBytes+3)
	writeFile(t, src, grown)
	if _, whole, err := readSmall(src, make([]byte, CloneMinBytes)); whole || err != nil {
		t.Errorf("a file past the small size read whole: %v %v", whole, err)
	}
	if info, err := s.PutFile(src); err != nil || info.Digest != Sum(grown) {
		t.Errorf("%+v, %v", info, err)
	}
}

// A staged file has the name asked for and its mode before it is in place, never writes over a file
// in its way, and once committed replaces the target whole; the target is untouched until then.
func TestStageThenCommit(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(p, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	tmp := StagingPath(p)
	if filepath.Dir(tmp) != dir || !IsStagingName(filepath.Base(tmp)) || StagingPath(p) == tmp {
		t.Fatalf("staging path %s", tmp)
	}
	if err := StageFile(tmp, []byte("new"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := StageFile(tmp, []byte("other"), 0o755); err == nil {
		t.Error("staged over a file")
	}
	if err := SyncFiles(dir, []string{tmp}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "old" {
		t.Errorf("before the commit: %q", b)
	}
	if err := CommitStaged(tmp, p); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	fi, err := os.Stat(p)
	if err != nil || string(b) != "new" || runtime.GOOS != "windows" && fi.Mode().Perm() != 0o755 {
		t.Errorf("after it: %q %v %v", b, fi.Mode(), err)
	}
	if left := stagingFiles(t, dir); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
	if err := SyncFiles(dir, []string{filepath.Join(dir, "none")}); err == nil {
		t.Error("synced a file that is not there")
	}
}
