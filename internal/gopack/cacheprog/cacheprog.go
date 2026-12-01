// Package cacheprog implements the go command's GOCACHEPROG protocol over jk's content-addressed
// store, so every go build and go test that names it, run by jk or by hand, reads and writes
// jk's CAS.
//
// # Protocol (cmd/go/internal/cacheprog, verified against Go 1.27.3)
//
// The go command starts the program named by GOCACHEPROG (a command line split like a shell
// would, without expansion) and talks JSON over its stdin and stdout; the program's stderr is the
// go command's. The program first writes a Response with ID 0 and KnownCommands (here: get, put,
// close). Then the go command writes Requests, one JSON object per line, from many goroutines,
// and the program answers each with a Response carrying the same ID, in any order:
//
//	{"ID":1,"Command":"get","ActionID":"<base64 32 bytes>"}
//	→ {"ID":1,"Miss":true}
//	→ {"ID":1,"OutputID":"<base64>","Size":123,"Time":"…","DiskPath":"/abs/file"}
//	{"ID":2,"Command":"put","ActionID":"…","OutputID":"…","BodySize":123}
//	"<base64 of the body>"                      (a second line, only when BodySize > 0)
//	→ {"ID":2,"DiskPath":"/abs/file"}
//	{"ID":3,"Command":"close"}
//	→ {"ID":3}                                  then the program exits
//
// The OutputID is the SHA-256 of the body (the go command computes it so), which is exactly the
// CAS digest: a body is stored once however many actions produce it, and DiskPath is the blob's
// own path in the CAS (read-only; the go command only reads or mmaps it, and copies it out when it
// installs a binary). Executables of go run and go tool are cached only by the go command's own
// disk cache, never through GOCACHEPROG, so a read-only blob is never executed in place.
//
// # Index
//
// The CAS holds bodies; the index maps a Go ActionID to the OutputID (= digest), the size and the
// time of the put. One small file per ActionID under <dir>/index/<aa>/<64 hex>, written through a
// unique staging name and renamed into place: any number of go processes (each starts its own
// cache program) may share the directory with no lock, the last put of an ActionID winning (every
// put of an ActionID is a valid answer). A get whose blob has gone (pruned) is a miss, and a hit
// refreshes the blob's mtime so a CAS sweep spares it while the go command uses it.
package cacheprog

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"jumpkick.build/jk/internal/cas"
)

// Cmd is a GOCACHEPROG command.
type Cmd string

// The commands of the protocol.
const (
	CmdGet   Cmd = "get"
	CmdPut   Cmd = "put"
	CmdClose Cmd = "close"
)

// Request is what the go command sends (cmd/go/internal/cacheprog.Request without the body).
type Request struct {
	ID       int64
	Command  Cmd
	ActionID []byte `json:",omitempty"`
	OutputID []byte `json:",omitempty"`
	BodySize int64  `json:",omitempty"`
}

// Response is what the program answers (cmd/go/internal/cacheprog.Response).
type Response struct {
	ID            int64
	Err           string     `json:",omitempty"`
	KnownCommands []Cmd      `json:",omitempty"`
	Miss          bool       `json:",omitempty"`
	OutputID      []byte     `json:",omitempty"`
	Size          int64      `json:",omitempty"`
	Time          *time.Time `json:",omitempty"`
	DiskPath      string     `json:",omitempty"`
}

// Entry is one index entry.
type Entry struct {
	Output cas.Digest // the OutputID, which is the body's SHA-256
	Size   int64
	Time   time.Time
}

// Index maps Go ActionIDs to entries, durably, under one directory.
type Index struct {
	dir string
}

// OpenIndex opens (creating owner-only) the index under dir.
func OpenIndex(dir string) (*Index, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &Index{dir: dir}, nil
}

func (ix *Index) path(action []byte) string {
	h := hex.EncodeToString(action)
	return filepath.Join(ix.dir, h[:2], h)
}

// Get reads the entry of an ActionID. A missing, torn or unreadable entry is a miss. A hit marks
// the entry used (its mtime, at most once per UseResolution), which is the clock Trim reads.
func (ix *Index) Get(action []byte) (Entry, bool) {
	if len(action) == 0 {
		return Entry{}, false
	}
	p := ix.path(action)
	data, err := cas.ReadFile(p) // other go processes replace entries as this one reads them
	if err != nil {
		return Entry{}, false
	}
	e, ok := parseEntry(string(data))
	if ok {
		if fi, err := os.Stat(p); err == nil && time.Since(fi.ModTime()) > UseResolution {
			now := time.Now()
			_ = os.Chtimes(p, now, now)
		}
	}
	return e, ok
}

// UseResolution is how stale an entry's use mark may get before a hit refreshes it (the go
// command's own cache refreshes its marks at the same resolution).
const UseResolution = time.Hour

// TrimWindow is how long an entry may go unused before Trim takes it: the go command trims its
// own cache at five days, and under GOCACHEPROG it trims nothing.
const TrimWindow = 5 * 24 * time.Hour

// Trim removes the entries unused for window (by their use mark) and calls retain with the
// output of every entry it keeps: those blobs are live in a store this index shares. A torn
// entry goes too.
func (ix *Index) Trim(ctx context.Context, window time.Duration, now time.Time, retain func(cas.Digest)) (removed int, err error) {
	shards, err := os.ReadDir(ix.dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	for _, sh := range shards {
		if !sh.IsDir() {
			continue
		}
		if err := ctx.Err(); err != nil {
			return removed, err
		}
		dir := filepath.Join(ix.dir, sh.Name())
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, de := range entries {
			p := filepath.Join(dir, de.Name())
			fi, err := de.Info()
			if err != nil {
				continue
			}
			if cas.IsStagingName(de.Name()) {
				if now.Sub(fi.ModTime()) >= cas.MinAgeForSweep {
					_ = os.Remove(p)
				}
				continue
			}
			data, rerr := os.ReadFile(p)
			e, ok := parseEntry(string(data))
			if rerr == nil && ok && now.Sub(fi.ModTime()) < window {
				retain(e.Output)
				continue
			}
			if rerr == nil && !ok && now.Sub(fi.ModTime()) < cas.MinAgeForSweep {
				continue // a writer may still be renaming it in
			}
			if os.Remove(p) == nil {
				removed++
			}
		}
	}
	return removed, nil
}

// Put records the entry of an ActionID.
func (ix *Index) Put(action []byte, e Entry) error {
	if len(action) == 0 {
		return errors.New("empty action id")
	}
	p := ix.path(action)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	line := fmt.Sprintf("v1 %s %d %d\n", e.Output, e.Size, e.Time.UnixNano())
	return cas.WriteFileAtomic(p, []byte(line), 0o600)
}

// Delete removes the entry of an ActionID.
func (ix *Index) Delete(action []byte) { _ = os.Remove(ix.path(action)) }

func parseEntry(s string) (Entry, bool) {
	f := strings.Fields(s)
	if len(f) != 4 || f[0] != "v1" || !strings.HasSuffix(s, "\n") {
		return Entry{}, false
	}
	d, err := cas.ParseDigest(f[1])
	if err != nil {
		return Entry{}, false
	}
	size, err1 := strconv.ParseInt(f[2], 10, 64)
	nanos, err2 := strconv.ParseInt(f[3], 10, 64)
	if err1 != nil || err2 != nil || size < 0 {
		return Entry{}, false
	}
	return Entry{Output: d, Size: size, Time: time.Unix(0, nanos)}, true
}

// Stats counts what a Server did.
type Stats struct {
	Gets     int64 `json:"gets"`
	Hits     int64 `json:"hits"`
	Misses   int64 `json:"misses"`
	Puts     int64 `json:"puts"`
	PutBytes int64 `json:"putBytes"`
	HitBytes int64 `json:"hitBytes"`
	Errors   int64 `json:"errors"`
	NewBlobs int64 `json:"newBlobs"` // puts whose body the CAS did not hold yet
}

// Server answers GOCACHEPROG requests from a CAS and an index. One Server may serve any number
// of connections at once (the daemon serving many go processes over a local socket); it is safe
// for concurrent use.
type Server struct {
	Store *cas.Store
	Index *Index
	// Now is the clock for put times; nil means time.Now.
	Now func() time.Time
	// Concurrency bounds the requests a connection handles at once; 0 means 16.
	Concurrency int

	gets, hits, misses, puts, putBytes, hitBytes, errs, newBlobs atomic.Int64
}

// Open opens a Server over dir: the CAS in dir/cas and the index in dir/index.
func Open(dir string) (*Server, error) { return OpenWith(dir, "") }

// OpenWith is Open with the blobs in casDir (another tool's CAS, such as jkd's own), when set.
func OpenWith(dir, casDir string) (*Server, error) {
	if casDir == "" {
		casDir = filepath.Join(dir, "cas")
	}
	st, err := cas.Open(casDir)
	if err != nil {
		return nil, err
	}
	ix, err := OpenIndex(filepath.Join(dir, "index"))
	if err != nil {
		return nil, err
	}
	return &Server{Store: st, Index: ix}, nil
}

// Stats returns the counters so far.
func (s *Server) Stats() Stats {
	return Stats{
		Gets: s.gets.Load(), Hits: s.hits.Load(), Misses: s.misses.Load(),
		Puts: s.puts.Load(), PutBytes: s.putBytes.Load(), HitBytes: s.hitBytes.Load(),
		Errors: s.errs.Load(), NewBlobs: s.newBlobs.Load(),
	}
}

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Get answers a get.
func (s *Server) Get(action []byte) Response {
	s.gets.Add(1)
	e, ok := s.Index.Get(action)
	if ok {
		// By size: a blob a crash tore keeps its name, and the go command reads DiskPath unhashed.
		if _, held := s.Store.ReuseSize(e.Output, e.Size); held {
			s.hits.Add(1)
			s.hitBytes.Add(e.Size)
			t := e.Time
			return Response{OutputID: e.Output[:], Size: e.Size, Time: &t, DiskPath: s.Store.Path(e.Output)}
		}
		s.Index.Delete(action) // the blob was pruned, or torn
	}
	s.misses.Add(1)
	return Response{Miss: true}
}

// Put stores a body read from r (exactly size bytes) under its digest, checks it against the
// OutputID the go command computed, and records the entry.
func (s *Server) Put(action, output []byte, size int64, r io.Reader) Response {
	s.puts.Add(1)
	if len(output) != len(cas.Digest{}) {
		return s.fail(fmt.Errorf("put: output id of %d bytes, want %d", len(output), len(cas.Digest{})))
	}
	var want cas.Digest
	copy(want[:], output)
	had := s.Store.Has(want)
	info, err := s.Store.PutVerified(io.LimitReader(r, size), want)
	if err != nil {
		return s.fail(fmt.Errorf("put: %w", err))
	}
	if info.Size != size {
		return s.fail(fmt.Errorf("put: body of %d bytes, BodySize said %d", info.Size, size))
	}
	if !had {
		s.newBlobs.Add(1)
	}
	s.putBytes.Add(size)
	if err := s.Index.Put(action, Entry{Output: want, Size: size, Time: s.now()}); err != nil {
		return s.fail(fmt.Errorf("put: index: %w", err))
	}
	return Response{DiskPath: s.Store.Path(want)}
}

// PutStaged is Put for a body already written to a staging file of the store (cas.Store.Stage,
// n bytes): the file is hashed, checked against the OutputID, placed and indexed. The staged
// file is taken whatever happens.
func (s *Server) PutStaged(action, output []byte, size int64, tmp string, n int64) Response {
	s.puts.Add(1)
	if len(output) != len(cas.Digest{}) {
		cas.DropStaged(tmp)
		return s.fail(fmt.Errorf("put: output id of %d bytes, want %d", len(output), len(cas.Digest{})))
	}
	if n != size {
		cas.DropStaged(tmp)
		return s.fail(fmt.Errorf("put: body of %d bytes, BodySize said %d", n, size))
	}
	var want cas.Digest
	copy(want[:], output)
	if testHookPlace != nil {
		testHookPlace()
	}
	had := s.Store.Has(want)
	if _, err := s.Store.PlaceStaged(tmp, want); err != nil {
		return s.fail(fmt.Errorf("put: %w", err))
	}
	if !had {
		s.newBlobs.Add(1)
	}
	s.putBytes.Add(size)
	if err := s.Index.Put(action, Entry{Output: want, Size: size, Time: s.now()}); err != nil {
		return s.fail(fmt.Errorf("put: index: %w", err))
	}
	return Response{DiskPath: s.Store.Path(want)}
}

// testHookPlace, when set, runs in PutStaged before the staged body is hashed and placed.
var testHookPlace func()

func (s *Server) fail(err error) Response {
	s.errs.Add(1)
	return Response{Err: err.Error()}
}

// Serve speaks the protocol on one connection (the go command's pipe to the program, or a socket
// the daemon accepted) until the go command sends close or closes its end. It returns nil after a
// close or a clean end of input.
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	br := bufio.NewReaderSize(r, 64<<10)
	bw := bufio.NewWriter(w)
	var wmu sync.Mutex
	enc := json.NewEncoder(bw)
	write := func(res Response) error {
		wmu.Lock()
		defer wmu.Unlock()
		if err := enc.Encode(res); err != nil {
			return err
		}
		return bw.Flush()
	}
	if err := write(Response{KnownCommands: []Cmd{CmdGet, CmdPut, CmdClose}}); err != nil {
		return err
	}
	n := s.Concurrency
	if n <= 0 {
		n = 16
	}
	sem := make(chan struct{}, n)
	var wg sync.WaitGroup
	defer wg.Wait()
	var werr atomic.Value
	async := func(f func() Response, id int64) {
		sem <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-sem; wg.Done() }()
			res := f()
			res.ID = id
			if err := write(res); err != nil {
				werr.Store(err)
			}
		}()
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if e, ok := werr.Load().(error); ok {
			return e
		}
		line, err := br.ReadBytes('\n')
		if len(line) == 0 && err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if len(bytes.TrimSpace(line)) == 0 {
			// The go command follows each request's own newline with another one.
			if err != nil {
				return nil
			}
			continue
		}
		var req Request
		if jerr := json.Unmarshal(line, &req); jerr != nil {
			return fmt.Errorf("cacheprog: bad request %q: %w", truncate(line), jerr)
		}
		switch req.Command {
		case CmdGet:
			action := req.ActionID
			async(func() Response { return s.Get(action) }, req.ID)
		case CmdPut:
			// The body follows on its own line and must be read here, in order. Only the decode
			// into a staging file stays on this goroutine: the hash, the placing and the index
			// entry run beside the next requests (the go command waits for each put's answer
			// with a compile's worker; one at a time they queued behind each other: helm's cold
			// build puts 4,153 bodies, 909 MB). A large body is never held in memory.
			action, output, size, id := req.ActionID, req.OutputID, req.BodySize, req.ID
			if size <= 0 {
				async(func() Response { return s.Put(action, output, 0, strings.NewReader("")) }, id)
				continue
			}
			body, berr := newBodyReader(br)
			if berr != nil {
				return fmt.Errorf("cacheprog: put %d: %w", id, berr)
			}
			tmp, n, serr := s.Store.Stage(io.LimitReader(body, size))
			if derr := body.drain(); derr != nil {
				if serr == nil {
					cas.DropStaged(tmp)
				}
				return fmt.Errorf("cacheprog: put %d: %w", id, derr)
			}
			async(func() Response {
				if serr != nil {
					s.puts.Add(1)
					return s.fail(fmt.Errorf("put: %w", serr))
				}
				return s.PutStaged(action, output, size, tmp, n)
			}, id)
		case CmdClose:
			wg.Wait()
			return write(Response{ID: req.ID})
		default:
			if err := write(Response{ID: req.ID, Err: fmt.Sprintf("unknown command %q", req.Command)}); err != nil {
				return err
			}
		}
	}
}

func truncate(b []byte) string {
	if len(b) > 200 {
		return string(b[:200]) + "…"
	}
	return string(b)
}

// bodyReader decodes the base64 JSON string that follows a put: a '"', base64 (the standard
// alphabet, which needs no JSON escapes), a closing '"' and a newline.
type bodyReader struct {
	src  *bufio.Reader
	q    *quoted
	dec  io.Reader
	done bool
}

func newBodyReader(br *bufio.Reader) (*bodyReader, error) {
	// Skip whitespace before the opening quote.
	for {
		c, err := br.ReadByte()
		if err != nil {
			return nil, err
		}
		if c == '"' {
			break
		}
		if c != ' ' && c != '\t' && c != '\r' && c != '\n' {
			return nil, fmt.Errorf("body does not start with a quote (%q)", c)
		}
	}
	q := &quoted{src: br}
	return &bodyReader{src: br, q: q, dec: base64.NewDecoder(base64.StdEncoding, q)}, nil
}

func (b *bodyReader) Read(p []byte) (int, error) { return b.dec.Read(p) }

// drain reads to the closing quote and the end of its line, so the next request starts clean
// whether or not the store consumed the whole body.
func (b *bodyReader) drain() error {
	if _, err := io.Copy(io.Discard, b.dec); err != nil {
		return err
	}
	if !b.q.closed {
		return errors.New("body string not terminated")
	}
	for {
		c, err := b.src.ReadByte()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if c == '\n' {
			return nil
		}
	}
}

// quoted yields bytes up to (not including) the closing '"'.
type quoted struct {
	src    *bufio.Reader
	closed bool
}

func (q *quoted) Read(p []byte) (int, error) {
	if q.closed {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	if q.src.Buffered() == 0 {
		if _, err := q.src.Peek(1); err != nil {
			if errors.Is(err, io.EOF) {
				return 0, io.ErrUnexpectedEOF
			}
			return 0, err
		}
	}
	chunk, _ := q.src.Peek(min(q.src.Buffered(), len(p)))
	if i := bytes.IndexByte(chunk, '"'); i >= 0 {
		n := copy(p, chunk[:i])
		_, _ = q.src.Discard(i + 1)
		q.closed = true
		return n, nil
	}
	n := copy(p, chunk)
	_, _ = q.src.Discard(n)
	return n, nil
}
