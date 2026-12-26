package journal

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/protocol"
)

// ErrNotFound is returned for a run the journal does not hold (never recorded, or pruned).
var ErrNotFound = errors.New("journal: no such run")

// ErrUnreadable is wrapped by the error for a run whose record this jk does not read: another
// version of jk wrote it. It is skipped, never migrated; see Page.Unread.
var ErrUnreadable = errors.New("journal: a run another version of jk recorded")

// Filter selects runs for List. Empty fields match anything.
type Filter struct {
	Workspace string // exact workspace root
	// DirPrefix matches runs whose workspace is at or under it.
	DirPrefix string
	Verb      string
	Status    protocol.JobStatus
	State     RunState
	Trigger   string
	Session   string
	Origin    string
	Since     int64 // begun at or after (Unix ms)
	Until     int64 // begun before (Unix ms)
	// Failed matches runs that did not succeed (failed, cancelled or incomplete).
	Failed bool
	// SkipNoop leaves out runs that did no work.
	SkipNoop bool
	Limit    int    // default 20
	Cursor   string // Next of the previous page
}

// Page is one page of runs, newest first. Next is empty on the last page.
type Page struct {
	Runs []Summary
	Next string
	// Unread counts the runs of the workspaces asked about that this jk does not read (another
	// version recorded them): left out of Runs, whatever the filter.
	Unread int
}

func (f *Filter) match(s *Summary) bool {
	switch {
	case f.Workspace != "" && s.Workspace != cleanDir(f.Workspace),
		f.DirPrefix != "" && !underDir(s.Workspace, cleanDir(f.DirPrefix)),
		f.Verb != "" && s.Verb != f.Verb,
		f.Status != "" && s.Status != f.Status,
		f.State != "" && s.State != f.State,
		f.Trigger != "" && s.Trigger != f.Trigger,
		f.Session != "" && s.Session != f.Session,
		f.Origin != "" && s.Origin != f.Origin,
		f.Since > 0 && s.BegunAt < f.Since,
		f.Until > 0 && s.BegunAt >= f.Until,
		f.Failed && (s.Status == protocol.JobSucceeded || s.State == StateRunning),
		f.SkipNoop && s.Noop != "":
		return false
	}
	return true
}

func underDir(dir, prefix string) bool {
	sep := string(filepath.Separator)
	return dir == prefix || strings.HasPrefix(dir, strings.TrimSuffix(prefix, sep)+sep)
}

// cursor: "<begunAt>/<workspace key>/<build>" of the last run of the previous page.
type cursor struct {
	at    int64
	key   string
	build int64
}

func (c cursor) String() string { return fmt.Sprintf("%d/%s/%d", c.at, c.key, c.build) }

func parseCursor(s string) (cursor, bool) {
	p := strings.Split(s, "/")
	if len(p) != 3 {
		return cursor{}, false
	}
	at, e1 := strconv.ParseInt(p[0], 10, 64)
	n, e2 := strconv.ParseInt(p[2], 10, 64)
	return cursor{at, p[1], n}, e1 == nil && e2 == nil
}

// newer orders runs newest first: by when they began, then workspace key, then build number.
func newer(a, b cursor) bool {
	if a.at != b.at {
		return a.at > b.at
	}
	if a.key != b.key {
		return a.key > b.key
	}
	return a.build > b.build
}

// List returns runs matching f, newest first, a page at a time.
func (j *Journal) List(f Filter) Page {
	if f.Limit <= 0 {
		f.Limit = 20
	}
	type row struct {
		c cursor
		s Summary
	}
	var rows []row
	j.refresh()
	unread := 0
	j.mu.Lock()
	for key, ws := range j.workspaces {
		if f.Workspace == "" || ws.key == WorkspaceKey(f.Workspace) {
			unread += len(ws.unread)
		}
		for _, s := range ws.runs {
			if f.match(s) {
				rows = append(rows, row{cursor{s.BegunAt, key, s.BuildNumber}, *s})
			}
		}
	}
	j.mu.Unlock()
	sort.Slice(rows, func(a, b int) bool { return newer(rows[a].c, rows[b].c) })
	start := 0
	if c, ok := parseCursor(f.Cursor); ok {
		start = sort.Search(len(rows), func(i int) bool { return !newer(rows[i].c, c) || rows[i].c == c })
		if start < len(rows) && rows[start].c == c {
			start++
		}
	}
	p := Page{Unread: unread}
	for i := start; i < len(rows) && len(p.Runs) < f.Limit; i++ {
		p.Runs = append(p.Runs, rows[i].s)
	}
	if end := start + len(p.Runs); end < len(rows) && len(p.Runs) > 0 {
		p.Next = rows[end-1].c.String()
	}
	return p
}

// Get reads one run's record. A run another daemon left running is read as it is now, and
// recovered first when that daemon is gone.
func (j *Journal) Get(workspace string, build int64) (*Record, error) {
	key := WorkspaceKey(workspace)
	r, err := j.readRecord(key, build)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if r.State != StateRunning {
		return r, nil
	}
	ws, _ := j.workspace(workspace, false)
	if ws == nil || j.isLive(ws, build) {
		return r, nil
	}
	if s := j.settleForeign(ws, build); s != nil && s.State != StateRunning {
		j.mu.Lock()
		ws.runs[build] = s
		j.mu.Unlock()
		if rr, err := j.readRecord(key, build); err == nil {
			r = rr
		}
	}
	j.markStale(ws, r)
	return r, nil
}

// markStale reports a running record whose owner is gone, and that recovery could not rebuild,
// as incomplete.
func (j *Journal) markStale(ws *wsState, r *Record) {
	if r.State != StateRunning || j.isLive(ws, r.BuildNumber) || j.ownerAlive(r.Owner) {
		return
	}
	r.State = StateIncomplete
	r.IncompleteReason = "the daemon recording it is gone"
}

// FindJob returns the run of a job id (NextJob), whichever of the home's daemons ran it: the
// newest, should two have it.
func (j *Journal) FindJob(job int64) (*Summary, bool) {
	j.refresh()
	var best *Summary
	j.mu.Lock()
	for _, ws := range j.workspaces {
		for _, s := range ws.runs {
			if s.Job == job && (best == nil || s.BegunAt > best.BegunAt) {
				best = s
			}
		}
	}
	j.mu.Unlock()
	if best == nil {
		return nil, false
	}
	c := *best
	return &c, true
}

// Unread is how many runs of workspace this jk does not read: another version recorded them.
func (j *Journal) Unread(workspace string) int {
	return j.List(Filter{Workspace: workspace, Limit: 1}).Unread
}

// Last returns the newest settled run of a workspace matching f (f.Workspace is set from the
// argument; running runs are skipped). The answer to "what happened last time here".
func (j *Journal) Last(workspace string, f Filter) (*Summary, bool) {
	f.Workspace = workspace
	f.Limit = 1 << 30
	for _, s := range j.List(f).Runs {
		if s.State != StateRunning {
			c := s
			return &c, true
		}
	}
	return nil, false
}

// Tests reads one run's test results.
func (j *Journal) Tests(workspace string, build int64) (*TestReport, error) {
	tr, err := readTests(filepath.Join(j.runDir(WorkspaceKey(workspace), build), TestsFile))
	if errors.Is(err, fs.ErrNotExist) {
		if _, rerr := os.Stat(j.runDir(WorkspaceKey(workspace), build)); rerr != nil {
			return nil, ErrNotFound
		}
		return &TestReport{}, nil
	}
	return tr, err
}

// Results reads one run's results file, without its byte-order mark.
func (j *Journal) Results(workspace string, build int64) ([]byte, error) {
	b, err := os.ReadFile(filepath.Join(j.runDir(WorkspaceKey(workspace), build), ResultsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	return []byte(strings.TrimPrefix(string(b), bom)), err
}

// Details defaults and limits, as the MCP details tool's.
const (
	DefaultDetailsTail = 80
	MaxDetailsTail     = 400
	DefaultDetailsMax  = 24_000
)

// DefaultDetailsTypes is what an agent acts on first.
var DefaultDetailsTypes = []string{protocol.EvDiagnostic, protocol.EvStepFinished}

// DetailsQuery pages through a run's transcript from its newest end.
type DetailsQuery struct {
	Types    []string // event types; empty: DefaultDetailsTypes; "*": every type
	Tail     int      // events wanted; default 80, at most 400
	Next     int      // cursor: matching events already consumed from the newest end
	MaxBytes int      // budget for the events returned; default 24,000. The newest event is always returned
}

// DetailsPage is one page of a transcript, oldest first within the page. Count is how many events
// matched in all; Next, when Truncated, is the cursor for the older events.
type DetailsPage struct {
	Path      string            `json:"path"`
	Types     []string          `json:"types"`
	Count     int               `json:"count"`
	Events    []json.RawMessage `json:"events"`
	Truncated bool              `json:"truncated,omitempty"`
	Next      int               `json:"next,omitempty"`
}

// detailsLineMax bounds a line of a transcript a reader takes: a longer one is skipped, and every
// line after it still read.
const detailsLineMax = 16 << 20

// Details reads a page of a run's details.jsonl. A transcript still being written is read as far
// as it has reached; a torn last line is skipped.
func (j *Journal) Details(workspace string, build int64, q DetailsQuery) (*DetailsPage, error) {
	path := filepath.Join(j.runDir(WorkspaceKey(workspace), build), DetailsFile)
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return ReadDetails(path, q)
}

// ReadDetails pages a details.jsonl file; see Details.
func ReadDetails(path string, q DetailsQuery) (*DetailsPage, error) {
	types := q.Types
	if len(types) == 0 {
		types = DefaultDetailsTypes
	}
	all := slices.Contains(types, "*")
	want := q.Tail
	if want <= 0 {
		want = DefaultDetailsTail
	}
	want = min(want, MaxDetailsTail)
	skip := max(0, q.Next)
	budget := q.MaxBytes
	if budget <= 0 {
		budget = DefaultDetailsMax
	}
	matches := func(line []byte) bool {
		if len(line) == 0 {
			return false
		}
		if all {
			return json.Valid(line)
		}
		var h struct {
			Type string `json:"type"`
		}
		return json.Unmarshal(line, &h) == nil && slices.Contains(types, h.Type)
	}
	f, err := osfile.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	// One pass, keeping where the newest skip+want matching lines are: a ring, whose oldest entry
	// each further match takes the place of. Then the page's own lines are read.
	type span struct {
		at int64
		n  int
	}
	keep := skip + want
	var ring []span
	total := 0
	err = eachLineAt(f, detailsLineMax, func(at int64, line []byte) {
		if !matches(line) {
			return
		}
		if s := (span{at, len(line)}); len(ring) < keep {
			ring = append(ring, s)
		} else {
			ring[total%keep] = s
		}
		total++
	})
	if err != nil {
		return nil, err
	}
	// The page's window: the want matches before the newest skip.
	newest := max(0, total-skip)
	window := make([][]byte, newest-max(0, newest-want))
	for i := range window {
		s := ring[(newest-len(window)+i)%keep]
		window[i] = make([]byte, s.n)
		if _, err := f.ReadAt(window[i], s.at); err != nil && err != io.EOF {
			return nil, err
		}
	}
	page := &DetailsPage{Path: path, Types: types, Count: total}
	used, first := 0, len(window)
	for i := len(window) - 1; i >= 0; i-- {
		if used+len(window[i]) > budget && first < len(window) {
			break
		}
		used += len(window[i])
		first = i
	}
	for _, l := range window[first:] {
		page.Events = append(page.Events, json.RawMessage(l))
	}
	older := total - skip - len(window[first:])
	if older > 0 {
		page.Truncated = true
		page.Next = skip + len(window[first:])
	}
	return page, nil
}
