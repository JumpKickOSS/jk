package journal

import (
	"encoding/json"
	"io"
	"path/filepath"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/osfile"
)

// memoryFile holds remembered memory figures, one record per key, its last samples newest first:
// a workspace's (the processes one action starts) under the workspace's directory, the daemon's
// (a pack's host process, a worker process: shared by every workspace) under the journal's root.
const memoryFile = "memory.json"

// Memory retention: the samples a key keeps, and the age past which a sample is forgotten.
const (
	MemorySamplesKept = 10
	MemoryMaxAge      = 30 * 24 * time.Hour
)

// MemorySample is one run's memory as jkd measured it: the most it held resident (Peak), the
// ceiling it ran under, the figure its size grows with (Scale, the pack's unit: slots for a
// worker, the action's cost.scale), and whether that ceiling was raised by a retry after an
// out-of-memory death (Raised). For the processes one action starts, also what one of them needed
// of the memory its worker sizes them by (Demand, the worker's measure), the figure that grows
// with (Size) and what it holds under (Basis, a digest of the action's cost.childBasis). At is
// when, Unix ms.
type MemorySample struct {
	Peak    int64  `json:"peak"`
	Ceiling int64  `json:"ceiling,omitempty"`
	Scale   int64  `json:"scale,omitempty"`
	Raised  bool   `json:"raised,omitempty"`
	Demand  int64  `json:"demand,omitempty"`
	Size    int64  `json:"size,omitempty"`
	Basis   string `json:"basis,omitempty"`
	At      int64  `json:"at"`
}

// RecallMemory returns key's samples in workspace, newest first, none older than MemoryMaxAge.
func (j *Journal) RecallMemory(workspace, key string) []MemorySample {
	ws, _ := j.workspace(workspace, true)
	if ws == nil {
		return nil
	}
	ws.mu.Lock()
	all := j.readMemory(ws)
	ws.mu.Unlock()
	return j.fresh(all[key])
}

// RememberMemory records s as key's newest sample in workspace, keeping MemorySamplesKept.
func (j *Journal) RememberMemory(workspace, key string, s MemorySample) error {
	ws, err := j.workspace(workspace, true)
	if err != nil {
		return err
	}
	if s.At == 0 {
		s.At = j.nowMs()
	}
	unlock := j.lock(ws)
	defer unlock()
	return j.writeMemory(filepath.Join(j.wsDir(ws.key), memoryFile), j.readMemory(ws), key, s)
}

func (j *Journal) fresh(in []MemorySample) []MemorySample {
	oldest := j.nowMs() - MemoryMaxAge.Milliseconds()
	var out []MemorySample
	for _, s := range in {
		if s.At >= oldest {
			out = append(out, s)
		}
	}
	return out
}

// RecallProcessMemory returns key's samples in the daemon's book (a process every workspace
// shares), newest first, none older than MemoryMaxAge.
func (j *Journal) RecallProcessMemory(key string) []MemorySample {
	j.procMu.Lock()
	all := readMemoryFile(filepath.Join(j.root, memoryFile))
	j.procMu.Unlock()
	return j.fresh(all[key])
}

// RememberProcessMemory records s as key's newest sample in the daemon's book, keeping
// MemorySamplesKept.
func (j *Journal) RememberProcessMemory(key string, s MemorySample) error {
	if s.At == 0 {
		s.At = j.nowMs()
	}
	j.procMu.Lock()
	defer j.procMu.Unlock()
	if unlock, err := cas.LockFile(filepath.Join(j.root, lockFile)); err == nil {
		defer unlock()
	}
	path := filepath.Join(j.root, memoryFile)
	return j.writeMemory(path, readMemoryFile(path), key, s)
}

// writeMemory writes all, with s as key's newest sample and what aged out dropped, to path.
func (j *Journal) writeMemory(path string, all map[string][]MemorySample, key string, s MemorySample) error {
	kept := append([]MemorySample{s}, j.fresh(all[key])...)
	if len(kept) > MemorySamplesKept {
		kept = kept[:MemorySamplesKept]
	}
	all[key] = kept
	for k, v := range all {
		if v = j.fresh(v); len(v) == 0 {
			delete(all, k)
		} else {
			all[k] = v
		}
	}
	b, err := json.MarshalIndent(all, "", " ")
	if err != nil {
		return err
	}
	return cas.WriteFileAtomic(path, append(b, '\n'), 0o600)
}

// readMemory reads the workspace's memory file; empty when absent or unreadable. Caller holds
// ws.mu.
func (j *Journal) readMemory(ws *wsState) map[string][]MemorySample {
	return readMemoryFile(filepath.Join(j.wsDir(ws.key), memoryFile))
}

// readMemoryFile reads a memory file; empty when absent or unreadable.
func readMemoryFile(path string) map[string][]MemorySample {
	out := map[string][]MemorySample{}
	f, err := osfile.Open(path)
	if err != nil {
		return out
	}
	defer f.Close()
	_ = json.NewDecoder(io.LimitReader(f, 4<<20)).Decode(&out)
	if out == nil {
		out = map[string][]MemorySample{}
	}
	return out
}
