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
// happen; after the run, and on a cache hit, the whole file is read (a hit replays it). A line
// that does not parse, or of a type jkd does not know, is skipped.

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

// readReportLines forwards the complete lines of the jk:jsonl file p from byte offset from, and
// returns the offset after the last complete line (a line still being written waits, unless final:
// the writer is done, and a last line without its newline counts).
func readReportLines(p string, from int64, final bool, emit func(protocol.WorkerEvent)) int64 {
	return readReportLinesSkipping(p, from, final, nil, emit)
}

// readReportLinesSkipping is readReportLines, leaving out the lines skip says (nil: none).
func readReportLinesSkipping(p string, from int64, final bool, skip func([]byte) bool, emit func(protocol.WorkerEvent)) int64 {
	f, err := os.Open(p)
	if err != nil {
		return from
	}
	defer f.Close()
	if _, err := f.Seek(from, io.SeekStart); err != nil {
		return from
	}
	r := bufio.NewReaderSize(f, 64<<10)
	for {
		line, err := r.ReadBytes('\n')
		if err != nil && (!final || len(line) == 0) {
			return from // a partial line: read again later
		}
		from += int64(len(line))
		line = bytes.TrimSpace(line)
		if len(line) == 0 || (skip != nil && skip(line)) {
			if err != nil {
				return from
			}
			continue
		}
		var ev protocol.ReportLine
		if json.Unmarshal(line, &ev) != nil {
			continue
		}
		switch ev.Type {
		case protocol.WevDiagnostic, protocol.WevTestCase, protocol.WevTestContainer:
			emit(ev)
		}
		if err != nil {
			return from
		}
	}
}

// reportTail follows an action's jk:jsonl file reports while it runs.
type reportTail struct {
	paths []string
	emit  func(protocol.WorkerEvent)
	stop  chan struct{}
	done  chan struct{}
	mu    sync.Mutex
	off   map[string]int64
	// outer are the outermost containers whose counts it forwarded: whole, as a report writes a
	// container after every case under it.
	outer map[string]bool
}

// tailReports starts following pa's jk:jsonl reports that are file outputs; nil when it has none.
func tailReports(pa *PlannedAction, outs map[string]OutputInfo, emit func(protocol.WorkerEvent)) *reportTail {
	var paths []string
	for _, r := range pa.Reports {
		if o, ok := outs[r.Output]; ok && r.Format == protocol.ReportJSONL && o.Kind == "file" {
			paths = append(paths, o.Path)
		}
	}
	if len(paths) == 0 {
		return nil
	}
	t := &reportTail{paths: paths, stop: make(chan struct{}), done: make(chan struct{}), off: map[string]int64{}, outer: map[string]bool{}}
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
	for _, p := range t.paths {
		t.off[p] = readReportLines(p, t.off[p], final, t.emit)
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
	for _, p := range t.paths {
		if p == path {
			return true
		}
	}
	return false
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
	for _, f := range reportFiles(path) {
		readReportLinesSkipping(f, 0, true, skip, stamp)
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
