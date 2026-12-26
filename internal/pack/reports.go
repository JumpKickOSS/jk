package pack

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"

	"jumpkick.build/jk/protocol"
)

// A report in protocol.ReportJSONL is read by jkd itself: one ReportLine (a worker/event payload
// without its exec token: test-case, test-container or diagnostic) per line. An exec action's
// file reports in that format are tailed while it runs, so its results reach the client as they
// happen; after the run, and on a cache hit, the whole file is read (a hit replays it). A line of
// a type jkd does not know is skipped; a complete one that does not parse is too, with a warning.

// reportFiles is the files of a report output: the file, or a directory's regular files sorted.
func reportFiles(p string) []string {
	fi, err := os.Stat(p)
	if err != nil {
		return nil
	}
	if !fi.IsDir() {
		return []string{p}
	}
	var out []string
	_ = filepath.WalkDir(p, func(f string, de os.DirEntry, err error) error {
		if err == nil && de.Type().IsRegular() {
			out = append(out, f)
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// Codes of the warnings about a jk:jsonl report that breaks its contract (protocol.ReportJSONL).
const (
	CodeReportRewritten = "core:report-rewritten"
	CodeReportLine      = "core:report-line"
)

// reportFile is a jk:jsonl report as far as it was read. Its writer only appends to it: one that
// is shorter than what was read was truncated or replaced, which is said, and it is then read
// from its start once its writer is done, so nothing in it is lost.
type reportFile struct {
	path string
	off  int64  // bytes read, line's included
	line []byte // the line still being written
	// rewritten: the writer truncated or replaced it; badLine: a line did not parse. Each is
	// said once.
	rewritten, badLine bool
}

// read forwards the lines written since the last read, through br. The line still being written
// is kept for the next one, unless final: the writer is done, and a last line without its newline
// counts. skip says the lines to leave out (nil: none). A file with nothing new costs a stat.
func (r *reportFile) read(br *bufio.Reader, final bool, skip func([]byte) bool, emit func(protocol.WorkerEvent)) {
	if r.rewritten && !final {
		return
	}
	fi, err := os.Stat(r.path)
	if err != nil {
		return
	}
	if fi.Size() < r.off {
		if !r.rewritten {
			warnReport(emit, CodeReportRewritten, "the report "+r.path+" was truncated or replaced while it was written; a jk:jsonl report is append-only, so its results may be reported twice")
		}
		r.rewritten, r.off, r.line = true, 0, nil
		if !final {
			return
		}
	}
	if fi.Size() == r.off && (!final || len(r.line) == 0) {
		return
	}
	f, err := os.Open(r.path)
	if err != nil {
		return
	}
	defer f.Close()
	if _, err := f.Seek(r.off, io.SeekStart); err != nil {
		return
	}
	br.Reset(f)
	for {
		chunk, err := br.ReadSlice('\n')
		r.off += int64(len(chunk))
		if err == bufio.ErrBufferFull || (err != nil && !final) {
			r.line = append(r.line, chunk...)
			if err != bufio.ErrBufferFull {
				return // the rest of the line is still to be written
			}
			continue
		}
		line := chunk
		if len(r.line) > 0 {
			line = append(r.line, chunk...)
			r.line = nil
		}
		r.take(bytes.TrimSpace(line), err == nil, skip, emit)
		if err != nil {
			return
		}
	}
}

// take forwards one line; whole says that its newline was written (a writer killed at its last
// line leaves half of one).
func (r *reportFile) take(line []byte, whole bool, skip func([]byte) bool, emit func(protocol.WorkerEvent)) {
	if len(line) == 0 || (skip != nil && skip(line)) {
		return
	}
	var ev protocol.ReportLine
	if err := json.Unmarshal(line, &ev); err != nil {
		if whole && !r.badLine {
			r.badLine = true
			warnReport(emit, CodeReportLine, "the report "+r.path+" has a line that is no jk:jsonl record, left out: "+err.Error())
		}
		return
	}
	switch ev.Type {
	case protocol.WevDiagnostic, protocol.WevTestCase, protocol.WevTestContainer:
		emit(ev)
	}
}

func warnReport(emit func(protocol.WorkerEvent), code, message string) {
	emit(protocol.WorkerEvent{Type: protocol.WevDiagnostic, Diagnostic: &protocol.Diagnostic{
		Severity: protocol.SeverityWarning, Code: code, Message: message}})
}

// reportBuffer is the buffer reports are read through: one for a tail's life, or for a replay.
func reportBuffer() *bufio.Reader { return bufio.NewReaderSize(nil, 64<<10) }

// reportTail follows an action's jk:jsonl file reports while it runs.
type reportTail struct {
	emit func(protocol.WorkerEvent)
	stop chan struct{}
	done chan struct{}
	mu   sync.Mutex
	// files are the reports as far as each was read, and br the one buffer they are read through.
	files []*reportFile
	br    *bufio.Reader
	// outer are the outermost containers whose counts it forwarded: whole, as a report writes a
	// container after every case under it.
	outer map[string]bool
}

// tailReports starts following pa's jk:jsonl reports that are file outputs; nil when it has none.
// A kept one is read after the run only: until its tool writes it, it is an earlier run's.
func tailReports(pa *PlannedAction, outs map[string]OutputInfo, emit func(protocol.WorkerEvent)) *reportTail {
	var files []*reportFile
	for _, r := range pa.Reports {
		if o, ok := outs[r.Output]; ok && r.Format == protocol.ReportJSONL && r.Kept == nil && o.Kind == "file" {
			files = append(files, &reportFile{path: o.Path})
		}
	}
	if len(files) == 0 {
		return nil
	}
	t := &reportTail{files: files, br: reportBuffer(), stop: make(chan struct{}), done: make(chan struct{}), outer: map[string]bool{}}
	t.emit = func(ev protocol.WorkerEvent) {
		if ev.Container != nil && len(ev.Container.Container) == 1 {
			t.outer[ev.Container.Container[0]] = true
		}
		emit(ev)
	}
	go func() {
		defer close(t.done)
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-t.stop:
				return
			case <-tick.C:
				t.read(false)
			}
		}
	}()
	return t
}

func (t *reportTail) read(final bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, f := range t.files {
		f.read(t.br, final, nil, t.emit)
	}
}

// finish stops following and reads what is left; nil-safe.
func (t *reportTail) finish() {
	if t == nil {
		return
	}
	close(t.stop)
	<-t.done
	t.read(true)
}

// containers are the outermost containers the tail forwarded whole, sorted; nil-safe.
func (t *reportTail) containers() []string {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Sorted(maps.Keys(t.outer))
}

// mergeSorted is the sorted union of a and b.
func mergeSorted(a, b []string) []string {
	if len(b) == 0 {
		return a
	}
	out := slices.Concat(a, b)
	slices.Sort(out)
	return slices.Compact(out)
}

// followed reports whether path's report was read as it was written (not to be read again).
func (t *reportTail) followed(path string) bool {
	if t == nil {
		return false
	}
	return slices.ContainsFunc(t.files, func(f *reportFile) bool { return f.path == path })
}

// readJSONLReport forwards every line of a jk:jsonl report output (a file, or a directory's
// files), stamping replayedFrom on a cache hit's replay.
func readJSONLReport(path string, replayedFrom int64, emit func(protocol.WorkerEvent)) {
	readJSONLReportAs(path, replayedFrom, emit, false)
}

// readJSONLReportAs is readJSONLReport; countsOnly leaves out the cases that passed or were
// skipped (quietCase), most without decoding their lines (quietCaseLine).
func readJSONLReportAs(path string, replayedFrom int64, emit func(protocol.WorkerEvent), countsOnly bool) {
	stamp := func(ev protocol.WorkerEvent) {
		if countsOnly && ev.Case != nil && quietCase(*ev.Case) {
			return
		}
		if replayedFrom > 0 {
			switch {
			case ev.Diagnostic != nil && ev.Diagnostic.ReplayedFrom == 0:
				d := *ev.Diagnostic
				d.ReplayedFrom = replayedFrom
				ev.Diagnostic = &d
			case ev.Case != nil && ev.Case.ReplayedFrom == 0:
				c := *ev.Case
				c.ReplayedFrom = replayedFrom
				ev.Case = &c
			case ev.Container != nil && ev.Container.ReplayedFrom == 0:
				c := *ev.Container
				c.ReplayedFrom = replayedFrom
				ev.Container = &c
			}
		}
		emit(ev)
	}
	var skip func([]byte) bool
	if countsOnly {
		skip = quietCaseLine
	}
	br := reportBuffer()
	for _, f := range reportFiles(path) {
		(&reportFile{path: f}).read(br, true, skip, stamp)
	}
}

// quietCase says whether c is a case a replay for counts leaves out: one that passed or was
// skipped on its first attempt (a re-run's pass is counted by its own case).
func quietCase(c protocol.TestResult) bool {
	return (c.Outcome == protocol.TestPassed || c.Outcome == protocol.TestSkipped) && c.Attempt <= 1
}

// quietCaseLine says, without decoding it, whether a report line is a case quietCase leaves out:
// a test-case line whose outcome is passed or skipped and that names no attempt. The quotes of a
// key and value are unescaped only outside a string, so the pairs cannot come from a message or
// output; a line written another way is decoded and judged by quietCase.
func quietCaseLine(line []byte) bool {
	if !bytes.HasPrefix(line, []byte(`{"type":"test-case",`)) || bytes.Contains(line, []byte(`"attempt":`)) {
		return false
	}
	return bytes.Contains(line, []byte(`"outcome":"passed"`)) || bytes.Contains(line, []byte(`"outcome":"skipped"`))
}
