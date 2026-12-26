package proc

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// HostLeaseFile is the shared file's name under its directory.
const HostLeaseFile = "worker-leases"

const (
	// hostFresh is how long a cached reading of the other processes may be reused.
	hostFresh = 250 * time.Millisecond
	// hostContended is the wait for the file lock that counts as contention.
	hostContended = 10 * time.Millisecond
	retryFirst    = 50 * time.Millisecond
	retryMost     = 5 * time.Second
)

// HostLine is what one process records in the shared file: its own budget and slot cap, the bytes
// its ledger charges, the slots its workers take, how many leases it has queued, and the workers it
// started.
type HostLine struct {
	Budget  int64
	SlotCap int
	Bytes   int64
	Slots   int
	Waiting int
	Workers []Owner
}

func (l HostLine) equal(o HostLine) bool {
	return l.Budget == o.Budget && l.SlotCap == o.SlotCap && l.Bytes == o.Bytes && l.Slots == o.Slots &&
		l.Waiting == o.Waiting && slices.Equal(l.Workers, o.Workers)
}

// HostReading is what the other processes of the file hold, summed, and the budget and slot cap
// every process leases against: the first live line's (0 when this process's line is first, or
// there is none).
type HostReading struct {
	Bytes   int64
	Slots   int
	Waiting int
	Budget  int64
	SlotCap int
}

// Publication is a line this process records, numbered in the order its ledger made it. A line
// numbered below the one already recorded is older than what the file holds and is not written.
type Publication struct {
	Seq  int64
	Line HostLine
}

// HostCounts is what a HostLeases has met: exchanges that waited for the file lock, and lines of
// gone processes whose leases or workers it reclaimed.
type HostCounts struct {
	LockWaits int64
	Reclaims  int64
}

// HostLeases is this process's line in a file that every daemon of one memory budget shares, so
// the budget, its overbook ceiling and the slot cap bound the host rather than one process: a
// daemon still draining and the successor that took over lease from one total.
//
// The file has one line per live process,
//
//	<pid> <start-ms> <budget> <slot-cap> <bytes> <slots> <waiting> [<pid>:<start-ms> ...]
//
// the trailing pairs naming the workers it started, and is replaced whole under an exclusive lock
// on "worker-leases.lock". Each process writes only its own line, only when it changed, and keeps
// it where it is: the first line's budget and slot cap are the ones every process leases against
// until that process is gone.
//
// A reader drops every line whose process is gone, or whose pid now names a process started at
// another time, and stops the workers that line names which still run: their daemon cannot read
// their output, and a hung one would hold its memory with nothing counting it. A worker is stopped
// only when its pid still names the process started when the line says.
//
// When the file cannot be read or written the process leases against the others' last reading and
// logs that once.
type HostLeases struct {
	file, lockPath string
	self           Owner
	alive          func(Owner) bool
	stop           func([]Owner) int
	log            func(string)
	fresh          time.Duration
	replace        func(path, text string) error

	mu           sync.Mutex
	published    *HostLine
	publishedSeq int64
	last         HostReading
	readAt       time.Time
	read         bool
	warned       bool
	budgetNoted  bool
	slotNoted    bool
	lockWaits    int64
	reclaims     int64
}

// HostLeasesConfig builds a HostLeases. Zero fields take this process's defaults.
type HostLeasesConfig struct {
	// Dir holds the shared file. Callers choose one per user and memory budget.
	Dir string
	// Self is this process; CurrentOwner by default.
	Self Owner
	// Alive decides whether another line still counts; Owner.Alive by default.
	Alive func(Owner) bool
	// Stop is handed the workers of a line that does not and answers how many it stopped;
	// StopOwner on each by default.
	Stop func([]Owner) int
	// Log receives the one-line notes (reclaims, unreadable file, another budget in force).
	Log func(string)
	// fresh, for tests: how long Recent reuses a reading (default hostFresh).
	fresh time.Duration
	// replace, for tests: how the file is written (default replaceFile).
	replace func(path, text string) error
}

// NewHostLeases returns this process's share of cfg.Dir's file. It touches no file.
func NewHostLeases(cfg HostLeasesConfig) *HostLeases {
	h := &HostLeases{
		file:         filepath.Join(cfg.Dir, HostLeaseFile),
		lockPath:     filepath.Join(cfg.Dir, HostLeaseFile+".lock"),
		self:         cfg.Self,
		alive:        cfg.Alive,
		stop:         cfg.Stop,
		log:          cfg.Log,
		fresh:        cfg.fresh,
		replace:      cfg.replace,
		publishedSeq: -1,
	}
	if h.fresh <= 0 {
		h.fresh = hostFresh
	}
	if h.replace == nil {
		h.replace = replaceFile
	}
	if h.self.PID == 0 {
		h.self = CurrentOwner()
	}
	if h.alive == nil {
		h.alive = Owner.Alive
	}
	if h.stop == nil {
		h.stop = func(ws []Owner) int {
			n := 0
			for _, w := range ws {
				if StopOwner(w) {
					n++
				}
			}
			return n
		}
	}
	if h.log == nil {
		h.log = func(string) {}
	}
	return h
}

// Exchange, under the file lock, hands the other processes' reading to mine, which answers this
// process's line (nil keeps the one recorded), and records it. It returns that reading. mine is
// called exactly once, whatever fails: with the last reading known when the file cannot be read, and
// with the fresh one when it was read and the line then could not be written (RecordedSeq says
// so). It may decide a grant, which must not be decided twice. mine runs with the file locked and
// may take a ledger's lock; HostLeases holds none of its own while it runs.
func (h *HostLeases) Exchange(mine func(HostReading) *Publication) HostReading {
	asked := time.Now()
	unlock, err := lockFile(h.lockPath)
	if err == nil {
		defer unlock()
		if time.Since(asked) >= hostContended {
			h.mu.Lock()
			h.lockWaits++
			h.mu.Unlock()
		}
		var f hostFile
		if f, err = h.readLocked(); err == nil {
			r, werr := h.recordLocked(f, mine(f.others))
			if werr != nil {
				h.warnOnce("not written", werr)
			}
			return r
		}
	}
	h.warnOnce("unreadable", err)
	kept := h.Cached()
	mine(kept)
	return kept
}

// warnOnce logs the first failure of the shared file.
func (h *HostLeases) warnOnce(what string, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.warned {
		h.warned = true
		h.log(fmt.Sprintf("worker leases shared with other processes %s at %s; leasing against their last known total: %v", what, h.file, err))
	}
}

// Publish records line, number seq; it touches no file when line is unchanged or older than the
// recorded one. False when the file did not take it.
func (h *HostLeases) Publish(seq int64, line HostLine) bool {
	h.mu.Lock()
	if h.read && seq <= h.publishedSeq {
		h.mu.Unlock()
		return true
	}
	if h.read && h.published != nil && line.equal(*h.published) {
		h.publishedSeq = seq
		h.mu.Unlock()
		return true
	}
	h.mu.Unlock()
	p := &Publication{Seq: seq, Line: line}
	h.Exchange(func(HostReading) *Publication { return p })
	return h.RecordedSeq() >= seq
}

// RecordedSeq is the number of the newest line the file is known to hold; -1 before any.
func (h *HostLeases) RecordedSeq() int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.publishedSeq
}

// RetryPause is how long to wait before offering again a line the file did not take, the
// failures-th time in a row: from 50 ms, doubling, up to 5 s.
func RetryPause(failures int) time.Duration {
	shift := min(max(0, failures-1), 7)
	return min(retryMost, retryFirst<<shift)
}

// Fresh reads the other processes now.
func (h *HostLeases) Fresh() HostReading {
	return h.Exchange(func(HostReading) *Publication { return nil })
}

// Recent reads the other processes again when the last reading is older than hostFresh.
func (h *HostLeases) Recent() HostReading {
	h.mu.Lock()
	if h.read && time.Since(h.readAt) < h.fresh {
		r := h.last
		h.mu.Unlock()
		return r
	}
	h.mu.Unlock()
	return h.Fresh()
}

// Cached is the other processes' reading as last read, without touching the file.
func (h *HostLeases) Cached() HostReading {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.last
}

// Budget is the budget every process leases against: the recorded one, or own before any is.
func (h *HostLeases) Budget(own int64) int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.read && h.last.Budget > 0 {
		return h.last.Budget
	}
	return own
}

// SlotCap is the slot cap every process leases against: the recorded one, or own before any is.
func (h *HostLeases) SlotCap(own int) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.read && h.last.SlotCap > 0 {
		return h.last.SlotCap
	}
	return own
}

// Counts is what this share has met so far.
func (h *HostLeases) Counts() HostCounts {
	h.mu.Lock()
	defer h.mu.Unlock()
	return HostCounts{LockWaits: h.lockWaits, Reclaims: h.reclaims}
}

// hostFile is the shared file as read under its lock: the lines to keep, this process's an empty
// one at selfAt, and what the other processes hold.
type hostFile struct {
	kept       []string
	selfAt     int
	firstOwner int  // the first other live process's pid
	changed    bool // lines were dropped, so the file is written even when this process's line stays
	others     HostReading
}

// readLocked reads the shared file, reclaiming the lines of processes that are gone. Under the
// file's lock.
func (h *HostLeases) readLocked() (hostFile, error) {
	raw, err := os.ReadFile(h.file)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return hostFile{}, err
	}
	var kept []string
	selfAt := -1
	changed := false
	var others HostReading
	firstOwner := 0
	for _, text := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(text) == "" {
			continue
		}
		owner, line, ok := parseHostLine(text)
		if !ok {
			changed = true
			continue
		}
		if owner.PID == h.self.PID {
			if selfAt < 0 {
				selfAt = len(kept)
				kept = append(kept, "")
			} else {
				changed = true
			}
			continue
		}
		if !h.alive(owner) {
			changed = true
			h.reclaim(owner, line)
			continue
		}
		if firstOwner == 0 {
			firstOwner = owner.PID
		}
		if others.Budget == 0 {
			others.Budget = line.Budget
		}
		if others.SlotCap == 0 {
			others.SlotCap = line.SlotCap
		}
		kept = append(kept, strings.TrimSpace(text))
		others.Bytes = satAdd(others.Bytes, line.Bytes)
		others.Slots += line.Slots
		others.Waiting += line.Waiting
	}
	if selfAt < 0 {
		selfAt = len(kept)
		kept = append(kept, "")
	}
	if selfAt == 0 {
		others.Budget, others.SlotCap = 0, 0
	}
	h.mu.Lock()
	h.last = others
	h.read = true
	h.mu.Unlock()
	return hostFile{kept: kept, selfAt: selfAt, firstOwner: firstOwner, changed: changed, others: others}, nil
}

// recordLocked writes the file f with this process's line, the one offered or the one recorded
// before, and returns the others' reading with the budget and slot cap in force. Under the file's
// lock.
func (h *HostLeases) recordLocked(f hostFile, offered *Publication) (HostReading, error) {
	others := f.others
	h.mu.Lock()
	before := h.published
	var line HostLine
	seq := h.publishedSeq
	if offered != nil && offered.Seq >= h.publishedSeq {
		line, seq = offered.Line, offered.Seq
	} else if before != nil {
		line = *before
	}
	h.mu.Unlock()

	if f.selfAt == 0 {
		others.Budget, others.SlotCap = line.Budget, line.SlotCap
	} else {
		h.noteRecorded(others, line, f.firstOwner)
	}
	if f.changed || before == nil || !line.equal(*before) {
		f.kept[f.selfAt] = renderHostLine(h.self, line)
		var b strings.Builder
		for _, l := range f.kept {
			if l != "" {
				b.WriteString(l)
				b.WriteByte('\n')
			}
		}
		if err := h.replace(h.file, b.String()); err != nil {
			return others, err
		}
	}
	h.mu.Lock()
	h.published = &line
	h.publishedSeq = seq
	h.last = others
	h.readAt = time.Now()
	h.mu.Unlock()
	return others, nil
}

func (h *HostLeases) noteRecorded(recorded HostReading, own HostLine, owner int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.budgetNoted && recorded.Budget > 0 && recorded.Budget != own.Budget {
		h.budgetNoted = true
		h.log(fmt.Sprintf("leasing workers against the %s budget process %d recorded, not this process's %s; one budget holds for every process of this host until that process is gone",
			FormatBytes(recorded.Budget), owner, FormatBytes(own.Budget)))
	}
	if !h.slotNoted && recorded.SlotCap > 0 && recorded.SlotCap != own.SlotCap {
		h.slotNoted = true
		h.log(fmt.Sprintf("running at most %d slotted workers, the cap process %d recorded, not this process's %d; one cap holds for every process of this host until that process is gone",
			recorded.SlotCap, owner, own.SlotCap))
	}
}

func (h *HostLeases) reclaim(owner Owner, line HostLine) {
	stopped := 0
	if len(line.Workers) > 0 {
		stopped = h.stop(line.Workers)
	}
	if line.Bytes <= 0 && stopped == 0 {
		return
	}
	h.mu.Lock()
	h.reclaims++
	h.mu.Unlock()
	msg := fmt.Sprintf("reclaimed %s of worker leases held by process %d, which is gone", FormatBytes(line.Bytes), owner.PID)
	if stopped > 0 {
		msg += fmt.Sprintf("; stopped %d %s it left running", stopped, plural(stopped, "worker", "workers"))
	}
	h.log(msg)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func renderHostLine(o Owner, l HostLine) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d %d %d %d %d %d %d", o.PID, o.StartMillis, max(0, l.Budget), max(0, l.SlotCap),
		max(0, l.Bytes), max(0, l.Slots), max(0, l.Waiting))
	for _, w := range l.Workers {
		fmt.Fprintf(&b, " %d:%d", w.PID, w.StartMillis)
	}
	return b.String()
}

func parseHostLine(text string) (Owner, HostLine, bool) {
	f := strings.Fields(text)
	if len(f) < 7 {
		return Owner{}, HostLine{}, false
	}
	var n [7]int64
	for i := range n {
		v, err := strconv.ParseInt(f[i], 10, 64)
		if err != nil {
			return Owner{}, HostLine{}, false
		}
		n[i] = v
	}
	if n[0] <= 0 || n[0] > pidMax || n[2] < 0 || n[3] < 0 || n[4] < 0 || n[5] < 0 || n[6] < 0 {
		return Owner{}, HostLine{}, false
	}
	line := HostLine{Budget: n[2], SlotCap: int(n[3]), Bytes: n[4], Slots: int(n[5]), Waiting: int(n[6])}
	for _, w := range f[7:] {
		p, s, ok := strings.Cut(w, ":")
		if !ok || p == "" {
			return Owner{}, HostLine{}, false
		}
		pid, err1 := strconv.Atoi(p)
		start, err2 := strconv.ParseInt(s, 10, 64)
		if err1 != nil || err2 != nil {
			return Owner{}, HostLine{}, false
		}
		line.Workers = append(line.Workers, Owner{PID: pid, StartMillis: start})
	}
	return Owner{PID: int(n[0]), StartMillis: n[1]}, line, true
}

// replaceFile writes text to path through a sibling temporary file and a rename, so a reader never
// sees half a file.
func replaceFile(path, text string) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.WriteString(text); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
