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
	"strconv"
	"sync"
	"sync/atomic"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/envconfig"
	"jumpkick.build/jk/internal/graph/extract/outline"
	"jumpkick.build/jk/internal/graph/extract/syntactic"
	"jumpkick.build/jk/internal/graph/extract/templates"
)

// parseRequest is what a parse helper is given on its standard input (one JSON object): the
// files to parse, in order, and where the fragment cache is. It answers with one line per file
// parsed or found cached ("<index>\n", in any order), then exits.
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
	Store string      `json:"store,omitempty"`
	Owned string      `json:"owned,omitempty"`
	Blobs string      `json:"blobs,omitempty"`
	Keys  string      `json:"keys"`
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
// order, stores them as the refresh does (blob, then key, never the key of a partial parse),
// and writes each file's index to out once it is done.
func ServeParse(in io.Reader, out io.Writer, extra func(*graph.Registry) error) error {
	var req parseRequest
	if err := json.NewDecoder(in).Decode(&req); err != nil {
		return fmt.Errorf("graph-parse: request: %w", err)
	}
	debug.SetGCPercent(bulkGOGC)
	r := &graph.Registry{}
	if err := syntactic.Register(r, req.Syntax); err != nil {
		return err
	}
	if err := envconfig.Register(r); err != nil {
		return err
	}
	if err := outline.Register(r); err != nil {
		return err
	}
	if err := templates.Register(r); err != nil {
		return err
	}
	if err := registerCompiledOnly(r, req.CompiledOnly); err != nil {
		return err
	}
	if extra != nil {
		if err := extra(r); err != nil {
			return err
		}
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
				f := req.Files[i]
				parseInto(r, blobs, keys, req.Root, f)
				mu.Lock()
				w.WriteString(strconv.Itoa(i))
				w.WriteByte('\n')
				w.Flush()
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return w.Flush()
}

// parseInto parses the file f into the cache, as readOne would, where a key is missing.
func parseInto(reg *graph.Registry, blobs blobStore, keys keyIndex, root string, f parseFile) {
	src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f.Path)))
	if err != nil || len(src) > MaxFileBytes {
		return
	}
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
		if err != nil || len(frag.Files) > 0 && frag.Files[0].Partial {
			continue // the refresh parses it again and says why
		}
		if blob, err := encode(blobs, frag); err == nil {
			_ = keys.put(key, blob)
		}
	}
}

// parser is a running parse helper: which of a refresh's jobs it has finished.
type parser struct {
	done   []chan struct{}
	cancel context.CancelFunc
	exited chan struct{}
}

// wait blocks until the helper has finished job i, or has stopped.
func (h *parser) wait(i int) {
	select {
	case <-h.done[i]:
	case <-h.exited:
	}
}

// stop ends the helper (a refresh cancelled part way) and waits for it.
func (h *parser) stop() {
	h.cancel()
	<-h.exited
}

// startParser starts the parse helper for a bulk read's jobs, or returns nil: none configured,
// too few files, extractors only this process has (tests), or it would not start.
func (st *wsState) startParser(ctx context.Context, jobs []job) *parser {
	cmdline := st.svc.cfg.ParseCommand
	if len(cmdline) == 0 || len(jobs) < bulkRead || st.svc.register != nil {
		return nil
	}
	req := parseRequest{Root: st.root, Syntax: st.regOpts, Registry: st.regKey, CompiledOnly: st.regOnly, Keys: st.svc.keys.dir, Files: make([]parseFile, len(jobs))}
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
	hctx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(hctx, cmdline[0], cmdline[1:]...)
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
	h := &parser{done: make([]chan struct{}, len(jobs)), cancel: cancel, exited: make(chan struct{})}
	for i := range h.done {
		h.done[i] = make(chan struct{})
	}
	go func() {
		defer close(h.exited)
		sc := bufio.NewScanner(stdout)
		n := 0
		for sc.Scan() {
			if i, err := strconv.Atoi(sc.Text()); err == nil && i >= 0 && i < len(h.done) {
				select {
				case <-h.done[i]:
				default:
					close(h.done[i])
					n++
				}
			}
		}
		if err := cmd.Wait(); err != nil && hctx.Err() == nil {
			st.svc.log.Warn("graph: parse helper failed; parsing the rest here", "root", st.root, "done", n, "of", len(jobs), "err", err)
		}
	}()
	return h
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
