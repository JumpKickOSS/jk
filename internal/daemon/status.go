package daemon

import (
	"cmp"
	"os"
	"runtime"
	"slices"

	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/protocol"
)

func pid() int { return os.Getpid() }

// status answers daemon/status.
func (d *Daemon) status() protocol.StatusResult {
	host, _ := os.Hostname()
	r := protocol.StatusResult{
		Version:   d.cfg.Version,
		PID:       pid(),
		StartedAt: d.started.UnixMilli(),
		BuildID:   d.cfg.BuildID,
		Identity: protocol.DaemonIdentity{
			ID: d.identity, Label: runtime.GOOS + " on " + host, Commit: d.cfg.BuildID,
		},
		Draining:       d.Draining(),
		DrainDeadline:  d.drainDeadline(),
		ActiveRequests: int(d.active.Load()),
		Memory:         d.memory(),
		Host:           hostVitals(),
		HTTP:           &protocol.Endpoint{Error: "not served by this jkd"},
		MCP:            &protocol.Endpoint{Error: "not served by this jkd"},
	}
	for _, j := range d.liveJobList() {
		if s, ok := j.summary(); ok {
			r.Jobs = append(r.Jobs, s)
		}
	}
	slices.SortFunc(r.Jobs, func(a, b protocol.JobSummary) int { return cmp.Compare(a.Job, b.Job) })
	if d.cfg.StatusExtra != nil {
		d.cfg.StatusExtra(&r)
	}
	if d.cfg.LogPath != "" {
		ls := &protocol.LogState{Path: d.cfg.LogPath}
		if fi, err := os.Stat(d.cfg.LogPath); err == nil {
			ls.Bytes = fi.Size()
		}
		r.Log = ls
	}
	return r
}

func (d *Daemon) drainDeadline() int64 {
	if !d.Draining() {
		return 0
	}
	return d.drainDL
}

func (d *Daemon) memory() protocol.DaemonMemory {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	rss := selfRSS()
	if rss <= 0 {
		rss = int64(ms.Sys)
	}
	return protocol.DaemonMemory{RSSBytes: rss, HeapBytes: int64(ms.HeapAlloc)}
}

func hostVitals() protocol.HostVitals {
	m := proc.ReadHostMemory()
	return protocol.HostVitals{
		Cores:                runtime.NumCPU(),
		TotalMemoryBytes:     max(m.Total, 0),
		AvailableMemoryBytes: max(m.Available, 0),
	}
}
