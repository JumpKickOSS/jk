package workspace

import (
	"path"
	"path/filepath"
	"strings"

	"jumpkick.build/jk/protocol"
)

// Unlisted is a project a pack recognises in a member's tree that is no member of the workspace.
type Unlisted struct {
	ID   string // the id it would have as a member
	Pack string
	// Read is the member/read request its pack would get for it as a member without a jk.toml.
	Read protocol.MemberReadParams
}

// UnlistedAbove are the unlisted projects holding the directory dir, outermost first: below the
// member dir belongs to, at or above dir. One that [workspace] exclude names is not among them: the
// project says it is no member on purpose. Nil when dir is in no member of the workspace's own.
func (w *Workspace) UnlistedAbove(dir string) []Unlisted {
	m := w.byID[w.memberAt(dir)]
	if m == nil || m.From != nil {
		return nil
	}
	rel, err := filepath.Rel(m.Dir, dir)
	if err != nil || rel == "." {
		return nil
	}
	var out []Unlisted
	at := m.Dir
	for _, seg := range strings.Split(rel, string(filepath.Separator)) {
		at = filepath.Join(at, seg)
		names, err := dirFiles(at)
		if err != nil {
			break
		}
		var files []string
		pack := ""
		for _, n := range w.Claims.matchNative(names) {
			if n.Role == RoleTruth || n.Role == RoleMarker {
				if pack == "" {
					pack = n.Pack
				}
				if n.Pack == pack {
					files = append(files, n.File)
				}
			}
		}
		id := path.Join(m.ID, filepath.ToSlash(strings.TrimPrefix(at, m.Dir+string(filepath.Separator))))
		if pack == "" || w.excludes(id) {
			continue
		}
		u := Unlisted{ID: id, Pack: pack, Read: protocol.MemberReadParams{Member: id, Dir: at, NativeFiles: files}}
		for _, o := range w.members {
			u.Read.Workspace = append(u.Read.Workspace, protocol.WorkspaceMember{Member: o.ID, Name: o.Name, Dir: o.Dir, Packs: o.Packs, Included: o.From != nil})
		}
		u.Read.Workspace = append(u.Read.Workspace, protocol.WorkspaceMember{Member: id, Dir: at, Packs: []string{pack}})
		out = append(out, u)
	}
	return out
}

// excludes reports whether [workspace] exclude names the member path id.
func (w *Workspace) excludes(id string) bool {
	if w.Manifest == nil || w.Manifest.Workspace == nil {
		return false
	}
	rules, err := parseIgnore(entryValues(w.Manifest.Workspace.Exclude))
	return err == nil && ignored(rules, id)
}
