package graphsvc

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// besideFile is a file an exact pass was read from that the graph does not walk (what a build of
// another member writes, protocol.ExtractResult.Beside), as it was: Mod is 0 when it was not there.
type besideFile struct {
	Path string `json:"path"`
	Size int64  `json:"size,omitempty"`
	Mod  int64  `json:"mod,omitempty"`
}

// besideNow is the workspace file p now; ok is false when that cannot be told.
func (st *wsState) besideNow(p string) (f besideFile, ok bool) {
	f.Path = p
	info, err := os.Stat(filepath.Join(st.root, filepath.FromSlash(p)))
	switch {
	case err == nil:
		f.Size, f.Mod = info.Size(), info.ModTime().UnixNano()
	case !errors.Is(err, fs.ErrNotExist):
		st.svc.log.Warn("graph: a file a member's exact facts were read from", "file", p, "err", err)
		return f, false
	}
	return f, true
}

// noteBeside records the files pack's answer for m, whose pass has just ended, was read from. One
// written since the pass began may not be what it read: the member is queued again. Caller holds
// st.mu.
func (st *wsState) noteBeside(m *memberRec, pack string, paths []string) {
	var files []besideFile
	for _, p := range paths {
		f, ok := st.besideNow(p)
		if !ok {
			continue
		}
		if start, running := st.started[m.Dir]; running && f.Mod > start.UnixNano() && f.Mod <= time.Now().UnixNano() {
			f.Mod = -1 // compares equal to nothing: the next refresh asks again
		}
		files = append(files, f)
	}
	if len(files) == 0 {
		delete(m.Beside, pack)
		return
	}
	if m.Beside == nil {
		m.Beside = map[string][]besideFile{}
	}
	m.Beside[pack] = files
}

// syncBeside queues a pass for every member one of whose beside files changed, came or went since
// its last pass: the graph does not walk them, so nothing else would say so. Caller holds st.mu.
func (st *wsState) syncBeside() {
	now := map[string]besideFile{}
	for _, m := range st.members {
		for _, files := range m.Beside {
			for _, was := range files {
				if m.Pending {
					break
				}
				f, seen := now[was.Path]
				if !seen {
					var ok bool
					if f, ok = st.besideNow(was.Path); !ok {
						continue
					}
					now[was.Path] = f
				}
				if f != was {
					m.Pending = true
				}
			}
		}
	}
}
