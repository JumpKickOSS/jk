package proc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf16"

	"jumpkick.build/jk/internal/secrets"
)

// Defaults of a Spec's zero fields.
const (
	// DefaultStopGrace is how long a cancelled child has between the soft signal and the kill.
	DefaultStopGrace = 500 * time.Millisecond
	// DefaultDrainGrace is how long the output readers get after the child exits. A child that
	// leaves a descendant holding its stdout open would otherwise keep the reader, and the caller,
	// waiting for as long as that descendant lives.
	DefaultDrainGrace = 5 * time.Second
)

// LineFunc receives one line of a child's output, without its line ending.
type LineFunc func(line string)

// Spec is what to launch.
type Spec struct {
	// Argv is the program and its arguments. Argv[0] is looked up in PATH when it has no separator.
	Argv []string
	// Env is the child's whole environment as "KEY=value". Nil inherits this process's.
	Env []string
	// Dir is the working directory; empty is this process's.
	Dir string
	// Label names the child in errors and logs.
	Label string
	// MemoryBytes is the child's memory budget. Start does not enforce it; it is the number the
	// caller leased and contained the child at, carried here so OnStart and the caller agree.
	MemoryBytes int64
	// Stdin feeds the child. Nil gives it end-of-input at once: a child that reads stdin, and
	// every child it starts, must never block on an open pipe nobody writes.
	Stdin io.Reader
	// Channel is a connection with the child beside its standard streams; nil for none. Start hands
	// the child its ends; when Start fails the caller still closes it.
	Channel *Channel
	// Stdout and Stderr receive the child's output line by line, each on its own goroutine. Nil
	// discards the stream. When MergeOutput is set, stderr goes to Stdout and Stderr is unused.
	Stdout, Stderr LineFunc
	// Secrets are masked in every line, before anything else sees it; nil masks nothing.
	Secrets     *secrets.Set
	MergeOutput bool
	// MaxLine bounds one line; DefaultMaxLine when zero.
	MaxLine int
	// IdleTimeout, when positive, kills the child once it has written no line for that long.
	IdleTimeout time.Duration
	// StopGrace is the pause between the soft signal and the kill when ctx ends;
	// DefaultStopGrace when zero.
	StopGrace time.Duration
	// DrainGrace is how long output may still arrive once the child exits; DefaultDrainGrace when
	// zero.
	DrainGrace time.Duration
	// KeepDescendants leaves running what the child started once it exits. By default those
	// stragglers are killed: their parent is gone and nobody reads them.
	KeepDescendants bool
	// OnStart runs right after the child starts, before any output is delivered: the place to
	// contain it and to name its pid on a lease.
	OnStart func(pid int)
	// OnExit runs once the child has ended, before it is reaped where the OS allows it: whoever
	// signals the pid OnStart gave lets go of it here, while it cannot name another process.
	OnExit func(pid int)
}

// StopReason says why this package ended a child; empty when the child ended on its own.
type StopReason string

// Stop reasons.
const (
	StopNone      StopReason = ""
	StopCancelled StopReason = "cancelled"
	StopIdle      StopReason = "idle"
	StopRequested StopReason = "stopped"
)

// Exit is how a child ended.
type Exit struct {
	PID int
	// Code is the exit status, or -1 when a signal ended the child.
	Code int
	// Signal names the signal that ended it ("killed", "terminated"), empty otherwise.
	Signal string
	// Reason is why this package stopped it, if it did.
	Reason StopReason
	// PeakRSS is the peak resident (or, on Windows, committed) memory in bytes where the OS
	// reports it; 0 when unknown. On Unix it covers the child and the descendants it waited for;
	// on Windows the whole job.
	PeakRSS         int64
	Wall            time.Duration
	UserCPU, SysCPU time.Duration
	OutputAbandoned bool // a descendant held the output open past DrainGrace
	StartedAt       time.Time
	Label           string
}

// Success reports a zero exit status the child reached on its own.
func (e *Exit) Success() bool { return e.Code == 0 && e.Signal == "" && e.Reason == StopNone }

func (e *Exit) String() string {
	what := e.Label
	if what == "" {
		what = "process"
	}
	switch {
	case e.Reason == StopIdle:
		return fmt.Sprintf("%s (pid %d) was stopped after writing nothing for too long", what, e.PID)
	case e.Reason != StopNone:
		return fmt.Sprintf("%s (pid %d) was %s", what, e.PID, e.Reason)
	case e.Signal != "":
		return fmt.Sprintf("%s (pid %d) was %s", what, e.PID, e.Signal)
	default:
		return fmt.Sprintf("%s (pid %d) exited %d", what, e.PID, e.Code)
	}
}

// Process is a started child.
//
// Its pid and process group are its own only until it is reaped: the OS may then hand both to a
// process of somebody else. sysProc is the one place that signals them, and wait lets go of them
// there (release) before it reaps, so Stop and Kill of a child that has ended, whenever they come,
// signal nobody.
type Process struct {
	spec    Spec
	cmd     *exec.Cmd
	sys     *sysProc
	started time.Time
	readers []*os.File

	lastLine atomic.Int64 // unix nanos of the last line or of the start
	reason   atomic.Value // StopReason
	done     chan struct{}
	exit     *Exit
	err      error
	stopOnce sync.Once
}

// Run starts spec and waits for it.
func Run(ctx context.Context, spec Spec) (*Exit, error) {
	p, err := Start(ctx, spec)
	if err != nil {
		return nil, err
	}
	return p.Wait()
}

// windowsDirMax is the longest path of a directory Windows starts a program in, whatever the program
// or the system's settings.
const windowsDirMax = 258

// tooDeep is why no program starts in dir, whose own error ("The directory name is invalid") says
// nothing of the length.
func tooDeep(dir string, windows bool) error {
	n := len(utf16.Encode([]rune(dir)))
	if !windows || n <= windowsDirMax {
		return nil
	}
	return fmt.Errorf("%s: Windows starts no program in a folder whose path is longer than %d characters, and this one has %d: move the project to a shorter path", dir, windowsDirMax, n)
}

// In has cmd (not started) run in dir; a dir Windows starts no program in is cmd's error when it
// starts.
func In(cmd *exec.Cmd, dir string) {
	cmd.Dir = dir
	if err := tooDeep(dir, runtime.GOOS == "windows"); err != nil {
		cmd.Err = err
	}
}

// Start launches spec. When ctx ends the child is stopped: a soft signal, StopGrace, then a kill
// of its whole tree.
func Start(ctx context.Context, spec Spec) (*Process, error) {
	if len(spec.Argv) == 0 {
		return nil, errors.New("proc: empty argv")
	}
	if spec.StopGrace <= 0 {
		spec.StopGrace = DefaultStopGrace
	}
	if spec.DrainGrace <= 0 {
		spec.DrainGrace = DefaultDrainGrace
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cmd := exec.Command(spec.Argv[0], spec.Argv[1:]...)
	cmd.Env = spec.Env
	In(cmd, spec.Dir)
	if spec.Dir != "" && spec.Env != nil && runtime.GOOS != "windows" {
		// As os/exec does when Env is nil: a child's os.Getwd names Dir as given, not with its
		// symbolic links resolved (macOS's /var/tmp is /private/var/tmp).
		cmd.Env = append(slices.Clip(spec.Env), "PWD="+spec.Dir)
	}
	cmd.Stdin = spec.Stdin
	cmd.WaitDelay = spec.DrainGrace
	prepareBatch(cmd)
	quietConsole(cmd)
	p := &Process{spec: spec, cmd: cmd, done: make(chan struct{})}
	p.reason.Store(StopNone)

	var writers []*os.File
	closeAll := func() {
		for _, f := range append(writers, p.readers...) {
			f.Close()
		}
	}
	pipe := func() (*os.File, error) {
		r, w, err := os.Pipe()
		if err != nil {
			return nil, err
		}
		writers = append(writers, w)
		p.readers = append(p.readers, r)
		return w, nil
	}
	if spec.Stdout != nil || (spec.MergeOutput && spec.Stderr != nil) {
		w, err := pipe()
		if err != nil {
			closeAll()
			return nil, err
		}
		cmd.Stdout = w
		if spec.MergeOutput {
			cmd.Stderr = w
		}
	}
	if spec.Stderr != nil && !spec.MergeOutput {
		w, err := pipe()
		if err != nil {
			closeAll()
			return nil, err
		}
		cmd.Stderr = w
	}
	if spec.Channel != nil {
		spec.Channel.attach(cmd)
	}
	p.sys = newSysProc(cmd, spec.KeepDescendants)
	if err := startCmd(cmd); err != nil {
		closeAll()
		return nil, fmt.Errorf("start %s: %w", labelOr(spec), err)
	}
	p.started = time.Now()
	p.lastLine.Store(p.started.UnixNano())
	for _, w := range writers {
		w.Close()
	}
	if spec.Channel != nil {
		spec.Channel.started()
	}
	p.sys.afterStart(cmd.Process.Pid)
	if !spec.KeepDescendants {
		trackStart(cmd.Process.Pid)
	}
	if spec.OnStart != nil {
		spec.OnStart(cmd.Process.Pid)
	}

	var readers sync.WaitGroup
	sinks := []LineFunc{}
	if cmd.Stdout != nil {
		sinks = append(sinks, spec.Stdout)
	}
	if spec.Stderr != nil && !spec.MergeOutput {
		sinks = append(sinks, spec.Stderr)
	}
	for i, r := range p.readers {
		fn := sinks[i]
		if fn == nil {
			fn = spec.Stderr
		}
		readers.Add(1)
		go func() {
			defer readers.Done()
			_ = readLines(r, spec.MaxLine, spec.Secrets, func(line string) {
				p.lastLine.Store(time.Now().UnixNano())
				fn(line)
			})
		}()
	}
	go p.watch(ctx)
	go p.wait(&readers)
	return p, nil
}

func labelOr(s Spec) string {
	if s.Label != "" {
		return s.Label
	}
	return s.Argv[0]
}

// PID is the child's process id.
func (p *Process) PID() int { return p.cmd.Process.Pid }

// Done is closed once the child has exited and its output is read.
func (p *Process) Done() <-chan struct{} { return p.done }

// Wait blocks until the child has exited and its output has been delivered, and reports how it
// ended. The error is for this package's own failures; a child that exits non-zero is an Exit.
func (p *Process) Wait() (*Exit, error) {
	<-p.done
	return p.exit, p.err
}

// Stop ends the child: a soft signal to its tree, grace, then a kill. It returns once the child
// has exited.
func (p *Process) Stop(grace time.Duration) {
	p.stop(grace, StopRequested)
	<-p.done
}

// Kill ends the child's whole tree now.
func (p *Process) Kill() {
	p.setReason(StopRequested)
	p.sys.kill()
}

func (p *Process) setReason(r StopReason) {
	p.reason.CompareAndSwap(StopNone, r)
}

func (p *Process) stop(grace time.Duration, why StopReason) {
	p.setReason(why)
	p.stopOnce.Do(func() {
		go func() {
			p.sys.terminate()
			t := time.NewTimer(grace)
			defer t.Stop()
			select {
			case <-p.done:
			case <-t.C:
				p.sys.kill()
			}
		}()
	})
}

// watch stops the child when ctx ends or it falls silent past IdleTimeout.
func (p *Process) watch(ctx context.Context) {
	var idle <-chan time.Time
	var ticker *time.Ticker
	if p.spec.IdleTimeout > 0 {
		ticker = time.NewTicker(min(p.spec.IdleTimeout/4+time.Millisecond, time.Second))
		defer ticker.Stop()
		idle = ticker.C
	}
	for {
		select {
		case <-p.done:
			return
		case <-ctx.Done():
			p.stop(p.spec.StopGrace, StopCancelled)
			return
		case <-idle:
			silent := time.Since(time.Unix(0, p.lastLine.Load()))
			if silent >= p.spec.IdleTimeout {
				p.setReason(StopIdle)
				p.sys.kill()
				return
			}
		}
	}
}

func (p *Process) wait(readers *sync.WaitGroup) {
	defer close(p.done)
	var werr error
	ended := p.sys.awaitExit()
	if !ended { // the OS cannot say without reaping it
		werr = p.cmd.Wait()
		p.sys.reaped()
	}
	wall := time.Since(p.started)
	if !p.spec.KeepDescendants {
		// The child is gone; what it left running is stopped either way, so nothing it started
		// keeps the output open or holds memory nobody counts.
		p.sys.kill()
		trackExit(p.cmd.Process.Pid)
	}
	if p.spec.Channel != nil {
		p.spec.Channel.childEnded()
	}
	if p.spec.OnExit != nil {
		p.spec.OnExit(p.cmd.Process.Pid)
	}
	p.sys.release()
	if ended {
		werr = p.cmd.Wait()
	}
	read := make(chan struct{})
	go func() { readers.Wait(); close(read) }()
	abandoned := false
	t := time.NewTimer(p.spec.DrainGrace)
	select {
	case <-read:
	case <-t.C:
		abandoned = true
		for _, r := range p.readers {
			r.Close()
		}
		<-read
	}
	t.Stop()
	for _, r := range p.readers {
		r.Close()
	}
	st := p.cmd.ProcessState
	e := &Exit{
		PID:             p.cmd.Process.Pid,
		Code:            -1,
		Reason:          p.reason.Load().(StopReason),
		Wall:            wall,
		OutputAbandoned: abandoned,
		StartedAt:       p.started,
		Label:           p.spec.Label,
	}
	if st != nil {
		e.Code = st.ExitCode()
		e.Signal = signalName(st)
		e.UserCPU = st.UserTime()
		e.SysCPU = st.SystemTime()
		e.PeakRSS = p.sys.peak(st)
	}
	p.exit = e
	var exitErr *exec.ExitError
	if werr != nil && !errors.As(werr, &exitErr) && !errors.Is(werr, exec.ErrWaitDelay) {
		p.err = fmt.Errorf("wait %s: %w", labelOr(p.spec), werr)
	}
}
