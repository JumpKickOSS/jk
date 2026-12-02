package journal

import (
	"encoding/json"
	"io"
	"path/filepath"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/osfile"
)

// memoryFile holds a workspace's remembered memory figures: one record per key (a worker process
// of a pack, the processes one action starts), its last samples newest first.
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
	all := j.readMemory(ws)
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
	return cas.WriteFileAtomic(filepath.Join(j.wsDir(ws.key), memoryFile), append(b, '\n'), 0o600)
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

// readMemory reads the workspace's memory file; empty when absent or unreadable. Caller holds
// ws.mu.
func (j *Journal) readMemory(ws *wsState) map[string][]MemorySample {
	out := map[string][]MemorySample{}
	f, err := osfile.Open(filepath.Join(j.wsDir(ws.key), memoryFile))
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
