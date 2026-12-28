package pack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"

	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// An exact pass on a worker (protocol.GraphWorker): a pack whose type checker lives in a worker of
// one of its pools (warm between builds, scoped to the workspace) answers the graph from that same
// process. The pass is run as an execution of the pool is: leased through workerFor (a warm worker
// with a slot free, else a new one reserved from what the pool's process last held, else the
// pack's estimate for the files asked), cancelled with $/cancel, run again on twice the ceiling
// after a death of memory and once on a fresh worker after any other death.

// GraphWorkerOf is the pool that answers pack's exact tier (its descriptor's graph.worker), nil
// when its host answers it, or the pack is not known.
func (m *Manager) GraphWorkerOf(ctx context.Context, pack string) *protocol.GraphWorker {
	h, err := m.Host(pack)
	if err != nil {
		return nil
	}
	desc, err := h.descriptor(ctx)
	if err != nil || desc.Graph == nil {
		return nil
	}
	return desc.Graph.Worker
}

// ExtractOnWorker runs pack's exact pass p on a worker of the pool its descriptor's graph.worker
// names, in the member's directory (p.Root and p.Member). bound gives the member's toolchain of a
// kind as its last plan bound it ("" for none: any install of the kind, the builds' identity when
// only one is installed). Retries and replays are said as warning diagnostics in the result.
func (m *Manager) ExtractOnWorker(ctx context.Context, pack string, bound func(kind string) string, p protocol.ExtractParams) (protocol.ExtractResult, error) {
	h, err := m.Host(pack)
	if err != nil {
		return protocol.ExtractResult{}, err
	}
	desc, err := h.descriptor(ctx)
	if err != nil {
		return protocol.ExtractResult{}, err
	}
	if desc.Graph == nil || desc.Graph.Worker == nil {
		return protocol.ExtractResult{}, fmt.Errorf("pack %s names no worker pool for its exact facts", pack)
	}
	gw := desc.Graph.Worker
	var launch *protocol.WorkerLaunch
	for i := range desc.Workers {
		if desc.Workers[i].Pool == gw.Pool {
			launch = &desc.Workers[i]
		}
	}
	if launch == nil {
		return protocol.ExtractResult{}, fmt.Errorf("pack %s has no worker pool %s for its exact facts", pack, gw.Pool)
	}
	home := ""
	if launch.Toolchain != "" && (h.inproc == nil || h.inproc.Workers[launch.Pool] == nil) {
		toolchain := ""
		if bound != nil {
			toolchain = bound(launch.Toolchain)
		}
		if home, err = m.workerToolchain(ctx, launch, toolchain); err != nil {
			return protocol.ExtractResult{}, fmt.Errorf("%s exact pass: %w", pack, err)
		}
	}
	size := launch.Memory.DefaultBytes
	if launch.Memory.MaxBytes > 0 && size > launch.Memory.MaxBytes {
		size = launch.Memory.MaxBytes
	}
	size = max(size, launch.Memory.MinBytes)
	var estimate int64
	if gw.ReserveBytes > 0 || gw.PerFileBytes > 0 {
		estimate = gw.ReserveBytes + gw.PerFileBytes*int64(len(p.Files))
	}
	what := pack + " exact pass of " + p.Member
	params := protocol.WorkerExtractParams{ExtractParams: p, Cwd: memberDir(p.Root, p.Member)}
	params.Tier = "exact"
	var said []protocol.Diagnostic
	note := func(s protocol.Severity, code, line string) {
		m.logf("%s", line)
		said = append(said, protocol.Diagnostic{Severity: s, Code: code, Message: line})
	}
	var tried []int64
	var key string
	stale := 0
	var died *WorkerError
	for {
		res, err := m.extractOnce(ctx, h, *launch, home, size, estimate, what, params)
		var we *WorkerError
		switch {
		case err == nil:
			if len(tried) > 0 && key != "" {
				m.rememberProcess(key, journal.MemorySample{Ceiling: m.cfg.Hosts.raised.get(key), Raised: true})
			}
			res.Diagnostics = append(said, res.Diagnostics...)
			return res, nil
		case ctx.Err() != nil || !errors.As(err, &we):
			return res, err
		case we.Stale && stale < staleRetries:
			stale++
			m.logf("%s: %v; running it again on a fresh worker", what, err)
			continue
		case we.Ran != nil:
			// It ran out of a limit apart from its ceiling: twice the ceiling does not cure it.
			_, line, lerr := limitRetry(we.Worker, what, we.Ran, we.LimitSize, we.Key, &m.cfg.Hosts.raised)
			if lerr != nil {
				return protocol.ExtractResult{}, fmt.Errorf("%s: %w", what, lerr)
			}
			note(protocol.SeverityInfo, CodeMemoryRetry, line)
			continue
		case !we.OutOfMemory && !we.Stale && !we.AtCap:
			if died != nil {
				return res, fmt.Errorf("%w (and %s before, run again on a fresh worker)", err, died.How)
			}
			died = we
			note(protocol.SeverityWarning, CodeWorkerReplay, fmt.Sprintf("%s %s while running the %s; ran it again on a fresh worker", we.Worker, we.How, what))
			continue
		case !we.OutOfMemory:
			return res, err
		}
		key = we.Key
		if key == "" {
			key = workerMemoryKey(pack, processOf(launch))
		}
		tried = append(tried, we.Ceiling)
		limit := we.Limit
		if limit <= 0 {
			limit = m.memoryLimit(pack, launch)
		}
		next, ok := nextCeiling(we.Ceiling, limit, len(tried)-1)
		if !ok {
			return protocol.ExtractResult{}, fmt.Errorf("%s: %s", what, spentLine(we.Worker, what, tried, limit))
		}
		m.cfg.Hosts.raised.raise(key, next)
		note(protocol.SeverityInfo, CodeMemoryRetry, retryLine(we.Worker, what, we.Ceiling, next, len(tried)))
	}
}

// extractOnce leases a worker of launch's pool and sends it one worker/extract.
func (m *Manager) extractOnce(ctx context.Context, h *Host, launch protocol.WorkerLaunch, home string, size, estimate int64, what string, p protocol.WorkerExtractParams) (protocol.ExtractResult, error) {
	lease, err := m.workerFor(ctx, h, launch, home, size, estimate, nil)
	if err != nil {
		return protocol.ExtractResult{}, fmt.Errorf("%s: %w", what, err)
	}
	w := lease.Worker()
	unpin, err := w.pinHost(ctx, what)
	if err != nil {
		w.kill()
		lease.Done(false)
		return protocol.ExtractResult{}, err
	}
	defer unpin()
	warm := launch.Reuse == "warm"
	res, err := w.extract(ctx, m, p, what)
	var we *WorkerError
	switch {
	case errors.As(err, &we):
		w.kill()
		lease.Done(false)
	case err != nil:
		lease.Done(warm && w.Alive())
	case res.Retire:
		// Another tool is installed where it loaded its own: nothing ran.
		lease.Done(false)
		return protocol.ExtractResult{}, &WorkerError{Worker: w.label, Action: what, How: "holds a tool that was replaced on disk", Stale: true}
	default:
		lease.Done(warm)
	}
	return res, err
}

// extract sends one worker/extract with a fresh exec token, for by (execute). The fragments of its fragments events
// come first in the answer, in the order they arrived, then the result's own. A worker that goes
// away during it is a *WorkerError, saying whether it died of memory; one whose message passed the
// framing's line bound is not (another worker would write the same message): that error says so.
func (w *worker) extract(ctx context.Context, by *Manager, p protocol.WorkerExtractParams, what string) (protocol.ExtractResult, error) {
	p.Exec = "e" + strconv.FormatInt(w.calls.Add(1), 10)
	w.retire.Store(false)
	defer w.asks().serving(p.Exec, callJob{env: JobEnvOf(ctx), by: by})()
	// Events run on the connection's read goroutine, one at a time, and every one sent before the
	// result is handled before Call returns (internal/rpc, "Streams"): no lock is needed.
	var streamed []json.RawMessage
	w.subs.Store(p.Exec, func(ev protocol.WorkerEvent) {
		if ev.Type == protocol.WevFragments {
			streamed = append(streamed, ev.Fragments...)
		}
	})
	defer w.subs.Delete(p.Exec)
	var r protocol.ExtractResult
	err := w.ep.conn.Call(ctx, "worker/extract", p, &r)
	var answered *rpc.Error
	switch {
	case err == nil:
		if len(streamed) > 0 {
			r.Fragments = append(streamed, r.Fragments...)
		}
		return r, nil
	case ctx.Err() != nil:
		return r, ctx.Err()
	case errors.Is(err, rpc.ErrLineTooLong):
		return r, fmt.Errorf("%s answered the %s with a message longer than the protocol's line bound (%d MiB), so its answer was not read: %w",
			w.label, what, rpc.DefaultMaxLine>>20, err)
	case errors.Is(err, rpc.ErrClosed):
		return r, w.diedError(what)
	case errors.As(err, &answered):
		// The worker's own word on why its pass failed (a compiler that threw): what a person
		// reads in the answer's note and jk code status, without the wire's code around it.
		return r, errors.New(answered.Message)
	default:
		return r, fmt.Errorf("%s: worker/extract: %w", w.label, err)
	}
}

// memberDir is the absolute directory of member (workspace-relative, slash-separated, "." the
// root) under root.
func memberDir(root, member string) string {
	if member == "" || member == "." {
		return filepath.Clean(root)
	}
	return filepath.Join(root, filepath.FromSlash(member))
}
