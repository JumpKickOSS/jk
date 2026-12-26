package nodepack

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// Workspace files: a package.json naming workspaces (npm, Yarn, Bun) and pnpm's own file.
const (
	fileWorkspacePnpm = "pnpm-workspace.yaml"
	filePackageJSON   = "package.json"
)

// workspaceMembers answers workspace/members: the root itself, then the package directories its
// workspace patterns match, in pattern order, each pattern's matches sorted. A package.json that
// names no workspaces answers the root alone.
func workspaceMembers(_ context.Context, in protocol.WorkspaceMembersParams) (protocol.WorkspaceMembersResult, error) {
	var out protocol.WorkspaceMembersResult
	var patterns []string
	switch in.File {
	case filePackageJSON:
		pj, err := readPackageJSON(in.Root)
		if err != nil {
			out.Diagnostics = append(out.Diagnostics, protocol.Diagnostic{Severity: protocol.SeverityError, Code: "node:workspace", Message: err.Error(), Location: &protocol.Location{File: filepath.Join(in.Root, in.File)}})
			return out, nil
		}
		patterns = pj.workspacePatterns()
	case fileWorkspacePnpm:
		b, err := os.ReadFile(filepath.Join(in.Root, in.File))
		if err != nil {
			return out, rpc.Errorf(rpc.CodeRequestFailed, "%v", err)
		}
		patterns = pnpmPackages(string(b))
	default:
		return out, rpc.Errorf(rpc.CodeInvalidParams, "workspace/members: %s is not a Node workspace file", in.File)
	}
	out.Members = append([]string{"."}, expandWorkspaces(in.Root, patterns)...)
	return out, nil
}

// workspacePatterns are the package.json's workspaces: an array, or Yarn's {packages: [...]}.
func (p *PackageJSON) workspacePatterns() []string {
	if len(p.Workspaces) == 0 {
		return nil
	}
	var list []string
	if json.Unmarshal(p.Workspaces, &list) == nil {
		return list
	}
	var obj struct {
		Packages []string `json:"packages"`
	}
	if json.Unmarshal(p.Workspaces, &obj) == nil {
		return obj.Packages
	}
	return nil
}

// pnpmPackages reads the packages list of a pnpm-workspace.yaml: the block sequence under the
// top-level packages key, or its flow form on one line.
func pnpmPackages(text string) []string {
	var out []string
	in := false
	unquote := func(s string) string {
		s = strings.TrimSpace(s)
		if i := strings.Index(s, " #"); i >= 0 {
			s = strings.TrimSpace(s[:i])
		}
		return strings.Trim(s, `"'`)
	}
	for _, l := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		top := l[0] != ' ' && l[0] != '\t' && l[0] != '-'
		if top {
			k, v, _ := strings.Cut(t, ":")
			in = strings.TrimSpace(k) == "packages"
			if v = strings.TrimSpace(v); in && strings.HasPrefix(v, "[") {
				for _, f := range strings.Split(strings.Trim(v, "[]"), ",") {
					if f = unquote(f); f != "" {
						out = append(out, f)
					}
				}
				in = false
			}
			continue
		}
		if in && strings.HasPrefix(t, "-") {
			if f := unquote(strings.TrimPrefix(t, "-")); f != "" {
				out = append(out, f)
			}
		}
	}
	return out
}

// expandWorkspaces is the directories under root holding a package.json that the patterns match,
// as npm reads them: a pattern is a slash path whose segments may hold * and ? (and [...]), "**"
// any number of segments; "!pattern" removes what it matches. node_modules and hidden directories
// are never entered. Matches outside root are left out.
func expandWorkspaces(root string, patterns []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, raw := range patterns {
		neg := strings.HasPrefix(raw, "!")
		pat := path.Clean(strings.TrimPrefix(strings.TrimPrefix(filepath.ToSlash(raw), "!"), "./"))
		if pat == "." || pat == ".." || strings.HasPrefix(pat, "../") || path.IsAbs(pat) {
			continue
		}
		if neg {
			out = slices.DeleteFunc(out, func(d string) bool { return matchSegments(strings.Split(pat, "/"), strings.Split(d, "/")) })
			continue
		}
		var found []string
		walkPackages(root, "", strings.Split(pat, "/"), &found)
		sort.Strings(found)
		for _, d := range found {
			if !seen[d] {
				seen[d] = true
				out = append(out, d)
			}
		}
	}
	return out
}

// walkPackages appends to found the directories below root/rel matching the pattern's segments
// that hold a package.json.
func walkPackages(root, rel string, segs []string, found *[]string) {
	if len(segs) == 0 {
		if rel != "" && isFile(filepath.Join(root, filepath.FromSlash(rel), filePackageJSON)) {
			*found = append(*found, rel)
		}
		return
	}
	join := func(name string) string {
		if rel == "" {
			return name
		}
		return rel + "/" + name
	}
	seg := segs[0]
	if !strings.ContainsAny(seg, "*?[") {
		if fi, err := os.Stat(filepath.Join(root, filepath.FromSlash(join(seg)))); err == nil && fi.IsDir() {
			walkPackages(root, join(seg), segs[1:], found)
		}
		return
	}
	ents, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return
	}
	if seg == "**" {
		walkPackages(root, rel, segs[1:], found) // none
	}
	for _, e := range ents {
		n := e.Name()
		if !e.IsDir() || n == "node_modules" || strings.HasPrefix(n, ".") {
			continue
		}
		if seg == "**" {
			walkPackages(root, join(n), segs, found)
			continue
		}
		if ok, _ := path.Match(seg, n); ok {
			walkPackages(root, join(n), segs[1:], found)
		}
	}
}

// matchSegments matches a pattern's segments ("**" any number) against a path's.
func matchSegments(pat, p []string) bool {
	if len(pat) == 0 {
		return len(p) == 0
	}
	if pat[0] == "**" {
		for i := 0; i <= len(p); i++ {
			if matchSegments(pat[1:], p[i:]) {
				return true
			}
		}
		return false
	}
	if len(p) == 0 {
		return false
	}
	if ok, _ := path.Match(pat[0], p[0]); !ok {
		return false
	}
	return matchSegments(pat[1:], p[1:])
}

// declaresWorkspace reports whether dir is a workspace root: a pnpm-workspace.yaml, or a
// package.json naming workspaces.
func declaresWorkspace(dir string) bool {
	if isFile(filepath.Join(dir, fileWorkspacePnpm)) {
		return true
	}
	pj, err := readPackageJSON(dir)
	return err == nil && len(pj.workspacePatterns()) > 0
}

// installRootDir is the directory whose install a package at dir uses: dir itself or the
// nearest directory above it, up to root, holding a lock file or declaring a workspace; "" when
// there is none (the package installs on its own, and has no lock).
func installRootDir(dir, root string) string {
	for d := dir; ; d = filepath.Dir(d) {
		for _, l := range lockFiles {
			if isFile(filepath.Join(d, l.file)) {
				return d
			}
		}
		if declaresWorkspace(d) {
			return d
		}
		if root == "" || d == root || !within(d, root) || filepath.Dir(d) == d {
			return ""
		}
	}
}

// within reports whether dir is base or below it.
func within(dir, base string) bool {
	rel, err := filepath.Rel(base, dir)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// placeInWorkspace sets where m's packages are installed and the workspace members it builds
// on: the install root's member (its own install, or another member's, which it depends on),
// the members its package.json's dependencies are linked to (linksTo), and, for an install root,
// the packages installed through it. A lock file in a directory no member holds is an error with
// the remedy.
func (p *Pack) placeInWorkspace(m *member, in protocol.MemberReadParams) (dependsOn []string, diag *protocol.Diagnostic) {
	m.installer = m.id
	dir := installRootDir(in.Dir, in.Root)
	byDir := map[string]string{}
	for _, w := range in.Workspace {
		byDir[filepath.Clean(w.Dir)] = w.Member
	}
	switch id, ok := byDir[filepath.Clean(dir)]; {
	case dir == "" || filepath.Clean(dir) == filepath.Clean(in.Dir):
	case ok:
		m.installer = id
		dependsOn = append(dependsOn, id)
	default:
		rel, _ := filepath.Rel(in.Root, dir)
		return nil, &protocol.Diagnostic{Severity: protocol.SeverityError, Code: "node:workspace",
			Message:  fmt.Sprintf("%s: its packages are installed at %s (the workspace's install root), which is no member of the workspace; list %q in the root jk.toml's [workspace] members", m.label, dir, filepath.ToSlash(rel)),
			Location: &protocol.Location{File: filepath.Join(dir, filePackageJSON)}}
	}
	for _, w := range in.Workspace {
		if w.Member == in.Member {
			continue
		}
		if m.installer == m.id && within(w.Dir, in.Dir) && isFile(filepath.Join(w.Dir, filePackageJSON)) && filepath.Clean(installRootDir(w.Dir, in.Root)) == filepath.Clean(in.Dir) {
			rel, _ := filepath.Rel(in.Dir, w.Dir)
			m.installs = append(m.installs, filepath.ToSlash(rel))
		}
	}
	sort.Strings(m.installs)
	names := p.packageNames(in)
	for _, dep := range m.pj.dependencyNames() {
		if w, ok := names[dep]; ok && w.Member != in.Member && !slices.Contains(m.uses, w.Member) && m.pj.linksTo(dep, w.Dir, in) {
			m.uses = append(m.uses, w.Member)
			if !slices.Contains(dependsOn, w.Member) {
				dependsOn = append(dependsOn, w.Member)
			}
		}
	}
	return dependsOn, nil
}

// packageNames are the workspace's members by their package's name, the last of two that share
// one. They are worked out once for the reads of one round (MemberReadParams.Round): each member's
// read asks for them, and they take every member's package.json.
func (p *Pack) packageNames(in protocol.MemberReadParams) map[string]protocol.WorkspaceMember {
	if in.Round != "" {
		p.mu.Lock()
		n := p.names[in.Root]
		p.mu.Unlock()
		if n.round == in.Round {
			return n.ids
		}
	}
	ids := make(map[string]protocol.WorkspaceMember, len(in.Workspace))
	for _, w := range in.Workspace {
		if pj, err := readPackageJSON(w.Dir); err == nil && pj.Name != "" {
			ids[pj.Name] = w
		}
	}
	if in.Round != "" {
		p.mu.Lock()
		p.names[in.Root] = roundNames{round: in.Round, ids: ids}
		p.mu.Unlock()
	}
	return ids
}

// linksTo reports whether an install links the package's dependency dep, a member's package name, to
// that member at dir: where both are installed by one root, or a range says so. Any other range is the
// registry's package of the same name.
func (p *PackageJSON) linksTo(dep, dir string, in protocol.MemberReadParams) bool {
	if root := installRootDir(in.Dir, in.Root); root != "" && root == installRootDir(dir, in.Root) {
		return true
	}
	for _, m := range []map[string]string{p.Dependencies, p.DevDependencies, p.PeerDependencies, p.OptionalDependencies} {
		kind, at, _ := strings.Cut(m[dep], ":")
		switch kind {
		case "workspace":
			return true
		case "file", "link", "portal":
			if at = filepath.FromSlash(at); !filepath.IsAbs(at) {
				at = filepath.Join(in.Dir, at)
			}
			return filepath.Clean(at) == filepath.Clean(dir)
		}
	}
	return false
}

// dependencyNames are the package's dependencies of every kind, sorted.
func (p *PackageJSON) dependencyNames() []string {
	var out []string
	for _, m := range []map[string]string{p.Dependencies, p.DevDependencies, p.PeerDependencies, p.OptionalDependencies} {
		for k := range m {
			if !slices.Contains(out, k) {
				out = append(out, k)
			}
		}
	}
	sort.Strings(out)
	return out
}
