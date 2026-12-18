package agents

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
)

// RecordFile is the record, in the jk home, of where jk wired agents: each project root and
// each home a setup wrote, its mode and the directories it created. A removal reads it to take
// those directories out again, and a daemon of a newer form re-applies each user-level wiring once
// (its Form).
const RecordFile = "agents.json"

// Record is the record's content.
type Record struct {
	// Form is the form the user-level wirings were last written in (docs/design/project-form.md).
	Form     int               `json:"form,omitempty"`
	Projects map[string]Wiring `json:"projects,omitempty"`
	Global   map[string]Wiring `json:"global,omitempty"`
}

// Wiring is one wired root.
type Wiring struct {
	Mode Mode     `json:"mode,omitempty"`
	Dirs []string `json:"dirs,omitempty"`
}

// LoadRecord reads the record at path; a missing file is an empty record.
func LoadRecord(path string) (Record, error) {
	var r Record
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	return r, json.Unmarshal(b, &r)
}

// Save writes the record to path (removing the file when the record is empty).
func (r Record) Save(path string) error {
	if len(r.Projects) == 0 && len(r.Global) == 0 && r.Form == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return writeFile(path, string(b)+"\n")
}

func (r *Record) table(global bool) *map[string]Wiring {
	if global {
		return &r.Global
	}
	return &r.Projects
}

// Note records a setup at root: its mode, and the directories it created beside those earlier
// setups created.
func (r *Record) Note(global bool, root string, mode Mode, dirs []string) {
	t := r.table(global)
	if *t == nil {
		*t = map[string]Wiring{}
	}
	w := (*t)[root]
	w.Mode = mode
	for _, d := range dirs {
		if !slices.Contains(w.Dirs, d) {
			w.Dirs = append(w.Dirs, d)
		}
	}
	slices.Sort(w.Dirs)
	(*t)[root] = w
}

// Forget drops root's entry and returns it.
func (r *Record) Forget(global bool, root string) Wiring {
	t := r.table(global)
	w := (*t)[root]
	delete(*t, root)
	return w
}
