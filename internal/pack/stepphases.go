package pack

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/protocol"
)

// A step whose output is an installer's tree spends its time in two places a person cannot tell
// apart from outside: its tool, and jk, which then keeps the tree or, on a hit, lays the kept one
// down without the tool. Such a step says which part begins (StepLabel.Phase) and, when it ends,
// what each took (StepFinished.Phases).

// A tree is said to be saved or restored when it is large enough for the wait to be seen.
const (
	saidFiles = 2000
	saidBytes = 64 << 20
)

// treeCount is how much marked trees hold.
type treeCount struct{ files, bytes int64 }

func (n *treeCount) add(m treeCount) { n.files, n.bytes = n.files+m.files, n.bytes+m.bytes }

// said reports whether saving or restoring n is worth a label.
func (n treeCount) said() bool { return n.files >= saidFiles || n.bytes >= saidBytes }

func (n treeCount) words() string {
	if n.files == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", n.files)
}

func countFiles(files []treeFile) treeCount {
	n := treeCount{files: int64(len(files))}
	for _, f := range files {
		n.bytes += f.size
	}
	return n
}

func hasMarked(pa *PlannedAction) bool {
	return slices.ContainsFunc(pa.Outputs, func(o protocol.OutputDecl) bool {
		return o.Store == protocol.StoreMarked && !pa.detached(o.Name)
	})
}

// withoutFlags is the command label names, up to its first flag.
func withoutFlags(label string) string {
	command, _, _ := strings.Cut(label, " -")
	return command
}

func (x *Executor) beginPhase(pa *PlannedAction, phase, text string) {
	x.opts.Sink.Event(&protocol.StepLabel{StepRef: protocol.StepRef{Member: pa.Member, Step: pa.ID}, Phase: phase, Text: text})
}

func (x *Executor) endPhase(pa *PlannedAction, phase string, start time.Time, n treeCount) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.phases[pa.ID] = append(x.phases[pa.ID], protocol.StepPhase{Phase: phase, DurationMs: time.Since(start).Milliseconds(), Files: n.files, Bytes: n.bytes})
}

// Phases are the parts action id's step has ended, in order (none for a step with no marked
// output, or whose tree was current).
func (x *Executor) Phases(id string) []protocol.StepPhase {
	x.mu.Lock()
	defer x.mu.Unlock()
	return slices.Clone(x.phases[id])
}
