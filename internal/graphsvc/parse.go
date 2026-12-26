package graphsvc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sync"
	"sync/atomic"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/envconfig"
	"jumpkick.build/jk/internal/graph/extract/outline"
	"jumpkick.build/jk/internal/graph/extract/syntactic"
	"jumpkick.build/jk/internal/graph/extract/templates"
	"jumpkick.build/jk/internal/proc"
)

// parseRequest is what a parse helper is given on its standard input (one JSON object): the
// files to parse, in order, where the fragment cache is and the spool to create. It answers with
// one line per file parsed or found cached, in any order (formatReport: the file's index, then
// the key, blob digest and place in the spool of each fragment it spooled), stores what it
// spooled, then exits: with an error when it could not store one.
type parseRequest struct {
	Root   string            `json:"root"`
	Syntax syntactic.Options `json:"syntax"`
	// Registry is the fingerprint of the extractors the asker registered: a helper whose own
	// differs (another build of jkd) parses nothing.
	Registry string `json:"registry"`
	// CompiledOnly are the suffixes of the sources only a compile reads (compiledonly.go).
	CompiledOnly []string `json:"compiledOnly,omitempty"`
	// Store is the content-addressed store holding the blobs (Owned its markers), else Blobs a
	// directory of them; Keys the key index.
	Store string `json:"store,omitempty"`
	Owned string `json:"owned,omitempty"`
	Blobs string `json:"blobs,omitempty"`
	Keys  string `json:"keys"`
	// Spool is the file the helper creates and appends the fragments it parses to (spool.go).
	Spool string      `json:"spool"`
	Files []parseFile `json:"files"`
}

type parseFile struct {
	Path string `json:"path"`
	// Exact is the digest of the content an exact report covers: at that content the extractors
	// that read code are skipped, as the refresh skips them.
	Exact string `json:"exact,omitempty"`
}

// ServeParse is the parse helper's side ([Config.ParseCommand]): it reads a request from in,
// registers the built-in extractors and then extra's (the asker's [Config.Extractors]; nil none),
// parses every file whose fragments the cache lacks, on GOMAXPROCS goroutines in the request's
// order, puts each fragment in the spool and reports the file to out once it is done. Behind
// the reports it stores the fragments as the refresh does (blob, then key, never the key of a
// parse a limit stopped), and returns once every one is stored.
func ServeParse(in io.Reader, out io.Writer, extra func(*graph.Registry) error) error {
	var req parseRequest
	if err := json.NewDecoder(in).Decode(&req); err != nil {
		return fmt.Errorf("graph-parse: request: %w", err)
	}
	debug.SetGCPercent(bulkGOGC)
	r, err := registerAll(req.Syntax, req.CompiledOnly, extra)
	if err != nil {
		return err
	}
	if r.Fingerprint() != req.Registry {
		return errors.New("graph-parse: another set of extractors than the asker's")
	}
	var blobs blobStore = dirBlobs{dir: req.Blobs}
	if req.Store != "" {
		s, err := cas.Open(req.Store)
		if err != nil {
			return err
		}
		blobs = casBlobs{s: s, owned: req.Owned}
	}
	keys := keyIndex{dir: req.Keys}
	if err := os.MkdirAll(filepath.Dir(req.Spool), 0o700); err != nil {
		return err
	}
	spool, err := os.OpenFile(req.Spool, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("graph-parse: spool: %w", err)
	}
	defer spool.Close()
	sp := &spoolWriter{f: spool}
	stores := newStoreQueue(func(e spooled, buf *[]byte) error { return storeSpooled(blobs, keys, spool, e, buf) })
	var mu sync.Mutex
	w := bufio.NewWriter(out)
	var next atomic.Int64
	var wg sync.WaitGroup
	for range runtime.GOMAXPROCS(0) {
		wg.Go(func() {
			for {
				i := int(next.Add(1) - 1)
				if i >= len(req.Files) {
					return
				}
				es := parseInto(r, blobs, keys, sp, req.Root, req.Files[i])
				mu.Lock()
				w.WriteString(formatReport(i, es))
				w.Flush()
				mu.Unlock()
				stores.add(es...)
			}
		})
	}
	wg.Wait()
	ferr := w.Flush()
	// The parses' memory goes back while the stores drain.
	syntactic.ReleaseMemory()
	debug.FreeOSMemory()
	if err := stores.close(); err != nil {
		return fmt.Errorf("graph-parse: storing a fragment: %w", err)
	}
	return ferr
}

// registerAll is the extractors a workspace's files are read with, in their order: the built-in
// ones under o, the compiled-only suffixes' and then extra's (nil: none). The refresh and its parse
// helper register through it alone, so both key a fragment alike.
func registerAll(o syntactic.Options, compiledOnly []string, extra func(*graph.Registry) error) (*graph.Registry, error) {
	r := &graph.Registry{}
	for _, reg := range []func(*graph.Registry) error{
		func(r *graph.Registry) error { return syntactic.Register(r, o) },
		envconfig.Register, outline.Register, templates.Register,
		func(r *graph.Registry) error { return registerCompiledOnly(r, compiledOnly) },
		extra,
	} {
		if reg == nil {
			continue
		}
		if err := reg(r); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// parseInto parses the file f where a key is missing, as readOne would, and puts each fragment
// in the spool; one the spool cannot take is stored in the cache now.
func parseInto(reg *graph.Registry, blobs blobStore, keys keyIndex, sp *spoolWriter, root string, f parseFile) []spooled {
	src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f.Path)))
	if err != nil || len(src) > MaxFileBytes {
		return nil
	}
	var out []spooled
	digest := graph.Digest(src)
	for _, x := range reg.For(f.Path) {
		if f.Exact != "" && f.Exact == digest && skipForExact(x, src) {
			continue
		}
		key := graph.CacheKey(x, f.Path, digest)
		if _, ok := keys.get(key); ok {
			continue
		}
		frag, err := x.Extract(f.Path, src)
		if err == nil {
			err = frag.Validate()
		}
		if err != nil || len(frag.Files) > 0 && frag.Files[0].Stopped {
			continue // the refresh parses it again and says why
		}
		data, err := frag.MarshalBinary()
		if err != nil {
			continue
		}
		if e, err := sp.add(key, data); err == nil {
			out = append(out, e)
		} else if blob, err := putBlob(blobs, data); err == nil {
			_ = keys.put(key, blob)
		}
	}
	return out
}

// parser is a running parse helper: which of a refresh's jobs it has finished, what it spooled
// for each, and whether all of that is stored.
type parser struct {
	done  []chan struct{}
	paths []string    // each job's file
	got   [][]spooled // what the helper spooled for each job, set before its done closes
	// detach stops the refresh's cancellation from ending the helper (it stores on after it).
	detach func() bool
	exited chan struct{}
	// stored closes once every fragment the helper reported is in the cache, or lost names the
	// blobs that could not be stored.
	stored chan struct{}
	lost   map[string]bool

	spool string
	rmu   sync.Mutex
	rf    *os.File // the spool, open for reading once a fragment is read from it
	gone  bool     // the spool was removed
}

// wait blocks until the helper has finished job i, or has stopped.
func (h *parser) wait(i int) {
	select {
	case <-h.done[i]:
	case <-h.exited:
	}
}

// spooledFor is what the helper spooled for job i, by key: a fragment and its blob digest.
func (h *parser) spooledFor(i int) func(key string) (string, *graph.Fragment, bool) {
	es := h.got[i]
	if len(es) == 0 {
		return nil
	}
	return func(key string) (string, *graph.Fragment, bool) {
		for _, e := range es {
			if e.key != key {
				continue
			}
			data, err := h.read(e)
			if err != nil || cas.Sum(data).String() != e.blob {
				return "", nil, false
			}
			f, err := unmarshal(data)
			if err != nil {
				return "", nil, false
			}
			return e.blob, f, true
		}
		return "", nil, false
	}
}

// startParser starts the parse helper for a bulk read's jobs, or returns nil: none configured,
// too few files, extractors only this process has (tests), or it would not start.
func (st *wsState) startParser(ctx context.Context, jobs []job) *parser {
	cmdline := st.svc.cfg.ParseCommand
	if len(cmdline) == 0 || len(jobs) < bulkRead || st.svc.register != nil {
		return nil
	}
	req := parseRequest{Root: st.root, Syntax: st.regOpts, Registry: st.regKey, CompiledOnly: st.regOnly, Keys: st.svc.keys.dir, Spool: st.svc.spoolPath(), Files: make([]parseFile, len(jobs))}
	switch b := st.svc.blobs.(type) {
	case casBlobs:
		req.Store, req.Owned = b.s.Root(), b.owned
	case dirBlobs:
		req.Blobs = b.dir
	default:
		return nil
	}
	for i, j := range jobs {
		req.Files[i] = parseFile{Path: j.path, Exact: j.exact}
	}
	body, err := json.Marshal(req)
	if err != nil {
		return nil
	}
	// The helper ends with the refresh while it parses, and with the service: then this process
	// stores what it spooled and did not store (Close waits for that).
	hctx, cancel := context.WithCancel(st.svc.ctx)
	cmd := proc.CommandContext(hctx, cmdline[0], cmdline[1:]...)
	cmd.Stdin = bytes.NewReader(body)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil
	}
	stderr := &lineLog{log: func(line string) { st.svc.log.Warn("graph: parse helper", "root", st.root, "say", line) }}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		cancel()
		st.svc.log.Warn("graph: parse helper did not start; parsing here", "root", st.root, "err", err)
		return nil
	}
	h := &parser{done: make([]chan struct{}, len(jobs)), paths: make([]string, len(jobs)), got: make([][]spooled, len(jobs)), exited: make(chan struct{}),
		stored: make(chan struct{}), spool: req.Spool}
	for i := range h.done {
		h.done[i] = make(chan struct{})
		h.paths[i] = jobs[i].path
	}
	st.svc.pendMu.Lock()
	if st.svc.spools == nil {
		st.svc.spools = map[string]bool{}
	}
	st.svc.spools[h.spool] = true
	st.svc.pendMu.Unlock()
	h.detach = context.AfterFunc(ctx, cancel)
	if !st.svc.goBackground(func() { st.followParser(h, cmd, stdout, hctx, cancel) }) {
		h.detach()
		cancel()
		_ = cmd.Wait()
		st.svc.dropPending(h)
		h.removeSpool()
		return nil
	}
	return h
}

// followParser reads the helper's reports until it exits, then stores what it spooled and did
// not store, and closes h.stored. A report that does not read whole (formatReport) ends the
// helper: what it reported before stands, and the refresh parses the rest here. A line its end
// cut off is no report.
func (st *wsState) followParser(h *parser, cmd *exec.Cmd, stdout io.Reader, hctx context.Context, cancel context.CancelFunc) {
	defer cancel()
	r := bufio.NewReaderSize(stdout, 1<<20)
	n := 0
	for {
		line, err := r.ReadSlice('\n')
		if err != nil {
			if !errors.Is(err, io.EOF) {
				cancel() // a line past the buffer, or the pipe failed
			}
			break
		}
		i, es, ok := parseReport(string(line[:len(line)-1]))
		if !ok || i >= len(h.done) {
			st.svc.log.Warn("graph: parse helper said what it cannot have; parsing the rest here", "root", st.root)
			cancel()
			break
		}
		select {
		case <-h.done[i]:
		default:
			h.got[i] = es
			st.svc.addPending(h, es)
			close(h.done[i])
			n++
		}
	}
	_, _ = io.Copy(io.Discard, r) // until the helper's end closes its side
	err := cmd.Wait()
	if err != nil && hctx.Err() == nil {
		st.svc.log.Warn("graph: parse helper failed; parsing the rest here", "root", st.root, "done", n, "of", len(h.done), "err", err)
	}
	close(h.exited)
	if hook := st.svc.helperExited.Load(); hook != nil {
		(*hook)()
	}
	if err != nil || hctx.Err() != nil {
		h.lost = h.storeRest(st.svc)
	}
	st.svc.dropPending(h)
	h.removeSpool()
	close(h.stored)
}

// lineLog hands each line written to it to log (a helper's standard error).
type lineLog struct {
	mu   sync.Mutex
	buf  []byte
	log  func(string)
	seen int
}

func (l *lineLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf = append(l.buf, p...)
	for {
		i := bytes.IndexByte(l.buf, '\n')
		if i < 0 {
			break
		}
		if l.seen < 20 { // a helper in trouble says so once or twice, not per file
			l.log(string(l.buf[:i]))
		}
		l.seen++
		l.buf = l.buf[i+1:]
	}
	return len(p), nil
}
