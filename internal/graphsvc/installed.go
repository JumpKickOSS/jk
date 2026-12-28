package graphsvc

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
)

// syncInstalled queues a pass for every member whose exact facts were read, or failed to be, with
// other tools than are installed now (Workspace.Installed): the graph does not walk where a package
// manager writes, so nothing else would say so. Caller holds st.mu.
func (st *wsState) syncInstalled(w Workspace) {
	if len(w.Installed) == 0 {
		return
	}
	read := map[string]string{} // by workspace-relative path: the digest of its content, "" for none there
	for _, m := range st.members {
		now, ok := "", true
		for _, pack := range m.Packs {
			for _, name := range w.Installed[pack] {
				d, err := nearest(st.root, m.Dir, name, read)
				if err != nil {
					st.svc.log.Warn("graph: what says which tools a member is read with", "member", m.Dir, "err", err)
					ok = false
				}
				now += pack + ":" + name + "=" + d + "\n"
			}
		}
		if !ok || now == m.Installed {
			continue
		}
		m.Installed, m.Pending = now, true
	}
}

// nearest is the digest of the file name under dir, or under the nearest directory above it that
// has one, up to root; "" when none does. read keeps what was read, for the next member.
func nearest(root, dir, name string, read map[string]string) (string, error) {
	for _, d := range append([]string{dir}, above(dir)...) {
		p := path.Join(d, name)
		sum, ok := read[p]
		if !ok {
			b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
			switch {
			case err == nil:
				h := sha256.Sum256(b)
				sum = hex.EncodeToString(h[:8])
			case !errors.Is(err, fs.ErrNotExist):
				return "", err
			}
			read[p] = sum
		}
		if sum != "" {
			return sum, nil
		}
	}
	return "", nil
}

// above are the directories above dir (workspace-relative, "." the root), the nearest first.
func above(dir string) []string {
	var out []string
	for dir != "." {
		dir = path.Dir(dir)
		out = append(out, dir)
	}
	return out
}
