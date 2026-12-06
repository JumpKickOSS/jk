package jktree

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

// rewriteIn rewrites src, the manifest of the module at dir: as a front end (RewriteFrontEnd)
// when the module is one, else as JVM settings (Rewrite).
func rewriteIn(dir string, src []byte) ([]byte, error) {
	if FrontEndModule(dir, src) {
		return RewriteFrontEnd(src)
	}
	return Rewrite(src)
}

// FrontEndModule reports whether the module at dir, whose manifest is src, is a Node front end:
// it sets node (node = 24, or a [node] table), holds a package.json at its root and no JVM
// sources, and is no workspace root. The Java-only jk built it as a resource jar; jkd's node pack
// builds it, and a JVM member that depends on it carries its static files.
func FrontEndModule(dir string, src []byte) bool {
	var doc map[string]any
	if toml.Unmarshal(src, &doc) != nil {
		return false
	}
	if _, ok := doc[FrontEndPack]; !ok {
		return false
	}
	if _, ok := doc["workspace"]; ok {
		return false
	}
	if p, ok := doc["pack"].(string); ok && p != FrontEndPack {
		return false
	}
	return isFile(filepath.Join(dir, "package.json")) && !jvmSources(dir)
}

// jvmSources reports whether dir holds JVM sources as the Java-only jk's NodeShape saw them: a
// src/main/{java,kotlin,groovy,scala} directory, or such a file anywhere below src/.
func jvmSources(dir string) bool {
	for _, l := range []string{"java", "kotlin", "groovy", "scala"} {
		if fi, err := os.Stat(filepath.Join(dir, "src", "main", l)); err == nil && fi.IsDir() {
			return true
		}
	}
	found := false
	_ = filepath.WalkDir(filepath.Join(dir, "src"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || found {
			return filepath.SkipDir
		}
		if d.IsDir() && d.Name() == "node_modules" {
			return filepath.SkipDir
		}
		switch filepath.Ext(p) {
		case ".java", ".kt", ".groovy", ".scala":
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

func isFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

func writeFile(file string, out []byte) error {
	mode := os.FileMode(0o644)
	if info, err := os.Stat(file); err == nil {
		mode = info.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".jk.toml-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(out); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}

// RewriteWorkspace rewrites every manifest WorkspaceFiles names under dir and returns the files
// that changed (or would, when write is false). Every manifest is rewritten in memory first;
// nothing is written when one of them is refused.
func RewriteWorkspace(dir string, write bool) ([]string, error) {
	files, err := WorkspaceFiles(dir)
	if err != nil {
		return nil, err
	}
	outs := map[string][]byte{}
	var changed []string
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		out, err := rewriteIn(filepath.Dir(f), src)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		if !bytes.Equal(src, out) {
			outs[f] = out
			changed = append(changed, f)
		}
	}
	if write {
		for _, f := range changed {
			if err := writeFile(f, outs[f]); err != nil {
				return nil, err
			}
		}
	}
	return changed, nil
}
