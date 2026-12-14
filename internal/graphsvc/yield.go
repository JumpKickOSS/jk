package graphsvc

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Background passes yield to builds
//
// The exact pass a background refresh starts (after a passing build, so the first question finds
// the facts of what was built) ran beside the next build or test in the same workspace, two go
// commands compiling the same packages at once (go-sqlite3: the sqlite amalgamation twice, a test
// peak of 957 MiB against go test's 446; cobra: 7 compiles at once against go test's 3). Such a
// pass now yields to the workspace's jobs: it does not start while one runs (JobStarted,
// JobFinished; the daemon's front reports build-shaped jobs), a job that starts stops it (its
// members are pending again, and what it compiled stays in the build cache), and it runs once
// the last job has ended. A pass a question asked for never yields.

// JobStarted notes a build-shaped job running in dir and stops the background passes of the
// workspaces holding it. It does not block: the daemon calls it on a job's event path, in order
// with JobFinished.
func (s *Service) JobStarted(dir string) { s.jobStarted(dir) }

// jobStarted is JobStarted, returning a channel closed once its stop of running passes is done.
func (s *Service) jobStarted(dir string) <-chan struct{} {
	dir = filepath.Clean(dir)
	done := make(chan struct{})
	s.busyMu.Lock()
	if s.busy == nil {
		s.busy = map[string]int{}
	}
	s.busy[dir]++
	s.busyMu.Unlock()
	go func() { // a workspace's lock may be held by a refresh: not on the job's event path
		defer close(done)
		for _, st := range s.statesHolding(dir) {
			st.mu.Lock()
			// Only while a job still runs there: this stop may come after the job ended, and
			// the pass its end started must not be stopped with nothing to start it again.
			if st.working && st.loopBg && st.loopCancel != nil && s.busyUnder(st.root) {
				st.loopCancel()
			}
			st.mu.Unlock()
		}
	}()
	return done
}

// JobFinished notes the end of a job JobStarted noted, and starts the passes left pending for it.
// A job that passed makes the next questions wait for those passes (Config.BuildWait).
func (s *Service) JobFinished(dir string, passed bool) {
	dir = filepath.Clean(dir)
	s.busyMu.Lock()
	if s.busy[dir]--; s.busy[dir] <= 0 {
		delete(s.busy, dir)
	}
	if passed {
		if s.passed == nil {
			s.passed = map[string]time.Time{}
		}
		s.passed[dir] = s.cfg.Now()
		if s.passedAt == nil {
			s.passedAt = map[string]uint64{}
		}
		s.builds++
		s.passedAt[dir] = s.builds
	}
	s.busyMu.Unlock()
	go func() {
		for _, st := range s.statesHolding(dir) {
			st.mu.Lock()
			st.kick()
			st.mu.Unlock()
		}
	}()
}

// busyUnder reports whether a job runs in root or below it.
func (s *Service) busyUnder(root string) bool {
	s.busyMu.Lock()
	defer s.busyMu.Unlock()
	for d := range s.busy {
		if within(d, root) {
			return true
		}
	}
	return false
}

// passedUnder is when a build-shaped job in root or below it last passed (zero: none did).
func (s *Service) passedUnder(root string) time.Time {
	s.busyMu.Lock()
	defer s.busyMu.Unlock()
	var last time.Time
	for d, t := range s.passed {
		if within(d, root) && t.After(last) {
			last = t
		}
	}
	return last
}

// buildsUnder is the count of passing build-shaped jobs (Service.builds) at the last that
// passed in root or below it; 0 when none did. A larger count is a later build.
func (s *Service) buildsUnder(root string) uint64 {
	s.busyMu.Lock()
	defer s.busyMu.Unlock()
	var last uint64
	for d, n := range s.passedAt {
		if within(d, root) {
			last = max(last, n)
		}
	}
	return last
}

// statesHolding are the loaded workspaces whose root holds dir.
func (s *Service) statesHolding(dir string) []*wsState {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*wsState
	for _, st := range s.ws {
		if within(dir, st.root) {
			out = append(out, st)
		}
	}
	return out
}

func within(dir, root string) bool {
	root = filepath.Clean(root)
	return dir == root || strings.HasPrefix(dir, root+string(filepath.Separator))
}

// repend makes the members of jobs a stopped pass had taken pending again. Caller holds st.mu.
func (st *wsState) repend(jobs []exactJob) {
	for _, j := range jobs {
		delete(st.running, j.dir)
		delete(st.started, j.dir)
		delete(st.runKeys, j.dir)
		if m := st.members[j.dir]; m != nil {
			m.Pending = true
		}
	}
}

// yielded reports whether ctx, a pass's, ended because the pass yielded, not because the service
// closed.
func (st *wsState) yielded(ctx context.Context) bool {
	return ctx.Err() != nil && st.svc.ctx.Err() == nil
}

// Work is an exact pass the service runs or has queued, for daemon/status: background work that
// outlives the build which started it must be visible (JK-6NK8C).
type Work struct {
	Root, Member string
	// Running: the pass runs now (since Started); else it is queued (a background pass waits
	// for the workspace's jobs to end).
	Running bool
	Started time.Time
	// Background: no question asked for it; it yields to the workspace's builds and reads only
	// what they compiled (ExtractParams.Background).
	Background bool
	// Refreshing: the workspace's lock is held (a walk, a relink): its passes are not known now.
	Refreshing bool
	// Waiting: it waits for its turn under the graphs' memory budget (heavy.go): a refresh when
	// Refreshing, else the member's pass.
	Waiting bool
}

// Work lists the exact passes running or queued in the loaded workspaces. It never blocks on a
// workspace busy refreshing: that one is listed as Refreshing.
func (s *Service) Work() []Work {
	s.mu.Lock()
	states := make([]*wsState, 0, len(s.ws))
	for _, st := range s.ws {
		states = append(states, st)
	}
	s.mu.Unlock()
	var out []Work
	for _, st := range states {
		waits := s.heavy.waitingKinds(st)
		if !st.mu.TryLock() {
			out = append(out, Work{Root: st.root, Refreshing: true, Waiting: slices.Contains(waits, heavyRefresh)})
			continue
		}
		for d, m := range st.members {
			if !m.Pending && !st.running[d] {
				continue
			}
			w := Work{Root: st.root, Member: d, Running: st.running[d], Background: st.loopBg && st.working || !st.working && st.bg,
				Waiting: slices.Contains(waits, heavyExact+d)}
			if w.Waiting {
				w.Running = false
			}
			if w.Running {
				w.Started = st.started[d]
			}
			out = append(out, w)
		}
		st.mu.Unlock()
	}
	slices.SortFunc(out, func(a, b Work) int { return strings.Compare(a.Root+"\x00"+a.Member, b.Root+"\x00"+b.Member) })
	return out
}
