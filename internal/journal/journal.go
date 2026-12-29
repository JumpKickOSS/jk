package journal

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/protocol"
)

// File names inside the journal. See the package documentation for the layout.
const (
	workspacesDir = "workspaces"
	workspaceFile = "workspace.json"
	seqFile       = "seq"
	// lockFile serialises a workspace's shared files (build numbers, histories, recovery)
	// between daemons: a successor and its draining predecessor may write them at once.
	lockFile    = "lock"
	runsDir     = "runs"
	RecordFile  = "record.json"
	SummaryFile = "summary.json"
	DetailsFile = "details.jsonl"
	ResultsFile = "jk-results.md"
	// ProblemsFile is the run's every problem with its source lines (AgentProblems): what
	// `jk results -A` prints.
	ProblemsFile    = "problems.txt"
	TestsFile       = "tests.jsonl"
	testHistoryFile = "test-history.jsonl"
	stepHistoryFile = "step-history.jsonl"
)

// Defaults for Options.
const (
	DefaultMaxRuns         = 50
	DefaultMaxAge          = 90 * 24 * time.Hour
	DefaultResultsMaxBytes = 48 << 10
	DefaultMaxDetailsBytes = 64 << 20
	DefaultFlushInterval   = 250 * time.Millisecond
)

// Options tune a Journal. Zero values take the defaults.
type Options struct {
	MaxRuns int           // finished runs kept per workspace; no-op runs go first
	MaxAge  time.Duration // finished runs older than this go
	// ResultsMaxBytes is the results file's byte budget.
	ResultsMaxBytes int
	// MaxDetailsBytes caps one run's details.jsonl; past it, output lines are dropped and
	// counted (every other event is still written).
	MaxDetailsBytes int64
	// FlushInterval is how long a details line may sit in memory before it reaches the file.
	FlushInterval time.Duration
	// Now is the wall clock; tests set it.
	Now func() time.Time
	// OwnerAlive says whether the daemon that left a running record is still alive (a draining
	// predecessor). Such a run is left to it: read as running, re-read on every query, and
	// recovered only once its owner is gone. Nil: every running record another journal left
	// belongs to a dead daemon.
	OwnerAlive func(Owner) bool
	// ProcessStart is this process's start (proc.Owner.Start), recorded in each running record's
	// owner for OwnerAlive. Empty: not recorded.
	ProcessStart string
	// TestHistoryRuns is how many runs of each test case the history keeps (default 100).
	TestHistoryRuns int
	// StepHistoryRuns is how many runs the step history keeps per workspace (default 60).
	StepHistoryRuns int
}

// Journal is the store of build records under one state directory. It is safe for concurrent
// use, and two daemons of one home may hold one each over the same directory: the files both
// write are written under the workspace's lock, and each index follows what the other records
// (refresh).
type Journal struct {
	root     string
	opts     Options
	instance Owner

	mu         sync.Mutex
	workspaces map[string]*wsState // by key
	procMu     sync.Mutex          // guards the daemon's memory file (RememberProcessMemory)
	live       map[*Recorder]struct{}
	// syncs are the settled records being synced in the background (writeRecord), by
	// syncWritten (cas.SyncWritten; tests hold it).
	syncs       sync.WaitGroup
	syncWritten func(string) error
	// scanMu serialises refresh; rootScanned (as wsState.scanned) is under it.
	scanMu      sync.Mutex
	rootScanned time.Time
	// tail is the section another service ends a settled run's results file with (SetResultsTail).
	tail atomic.Pointer[ResultsTail]
}

// ResultsTail gives the section, in the results file's markdown, that ends a settled run's
// results file: what a service beside the journal has to say about the run (the front's
// stale-anchor check). own is the run's own results file, latest its latest copy ("" when none
// is written). It is called once per settled run, while the run's job is settling: it must not
// block. "" adds nothing.
type ResultsTail func(rec *Record, own, latest string) string

// SetResultsTail installs the results file's tail: the file is then whole when the run settles,
// with no second writer after it.
func (j *Journal) SetResultsTail(f ResultsTail) {
	if f == nil {
		j.tail.Store(nil)
		return
	}
	j.tail.Store(&f)
}

func (j *Journal) resultsTail(rec *Record, own, latest string) string {
	f := j.tail.Load()
	if f == nil {
		return ""
	}
	return (*f)(rec, own, latest)
}

// Synced waits for the settled records written so far to be synced to disk.
func (j *Journal) Synced() { j.syncs.Wait() }

type wsState struct {
	key  string
	dir  string
	mu   sync.Mutex // guards the workspace's shared files and build-number allocation
	runs map[int64]*Summary
	// unread are the runs whose record this journal does not read: another version of jk wrote
	// them (two versions share a home when CI runs the release a project's form chooses). They
	// are listed by no query, counted in each, and go by their directory's age.
	unread map[int64]bool
	// scanned is the time stamp of the workspace's runs directory when the index last took all of
	// it (Journal.scanRuns, under scanMu); zero: it is to be read again.
	scanned time.Time
}

// lock takes the workspace's shared-file lock: ws.mu in this process and the workspace's lock
// file across daemons. A lock file that cannot be taken (a read-only journal) leaves ws.mu alone
// guarding, as before.
func (j *Journal) lock(ws *wsState) func() {
	ws.mu.Lock()
	unlock, err := cas.LockFile(filepath.Join(j.wsDir(ws.key), lockFile))
	if err != nil {
		return ws.mu.Unlock
	}
	return func() { unlock(); ws.mu.Unlock() }
}

// Open opens (creating) the journal under root, loads its index and recovers the records of jobs
// whose daemon died mid-way: each is rebuilt from its details transcript and marked incomplete.
func Open(root string, opts Options) (*Journal, error) {
	if opts.MaxRuns <= 0 {
		opts.MaxRuns = DefaultMaxRuns
	}
	if opts.MaxAge <= 0 {
		opts.MaxAge = DefaultMaxAge
	}
	if opts.ResultsMaxBytes <= 0 {
		opts.ResultsMaxBytes = DefaultResultsMaxBytes
	}
	if opts.MaxDetailsBytes <= 0 {
		opts.MaxDetailsBytes = DefaultMaxDetailsBytes
	}
	if opts.FlushInterval <= 0 {
		opts.FlushInterval = DefaultFlushInterval
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.TestHistoryRuns <= 0 {
		opts.TestHistoryRuns = 100
	}
	if opts.StepHistoryRuns <= 0 {
		opts.StepHistoryRuns = 60
	}
	if err := os.MkdirAll(filepath.Join(root, workspacesDir), 0o700); err != nil {
		return nil, fmt.Errorf("journal: %w", err)
	}
	var id [8]byte
	_, _ = rand.Read(id[:])
	j := &Journal{
		root:       root,
		opts:       opts,
		instance:   Owner{Instance: hex.EncodeToString(id[:]), PID: os.Getpid(), Start: opts.ProcessStart},
		workspaces: map[string]*wsState{},
		live:       map[*Recorder]struct{}{},
	}
	if _, err := os.ReadDir(filepath.Join(root, workspacesDir)); err != nil {
		return nil, fmt.Errorf("journal: %w", err)
	}
	j.refresh() // the index, and the records a dead daemon left running
	return j, nil
}

// Root is the journal's directory.
func (j *Journal) Root() string { return j.root }

func (j *Journal) nowMs() int64 { return j.opts.Now().UnixMilli() }

// WorkspaceKey is the directory name a workspace's runs are kept under: its leaf, made safe, and
// a digest of its cleaned path with forward slashes, so two checkouts with the same leaf never
// share history and one workspace's key is spelled one way on every host.
func WorkspaceKey(dir string) string {
	clean := cleanDir(dir)
	sum := sha256.Sum256([]byte(filepath.ToSlash(clean)))
	leaf := filepath.Base(clean)
	var b strings.Builder
	for _, r := range leaf {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
		if b.Len() >= 40 {
			break
		}
	}
	name := strings.Trim(b.String(), ".")
	if name == "" {
		name = "ws"
	}
	return name + "-" + hex.EncodeToString(sum[:6])
}

// cleanDir is a workspace path as records name it: cleaned, in the host's separators, as every
// other record names a directory (a Windows record that named its workspace C:/ws beside a job's
// C:\ws spelled one directory two ways).
func cleanDir(dir string) string {
	if dir == "" {
		return ""
	}
	return filepath.Clean(dir)
}

func (j *Journal) wsDir(key string) string { return filepath.Join(j.root, workspacesDir, key) }

func (j *Journal) runDir(key string, n int64) string {
	return filepath.Join(j.wsDir(key), runsDir, strconv.FormatInt(n, 10))
}

// workspace returns the state for dir, creating its directory when create is set; nil when the
// journal holds nothing of it.
func (j *Journal) workspace(dir string, create bool) (*wsState, error) {
	dir = cleanDir(dir)
	key := WorkspaceKey(dir)
	j.mu.Lock()
	ws := j.workspaces[key]
	j.mu.Unlock()
	if ws != nil {
		return ws, nil
	}
	if !create {
		return j.known(key), nil // the home's other daemon may have made it
	}
	if err := os.MkdirAll(filepath.Join(j.wsDir(key), runsDir), 0o700); err != nil {
		return nil, err
	}
	b, _ := json.Marshal(struct {
		Dir string `json:"dir"`
	}{dir})
	if err := cas.WriteFileAtomic(filepath.Join(j.wsDir(key), workspaceFile), append(b, '\n'), 0o600); err != nil {
		return nil, err
	}
	return j.hold(key, dir), nil
}

// known is the state of the workspace kept under key on disk; nil when there is none.
func (j *Journal) known(key string) *wsState {
	var id struct {
		Dir string `json:"dir"`
	}
	if b, err := cas.ReadFile(filepath.Join(j.wsDir(key), workspaceFile)); err != nil || json.Unmarshal(b, &id) != nil || id.Dir == "" {
		return nil
	}
	return j.hold(key, id.Dir)
}

// hold is the one state of the workspace under key, made when the journal holds none.
func (j *Journal) hold(key, dir string) *wsState {
	j.mu.Lock()
	defer j.mu.Unlock()
	ws, ok := j.workspaces[key]
	if !ok {
		ws = &wsState{key: key, dir: dir, runs: map[int64]*Summary{}, unread: map[int64]bool{}}
		j.workspaces[key] = ws
	}
	return ws
}

// ownerAlive reports whether the daemon named by a running record's owner still records it.
// This journal's own runs count as alive: Begin writes the record before it registers the
// recorder, and Close settles it.
func (j *Journal) ownerAlive(o *Owner) bool {
	switch {
	case o == nil:
		return false
	case o.Instance == j.instance.Instance:
		return true
	case j.opts.OwnerAlive == nil:
		return false
	}
	return j.opts.OwnerAlive(*o)
}

// isLive reports whether one of this journal's recorders holds run n of ws.
func (j *Journal) isLive(ws *wsState, n int64) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	for r := range j.live {
		if r.ws == ws && r.rec.BuildNumber == n {
			return true
		}
	}
	return false
}

// settleForeign re-reads run n of ws, which another daemon left running: the run as it is now
// (another daemon may have finished it since), or recovered as incomplete when its daemon is
// gone. Nil when the run cannot be read.
func (j *Journal) settleForeign(ws *wsState, n int64) *Summary {
	s, err := j.readSummary(ws.key, n)
	if err != nil || s.State != StateRunning {
		return s
	}
	rec, err := j.readRecord(ws.key, n)
	if err != nil || j.ownerAlive(rec.Owner) {
		return s
	}
	unlock := j.lock(ws)
	defer unlock()
	// Another successor may have recovered it while this one waited for the lock.
	if rec, err = j.readRecord(ws.key, n); err != nil || rec.State != StateRunning {
		if s2, err := j.readSummary(ws.key, n); err == nil {
			return s2
		}
		return s
	}
	if rs, err := j.recover(ws, rec); err == nil {
		return rs
	}
	return s
}

// refreshForeign re-reads every run this journal shows as running but does not record: the
// runs of a predecessor still draining when this daemon started, which it may have finished,
// or died leaving, since.
func (j *Journal) refreshForeign() {
	type ref struct {
		ws *wsState
		n  int64
	}
	var refs []ref
	j.mu.Lock()
	mine := map[*wsState]map[int64]bool{}
	for r := range j.live {
		if mine[r.ws] == nil {
			mine[r.ws] = map[int64]bool{}
		}
		mine[r.ws][r.rec.BuildNumber] = true
	}
	for _, ws := range j.workspaces {
		for n, s := range ws.runs {
			if s.State == StateRunning && !mine[ws][n] {
				refs = append(refs, ref{ws, n})
			}
		}
	}
	j.mu.Unlock()
	for _, r := range refs {
		if s := j.settleForeign(r.ws, r.n); s != nil && s.State != StateRunning {
			j.mu.Lock()
			if cur, ok := r.ws.runs[r.n]; ok && cur.State == StateRunning {
				r.ws.runs[r.n] = s
			}
			j.mu.Unlock()
		}
	}
}

func (j *Journal) fill(key string, s *Summary) {
	dir := j.runDir(key, s.BuildNumber)
	s.RunDir = dir
	s.DetailsPath = filepath.Join(dir, DetailsFile)
	s.ResultsPath = filepath.Join(dir, ResultsFile)
}

func (j *Journal) readSummary(key string, n int64) (*Summary, error) {
	var s Summary
	b, err := cas.ReadFile(filepath.Join(j.runDir(key, n), SummaryFile))
	if err == nil {
		err = json.Unmarshal(b, &s)
	}
	if err != nil {
		rec, rerr := j.readRecord(key, n)
		if rerr != nil {
			return nil, rerr
		}
		s = rec.summary()
	}
	s.BuildNumber = n
	j.fill(key, &s)
	return &s, nil
}

func (j *Journal) readRecord(key string, n int64) (*Record, error) {
	b, err := cas.ReadFile(filepath.Join(j.runDir(key, n), RecordFile))
	if err != nil {
		return nil, err
	}
	var r Record
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrUnreadable, filepath.Join(key, strconv.FormatInt(n, 10)), err)
	}
	r.BuildNumber = n
	return &r, nil
}

// writeRecord commits a record and its summary. The record is the commit point: it is written
// last, so a reader that sees it finished sees every other file of the run.
func (j *Journal) writeRecord(key string, rec *Record) error {
	dir := j.runDir(key, rec.BuildNumber)
	s := rec.summary()
	sb, err := json.Marshal(&s)
	if err != nil {
		return err
	}
	rb, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if err := cas.WriteFileAtomic(filepath.Join(dir, SummaryFile), append(sb, '\n'), 0o600); err != nil {
		return err
	}
	// The commit point: a settled record is synced, after the daemon has answered the client (the
	// sync ran inside the job's settle, before its job-finished reached the client: 4–13 ms a
	// job, 65 ms after a large build's writes); a running one is not, since a torn one fails to
	// parse and recovery starts from nothing. A power loss before the sync lands leaves the
	// record "running" (or torn), which Open settles from the details transcript.
	p := filepath.Join(dir, RecordFile)
	if err := cas.WriteFileAtomic(p, append(rb, '\n'), 0o600); err != nil || rec.State == StateRunning {
		return err
	}
	j.syncs.Add(1)
	go func() {
		defer j.syncs.Done()
		do := cas.SyncWritten
		if j.syncWritten != nil {
			do = j.syncWritten
		}
		_ = do(p)
	}()
	return nil
}

func (j *Journal) setSummary(ws *wsState, rec *Record) {
	s := rec.summary()
	j.fill(ws.key, &s)
	j.mu.Lock()
	ws.runs[rec.BuildNumber] = &s
	j.mu.Unlock()
}

// recover rebuilds a running record whose daemon is gone from its details transcript, renders
// its results file and marks it incomplete. The caller holds the workspace lock.
func (j *Journal) recover(ws *wsState, stub *Record) (*Summary, error) {
	dir := j.runDir(ws.key, stub.BuildNumber)
	rec := &Record{
		Workspace: stub.Workspace, Dir: stub.Dir, BuildNumber: stub.BuildNumber, Job: stub.Job,
		Origin: stub.Origin, Verb: stub.Verb, Trigger: stub.Trigger, Session: stub.Session,
		Client: stub.Client, Version: stub.Version, Commit: stub.Commit, Shape: stub.Shape,
		BegunAt: stub.BegunAt, Request: stub.Request, State: StateRunning,
	}
	acc := newAccumulator(rec)
	if sp, err := newSpill(dir, true); err == nil {
		acc.spill = sp
	}
	last := rec.BegunAt
	if f, err := osfile.Open(filepath.Join(dir, DetailsFile)); err == nil {
		_ = eachLine(f, detailsLineMax, func(line []byte) {
			e, err := protocol.DecodeJobEvent(line)
			if err != nil {
				return // a torn last line
			}
			now := rec.BegunAt
			if rec.StartedAt > 0 {
				now = rec.StartedAt + e.Header().T
			}
			last = max(last, now)
			acc.apply(e, now)
		})
		f.Close()
	}
	if fi, err := os.Stat(filepath.Join(dir, DetailsFile)); err == nil {
		last = max(last, fi.ModTime().UnixMilli())
	}
	if rec.FinishedAt == 0 {
		rec.FinishedAt = last
		if rec.StartedAt > 0 && last > rec.StartedAt {
			rec.DurationMs = last - rec.StartedAt
		}
	}
	finished := rec.Status != "" // job-finished reached the transcript before the crash
	if finished {
		acc.finish(StateFinished, "")
	} else {
		acc.finish(StateIncomplete, "the daemon stopped before the job finished")
	}
	j.finalizeFiles(ws, rec, acc.report(), "", "", true)
	if err := j.writeRecord(ws.key, rec); err != nil {
		return nil, err
	}
	s := rec.summary()
	j.fill(ws.key, &s)
	return &s, nil
}

// Begin reserves the next build number of meta's workspace, writes the run's running record and
// opens its details transcript. The daemon calls it at submit, before the job's first event, so
// job-started can carry the build number and details path; it then tees every event of the job
// into the recorder's Consume.
func (j *Journal) Begin(meta Meta) (*Recorder, error) {
	if meta.Workspace == "" {
		return nil, errors.New("journal: begin: no workspace")
	}
	ws, n, err := j.reserveIn(meta.Workspace)
	if err != nil {
		return nil, fmt.Errorf("journal: %w", err)
	}
	request, err := secrets.WithoutLoginsIn(meta.Request)
	if err != nil {
		return nil, fmt.Errorf("journal: %w", err)
	}
	if request != nil { // a copy
		if i := request.Image; i != nil {
			i.Registry, i.Tag = secrets.WithoutImageLogin(i.Registry), secrets.WithoutImageLogin(i.Tag)
		}
		if p := request.Publish; p != nil {
			p.Repository = secrets.URLForMessage(p.Repository)
		}
		if a := request.Audit; a != nil {
			a.Source = secrets.URLForMessage(a.Source)
		}
	}
	owner := j.instance
	rec := &Record{
		Workspace: cleanDir(meta.Workspace), Dir: meta.Dir, BuildNumber: n, Origin: meta.Origin,
		Verb: meta.Verb, Trigger: meta.Trigger, Session: meta.Session, Client: meta.Client,
		Version: meta.Version, Commit: meta.Commit, Shape: meta.Shape, State: StateRunning,
		BegunAt: j.nowMs(), Request: request, Owner: &owner,
	}
	if rec.Dir == "" {
		rec.Dir = rec.Workspace
	}
	if rec.Shape == "" {
		rec.Shape = shapeOf(meta.Request)
	}
	dir := j.runDir(ws.key, n)
	details, err := osfile.OpenFile(filepath.Join(dir, DetailsFile), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("journal: %w", err)
	}
	if err := j.writeRecord(ws.key, rec); err != nil {
		details.Close()
		return nil, fmt.Errorf("journal: %w", err)
	}
	j.setSummary(ws, rec)
	latest := meta.LatestResults
	switch latest {
	case "":
		latest = filepath.Join(rec.Workspace, "target", ResultsFile)
	case "-":
		latest = ""
	}
	acc := newAccumulator(rec)
	if acc.spill, err = newSpill(dir, false); err != nil {
		details.Close()
		return nil, fmt.Errorf("journal: %w", err)
	}
	r := &Recorder{j: j, ws: ws, rec: rec, acc: acc, dir: dir, details: details, latest: latest}
	j.mu.Lock()
	j.live[r] = struct{}{}
	j.mu.Unlock()
	return r, nil
}

// reserveIn reserves the next build number of dir's workspace. A workspace retention removed
// between the two (dropGone, this daemon's or the home's other) is made again, once.
func (j *Journal) reserveIn(dir string) (ws *wsState, n int64, err error) {
	for try := 0; ; try++ {
		if ws, err = j.workspace(dir, true); err != nil {
			return nil, 0, err
		}
		unlock := j.lock(ws)
		n, err = j.reserve(ws)
		unlock()
		if try > 0 || !errors.Is(err, fs.ErrNotExist) {
			return ws, n, err
		}
		j.forget(ws)
	}
}

// forget drops ws from the index.
func (j *Journal) forget(ws *wsState) {
	j.mu.Lock()
	if j.workspaces[ws.key] == ws {
		delete(j.workspaces, ws.key)
	}
	j.mu.Unlock()
}

// reserve allocates the workspace's next build number by creating its run directory: Mkdir is
// exclusive, so a number is never handed out twice, and the seq file keeps numbers rising after
// retention deleted the newest directories' predecessors.
func (j *Journal) reserve(ws *wsState) (int64, error) {
	runs := filepath.Join(j.wsDir(ws.key), runsDir)
	var n int64
	if b, err := os.ReadFile(filepath.Join(j.wsDir(ws.key), seqFile)); err == nil {
		n, _ = strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	}
	if entries, err := os.ReadDir(runs); err == nil {
		for _, e := range entries {
			if v, err := strconv.ParseInt(e.Name(), 10, 64); err == nil && v > n {
				n = v
			}
		}
	}
	for {
		n++
		err := os.Mkdir(filepath.Join(runs, strconv.FormatInt(n, 10)), 0o700)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrExist) {
			return 0, err
		}
	}
	return n, cas.WriteFileAtomic(filepath.Join(j.wsDir(ws.key), seqFile), []byte(strconv.FormatInt(n, 10)+"\n"), 0o600)
}

// Workspaces are the directories of every workspace the journal keeps runs of, as recorded: the
// workspaces this home has built.
func (j *Journal) Workspaces() []string {
	j.refresh()
	j.mu.Lock()
	defer j.mu.Unlock()
	out := make([]string, 0, len(j.workspaces))
	for _, ws := range j.workspaces {
		out = append(out, ws.dir)
	}
	return out
}

// Prune applies retention to every workspace: runs past the count, then runs past the age, never
// one still being recorded; and a workspace whose directory is gone goes with its last run. A
// workspace's own runs prune it as each settles, so this is for those nobody builds in: the
// daemon's maintenance calls it.
func (j *Journal) Prune() (removed int, err error) {
	j.refresh()
	j.mu.Lock()
	all := make([]*wsState, 0, len(j.workspaces))
	for _, ws := range j.workspaces {
		all = append(all, ws)
	}
	j.mu.Unlock()
	for _, ws := range all {
		n, perr := j.pruneWorkspace(ws)
		removed += n
		if err == nil {
			err = perr
		}
		j.dropGone(ws)
	}
	return removed, err
}

// dropGone removes what the journal keeps of a workspace whose directory no longer exists, once
// retention took its last run: every start read it, and nothing would ever remove it. One that
// never had a run goes by the age of its directory.
func (j *Journal) dropGone(ws *wsState) {
	if _, err := os.Stat(ws.dir); !errors.Is(err, fs.ErrNotExist) {
		return
	}
	dir := j.wsDir(ws.key)
	if fi, err := os.Stat(filepath.Join(dir, workspaceFile)); err != nil || j.nowMs()-fi.ModTime().UnixMilli() <= j.opts.MaxAge.Milliseconds() {
		return
	}
	unlock := j.lock(ws)
	// Under the lock no daemon reserves a run here; one that comes after finds the directory gone
	// and makes the workspace anew (reserveIn).
	if runs, err := os.ReadDir(filepath.Join(dir, runsDir)); err != nil || len(runs) > 0 {
		unlock()
		return
	}
	for _, name := range []string{runsDir, workspaceFile, seqFile, memoryFile, testHistoryFile, stepHistoryFile} {
		_ = os.RemoveAll(filepath.Join(dir, name))
	}
	j.forget(ws)
	unlock()
	_, _ = cas.RemoveLockFile(filepath.Join(dir, lockFile))
	_ = os.Remove(dir) // only when nothing was made in it meanwhile
}

func (j *Journal) pruneWorkspace(ws *wsState) (int, error) {
	now := j.nowMs()
	j.mu.Lock()
	live := map[int64]bool{}
	for r := range j.live {
		if r.ws == ws {
			live[r.rec.BuildNumber] = true
		}
	}
	var done []*Summary
	for n, s := range ws.runs {
		if !live[n] && s.State != StateRunning {
			done = append(done, s)
		}
	}
	j.mu.Unlock()
	// Newest first.
	sort.Slice(done, func(a, b int) bool { return done[a].BuildNumber > done[b].BuildNumber })
	victims := map[int64]bool{}
	for _, s := range done {
		at := s.FinishedAt
		if at == 0 {
			at = s.BegunAt
		}
		if now-at > j.opts.MaxAge.Milliseconds() {
			victims[s.BuildNumber] = true
		}
	}
	keep := 0
	for _, s := range done {
		if !victims[s.BuildNumber] {
			keep++
		}
	}
	// Over the count: no-op runs go first, oldest first; then the oldest of the rest. Never the
	// newest: it is the run that just settled, whose verdict its caller is about to read (once a
	// workspace had MaxRuns runs that did work, every no-op run was gone as it settled, and the
	// MCP build said FAIL, no run record).
	for _, noopFirst := range []bool{true, false} {
		for i := len(done) - 1; i >= 1 && keep > j.opts.MaxRuns; i-- {
			s := done[i]
			if victims[s.BuildNumber] || (noopFirst && s.Noop == "") {
				continue
			}
			victims[s.BuildNumber] = true
			keep--
		}
	}
	// A run this journal does not read goes by its directory's age alone.
	j.mu.Lock()
	unread := slices.Collect(maps.Keys(ws.unread))
	j.mu.Unlock()
	for _, n := range unread {
		if fi, err := os.Stat(j.runDir(ws.key, n)); err == nil && now-fi.ModTime().UnixMilli() > j.opts.MaxAge.Milliseconds() {
			victims[n] = true
		}
	}
	cas.SweepStagedIn(j.wsDir(ws.key), time.UnixMilli(now))
	var firstErr error
	removed := 0
	for n := range victims {
		if err := os.RemoveAll(j.runDir(ws.key, n)); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		removed++
		j.mu.Lock()
		delete(ws.runs, n)
		delete(ws.unread, n)
		j.mu.Unlock()
	}
	return removed, firstErr
}

// shapeOf fingerprints what shaped a request's work, for the step history: two runs of one shape
// do comparable work per step. Members are left out: the history is keyed by member already.
func shapeOf(req *protocol.BuildRequest) string {
	if req == nil {
		return "default"
	}
	var parts []string
	if req.Profile != "" {
		parts = append(parts, "profile="+req.Profile)
	}
	if len(req.Variants) > 0 {
		parts = append(parts, "variants="+strings.Join(req.Variants, ","))
	}
	if req.Force {
		parts = append(parts, "forced")
	}
	if req.SkipTests {
		parts = append(parts, "no-tests")
	}
	if req.TestOnly {
		parts = append(parts, "test-only")
	}
	if t := req.Tests; t != nil {
		if len(t.Containers)+len(t.Cases)+len(t.IncludeTags)+len(t.ExcludeTags) > 0 {
			parts = append(parts, "filtered")
		}
		if t.AllSuites {
			parts = append(parts, "suites=all")
		} else if len(t.Suites) > 0 {
			s := append([]string(nil), t.Suites...)
			sort.Strings(s)
			parts = append(parts, "suites="+strings.Join(s, ","))
		}
		if t.Coverage {
			parts = append(parts, "coverage")
		}
	}
	if len(parts) == 0 {
		return "default"
	}
	return strings.Join(parts, " ")
}
