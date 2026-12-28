package graphsvc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"jumpkick.build/jk/internal/rpc"
)

// A failed exact pass
//
// A member whose exact pass failed answers from syntactic facts, and the answer says so first,
// with the pass's reason. What runs the pass again is what could change its outcome:
//
//   - an edit under the member, a new member shape, another asker's environment or other tools
//     installed: the refresh makes the member pending whatever its last pass did (state.go, env.go,
//     installed.go), so the pass runs on the changed inputs;
//   - a build that passed in the workspace since the pass was taken: it may have bound or
//     installed the toolchain, or written what the pass lacked (dependencies, generated sources);
//   - another daemon than the one it failed in: its packs, and the compilers they find, may be new.
//
// "Since" is never read off the clock: two events in one tick of a coarse clock (Windows') read
// the same time. A pass records the count of passing builds it was taken after
// (memberRec.FailedAfter, Service.buildsUnder) and the daemon it ran in (memberRec.FailedIn,
// Service.id); only the 30 s below is a duration on the clock.
//   - for a pass that did not reach its end (transientPass: a deadline, a connection that
//     closed, a daemon shutting down), failedRetry gone by since it failed.
//
// Anything else is the pass's own answer on these inputs (a compiler that threw, a toolchain
// installed nowhere): a question does not run it again, as it would fail the same way, at the
// cost of a pass each time, and the answer says what will run it again instead of "ask again".

// failedRetry is how long a pass that did not reach its end (transientPass) stands before a
// question runs it again.
const failedRetry = 30 * time.Second

// again is what will run a failed pass again.
type again int

const (
	againRunning again = iota // it is pending or running again (inputs changed, or due)
	againNext                 // the next question runs it again (retryFailed)
	againLater                // it did not reach its end: a question after failedRetry runs it again
	againSettled              // it failed on these inputs: only a change runs it again
)

// failure is what a failed pass recorded, and what has happened since, for retryFailed.
type failure struct {
	at         time.Time // when it failed (memberRec.ExactAt)
	transient  bool      // it did not reach its end (memberRec.Transient)
	in, daemon string    // the daemon it failed in (memberRec.FailedIn), and this one (Service.id)
	after      uint64    // the passing builds counted when it was taken (memberRec.FailedAfter)
	builds     uint64    // the passing builds counted now (Service.buildsUnder)
}

// retryFailed reports whether a question runs again an exact pass that failed: it failed in
// another daemon (whose packs may differ), a build passed in the workspace since it was taken, or
// it did not reach its end and failedRetry has gone by.
func retryFailed(f failure, now time.Time) bool {
	return f.in != f.daemon || f.builds > f.after || f.transient && now.Sub(f.at) >= failedRetry
}

// failedAgain is what will run member d's failed pass again, and for againLater how long until
// a question does. Caller holds st.mu.
func (st *wsState) failedAgain(d string, m *memberRec, builds uint64, now time.Time) (again, time.Duration) {
	f := failure{at: m.ExactAt, transient: m.Transient, in: m.FailedIn, daemon: st.svc.id, after: m.FailedAfter, builds: builds}
	switch {
	case m.Pending || st.running[d]:
		return againRunning, 0
	case retryFailed(f, now):
		return againNext, 0
	case m.Transient:
		return againLater, failedRetry - now.Sub(m.ExactAt)
	}
	return againSettled, 0
}

// failedNote is the answer's note on member d's failed pass, saying what runs it again.
func failedNote(d, err string, a again, wait time.Duration) string {
	head := fmt.Sprintf("the exact pass of member %s failed (%s)", d, err)
	switch a {
	case againRunning:
		return head + "; its files answer from syntactic facts until the pass on what changed since lands"
	case againNext:
		return head + "; its files answer from syntactic facts until the next question runs it again"
	case againLater:
		return head + fmt.Sprintf(" before its end; its files answer from syntactic facts, and a question in ~%d s runs it again", secondsUp(wait))
	}
	return head + "; its files answer from syntactic facts: it failed on the files as they are, so asking again changes nothing, and it runs again when they or the settings change or a build passes"
}

// failedStatus is jk code status's word on what runs a failed pass again (MemberStatus.Again).
func failedStatus(a again, wait time.Duration) string {
	switch a {
	case againRunning:
		return "running again on what changed since"
	case againNext:
		return "the next question runs it again"
	case againLater:
		return fmt.Sprintf("it did not reach its end; a question in ~%d s runs it again", secondsUp(wait))
	}
	return "it runs again when the files or settings change or a build passes"
}

func secondsUp(d time.Duration) int {
	return int((max(d, 0) + time.Second - 1) / time.Second)
}

// transientPass reports whether err is a pass that did not reach its end for a reason outside
// the member: its deadline or cancellation, the connection to the pack that closed, a daemon
// shutting down, a wait for memory given up. Any other error is the pack's answer on these
// inputs (a compiler that threw, a toolchain it cannot find) and stands until they change.
func transientPass(err error) bool {
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || errors.Is(err, rpc.ErrClosed) ||
		rpc.IsCode(err, rpc.CodeDeadline) || rpc.IsCode(err, rpc.CodeShuttingDown) || rpc.IsCode(err, rpc.CodeQueueWait) ||
		rpc.IsCode(err, rpc.CodeRequestCancelled)
}

// newServiceID is a name no other daemon of the home has (Service.id).
func newServiceID() string {
	b := make([]byte, 8)
	rand.Read(b) // never fails (crypto/rand)
	return hex.EncodeToString(b)
}
