package journal

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/cas"
)

// jobFile holds the last job id a daemon of the home was handed (NextJob); its lock is beside it.
const jobFile = "jobs"

// NextJob is a job id no other job of the home has, of this daemon, an earlier one or one that
// runs beside it (another elevation's, another container's): the ids count in a file of the
// journal's, under its lock. It is above after, the last id the caller used: an error leaves the
// caller to number a job itself.
func (j *Journal) NextJob(after int64) (int64, error) {
	path := filepath.Join(j.root, jobFile)
	unlock, err := cas.LockFile(path + ".lock")
	if err != nil {
		return 0, err
	}
	defer unlock()
	var last int64
	b, err := cas.ReadFile(path)
	if err == nil {
		last, err = strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	}
	if err != nil || last < 0 {
		last = j.lastJob() // no count yet, or a torn one
	}
	last = max(last, after) + 1
	return last, cas.WriteFileAtomic(path, []byte(strconv.FormatInt(last, 10)+"\n"), 0o600)
}

// lastJob is the largest job id among the runs kept.
func (j *Journal) lastJob() int64 {
	j.refresh()
	j.mu.Lock()
	defer j.mu.Unlock()
	var last int64
	for _, ws := range j.workspaces {
		for _, s := range ws.runs {
			last = max(last, s.Job)
		}
	}
	return last
}

// The index follows the disk by the directories' time stamps: one written less than stampSettles
// ago may be written again under the same stamp (a file system's coarse clock), so it is read
// again until it is older. A run directory whose record is not written yet is waited for as long
// as recordSettles; past it the daemon that made it died in between.
const (
	stampSettles  = 2 * time.Second
	recordSettles = time.Minute
)

// refresh brings the index up to what is on disk: the workspaces and runs the home's other
// daemon recorded or pruned since, and the end of runs it had running. Every query asks it first;
// unchanged directories cost a stat each.
func (j *Journal) refresh() {
	j.scanMu.Lock()
	root := filepath.Join(j.root, workspacesDir)
	if fi, err := os.Stat(root); err == nil && !fi.ModTime().Equal(j.rootScanned) {
		entries, _ := os.ReadDir(root)
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			j.mu.Lock()
			_, held := j.workspaces[e.Name()]
			j.mu.Unlock()
			if !held {
				j.known(e.Name())
			}
		}
		j.rootScanned = settled(fi.ModTime())
	}
	j.mu.Lock()
	all := make([]*wsState, 0, len(j.workspaces))
	for _, ws := range j.workspaces {
		all = append(all, ws)
	}
	j.mu.Unlock()
	for _, ws := range all {
		j.scanRuns(ws)
	}
	j.scanMu.Unlock()
	j.refreshForeign()
}

// settled is a directory's stamp when it is old enough to vouch for what was read, else zero.
func settled(stamp time.Time) time.Time {
	if time.Since(stamp) < stampSettles {
		return time.Time{}
	}
	return stamp
}

// scanRuns reads the runs of ws the index does not hold and drops those no longer on disk. The
// caller holds scanMu.
func (j *Journal) scanRuns(ws *wsState) {
	dir := filepath.Join(j.wsDir(ws.key), runsDir)
	fi, err := os.Stat(dir)
	if err != nil {
		if _, werr := os.Stat(filepath.Join(j.wsDir(ws.key), workspaceFile)); errors.Is(werr, os.ErrNotExist) {
			j.forget(ws) // the other daemon's retention removed it (dropGone)
		}
		return
	}
	if fi.ModTime().Equal(ws.scanned) {
		return
	}
	// The index before the listing: a run in it and not in the listing was removed, where one
	// this daemon began after the listing is in neither.
	gone := j.indexed(ws)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	whole := true
	for _, e := range entries {
		n, err := strconv.ParseInt(e.Name(), 10, 64)
		if err != nil || n <= 0 || !e.IsDir() {
			continue
		}
		if gone[n] {
			delete(gone, n)
			continue
		}
		s, err := j.readSummary(ws.key, n)
		if err != nil && !errors.Is(err, ErrUnreadable) {
			// Reserved, its record not written: about to be, or never.
			if di, derr := e.Info(); derr == nil && time.Since(di.ModTime()) < recordSettles {
				whole = false
			}
			continue
		}
		j.mu.Lock()
		if err != nil {
			ws.unread[n] = true
		} else if ws.runs[n] == nil { // this daemon's own may have been indexed meanwhile
			ws.runs[n] = s
		}
		j.mu.Unlock()
	}
	j.mu.Lock()
	for n := range gone {
		delete(ws.runs, n)
		delete(ws.unread, n)
	}
	j.mu.Unlock()
	ws.scanned = time.Time{}
	if whole {
		ws.scanned = settled(fi.ModTime())
	}
}

// indexed are the runs of ws the index holds, read or not.
func (j *Journal) indexed(ws *wsState) map[int64]bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := make(map[int64]bool, len(ws.runs)+len(ws.unread))
	for n := range ws.runs {
		out[n] = true
	}
	for n := range ws.unread {
		out[n] = true
	}
	return out
}
