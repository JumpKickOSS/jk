package proc

import (
	"context"
	"errors"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// Pool defaults.
const (
	// DefaultLinger is how long an idle worker stays up.
	DefaultLinger = 10 * time.Minute
	// PressureWarnIdle is how long a worker must have been idle to exit under a pressure warning:
	// one between two steps of a build stays.
	PressureWarnIdle = time.Minute
)

// PoolWorker is a process kept up between runs.
type PoolWorker interface {
	// Alive reports whether the process still runs.
	Alive() bool
	// Close ends it. Called at most once by the pool, never with the pool's lock held.
	Close()
}

// SlottedWorker is a PoolWorker that says how many runs it accepted to serve at once, which may be
// fewer than the pool offered it (TakeShared). A worker that does not implement it serves as many
// as it was offered.
type SlottedWorker interface {
	PoolWorker
	Slots() int
}

// PoolConfig builds a Pool.
type PoolConfig struct {
	// Linger is how long an idle worker stays up; DefaultLinger when zero, never when negative.
	Linger time.Duration
	// MaxIdle bounds the idle workers across identities; the least recently used past it exit.
	// Zero is no bound.
	MaxIdle int
	Clock   Clock
}

// ErrPoolClosed is returned by Take after Shutdown.
var ErrPoolClosed = errors.New("worker pool is shut down")

// Pool keeps workers warm, keyed by an opaque identity (everything a running worker cannot be
// given: its argv, environment, toolchain) and a size, the memory limit it was started with. A
// worker of one identity with at least the size a run asks for serves it; a run that names no
// size (-1) takes only a worker that names none.
//
// A worker has slots: how many runs it serves at once (1 for Take, up to what it accepted for
// TakeShared). A run joins the busiest worker that has a free slot, or one still starting that
// has one, before a new worker starts, so a burst of runs starts one worker per slots' worth and
// a narrow build keeps one. When a worker goes idle, idle siblings of its identity that it covers
// (smaller size) exit, so an identity settles on one warm worker at the largest size it needed.
//
// Four things end an idle worker: Linger, MaxIdle, memory pressure (Shed) and Shutdown. A worker
// asked to Retire, or given back with keep false, takes no new run and exits once its runs end.
type Pool[W PoolWorker] struct {
	cfg PoolConfig

	mu      sync.Mutex
	workers []*pooled[W] // every worker, started or starting
	closed  bool
	wake    chan struct{}
	freed   chan struct{} // closed and replaced when a slot or room frees up
	waiting int           // runs waiting on freed for a slot or room
	// yielded holds workers asked to yield (Resident) before their entry was up: a lease ledger
	// may ask while start is still running, and asks once. It is kept only while an entry is
	// starting (startingEnded): a worker that is gone is asked too, and has nothing to yield.
	yielded map[any]bool
}

type pooled[W PoolWorker] struct {
	w        W
	identity string
	size     int64
	slots    int // runs it serves at once
	inflight int // leases held, and reservations on a worker still starting
	lastUsed time.Time
	retire   bool
	closed   bool
	// ready is closed when a starting worker has started or failed (err); nil once it serves.
	ready chan struct{}
	err   error
}

func (e *pooled[W]) started() bool { return e.ready == nil }

// idle reports whether e serves and runs nothing.
func (e *pooled[W]) idle() bool { return e.started() && !e.closed && e.inflight == 0 }

// NewPool returns an empty pool.
func NewPool[W PoolWorker](cfg PoolConfig) *Pool[W] {
	if cfg.Clock == nil {
		cfg.Clock = SystemClock()
	}
	if cfg.Linger == 0 {
		cfg.Linger = DefaultLinger
	}
	return &Pool[W]{cfg: cfg, wake: make(chan struct{}, 1), freed: make(chan struct{})}
}

// Lease is a slot of a worker taken from the pool for one run.
type Lease[W PoolWorker] struct {
	p    *Pool[W]
	e    *pooled[W]
	done atomic.Bool
}

// Worker is the leased worker.
func (l *Lease[W]) Worker() W { return l.e.w }

// Fits reports whether a worker started at size have serves a run that asks for want.
func Fits(have, want int64) bool {
	if want < 0 {
		return have < 0
	}
	return have >= want
}

// Take hands out the idle worker of identity with the smallest size that fits, or starts one with
// start. Each worker serves one run at a time. Dead idle workers met on the way are dropped.
func (p *Pool[W]) Take(ctx context.Context, identity string, size int64, start func(context.Context) (W, error)) (*Lease[W], error) {
	one := func(int64) (Offer, bool) { return Offer{Slots: 1, Size: size}, true }
	return p.TakeShared(ctx, identity, size, one, start)
}

// Offer is how a new worker starts: the runs it is offered at once and its size.
type Offer struct {
	Slots int
	Size  int64
	// Alone says the identity runs in one process: while a live worker of it that fits the run
	// and takes runs is up, the run waits for one of its slots rather than start a second, whose
	// warm state would start cold.
	Alone bool
}

// TakeShared hands out a slot of a worker of identity whose size fits want: the busiest that has
// a free slot, else one still starting that has one (waiting for it), else a new one from start.
// offer, called with the bytes the pool's live workers hold (Size summed), says how the new one
// starts; false means there is no room for one now, and the run waits for a slot of a worker of
// its identity to free up (it starts one anyway when the identity has none, so a build always
// makes progress). An offer that says Alone waits the same way while a worker of the identity that
// fits the run is up and not retiring, whatever room there is. The worker may accept fewer slots
// than offered (SlottedWorker). Under a negative Linger every run gets a worker of its own.
func (p *Pool[W]) TakeShared(ctx context.Context, identity string, want int64, offer func(running int64) (Offer, bool), start func(context.Context) (W, error)) (*Lease[W], error) {
	for {
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			return nil, ErrPoolClosed
		}
		dead := p.dropDead()
		e := p.pick(identity, want)
		if e == nil {
			o, ok := offer(p.running())
			if !ok && p.has(identity) || o.Alone && p.cfg.Linger >= 0 && p.serves(identity, want) {
				freed := p.freed
				p.waiting++
				p.mu.Unlock()
				closeAll(dead)
				select {
				case <-freed:
				case <-ctx.Done():
				}
				p.mu.Lock()
				p.waiting--
				p.mu.Unlock()
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				continue
			}
			slots := max(1, o.Slots)
			if p.cfg.Linger < 0 {
				slots = 1
			}
			e = &pooled[W]{identity: identity, size: max(want, o.Size), slots: slots, inflight: 1, ready: make(chan struct{})}
			if want < 0 {
				e.size = want
			}
			p.workers = append(p.workers, e)
			p.mu.Unlock()
			closeAll(dead)
			return p.start(ctx, e, start)
		}
		e.inflight++
		ready := e.ready
		p.mu.Unlock()
		closeAll(dead)
		if ready == nil {
			return &Lease[W]{p: p, e: e}, nil
		}
		select {
		case <-ready:
		case <-ctx.Done():
			p.unreserve(e)
			return nil, ctx.Err()
		}
		p.mu.Lock()
		switch {
		case e.err != nil:
			err := e.err
			e.inflight--
			p.mu.Unlock()
			// The starter's own cancellation is not this run's: try again.
			if ctx.Err() == nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
				continue
			}
			return nil, err
		case e.inflight > e.slots || e.retire || e.closed:
			// It accepted fewer slots than were reserved on it, or is on its way out.
			p.mu.Unlock()
			p.unreserve(e)
			continue
		}
		p.mu.Unlock()
		return &Lease[W]{p: p, e: e}, nil
	}
}

// running is the size of every live worker, starting ones included. Called with p.mu held.
func (p *Pool[W]) running() int64 {
	var n int64
	for _, e := range p.workers {
		if !e.closed && e.size > 0 {
			n += e.size
		}
	}
	return n
}

// has reports whether a live worker of identity exists. Called with p.mu held.
func (p *Pool[W]) has(identity string) bool {
	for _, e := range p.workers {
		if !e.closed && e.identity == identity {
			return true
		}
	}
	return false
}

// serves reports whether a live worker of identity that fits size takes runs: one whose slot a
// run of that size may wait for. Called with p.mu held.
func (p *Pool[W]) serves(identity string, size int64) bool {
	for _, e := range p.workers {
		if !e.closed && !e.retire && e.identity == identity && Fits(e.size, size) {
			return true
		}
	}
	return false
}

// signal wakes runs waiting for room. Called with p.mu held.
func (p *Pool[W]) signal() {
	close(p.freed)
	p.freed = make(chan struct{})
}

// pick is the worker of identity with a free slot that fits size: the started one with the most
// runs in flight (then the smallest), else a starting one. Called with p.mu held.
func (p *Pool[W]) pick(identity string, size int64) *pooled[W] {
	var best *pooled[W]
	better := func(e *pooled[W]) bool {
		if best == nil {
			return true
		}
		if e.started() != best.started() {
			return e.started()
		}
		if e.inflight != best.inflight {
			return e.inflight > best.inflight
		}
		return e.size < best.size
	}
	for _, e := range p.workers {
		if e.identity != identity || !Fits(e.size, size) || e.retire || e.closed || e.inflight >= e.slots {
			continue
		}
		if p.cfg.Linger < 0 && e.inflight > 0 {
			continue
		}
		if better(e) {
			best = e
		}
	}
	return best
}

// start runs start for the new entry e (one slot reserved for this caller) and wakes whoever
// reserved a slot on it meanwhile.
func (p *Pool[W]) start(ctx context.Context, e *pooled[W], start func(context.Context) (W, error)) (*Lease[W], error) {
	w, err := start(ctx)
	p.mu.Lock()
	ready := e.ready
	if err == nil && p.closed {
		err = ErrPoolClosed
		p.mu.Unlock()
		w.Close()
		p.mu.Lock()
	}
	if err != nil {
		e.err, e.closed = err, true
		e.inflight--
		p.remove(e)
		p.startingEnded()
		close(ready)
		p.mu.Unlock()
		return nil, err
	}
	e.w = w
	e.retire = p.yielded[any(w)]
	if s, ok := any(w).(SlottedWorker); ok {
		e.slots = max(1, min(e.slots, s.Slots()))
	}
	e.ready = nil
	p.startingEnded()
	close(ready)
	p.mu.Unlock()
	return &Lease[W]{p: p, e: e}, nil
}

// starting reports whether an entry is starting. Called with p.mu held.
func (p *Pool[W]) starting() bool {
	return slices.ContainsFunc(p.workers, func(e *pooled[W]) bool { return !e.started() })
}

// startingEnded forgets who was asked to yield before it was up once no entry is starting: what
// is left was asked of workers that never came up. Called with p.mu held.
func (p *Pool[W]) startingEnded() {
	if !p.starting() {
		p.yielded = nil
	}
}

// unreserve gives back a slot reserved on e that no lease will use.
func (p *Pool[W]) unreserve(e *pooled[W]) {
	p.mu.Lock()
	e.inflight--
	exit := p.settle(e)
	p.mu.Unlock()
	closeAll(exit)
}

// dropDead removes started workers that run nothing and whose process is gone, and returns them
// for closing. Called with p.mu held.
func (p *Pool[W]) dropDead() []*pooled[W] {
	var dead []*pooled[W]
	for _, e := range p.workers {
		if e.idle() && !e.w.Alive() {
			dead = append(dead, e)
		}
	}
	for _, e := range dead {
		e.closed = true
		p.remove(e)
	}
	return dead
}

// remove drops e from the list and wakes runs waiting for room. Called with p.mu held.
func (p *Pool[W]) remove(e *pooled[W]) {
	for i, s := range p.workers {
		if s == e {
			p.workers = append(p.workers[:i], p.workers[i+1:]...)
			p.signal()
			return
		}
	}
}

func closeAll[W PoolWorker](es []*pooled[W]) {
	for _, e := range es {
		e.w.Close()
	}
}

// Done returns the slot. keep false (it failed, was cancelled, or the worker must not serve
// again) retires the worker: it takes no new run and closes once its runs end, at once when this
// was its only one. So does a retire request, a closed pool, a negative Linger or a dead process.
// A second Done does nothing.
func (l *Lease[W]) Done(keep bool) {
	if !l.done.CompareAndSwap(false, true) {
		return
	}
	p, e := l.p, l.e
	p.mu.Lock()
	e.inflight--
	if !keep || p.cfg.Linger < 0 || !e.w.Alive() {
		e.retire = true
	}
	exit := p.settle(e)
	p.mu.Unlock()
	select {
	case p.wake <- struct{}{}:
	default:
	}
	closeAll(exit)
}

// settle decides what becomes of e after one of its runs ended, and returns the workers to close:
// e itself when it is to go and runs nothing; else, when e went idle, the idle siblings of its
// identity it covers and the least recently used past MaxIdle. Called with p.mu held.
func (p *Pool[W]) settle(e *pooled[W]) []*pooled[W] {
	p.signal() // a slot of e is free
	if e.inflight > 0 || !e.started() || e.closed {
		return nil
	}
	if e.retire || p.closed {
		e.closed = true
		p.remove(e)
		return []*pooled[W]{e}
	}
	e.lastUsed = p.cfg.Clock.Now()
	var exit []*pooled[W]
	if e.size >= 0 {
		largest := e.size
		for _, s := range p.workers {
			if s.identity == e.identity && s.idle() {
				largest = max(largest, s.size)
			}
		}
		for _, s := range p.workers {
			if s.identity == e.identity && s.idle() && s.size >= 0 && s.size < largest {
				exit = append(exit, s)
			}
		}
	}
	if p.cfg.MaxIdle > 0 {
		idle := p.idleLRU(exit)
		for len(idle) > p.cfg.MaxIdle {
			exit = append(exit, idle[0])
			idle = idle[1:]
		}
	}
	for _, s := range exit {
		s.closed = true
		p.remove(s)
	}
	return exit
}

// idleLRU is the idle workers not in skip, least recently used first. Called with p.mu held.
func (p *Pool[W]) idleLRU(skip []*pooled[W]) []*pooled[W] {
	var out []*pooled[W]
next:
	for _, e := range p.workers {
		if !e.idle() {
			continue
		}
		for _, s := range skip {
			if s == e {
				continue next
			}
		}
		out = append(out, e)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].lastUsed.Before(out[j].lastUsed) })
	return out
}

// Retire asks the leased worker to take no new run and exit once its runs end instead of going
// idle: the lease ledger wants its memory.
func (l *Lease[W]) Retire() {
	l.p.mu.Lock()
	l.e.retire = true
	l.p.mu.Unlock()
}

// Resident returns what a lease ledger needs to treat w as a resident helper: idle while it runs
// nothing, and asked to give its memory back by exiting now when idle or after its runs when
// busy. W's dynamic type must be comparable (a pointer, typically).
func (p *Pool[W]) Resident(w W) Resident { return poolResident[W]{p, w} }

type poolResident[W PoolWorker] struct {
	p *Pool[W]
	w W
}

func (r poolResident[W]) find() *pooled[W] {
	for _, e := range r.p.workers {
		if e.started() && any(e.w) == any(r.w) {
			return e
		}
	}
	return nil
}

func (r poolResident[W]) Idle() bool {
	r.p.mu.Lock()
	defer r.p.mu.Unlock()
	e := r.find()
	return e != nil && e.idle()
}

func (r poolResident[W]) Yield() {
	r.p.mu.Lock()
	e := r.find()
	if e == nil {
		// Still starting (its lease is taken before it is up): it retires once it is. With
		// nothing starting it is gone already.
		if r.p.starting() {
			if r.p.yielded == nil {
				r.p.yielded = map[any]bool{}
			}
			r.p.yielded[any(r.w)] = true
		}
		r.p.mu.Unlock()
		return
	}
	e.retire = true
	exit := r.p.settle(e)
	r.p.mu.Unlock()
	closeAll(exit)
}

// Shed ends every worker idle at least minIdle and says how many.
func (p *Pool[W]) Shed(minIdle time.Duration) int {
	now := p.cfg.Clock.Now()
	var exit []*pooled[W]
	p.mu.Lock()
	for _, e := range p.workers {
		if e.idle() && now.Sub(e.lastUsed) >= minIdle {
			exit = append(exit, e)
		}
	}
	for _, e := range exit {
		e.closed = true
		p.remove(e)
	}
	p.mu.Unlock()
	closeAll(exit)
	return len(exit)
}

// ShedFor sheds as a pressure level asks: under a warning the workers idle a minute or more, under
// critical pressure every idle worker. Busy workers are left to finish.
func (p *Pool[W]) ShedFor(level PressureLevel) int {
	switch level {
	case PressureWarn:
		return p.Shed(PressureWarnIdle)
	case PressureCritical:
		return p.Shed(0)
	default:
		return 0
	}
}

// Reap ends the workers idle past Linger and says how many.
func (p *Pool[W]) Reap() int {
	if p.cfg.Linger < 0 {
		return 0
	}
	return p.Shed(p.cfg.Linger)
}

// Run reaps on Linger and sheds on pressure, read every pressureEvery, until ctx ends. pressure
// may be nil.
func (p *Pool[W]) Run(ctx context.Context, pressure PressureSource, pressureEvery time.Duration) {
	for {
		next := pressureEvery
		p.mu.Lock()
		if p.cfg.Linger > 0 {
			now := p.cfg.Clock.Now()
			for _, e := range p.workers {
				if !e.idle() {
					continue
				}
				due := e.lastUsed.Add(p.cfg.Linger).Sub(now)
				if next <= 0 || due < next {
					next = max(due, time.Millisecond)
				}
			}
		}
		p.mu.Unlock()
		var timer <-chan time.Time
		stop := func() {}
		if next > 0 {
			timer, stop = p.cfg.Clock.Timer(next)
		}
		select {
		case <-ctx.Done():
			stop()
			return
		case <-p.wake:
			stop()
			continue
		case <-timer:
		}
		p.Reap()
		if pressure != nil {
			p.ShedFor(pressure.Level())
		}
	}
}

// EachIdle calls f, outside the pool's lock, with every idle worker and when its last run ended.
func (p *Pool[W]) EachIdle(f func(w W, since time.Time)) {
	type idle struct {
		w     W
		since time.Time
	}
	var all []idle
	p.mu.Lock()
	for _, e := range p.workers {
		if e.idle() {
			all = append(all, idle{e.w, e.lastUsed})
		}
	}
	p.mu.Unlock()
	for _, i := range all {
		f(i.w, i.since)
	}
}

// Idle is how many workers are idle.
func (p *Pool[W]) Idle() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, e := range p.workers {
		if e.idle() {
			n++
		}
	}
	return n
}

// Waiting is how many runs wait for a slot of a worker, or for room to start one.
func (p *Pool[W]) Waiting() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.waiting
}

// Busy is how many workers run something or are starting.
func (p *Pool[W]) Busy() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, e := range p.workers {
		if !e.closed && e.inflight > 0 {
			n++
		}
	}
	return n
}

// Shutdown closes every idle worker now and refuses new runs; busy workers close when their runs
// end.
func (p *Pool[W]) Shutdown() {
	p.mu.Lock()
	p.closed = true
	var idle []*pooled[W]
	for _, e := range p.workers {
		if e.idle() {
			idle = append(idle, e)
		}
	}
	for _, e := range idle {
		e.closed = true
		p.remove(e)
	}
	p.mu.Unlock()
	closeAll(idle)
}
