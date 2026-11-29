package manifest

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// ManifestName is the file a rewrite reads.
const ManifestName = "jk.toml"

// WorkspaceFiles is the manifests of the project or workspace at dir: its jk.toml, then the
// jk.toml of every member its [workspace] lists (members, or modules in the old format), in
// listed order. A member entry is a path or a glob (*, ?, [...] within a segment, ** for any
// depth); a wildcard never selects a hidden directory or target, node_modules, build, out, dist.
// A member without a jk.toml is skipped.
func WorkspaceFiles(dir string) ([]string, error) {
	root := filepath.Join(dir, ManifestName)
	data, err := os.ReadFile(root)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Workspace struct {
			Members []string `toml:"members"`
			Modules []string `toml:"modules"`
		} `toml:"workspace"`
	}
	if err := toml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", root, err)
	}
	out := []string{root}
	seen := map[string]bool{root: true}
	add := func(rel string) {
		f := filepath.Join(dir, filepath.FromSlash(rel), ManifestName)
		if seen[f] {
			return
		}
		if _, err := os.Stat(f); err == nil {
			seen[f] = true
			out = append(out, f)
		}
	}
	for _, e := range append(doc.Workspace.Members, doc.Workspace.Modules...) {
		e = strings.Trim(filepath.ToSlash(strings.TrimSpace(e)), "/")
		if !strings.ContainsAny(e, "*?[") {
			add(e)
			continue
		}
		matches, err := glob(dir, e)
		if err != nil {
			return nil, fmt.Errorf("%s: [workspace] entry %q: %w", root, e, err)
		}
		for _, m := range matches {
			add(m)
		}
	}
	return out, nil
}

var pruned = map[string]bool{"target": true, "node_modules": true, "build": true, "out": true, "dist": true}

// glob is the directories below dir (as slash paths relative to it) that pattern matches, sorted.
func glob(dir, pattern string) ([]string, error) {
	segs := strings.Split(pattern, "/")
	for _, s := range segs {
		if _, err := path.Match(s, ""); err != nil {
			return nil, err
		}
	}
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() || p == dir {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") || pruned[d.Name()] {
			return filepath.SkipDir
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if matchSegs(segs, strings.Split(rel, "/")) {
			out = append(out, rel)
		}
		return nil
	})
	return out, err
}

func matchSegs(pat, name []string) bool {
	if len(pat) == 0 {
		return len(name) == 0
	}
	if pat[0] == "**" {
		for i := 0; i <= len(name); i++ {
			if matchSegs(pat[1:], name[i:]) {
				return true
			}
		}
		return false
	}
	if len(name) == 0 {
		return false
	}
	ok, _ := path.Match(pat[0], name[0])
	return ok && matchSegs(pat[1:], name[1:])
}

// RewriteFile rewrites the manifest at file in the new format, writing it (atomically, keeping
// its mode) when write is set and it changed. It reports whether it changed.
func RewriteFile(file string, write bool) (bool, error) {
	src, err := os.ReadFile(file)
	if err != nil {
		return false, err
	}
	out, err := Rewrite(src)
	if err != nil {
		return false, fmt.Errorf("%s: %w", file, err)
	}
	if bytes.Equal(src, out) {
		return false, nil
	}
	if !write {
		return true, nil
	}
	info, err := os.Stat(file)
	if err != nil {
		return false, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".jk.toml-*")
	if err != nil {
		return false, err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(out); err != nil {
		tmp.Close()
		return false, err
	}
	if err := tmp.Close(); err != nil {
		return false, err
	}
	if err := os.Chmod(tmp.Name(), info.Mode().Perm()); err != nil {
		return false, err
	}
	return true, os.Rename(tmp.Name(), file)
}

// RewriteWorkspace rewrites every manifest WorkspaceFiles names under dir and returns the files
// that changed (or would, when write is false). Every file is rewritten in memory first; nothing
// is written when one of them is refused.
func RewriteWorkspace(dir string, write bool) ([]string, error) {
	files, err := WorkspaceFiles(dir)
	if err != nil {
		return nil, err
	}
	var changed []string
	for _, f := range files {
		c, err := RewriteFile(f, false)
		if err != nil {
			return nil, err
		}
		if c {
			changed = append(changed, f)
		}
	}
	if write {
		for _, f := range changed {
			if _, err := RewriteFile(f, true); err != nil {
				return nil, err
			}
		}
	}
	return changed, nil
}
