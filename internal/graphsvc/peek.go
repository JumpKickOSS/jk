package graphsvc

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime/debug"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/osfile"
)

// Declared is which of names the workspace holding dir declares, read without a daemon from the
// graph state a service with stateDir and key (Config.StateDir, Config.StateKey) last committed:
// ok false when there is none or it does not read, and then nothing is known. The workspace is
// the nearest of dir and its parents (links resolved, as jkd resolves a directory) that has a
// committed state. A name is a declaration's own name (the leaf of Type.member), and a local's
// (a parameter, a variable in a body) is not a declaration here, as no address names it. It reads the
// table's head (the snapshot and delta it names lead it, [wsState.commit]), maps the snapshot
// unverified ([graph.PeekSnapshotFile]) and the delta over it, and looks each name up: well under
// a millisecond whatever the workspace's size, for a process that asks once and exits (jk
// agent-hook). A damaged file answers ok false.
func Declared(stateDir, key, dir string, names []string) (declared map[string]bool, ok bool) {
	var snap, delta string
	for d := osfile.RealPath(dir); ; {
		state := StateDirOf(stateDir, key, d)
		if snap, delta, ok = tableHead(filepath.Join(state, "table.json")); ok {
			dir = state
			break
		}
		parent := filepath.Dir(d)
		if parent == d {
			return nil, false
		}
		d = parent
	}
	if snap == "" {
		return nil, false
	}
	defer debug.SetPanicOnFault(debug.SetPanicOnFault(true))
	defer func() {
		if recover() != nil {
			declared, ok = nil, false
		}
	}()
	g, err := graph.PeekSnapshotFile(filepath.Join(dir, snap))
	if err != nil {
		return nil, false
	}
	if delta != "" {
		if g, err = graph.MapDeltaFile(filepath.Join(dir, delta), g); err != nil {
			return nil, false
		}
	}
	declared = map[string]bool{}
	for _, name := range names {
		nodes, _ := g.Find(name, 0)
		for _, n := range nodes {
			if _, _, local := graph.ParseLocalNodeID(n.ID); !local && n.Type == graph.SymbolNode && n.Declared() && n.Name == name {
				declared[name] = true
				break
			}
		}
	}
	return declared, true
}

// tableHead is the snapshot and delta a table names, read from its first keys without the rest.
func tableHead(path string) (snap, delta string, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", false
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return "", "", false
	}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return "", "", false
		}
		var v *string
		switch t {
		case "snapshot":
			v = &snap
		case "delta":
			v = &delta
		default:
			return snap, delta, true
		}
		if dec.Decode(v) != nil {
			return "", "", false
		}
	}
	return snap, delta, true
}
