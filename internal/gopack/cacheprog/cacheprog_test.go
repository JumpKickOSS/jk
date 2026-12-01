package cacheprog

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/cas"
)

func newServer(t *testing.T, dir string) *Server {
	t.Helper()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Now = func() time.Time { return time.Unix(1700000000, 0) }
	return s
}

func actionID(n int) []byte {
	h := sha256.Sum256([]byte(fmt.Sprint("action", n)))
	return h[:]
}

// session drives a Server through a pipe the way the go command does: JSON request, its newline,
// another newline, then the base64 body line for a put.
type session struct {
	t    *testing.T
	in   *io.PipeWriter
	out  *bufio.Scanner
	done chan error
	id   int64
}

func start(t *testing.T, s *Server) *session {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ss := &session{t: t, in: inW, out: bufio.NewScanner(outR), done: make(chan error, 1)}
	ss.out.Buffer(nil, 1<<20)
	go func() {
		err := s.Serve(context.Background(), inR, outW)
		outW.Close()
		ss.done <- err
	}()
	first := ss.read()
	if first.ID != 0 || len(first.KnownCommands) != 3 {
		t.Fatalf("capabilities %+v", first)
	}
	return ss
}

func (ss *session) read() Response {
	ss.t.Helper()
	if !ss.out.Scan() {
		ss.t.Fatalf("no response: %v", ss.out.Err())
	}
	var r Response
	if err := json.Unmarshal(ss.out.Bytes(), &r); err != nil {
		ss.t.Fatal(err)
	}
	return r
}

func (ss *session) send(req Request, body []byte) Response {
	ss.t.Helper()
	ss.id++
	req.ID = ss.id
	b, _ := json.Marshal(req)
	var buf bytes.Buffer
	buf.Write(b)
	buf.WriteString("\n\n")
	if len(body) > 0 {
		buf.WriteByte('"')
		buf.WriteString(base64.StdEncoding.EncodeToString(body))
		buf.WriteString("\"\n")
	}
	go func() { _, _ = ss.in.Write(buf.Bytes()) }()
	r := ss.read()
	if r.ID != req.ID {
		ss.t.Fatalf("response id %d, want %d", r.ID, req.ID)
	}
	return r
}

func (ss *session) put(action []byte, body []byte) Response {
	sum := sha256.Sum256(body)
	return ss.send(Request{Command: CmdPut, ActionID: action, OutputID: sum[:], BodySize: int64(len(body))}, body)
}

func (ss *session) close() {
	ss.t.Helper()
	if r := ss.send(Request{Command: CmdClose}, nil); r.Err != "" {
		ss.t.Fatal(r.Err)
	}
	if err := <-ss.done; err != nil {
		ss.t.Fatal(err)
	}
}

func TestProtocol(t *testing.T) {
	dir := t.TempDir()
	s := newServer(t, dir)
	ss := start(t, s)

	big := bytes.Repeat([]byte("0123456789abcdef"), 300_000) // 4.8 MB, several bufio fills
	tests := []struct {
		name string
		body []byte
	}{
		{"small", []byte("export data")},
		{"empty", nil},
		{"large", big},
		{"quote-free base64 padding", []byte("ab")},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ss.t = t
			a := actionID(i)
			if r := ss.send(Request{Command: CmdGet, ActionID: a}, nil); !r.Miss {
				t.Fatalf("get before put: %+v", r)
			}
			r := ss.put(a, tt.body)
			if r.Err != "" || r.DiskPath == "" {
				t.Fatalf("put: %+v", r)
			}
			got, err := os.ReadFile(r.DiskPath)
			if err != nil || !bytes.Equal(got, tt.body) {
				t.Fatalf("disk path holds %d bytes (%v), want %d", len(got), err, len(tt.body))
			}
			h := ss.send(Request{Command: CmdGet, ActionID: a}, nil)
			sum := sha256.Sum256(tt.body)
			if h.Miss || h.DiskPath != r.DiskPath || !bytes.Equal(h.OutputID, sum[:]) || h.Size != int64(len(tt.body)) || h.Time == nil || h.Time.Unix() != 1700000000 {
				t.Fatalf("get after put: %+v", h)
			}
		})
	}
	ss.t = t

	// A body that does not hash to the OutputID is refused, and the stream stays in step.
	wrong := sha256.Sum256([]byte("something else"))
	r := ss.send(Request{Command: CmdPut, ActionID: actionID(99), OutputID: wrong[:], BodySize: 5}, []byte("hello"))
	if r.Err == "" {
		t.Fatalf("mismatched body accepted: %+v", r)
	}
	if r := ss.send(Request{Command: CmdGet, ActionID: actionID(99)}, nil); !r.Miss {
		t.Fatalf("refused put left an entry: %+v", r)
	}
	if r := ss.send(Request{Command: "get2"}, nil); r.Err == "" {
		t.Fatalf("unknown command answered %+v", r)
	}
	ss.close()

	st := s.Stats()
	if st.Hits != 4 || st.Misses != 5 || st.Puts != 5 || st.Errors != 1 {
		t.Errorf("stats %+v", st)
	}
}

func TestPrunedBlobIsAMiss(t *testing.T) {
	s := newServer(t, t.TempDir())
	body := []byte("will be pruned")
	sum := sha256.Sum256(body)
	if r := s.Put(actionID(1), sum[:], int64(len(body)), bytes.NewReader(body)); r.Err != "" {
		t.Fatal(r.Err)
	}
	if err := s.Store.Delete(cas.Digest(sum)); err != nil {
		t.Fatal(err)
	}
	if r := s.Get(actionID(1)); !r.Miss {
		t.Fatalf("hit on a pruned blob: %+v", r)
	}
	if _, ok := s.Index.Get(actionID(1)); ok {
		t.Error("stale entry kept")
	}
}

func TestIndexEntries(t *testing.T) {
	tests := []struct {
		name string
		text string
		ok   bool
	}{
		{"good", "v1 " + strings.Repeat("ab", 32) + " 12 1700000000000000000\n", true},
		{"torn", "v1 " + strings.Repeat("ab", 32) + " 12 17000", false},
		{"other version", "v2 " + strings.Repeat("ab", 32) + " 12 1\n", false},
		{"bad digest", "v1 xyz 12 1\n", false},
		{"negative size", "v1 " + strings.Repeat("ab", 32) + " -1 1\n", false},
		{"empty", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, ok := parseEntry(tt.text); ok != tt.ok {
				t.Errorf("parseEntry ok=%v, want %v", ok, tt.ok)
			}
		})
	}
}

// Several servers (as several go processes would start) share one directory.
func TestConcurrentServersShareADirectory(t *testing.T) {
	dir := t.TempDir()
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			s, err := Open(dir)
			if err != nil {
				errs <- err
				return
			}
			for i := 0; i < 50; i++ {
				body := []byte(fmt.Sprintf("body %d", i%10))
				sum := sha256.Sum256(body)
				if r := s.Put(actionID(i), sum[:], int64(len(body)), bytes.NewReader(body)); r.Err != "" {
					errs <- fmt.Errorf("put: %s", r.Err)
					return
				}
				if r := s.Get(actionID(i)); r.Miss || !bytes.Equal(r.OutputID, sum[:]) {
					errs <- fmt.Errorf("worker %d: get %d after put: %+v", w, i, r)
					return
				}
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestEndOfInputWithoutClose(t *testing.T) {
	s := newServer(t, t.TempDir())
	var out bytes.Buffer
	if err := s.Serve(context.Background(), strings.NewReader("\n\n"), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"KnownCommands":["get","put","close"]`) {
		t.Errorf("no capabilities: %s", out.String())
	}
}

func TestTruncatedBody(t *testing.T) {
	s := newServer(t, t.TempDir())
	sum := sha256.Sum256([]byte("hello"))
	req, _ := json.Marshal(Request{ID: 1, Command: CmdPut, ActionID: actionID(1), OutputID: sum[:], BodySize: 5})
	in := string(req) + "\n\"aGVs" // the stream ends inside the body
	err := s.Serve(context.Background(), strings.NewReader(in), io.Discard)
	if err == nil {
		t.Fatal("truncated body accepted")
	}
}

// A blob torn by a crash keeps its name; a get must not hand the go command its short bytes
// (review C11).
func TestTornBlobIsAMiss(t *testing.T) {
	s := newServer(t, t.TempDir())
	body := []byte("an output a crash will tear")
	sum := sha256.Sum256(body)
	if r := s.Put(actionID(1), sum[:], int64(len(body)), bytes.NewReader(body)); r.Err != "" {
		t.Fatal(r.Err)
	}
	p := s.Store.Path(cas.Digest(sum))
	_ = os.Chmod(p, 0o600)
	if err := os.WriteFile(p, body[:3], 0o600); err != nil {
		t.Fatal(err)
	}
	if r := s.Get(actionID(1)); !r.Miss {
		t.Fatalf("hit on a torn blob: %+v", r)
	}
}

// Under GOCACHEPROG the go command trims nothing; Trim is the index's bound, and the blobs of the
// entries it keeps are live in the shared store (review C10).
func TestTrimTakesUnusedEntriesAndRootsTheRest(t *testing.T) {
	s := newServer(t, t.TempDir())
	put := func(n int, body string) cas.Digest {
		sum := sha256.Sum256([]byte(body))
		if r := s.Put(actionID(n), sum[:], int64(len(body)), strings.NewReader(body)); r.Err != "" {
			t.Fatal(r.Err)
		}
		return cas.Digest(sum)
	}
	fresh, stale, used := put(1, "fresh"), put(2, "stale"), put(3, "used")
	old := time.Now().Add(-6 * 24 * time.Hour)
	for _, n := range []int{2, 3} {
		if err := os.Chtimes(s.Index.path(actionID(n)), old, old); err != nil {
			t.Fatal(err)
		}
	}
	if r := s.Get(actionID(3)); r.Miss {
		t.Fatal("miss")
	}
	held := map[cas.Digest]bool{}
	n, err := s.Index.Trim(context.Background(), TrimWindow, time.Now(), func(d cas.Digest) { held[d] = true })
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 || !held[fresh] || !held[used] || held[stale] {
		t.Fatalf("trimmed %d, held %v", n, held)
	}
	if _, ok := s.Index.Get(actionID(2)); ok {
		t.Error("the unused entry is still there")
	}
}

// TestPutDoesNotHoldTheConnection: while one put's body is hashed and placed, the next requests
// are read and answered. The go command waits for each put's answer on a compile's worker; with
// the hash and the rename on the reading goroutine, every put queued behind the one before it.
func TestPutDoesNotHoldTheConnection(t *testing.T) {
	s := newServer(t, t.TempDir())
	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	testHookPlace = func() {
		select {
		case entered <- struct{}{}:
			<-release
		default:
		}
	}
	defer func() { testHookPlace = nil }()
	ss := start(t, s)
	body := bytes.Repeat([]byte("body"), 1000)
	sum := sha256.Sum256(body)
	req, _ := json.Marshal(Request{ID: 1, Command: CmdPut, ActionID: actionID(1), OutputID: sum[:], BodySize: int64(len(body))})
	get, _ := json.Marshal(Request{ID: 2, Command: CmdGet, ActionID: actionID(2)})
	go func() {
		_, _ = ss.in.Write([]byte(string(req) + "\n\n\"" + base64.StdEncoding.EncodeToString(body) + "\"\n"))
		_, _ = ss.in.Write([]byte(string(get) + "\n\n"))
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the put never reached its placing")
	}
	got := make(chan Response, 2)
	go func() { got <- ss.read(); got <- ss.read() }()
	select {
	case r := <-got:
		if r.ID != 2 || !r.Miss {
			t.Fatalf("first answer while the put is held: %+v, want the get's miss", r)
		}
	case <-time.After(10 * time.Second):
		close(release)
		t.Fatal("the get was not answered while a put was being placed")
	}
	close(release)
	if r := <-got; r.ID != 1 || r.Err != "" || r.DiskPath == "" {
		t.Fatalf("put: %+v", r)
	}
	ss.id = 2
	ss.close()
	if st := s.Stats(); st.Puts != 1 || st.NewBlobs != 1 || st.Gets != 1 {
		t.Fatalf("stats %+v", st)
	}
}
