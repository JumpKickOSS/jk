package agents

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// The wiring's list (docs/design/project-form.md): the begin marker of jk's AGENTS.md section names
// the project files jk's wiring holds beside the section, committed with the project:
//
//	<!-- BEGIN:jumpkick form=1 files=.claude/settings.json,.cursor/rules/jk.mdc#3f2a9c1b04de,.mcp.json,CLAUDE.md -->
//
// A file named for jk is wholly jk's, and carries a digest of the bytes jk wrote (#, then sumLen
// hex digits of their SHA-256); any other holds jk's entry beside the project's own. A file a later
// jk no longer writes is taken out by the list: a whole file of jk's goes while its bytes are still
// the ones jk wrote, and jk's entry goes from a shared file. A marker with no list names nothing,
// and nothing is taken out for it.

// WiringFile is one file of the list.
type WiringFile struct {
	Path string // relative to the root, slash-separated
	Sum  string // a file wholly jk's: the first sumLen hex digits of the SHA-256 of what jk wrote; "" for a shared file
}

// sumLen is how much of a digest the list keeps. It answers "are these still the bytes jk wrote",
// against an accident: a hand edit matches by chance once in 2^48. It is no defence against a forged
// list, and need not be: a person who can commit a list entry can as well commit the deletion, and a
// digest names only bytes its writer already knew, so a file it matches loses nothing unknown.
const sumLen = 12

// sumOf is the list's digest of b.
func sumOf(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])[:sumLen]
}

// wholly reports whether the project file rel is jk's alone: jk.<ext>, an extension required, in an
// agent's directory (the path's first segment begins with a dot), as every rule file and hook file
// jk's wiring writes is. A file at the project's root is never one, nor is jk.toml anywhere: the
// project's own manifest, a binary named jk, jk-lock.toml and jk-guards.toml are never a list's to
// delete.
func wholly(rel string) bool {
	base := path.Base(rel)
	ext := path.Ext(base)
	first, _, nested := strings.Cut(rel, "/")
	return nested && strings.HasPrefix(first, ".") && ext != "" && ext != "." && strings.TrimSuffix(base, ext) == Server && base != "jk.toml"
}

// BeginWith is the begin marker of form naming files; with none, BeginAt(form).
func BeginWith(form int, files []WiringFile) string {
	if len(files) == 0 {
		return BeginAt(form)
	}
	return strings.TrimSuffix(BeginAt(form), " -->") + " " + filesAttr + formatList(files) + " -->"
}

const filesAttr = "files="

func formatList(files []WiringFile) string {
	parts := make([]string, len(files))
	for i, f := range files {
		parts[i] = f.Path
		if f.Sum != "" {
			parts[i] += "#" + f.Sum
		}
	}
	return strings.Join(parts, ",")
}

// maxListed is the most files a list may name: every agent's wiring holds 21 today. A marker naming
// more is malformed (Marker.Fault), and its wiring is left as it is.
const maxListed = 64

// listOf is the list the begin marker in text names: nil for none; n is how many entries it spells,
// good or bad. An entry jk would not write is no entry, so a hand-edited list names nothing for jk to
// take out but what jk could have written: a path leading up or out of the project, into .git, at
// AGENTS.md itself, one a file system would read as another (a segment ending in a dot or a
// space, a colon, an 8.3 short name's tilde), a digest of another length, a digest on a file not
// named for jk, or a file named for jk without one.
func listOf(text string) (out []WiringFile, n int) {
	begin := beginOf(text)
	if begin == "" {
		return nil, 0
	}
	attrs := strings.TrimSuffix(strings.TrimPrefix(begin, BeginPrefix), "-->")
	for _, f := range strings.Fields(attrs) {
		v, ok := strings.CutPrefix(f, filesAttr)
		if !ok {
			continue
		}
		for _, e := range strings.Split(v, ",") {
			n++
			p, sum, _ := strings.Cut(e, "#")
			if listable(p) && (sum != "") == wholly(p) && (sum == "" || validSum(sum)) && !slices.ContainsFunc(out, func(w WiringFile) bool { return w.Path == p }) {
				out = append(out, WiringFile{Path: p, Sum: sum})
			}
		}
		break
	}
	return out, n
}

// listable reports whether p is a path the list may name: relative, clean, slash-separated, inside
// the project by its spelling, outside .git, not AGENTS.md (the list's own file), and spelled so
// that no file system reads it as another path (Windows drops a segment's trailing dots and
// spaces, a colon names a stream, a tilde an 8.3 short name): on every system alike.
func listable(p string) bool {
	if p == "" || strings.ContainsAny(p, "\\:#,<> \t~") || path.IsAbs(p) || path.Clean(p) != p || strings.EqualFold(p, GuideFile) {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." || seg == "." || strings.HasSuffix(seg, ".") || strings.EqualFold(seg, ".git") {
			return false
		}
	}
	return true
}

func validSum(s string) bool {
	if len(s) != sumLen {
		return false
	}
	for _, c := range s {
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f') {
			return false
		}
	}
	return true
}

// WiredFiles is every project file this jk's wiring writes, for any agent, sorted.
func WiredFiles() []string {
	var out []string
	for _, fs := range hostFiles {
		for _, f := range fs {
			out = appendOnce(out, f)
		}
	}
	slices.Sort(out)
	return out
}

// wiringList is the list a wiring holds once p is committed: every file of this jk's wiring that
// holds jk's entry then, in p's text where p writes it, else as it is, whichever agents this run
// wired (a file of an agent wired before stays jk's).
func wiringList(root string, p *plan) []WiringFile {
	var out []WiringFile
	for _, f := range WiredFiles() {
		b, ok := p.final(root, f)
		if !ok || !holdsJKIn(f, b) {
			continue
		}
		w := WiringFile{Path: f}
		if wholly(f) {
			w.Sum = sumOf(b)
		}
		out = append(out, w)
	}
	return out
}

// final is rel's bytes once p is committed: p's last write of it, none when p takes it out, else
// the file as it is.
func (p *plan) final(root, rel string) ([]byte, bool) {
	file := filepath.Join(root, filepath.FromSlash(rel))
	for i := len(p.entries) - 1; i >= 0; i-- {
		if e := p.entries[i]; e.file == file {
			return []byte(e.text), !e.drop
		}
	}
	b, err := os.ReadFile(file)
	return b, err == nil
}

// retire takes out what old (the list the marker named) holds that this jk's wiring no longer
// writes: a path that is no file of any agent's wiring of this form (by its spelling, or as the same
// file: a case-insensitive file system's other spelling, a short name). A file wholly jk's goes
// while its bytes are still the ones jk wrote (its digest), and the empty directories on its path
// with it; one edited since, or a symlink there, is the project's now, left and named (Result.Left).
// A shared file is touched only while it holds jk's own entry in the shape jk's writers give it
// (sharedHolds: jk's server, jk's hook); one holding something named jk in another shape is the
// person's, left and named "edited by hand"; otherwise it loses jk's entries by the edits that
// take them out (jk agents -R's), the file staying unless it is left with nothing (the rule every
// removal follows), which so only ever follows taking out what was jk's; one that holds none of it
// has nothing of jk's to take out. A shared file that links to a file inside the project is
// edited through the link, as the regeneration edits one. A path already gone is nothing to do.
// Nothing is taken out from a path that leads outside the project. A file that does not read, or
// that holds jk's entry but cannot be edited, is an error (r.errs), as for any file of the wiring.
// An agent this run does not wire is no reason: its files are this form's.
//
// next is the run that finishes once the person fixed what stopped it ("build", "run jk agents
// again"), for the remedy.
func (r *Result) retire(root string, old []WiringFile, next string) {
	known := WiredFiles()
	for _, e := range old {
		if slices.Contains(known, e.Path) || sameAsAny(root, e.Path, known) {
			continue
		}
		full := filepath.Join(root, filepath.FromSlash(e.Path))
		fi, err := os.Lstat(full)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrInvalid) || isNotDir(err) {
			continue
		}
		if err != nil {
			r.fail(e.Path, err)
			continue
		}
		if outside(root, e.Path) {
			r.leave(e.Path, "it leads outside the project")
			continue
		}
		link := fi.Mode()&fs.ModeSymlink != 0
		if !link && !fi.Mode().IsRegular() || link && e.Sum != "" {
			r.leave(e.Path, "not a file of jk's any more")
			continue
		}
		if e.Sum == "" {
			b, err := os.ReadFile(full)
			if err != nil {
				r.fail(e.Path, err)
				continue
			}
			held, err := sharedHolds(e.Path, b)
			switch {
			case err != nil:
				r.fail(e.Path, fmt.Errorf("it may hold jk's entry, which jk cannot take out (%v); take jk's entry out by hand, or take the file out of the files= list in %s's begin marker, then %s", err, GuideFile, next))
				continue
			case held == heldByPerson:
				r.leave(e.Path, "edited by hand")
				continue
			case held == heldByNone:
				continue // nothing of jk's in it: nothing to take out, and the next list names it not
			}
			c, err := unwireShared(r.w, root, e.Path)
			if err != nil {
				r.fail(e.Path, fmt.Errorf("it holds jk's entry, which jk cannot take out (%s); take jk's entry out by hand, or take the file out of the files= list in %s's begin marker, then %s",
					strings.TrimSuffix(err.Error(), "; edit it by hand"), GuideFile, next))
				continue
			}
			if c != Unchanged && c != "" {
				r.Retired = append(r.Retired, FileChange{File: e.Path, Change: c})
			}
			continue
		}
		b, err := os.ReadFile(full)
		if err != nil {
			r.fail(e.Path, err)
			continue
		}
		if sumOf(b) != e.Sum {
			r.leave(e.Path, "edited by hand")
			continue
		}
		if err := r.w.retire(root, e.Path, e.Sum); err != nil {
			r.fail(e.Path, err)
			continue
		}
		r.Retired = append(r.Retired, FileChange{File: e.Path, Change: Deleted})
	}
}

// sameAsAny reports whether root/rel is the same file as one of files (relative to root).
func sameAsAny(root, rel string, files []string) bool {
	fi, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return false
	}
	return slices.ContainsFunc(files, func(f string) bool {
		fo, err := os.Stat(filepath.Join(root, filepath.FromSlash(f)))
		return err == nil && os.SameFile(fi, fo)
	})
}

// held is whose a listed shared file's entry named jk is.
type held int

const (
	heldByNone   held = iota // no entry named jk, no hook of jk's
	heldByJK                 // only entries in the shape jk's writers give them
	heldByPerson             // an entry named jk, or a hook running jk's, in a shape jk never writes
)

// sharedHolds is whose entries the shared file rel, holding b, has: jk's when what only jk writes
// is there, in the shape jk's writers give it (jkServer, jkHookEntry); the person's when something
// named jk is there in another shape (a server named jk with a url and headers is not jk's, and
// never taken out); none otherwise. A context's file names holding AGENTS.md, a permission rule, an
// enabled server's name or an import of AGENTS.md are no proof, and a file of any kind but JSON and
// TOML holds no entry of jk's. A file that does not parse is an error when its text spells jk's
// server key or hook command: it may hold jk's entry, and jk cannot tell.
func sharedHolds(rel string, b []byte) (held, error) {
	switch strings.ToLower(path.Ext(rel)) {
	case ".toml":
		return tomlHolds(b)
	case ".json", ".jsonc":
	default:
		return heldByNone, nil
	}
	o, err := parseObject(b)
	if err != nil {
		if jkServerKey.Match(b) || strings.Contains(string(b), HookPrefix) {
			return heldByNone, err
		}
		return heldByNone, nil
	}
	h := heldByNone
	mark := func(jk bool) {
		switch {
		case !jk:
			h = heldByPerson
		case h == heldByNone:
			h = heldByJK
		}
	}
	for _, t := range serverTables {
		if tv, ok := o.vals[t].(*object); ok {
			if v, ok := tv.get(Server); ok {
				mark(jkServer(v))
			}
		}
	}
	if hooks, ok := o.vals["hooks"].(*object); ok {
		if pre, ok := hooks.vals["PreToolUse"].([]any); ok {
			for _, e := range pre {
				eo, _ := e.(*object)
				if eo == nil {
					continue
				}
				hs, _ := eo.vals["hooks"].([]any)
				for _, x := range hs {
					if ho, ok := x.(*object); ok {
						if cmd, _ := ho.vals["command"].(string); isJKHook(cmd) {
							mark(onlyKeys(ho, "type", "command") && ho.vals["type"] == "command" && jkHookCommand.MatchString(cmd))
						}
					}
				}
			}
		}
		if pre, ok := hooks.vals["preToolUse"].([]any); ok {
			for _, e := range pre {
				if eo, ok := e.(*object); ok && copilotJK(eo) {
					mark(jkCopilotEntry(eo))
				}
			}
		}
	}
	return h, nil
}

// jkServerKeys are the keys jk's writers put in its server entry, in any agent's file.
var jkServerKeys = []string{"type", "command", "args", "trust", "enabled", "source", "disabled"}

// jkServer reports whether v, an entry named jk under a servers table, has the shape jk's writers
// give it: no key but theirs, and jk's arguments, the first mcp (a command as a string, the
// person's to set, with args; or as an array, the program then mcp).
func jkServer(v any) bool {
	o, ok := v.(*object)
	if !ok || !onlyKeys(o, jkServerKeys...) {
		return false
	}
	switch c := o.vals["command"].(type) {
	case string:
		a, ok := o.vals["args"].([]any)
		return ok && len(a) > 0 && a[0] == "mcp"
	case []any:
		_, args := o.vals["args"]
		return !args && len(c) > 1 && c[1] == "mcp"
	}
	return false
}

// jkHookCommand is the hook command jk writes: jk agent-hook, a host, the programs it turns back.
var jkHookCommand = regexp.MustCompile(`^jk agent-hook( --host [a-z]+)?( --deny [A-Za-z0-9._+-]+(,[A-Za-z0-9._+-]+)*)?$`)

// jkCopilotEntry reports whether a Copilot CLI preToolUse entry has the shape copilotWire gives it.
func jkCopilotEntry(eo *object) bool {
	if !onlyKeys(eo, "type", "bash", "powershell", "command", "matcher", "timeoutSec") {
		return false
	}
	for _, k := range []string{"bash", "powershell", "command"} {
		if v, ok := eo.vals[k]; ok {
			if s, ok := v.(string); !ok || !jkHookCommand.MatchString(s) {
				return false
			}
		}
	}
	return true
}

// onlyKeys reports whether o has no key but keys.
func onlyKeys(o *object, keys ...string) bool {
	for _, k := range o.keys {
		if !slices.Contains(keys, k) {
			return false
		}
	}
	return true
}

// tomlHolds is sharedHolds of a TOML file: jk's table [mcp_servers.jk] as jk writes it (command and
// args, the first mcp, nothing else, no sub-table) is jk's; another table of that name the person's.
func tomlHolds(b []byte) (held, error) {
	var doc map[string]any
	if err := toml.Unmarshal(b, &doc); err != nil {
		if tomlHoldsJK(b) {
			return heldByNone, fmt.Errorf("not TOML jk can read (%v)", err)
		}
		return heldByNone, nil
	}
	servers, _ := doc["mcp_servers"].(map[string]any)
	v, ok := servers[Server]
	if !ok {
		return heldByNone, nil
	}
	t, ok := v.(map[string]any)
	if !ok {
		return heldByPerson, nil
	}
	for k := range t {
		if k != "command" && k != "args" {
			return heldByPerson, nil
		}
	}
	if _, ok := t["command"].(string); !ok {
		return heldByPerson, nil
	}
	if a, ok := t["args"].([]any); !ok || len(a) == 0 || a[0] != "mcp" {
		return heldByPerson, nil
	}
	return heldByJK, nil
}

// leave notes a file the list names that this jk no longer writes and leaves as it is: it is no
// longer jk's, and the list written next does not name it.
func (r *Result) leave(rel, why string) {
	r.Left = append(r.Left, rel+" ("+why+")")
	r.Notes = append(r.Notes, fmt.Sprintf("Left %s alone: %s; jk no longer writes it", rel, why))
}

// fail notes a file jk could not do what was asked of (take its part out of, write), and keeps the
// error: the setup is not whole.
func (r *Result) fail(rel string, err error) {
	note := fmt.Sprintf("Left %s alone: %v", rel, err)
	r.Notes = append(r.Notes, note)
	r.failed = append(r.failed, note)
	r.errs = append(r.errs, fmt.Errorf("%s: %w", rel, err))
}

// unwireShared takes jk's entries out of a shared file this jk's wiring no longer writes and that
// holds jk's entry (sharedHolds), by its kind: JSON (every entry jk's wiring writes into one: its
// server under any of the tables an agent keeps servers in, its permission rules, its hooks,
// AGENTS.md in a context's file names), TOML (its [mcp_servers.jk] table). Each edit is read back as
// any edit of a shared file is.
func unwireShared(w writer, root, rel string) (Change, error) {
	switch strings.ToLower(path.Ext(rel)) {
	case ".json", ".jsonc":
		return mergeJSON(w, root, rel, jkOut, jkOut)
	case ".toml":
		return mergeTOMLServer(w, root, rel, true)
	}
	return "", errors.New("jk does not know how to take its entry out of it; edit it by hand")
}

// serverTables are the tables an agent's JSON configuration keeps MCP servers in.
var serverTables = []string{"mcpServers", "servers", "context_servers", "mcp"}

// jkOut takes every entry jk's wiring writes into a JSON file out of o, wherever it is, and
// touches nothing else: a container is dropped only when taking jk's entry out left it empty. It
// is its own strip for the read-back (verifyJSON): applied again it finds nothing.
func jkOut(o *object) error {
	for _, t := range serverTables {
		if tv, ok := o.vals[t].(*object); ok && tv.del(Server) && tv.empty() {
			o.del(t)
		}
	}
	if perms, ok := o.vals["permissions"].(*object); ok {
		changed := false
		for _, k := range []string{"allow", "ask"} {
			if l, ok := perms.vals[k].([]any); ok && slices.ContainsFunc(l, claudeRule) {
				setOrDrop(perms, k, slices.DeleteFunc(slices.Clone(l), claudeRule))
				changed = true
			}
		}
		if changed && perms.empty() {
			o.del("permissions")
		}
	}
	if l, ok := o.vals["enabledMcpjsonServers"].([]any); ok && slices.Contains(l, any(Server)) {
		setOrDrop(o, "enabledMcpjsonServers", slices.DeleteFunc(slices.Clone(l), func(v any) bool { return v == Server }))
	}
	if hooks, ok := o.vals["hooks"].(*object); ok {
		if pre, ok := hooks.vals["PreToolUse"].([]any); ok && slices.ContainsFunc(pre, holdsJKHook) {
			if err := dropHooks(o); err != nil {
				return err
			}
		}
		if hooks, ok := o.vals["hooks"].(*object); ok {
			if pre, ok := hooks.vals["preToolUse"].([]any); ok && slices.ContainsFunc(pre, func(e any) bool { eo, ok := e.(*object); return ok && copilotJK(eo) }) {
				if err := copilotUnwire(o); err != nil {
					return err
				}
			}
		}
	}
	if ctx, ok := o.vals["context"].(*object); ok {
		if names, ok := ctx.vals["fileName"].([]any); ok && slices.Contains(names, any(GuideFile)) {
			names = slices.DeleteFunc(slices.Clone(names), func(v any) bool { return v == GuideFile })
			switch {
			case len(names) == 0:
				ctx.del("fileName")
			case len(names) == 1:
				ctx.set("fileName", names[0])
			default:
				ctx.set("fileName", names)
			}
			if ctx.empty() {
				o.del("context")
			}
		}
	}
	return nil
}

// holdsJKHook reports whether a PreToolUse entry runs jk's hook.
func holdsJKHook(e any) bool {
	eo, ok := e.(*object)
	if !ok {
		return false
	}
	hs, _ := eo.vals["hooks"].([]any)
	return slices.ContainsFunc(hs, func(h any) bool {
		ho, ok := h.(*object)
		if !ok {
			return false
		}
		cmd, _ := ho.vals["command"].(string)
		return isJKHook(cmd)
	})
}

// retire is the removal of a file wholly jk's that the list names and this jk no longer writes
// (sum, its digest): into the plan, or done now. Right before it, the file is checked again: still
// a file of its own inside the project, with the bytes jk wrote. The empty directories on its path
// go with it, none above the project.
func (w writer) retire(root, rel, sum string) error {
	file := filepath.Join(root, filepath.FromSlash(rel))
	if w.plan != nil {
		w.plan.entries = append(w.plan.entries, planned{file: file, drop: true, sum: sum})
		return nil
	}
	return retireNow(root, rel, sum, w.guard)
}

// retireNow removes root/rel, a file wholly jk's whose digest is sum, once guard (when set) lets it
// and the file is still as the list says; a file gone meanwhile is nothing to do.
func retireNow(root, rel, sum string, guard func(string) error) error {
	file := filepath.Join(root, filepath.FromSlash(rel))
	if f := landing; f != nil {
		f(file)
	}
	if guard != nil {
		if err := guard(file); err != nil {
			return err
		}
	}
	fi, err := os.Lstat(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if fi.Mode()&fs.ModeSymlink != 0 || !fi.Mode().IsRegular() || outside(root, rel) {
		return errors.New("it is no file of jk's any more")
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if sumOf(b) != sum {
		return errors.New("it was edited meanwhile")
	}
	if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	pruneUp(root, rel)
	return nil
}

// pruneUp removes the directories on rel's path that are left empty, deepest first, stopping at the
// first that is not (or is a link, or leads out of the project): never the root, nor above it.
func pruneUp(root, rel string) {
	for d := path.Dir(rel); d != "." && d != "/" && d != ""; d = path.Dir(d) {
		full := filepath.Join(root, filepath.FromSlash(d))
		fi, err := os.Lstat(full)
		if err != nil || !fi.IsDir() || outside(root, d) || os.Remove(full) != nil {
			return
		}
	}
}

// dropImportIn takes the import of AGENTS.md out of the Markdown file rel (CLAUDE.md's,
// dropImport).
func dropImportIn(w writer, root, rel string) (Change, error) {
	p := filepath.Join(root, filepath.FromSlash(rel))
	if sameFile(root, rel, GuideFile) {
		return Unchanged, nil
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	text := string(data)
	nl := eol(text)
	lines := strings.Split(text, nl)
	kept := slices.DeleteFunc(slices.Clone(lines), func(l string) bool { return strings.TrimSpace(l) == importLine })
	if len(kept) == len(lines) {
		return Unchanged, nil
	}
	out := strings.Join(kept, nl)
	if strings.TrimSpace(out) == "" {
		return dropFile(w, p, "")
	}
	for strings.HasSuffix(out, nl+nl) {
		out = strings.TrimSuffix(out, nl)
	}
	return Removed, w.write(p, out)
}

// RetiredNames is how a notice names what retire took out: a file deleted by its path, an entry by
// "jk's entry in <path>".
func RetiredNames(retired []FileChange) []string {
	out := make([]string, 0, len(retired))
	for _, c := range retired {
		if c.Change == Deleted {
			out = append(out, c.File)
		} else {
			out = append(out, "jk's entry in "+c.File)
		}
	}
	return out
}

// RetiredFact is what a job says, as a fact for agents, of what its regeneration took out of the
// files the list named that this jk no longer writes, and of those it left: every one named.
func RetiredFact(retired []FileChange, left []string) string {
	var parts []string
	if len(retired) > 0 {
		parts = append(parts, "removed "+strings.Join(RetiredNames(retired), ", "))
	}
	if len(left) > 0 {
		parts = append(parts, "left "+strings.Join(left, ", ")+", no longer jk's")
	}
	if len(parts) == 0 {
		return ""
	}
	return GuideFile + "'s marker named files this jk's wiring no longer writes: " + strings.Join(parts, "; ")
}
