package journal

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/protocol"
)

// StepKey is one step's terminal in a run: its status and the action key it was looked up and
// stored under, as the run's transcript has them.
type StepKey struct {
	Member     string
	Step       string
	Status     string
	Key        string
	Restored   bool
	DurationMs int64
}

// StepKeys reads every step-finished event of a run's details.jsonl, in the order they came.
func (j *Journal) StepKeys(workspace string, build int64) ([]StepKey, error) {
	f, err := osfile.Open(filepath.Join(j.runDir(WorkspaceKey(workspace), build), DetailsFile))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	defer f.Close()
	var out []StepKey
	needle := []byte(`"` + protocol.EvStepFinished + `"`)
	err = eachLine(f, 16<<20, func(line []byte) {
		if !bytes.Contains(line, needle) {
			return
		}
		var ev protocol.StepFinished
		if json.Unmarshal(line, &ev) != nil || ev.Type != protocol.EvStepFinished {
			return
		}
		out = append(out, StepKey{Member: ev.Member, Step: ev.Step, Status: ev.Status, Key: ev.Key,
			Restored: ev.Restored, DurationMs: ev.DurationMs})
	})
	return out, err
}
