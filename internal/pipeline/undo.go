package pipeline

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/protocol"
)

// A dependency edit (deps/edit) writes a manifest, and the lock job after it resolves what the
// manifest now asks for. When that fails, the edit is taken back: a version nobody publishes would
// otherwise stay in the manifest and fail every build after it. jkd keeps what the files held, in
// memory, from the edit to the end of its lock job.

// undoFile is a file an edit wrote.
type undoFile struct {
	path          string
	before, after []byte
}

// undoKept is how many edits wait for a lock job at once; one whose client went away between the
// two is dropped by those after it.
const undoKept = 32

// undoLog is the edits whose lock job has not ended, by id. Its zero value is empty.
type undoLog struct {
	mu    sync.Mutex
	last  int64
	order []string
	edits map[string][]undoFile
}

// keep remembers files as one edit and is its id; "" for an edit that wrote none.
func (l *undoLog) keep(files []undoFile) string {
	if len(files) == 0 {
		return ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.edits == nil {
		l.edits = map[string][]undoFile{}
	}
	if len(l.order) >= undoKept {
		delete(l.edits, l.order[0])
		l.order = l.order[1:]
	}
	l.last++
	id := strconv.FormatInt(l.last, 10)
	l.order, l.edits[id] = append(l.order, id), files
	return id
}

// take is the files of the edit id, forgotten: nil for one not known.
func (l *undoLog) take(id string) []undoFile {
	l.mu.Lock()
	defer l.mu.Unlock()
	files := l.edits[id]
	delete(l.edits, id)
	for i, o := range l.order {
		if o == id {
			l.order = append(l.order[:i:i], l.order[i+1:]...)
			break
		}
	}
	return files
}

// settleEdits ends the edits a lock job followed: they stand when it succeeded, else their files
// are put back, the last edit first, and the job (of dir) says which.
func (p *Pipeline) settleEdits(dir string, ids []string, ok bool, emit func(protocol.JobEvent)) {
	var back []string
	for i := len(ids) - 1; i >= 0; i-- {
		files := p.undo.take(ids[i])
		if ok {
			continue
		}
		done, err := putBack(files)
		for _, f := range done {
			if rel, ok := osfile.BelowReal(dir, f); ok {
				f = filepath.ToSlash(rel)
			}
			if !slices.Contains(back, f) {
				back = append(back, f)
			}
		}
		if err != nil {
			emit(&protocol.DiagnosticEvent{Diagnostic: protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: "core:edit-kept",
				Message: "the edit could not be taken back: " + err.Error()}})
		}
	}
	if len(back) > 0 {
		emit(&protocol.DiagnosticEvent{Diagnostic: protocol.Diagnostic{Severity: protocol.SeverityNotice, Code: "core:edit-undone",
			Message: "the edit was taken back: " + strings.Join(back, ", ") + map[bool]string{true: " is", false: " are"}[len(back) == 1] + " as before"}})
	}
}

// putBack writes each file's earlier content over the edit's, last first, and is the files it put
// back. One that no longer holds what the edit wrote is somebody's later change and stays.
func putBack(files []undoFile) (done []string, err error) {
	for i := len(files) - 1; i >= 0; i-- {
		f := files[i]
		now, rerr := os.ReadFile(f.path)
		if rerr == nil && bytes.Equal(now, f.after) {
			rerr = writeKeepingMode(f.path, f.before)
			if rerr == nil {
				done = append(done, f.path)
			}
		}
		if rerr != nil && err == nil {
			err = rerr
		}
	}
	return done, err
}

// writeKeepingMode writes a file whole, with the mode it has.
func writeKeepingMode(path string, b []byte) error {
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	return cas.WriteFileAtomic(path, b, mode)
}
