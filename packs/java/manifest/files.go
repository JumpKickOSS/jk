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
	out, err := rewriteIn(filepath.Dir(file), src)
	if err != nil {
		return false, fmt.Errorf("%s: %w", file, err)
	}
	if bytes.Equal(src, out) {
		return false, nil
	}
	if !write {
		return true, nil
	}
	return true, writeFile(file, out)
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

// RewriteWorkspace rewrites every manifest WorkspaceFiles names under dir, and the starter guard
// pack pins of dir's rules file (RewriteGuards), and returns the files that changed or were made
// (or would be, when write is false). Every manifest is rewritten in memory first; nothing is
// written when one of them is refused.
//
// A root module that keeps its front end beside its JVM sources ([node] dir = "web" in the old
// format) gets it split off: jkd's packs plan one member each, so the front end becomes a member of
// its own (web/jk.toml: pack = "node", [node] version), the root lists itself and it in
// [workspace] members, and [java.node] dir tells the Java pack to carry its static files.
func RewriteWorkspace(dir string, write bool) ([]string, error) {
	files, err := WorkspaceFiles(dir)
	if err != nil {
		return nil, err
	}
	outs := map[string][]byte{}
	var changed []string
	for i, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		out, err := rewriteIn(filepath.Dir(f), src)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		if i == 0 {
			extra, err := splitFrontEnd(dir, src, out)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", f, err)
			}
			for _, e := range extra {
				if e.file == f {
					out = e.data
					continue
				}
				outs[e.file] = e.data
				changed = append(changed, e.file)
			}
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
	guards, c, err := RewriteGuardsFile(dir, write)
	if err != nil {
		return nil, err
	}
	if c {
		changed = append(changed, guards)
	}
	return changed, nil
}

type fileOut struct {
	file string
	data []byte
}

// splitFrontEnd is the files a side-by-side front end's split makes (see RewriteWorkspace): the
// front end's jk.toml, and the root's rewritten text (out) with [workspace] members added. None
// when the root is no JVM module with [node] dir naming a directory with a package.json, when it
// is already a workspace, or when the front end already has a jk.toml.
func splitFrontEnd(dir string, src, out []byte) ([]fileOut, error) {
	var doc struct {
		Name      string         `toml:"name"`
		Node      any            `toml:"node"`
		Workspace map[string]any `toml:"workspace"`
	}
	if err := toml.Unmarshal(src, &doc); err != nil || doc.Workspace != nil {
		return nil, nil
	}
	node, ok := doc.Node.(map[string]any)
	if !ok {
		return nil, nil
	}
	rel, _ := node["dir"].(string)
	rel = strings.Trim(filepath.ToSlash(rel), "/")
	if rel == "" || rel == "." || strings.HasPrefix(rel, "../") || !jvmSources(dir) {
		return nil, nil
	}
	fe := filepath.Join(dir, filepath.FromSlash(rel))
	if !isFile(filepath.Join(fe, "package.json")) || isFile(filepath.Join(fe, ManifestName)) {
		return nil, nil
	}
	version := ""
	switch v := node["version"].(type) {
	case int64:
		version = fmt.Sprint(v)
	case string:
		version = fmt.Sprintf("%q", v)
	}
	name := path.Base(rel)
	var b strings.Builder
	fmt.Fprintf(&b, "# The front end %s carries under static/ in its jar: a member of its own, built by the node\n", doc.Name)
	fmt.Fprintf(&b, "# pack (npm ci, then the build script), split off by jk-manifest-rewrite from [node] dir.\n")
	fmt.Fprintf(&b, "name = %q\npack = %q\n", name, FrontEndPack)
	if version != "" {
		fmt.Fprintf(&b, "\n[node]\nversion = %s\n", version)
	}
	root := string(out)
	if !strings.HasSuffix(root, "\n") {
		root += "\n"
	}
	root += fmt.Sprintf("\n# The front end in %s is a member of its own (the node pack's); [java.node] dir carries it.\n[workspace]\nmembers = [\".\", %q]\n", rel, rel)
	return []fileOut{
		{file: filepath.Join(fe, ManifestName), data: []byte(b.String())},
		{file: filepath.Join(dir, ManifestName), data: []byte(root)},
	}, nil
}
