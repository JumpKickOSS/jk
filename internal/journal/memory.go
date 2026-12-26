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
	ws, _ := j.workspace(workspace, false)
	if ws == nil {
		return nil
	}
	ws.mu.Lock()
	all := j.readMemory(ws)
	ws.mu.Unlock()
	raws, _ := all.samples(key)
	return j.recall(raws)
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

// memoryBook is a memory file as stored: each key's samples, newest first, each kept as written.
// Two versions of jk share a home (CI runs the release a project's form chooses) and so this
// file: a sample this one does not decode, a field it does not know, or a key whose value is not
// a list of samples is another version's and is written back as it was, never dropped.
type memoryBook map[string]json.RawMessage

// samples is key's samples as stored; ok false when its value is not a list.
func (b memoryBook) samples(key string) (raws []json.RawMessage, ok bool) {
	v, there := b[key]
	if !there {
		return nil, true
	}
	return raws, json.Unmarshal(v, &raws) == nil
}

// sampleAt is when raw was taken, Unix ms; ok false when its at does not read, and then it is
// kept, as its own version ages it.
func sampleAt(raw json.RawMessage) (at int64, ok bool) {
	var s struct {
		At int64 `json:"at"`
	}
	if json.Unmarshal(raw, &s) != nil || s.At == 0 {
		return 0, false
	}
	return s.At, true
}

// recall is the samples of raws this jk reads, none older than MemoryMaxAge.
func (j *Journal) recall(raws []json.RawMessage) []MemorySample {
	oldest := j.nowMs() - MemoryMaxAge.Milliseconds()
	var out []MemorySample
	for _, raw := range raws {
		var s MemorySample
		if json.Unmarshal(raw, &s) != nil || s.At < oldest {
			continue
		}
		out = append(out, s)
	}
	return out
}

// fresh is raws without the samples older than MemoryMaxAge.
func (j *Journal) fresh(raws []json.RawMessage) []json.RawMessage {
	oldest := j.nowMs() - MemoryMaxAge.Milliseconds()
	var out []json.RawMessage
	for _, raw := range raws {
		if at, ok := sampleAt(raw); !ok || at >= oldest {
			out = append(out, raw)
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
	raws, _ := all.samples(key)
	return j.recall(raws)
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
func (j *Journal) writeMemory(path string, all memoryBook, key string, s MemorySample) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	// A key another version stores as something other than a list is replaced by this
	// version's samples alone: the key is this version's to write.
	raws, _ := all.samples(key)
	kept := append([]json.RawMessage{b}, raws...)
	if len(kept) > MemorySamplesKept {
		kept = kept[:MemorySamplesKept]
	}
	if all[key], err = json.Marshal(kept); err != nil {
		return err
	}
	for k := range all {
		raws, ok := all.samples(k)
		if !ok {
			continue // not a list: another version's, kept as written
		}
		if raws = j.fresh(raws); len(raws) == 0 {
			delete(all, k)
		} else if all[k], err = json.Marshal(raws); err != nil {
			return err
		}
	}
	out, err := json.MarshalIndent(all, "", " ")
	if err != nil {
		return err
	}
	return cas.WriteFileAtomic(path, append(out, '\n'), 0o600)
}

// readMemory reads the workspace's memory file; empty when absent or unreadable. Caller holds
// ws.mu.
func (j *Journal) readMemory(ws *wsState) memoryBook {
	return readMemoryFile(filepath.Join(j.wsDir(ws.key), memoryFile))
}

// readMemoryFile reads a memory file; empty when absent or not a book of samples.
func readMemoryFile(path string) memoryBook {
	out := memoryBook{}
	f, err := osfile.Open(path)
	if err != nil {
		return out
	}
	defer f.Close()
	if json.NewDecoder(io.LimitReader(f, 4<<20)).Decode(&out) != nil || out == nil {
		return memoryBook{}
	}
	return out
}
