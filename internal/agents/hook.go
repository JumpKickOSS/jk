package agents

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/callform"
)

// HookOptions is what jk agent-hook was installed with, and what it may read.
type HookOptions struct {
	// Deny is the programs to turn back to jk (another build tool's).
	Deny []string
	// Host is the agent whose hook input and reply format the call uses: "" for Claude Code's
	// (which Codex shares), or Copilot.
	Host string
	// State is the directory that keeps, per agent session, the names the hook has nudged ("":
	// none kept, every search is nudged).
	State string
	// Declared is which of names the workspace holding dir declares, ok false when that is not
	// known (nil: never known). A name not declared there is a library's: not nudged.
	Declared func(dir string, names []string) (declared map[string]bool, ok bool)
}

// searchers are the programs whose pattern the hook reads.
var searchers = []string{"grep", "egrep", "fgrep", "rg", "ag", "ack"}

var (
	assignment = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`) })
	symbolLike = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*(\.[A-Za-z_$][A-Za-z0-9_$]*)*$`)
	})
	codeShaped = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`[a-z0-9][A-Z]|^[A-Z][a-z]|\.`) })
	extension  = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[^A-Z]+\.[a-z0-9]{1,4}$`) })
	// writes is a script's call that writes a file: write(…), writeFile(…), write_text(…), or a
	// file opened to write or append.
	writes = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?i)\bwrite\w*\s*\(|\bopen\([^)]*['"](w|a|wb|ab|w\+|a\+|r\+)['"]`)
	})
)

// call is one tool call, in the neutral form every host's input is read into.
type call struct {
	shell      bool // a shell command
	command    string
	pattern    string // a search tool's pattern
	ignoreCase bool   // the search tool ignores case
	session    string // the agent session it belongs to ("" when the input names none)
	dir        string // the directory it runs in ("" when the input names none)
}

// Decide is a pre-tool hook's reply to one tool call (the host's pre-tool JSON on stdin): a
// denial for a shell command that runs a program o.Deny names, a nudge toward the code graph for
// a search whose pattern is a symbol, or "" to let the call through unremarked. Input that is
// not a tool call is let through, and so is every read and edit. The reply is in the host's
// format; a host whose pre-tool reply has no place for context (Copilot CLI) gets denials only.
//
// What is a symbol search, one rule set for every agent:
//   - The search is a grep-like program's (or the search tool's) first positive pattern: in a
//     pipeline, the first search stage's; a later stage is a filter, and an inverted one (-v) or
//     an option's value (--include, --exclude, -g '!…') is never the search.
//   - Its pattern is one name or an alternation of names (A|B, A\|B, -e A -e B), each a plain
//     identifier or a dotted one, with \b, a call's paren and a leading dot taken off; anything
//     else is a text search. Names that differ only in case, or a search that ignores case, are a
//     word's spellings, not a symbol's.
//   - A name is code-shaped (camel case, Pascal case or dotted) and not a file name (a dotted
//     name with no capital whose last part is a 1-4 character lowercase extension).
//   - A command that edits (a redirection into a file, sed -i or any in-place or --write flag, a
//     script that writes a file, a program that moves or writes files, a git command that changes
//     the tree) or builds or tests (make, or a program's build, test, vet, check, compile,
//     install, run or lint) is not a search: the agent has decided what to do.
//   - A name is nudged once per agent session (o.State), and only when the workspace declares it
//     (each part of a dotted name) where that is known (o.Declared): a library's name is not the
//     project's to list.
func Decide(input []byte, o HookOptions) string {
	c, ok := readCall(input, o.Host)
	if !ok {
		return ""
	}
	var names []string
	if c.shell {
		p := parseShell(c.command)
		if prog := denied(p, o.Deny); prog != "" {
			return deny(prog, o.Host)
		}
		names = shellSymbols(p)
	} else if !c.ignoreCase {
		names = symbols(c.pattern, false)
	}
	if len(names) == 0 || o.Host == Copilot {
		return ""
	}
	file := sessionFile(o.State, c.session)
	if seen := nudged(file); len(seen) > 0 {
		names = slices.DeleteFunc(names, func(n string) bool { return seen[n] })
	}
	if len(names) > 0 && o.Declared != nil && c.dir != "" {
		var parts []string
		for _, n := range names {
			parts = append(parts, strings.Split(n, ".")...)
		}
		if declared, ok := o.Declared(c.dir, parts); ok {
			// gin.New is a library's even where the workspace declares a New of its own.
			names = slices.DeleteFunc(names, func(n string) bool {
				return slices.ContainsFunc(strings.Split(n, "."), func(p string) bool { return !declared[p] })
			})
		}
	}
	if len(names) == 0 {
		return ""
	}
	if len(names) > maxNudged {
		names = names[:maxNudged]
	}
	remember(file, names)
	return reply(map[string]string{"additionalContext": nudge(names)})
}

// maxNudged is the most names one nudge names a call for.
const maxNudged = 4

// readCall reads a host's pre-tool input.
func readCall(input []byte, host string) (call, bool) {
	if host == Copilot {
		return copilotCall(input)
	}
	var in struct {
		Tool    string `json:"tool_name"`
		Session string `json:"session_id"`
		Dir     string `json:"cwd"`
		Input   struct {
			Command    string `json:"command"`
			Pattern    string `json:"pattern"`
			IgnoreCase bool   `json:"-i"`
		} `json:"tool_input"`
	}
	if json.Unmarshal(input, &in) != nil {
		return call{}, false
	}
	c := call{session: in.Session, dir: in.Dir}
	switch in.Tool {
	case "Bash":
		c.shell, c.command = true, in.Input.Command
	case "Grep":
		c.pattern, c.ignoreCase = in.Input.Pattern, in.Input.IgnoreCase
	default:
		return call{}, false
	}
	return c, true
}

// copilotCall reads Copilot CLI's preToolUse input: toolName and toolArgs (an object, or that
// object as a JSON string), or the snake_case form it also sends.
func copilotCall(input []byte) (call, bool) {
	var in struct {
		Tool      string          `json:"toolName"`
		ToolSnake string          `json:"tool_name"`
		Args      json.RawMessage `json:"toolArgs"`
		ArgsSnake json.RawMessage `json:"tool_input"`
	}
	if json.Unmarshal(input, &in) != nil {
		return call{}, false
	}
	tool, raw := in.Tool, in.Args
	if tool == "" {
		tool = in.ToolSnake
	}
	if len(raw) == 0 {
		raw = in.ArgsSnake
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		raw = []byte(s)
	}
	var args struct {
		Command string `json:"command"`
		Pattern string `json:"pattern"`
	}
	_ = json.Unmarshal(raw, &args)
	switch strings.ToLower(tool) {
	case "bash", "powershell":
		return call{shell: true, command: args.Command}, true
	case "grep", "rg":
		return call{pattern: args.Pattern}, true
	}
	return call{}, false
}

// denied is the first program of the command that deny names ("" when none).
func denied(p []pipeline, deny []string) string {
	for _, pl := range p {
		for _, st := range pl {
			if prog, _ := st.program(); slices.Contains(deny, prog) {
				return prog
			}
		}
	}
	return ""
}

// shellSymbols is the names a command searches for: each pipeline's search, none when the
// command edits, builds or tests.
func shellSymbols(p []pipeline) []string {
	p = withScripts(p)
	var out []string
	for _, pl := range p {
		for _, st := range pl {
			if acts(st) {
				return nil
			}
		}
	}
	for _, pl := range p {
		for _, st := range pl {
			s, ok := search(st)
			if !ok {
				continue
			}
			if !s.invert {
				for _, n := range s.symbols() {
					if !slices.Contains(out, n) {
						out = append(out, n)
					}
				}
				break // a later stage filters what this one found
			}
		}
	}
	return out
}

// withScripts is p with the commands of the shell scripts it runs (a shell's here-document or
// -c) after it.
func withScripts(p []pipeline) []pipeline {
	for i := 0; i < len(p) && i < 64; i++ {
		for _, st := range p[i] {
			prog, args := st.program()
			if prog != "sh" && prog != "bash" && prog != "zsh" && prog != "dash" {
				continue
			}
			for _, b := range st.bodies {
				p = append(p, parseShell(b)...)
			}
			if j := slices.Index(args, "-c"); j >= 0 && j+1 < len(args) {
				p = append(p, parseShell(args[j+1])...)
			}
		}
	}
	return p
}

// builds are the subcommands that build or test, whatever the program.
var builds = []string{"build", "test", "vet", "check", "compile", "install", "run", "lint"}

// fileWriters are the programs whose act is to write, move or remove files.
var fileWriters = []string{"tee", "mv", "cp", "rm", "touch", "patch", "truncate", "mkdir", "rmdir", "ln"}

// readers are the programs whose first argument is a file, never a subcommand (cat test).
var readers = []string{"cat", "ls", "cd", "head", "tail", "less", "more", "wc", "file", "stat", "echo", "printf", "sed", "awk", "tree", "du"}

// treeChanges are the git subcommands that change the working tree.
var treeChanges = []string{"apply", "checkout", "restore", "mv", "rm", "commit", "stash", "reset", "merge", "rebase", "cherry-pick", "am", "revert"}

// acts reports whether st edits files, builds or tests.
func acts(st *stage) bool {
	for _, w := range st.writes {
		if !strings.HasPrefix(w, "/dev/") {
			return true
		}
	}
	prog, args := st.program()
	switch {
	case prog == "" || slices.Contains(searchers, prog):
		return false
	case prog == "make" || slices.Contains(fileWriters, prog):
		return true
	case prog == "git":
		sub, _ := gitSubcommand(args)
		return slices.Contains(treeChanges, sub)
	case prog == "find":
		// find's options are single-dash words (-iname, -print): only -delete and what -exec runs.
		for i, a := range args {
			if a == "-delete" || (a == "-exec" || a == "-execdir") && acts(&stage{words: args[i+1:]}) {
				return true
			}
		}
		return false
	case len(args) > 0 && slices.Contains(builds, args[0]) && !slices.Contains(readers, prog):
		return true
	}
	for _, b := range st.bodies {
		if writes().MatchString(b) {
			return true
		}
	}
	for i, a := range args {
		switch {
		case a == "-w" || a == "--write" || a == "--fix" || strings.HasPrefix(a, "--in-place") || strings.HasPrefix(a, "-i"):
			return true
		case len(a) > 2 && len(a) <= 4 && a[0] == '-' && strings.Trim(a[1:], "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ") == "" && strings.Contains(a, "i"):
			return true // a cluster with -i: sed -Ei, perl -pi
		case (a == "-c" || a == "-e") && i+1 < len(args) && writes().MatchString(args[i+1]):
			return true
		}
	}
	return false
}

// gitSubcommand is git's subcommand among args and the arguments after it.
func gitSubcommand(args []string) (string, []string) {
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "-C" || a == "-c" || a == "--git-dir" || a == "--work-tree":
			i++
		case strings.HasPrefix(a, "-"):
		default:
			return a, args[i+1:]
		}
	}
	return "", nil
}

// searchCall is what one search stage looks for.
type searchCall struct {
	patterns   []string
	invert     bool
	ignoreCase bool
	fixed      bool
}

// valued are the options that take a value, by program: the short ones' letters and the long
// ones (whose value may follow as the next word).
var valued = map[string]string{"grep": "efmABCdD", "rg": "efgmABCEjMrtT", "ag": "GgmABCp", "ack": "ABCmg"}

var valuedLong = []string{"--regexp", "--file", "--max-count", "--after-context", "--before-context", "--context", "--include",
	"--exclude", "--exclude-dir", "--exclude-from", "--label", "--binary-files", "--devices", "--directories", "--glob", "--iglob",
	"--encoding", "--threads", "--max-columns", "--replace", "--type", "--type-not", "--max-depth", "--max-filesize", "--sort",
	"--sortr", "--type-add", "--pre", "--pre-glob", "--ignore-file", "--ignore", "--ignore-dir", "--depth", "--file-search-regex"}

// search reads st as a search: its patterns and how it matches them (false: st is no search).
func search(st *stage) (searchCall, bool) {
	prog, args := st.program()
	switch {
	case prog == "git":
		sub, rest := gitSubcommand(args)
		if sub != "grep" {
			return searchCall{}, false
		}
		prog, args = "grep", rest
	case prog == "egrep" || prog == "fgrep":
	case !slices.Contains(searchers, prog):
		return searchCall{}, false
	}
	s := searchCall{fixed: prog == "fgrep"}
	short := valued[prog]
	if short == "" {
		short = valued["grep"]
	}
	var positional []string
	explicit := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			positional = append(positional, args[i+1:]...)
			i = len(args)
		case strings.HasPrefix(a, "--"):
			name, value, inline := strings.Cut(a, "=")
			switch name {
			case "--invert-match":
				s.invert = true
			case "--ignore-case":
				s.ignoreCase = true
			case "--fixed-strings", "--literal":
				s.fixed = true
			}
			if slices.Contains(valuedLong, name) && !inline && i+1 < len(args) {
				i++
				value = args[i]
			}
			if name == "--regexp" {
				s.patterns, explicit = append(s.patterns, value), true
			} else if name == "--file" {
				explicit = true
			}
		case len(a) > 1 && a[0] == '-':
			for j := 1; j < len(a); j++ {
				f := a[j]
				if strings.IndexByte(short, f) >= 0 {
					value := a[j+1:]
					if value == "" && i+1 < len(args) {
						i++
						value = args[i]
					}
					switch f {
					case 'e':
						s.patterns, explicit = append(s.patterns, value), true
					case 'f':
						explicit = true
					}
					break
				}
				switch f {
				case 'v':
					s.invert = true
				case 'i', 'y':
					s.ignoreCase = true
				case 'F', 'Q':
					s.fixed = true
				}
			}
		default:
			positional = append(positional, a)
		}
	}
	if !explicit && len(positional) > 0 {
		s.patterns = positional[:1]
	}
	return s, len(s.patterns) > 0
}

// symbols is the names the search's patterns are, all or none.
func (s searchCall) symbols() []string {
	if s.ignoreCase {
		return nil
	}
	var out []string
	for _, p := range s.patterns {
		names := symbols(p, s.fixed)
		if names == nil {
			return nil
		}
		out = append(out, names...)
	}
	return out
}

// symbols is the code symbols a search pattern names: nil when it is text, or a name's
// spellings; the code-shaped names of an alternation of plain names otherwise.
func symbols(pattern string, fixed bool) []string {
	p := pattern
	if strings.HasPrefix(p, "(?") {
		return nil // inline flags: (?i) and its kin
	}
	for _, b := range []string{`\b`, `\<`, `\>`} {
		p = strings.ReplaceAll(p, b, "")
	}
	alts := []string{p}
	if !fixed {
		alts = alternatives(p)
	}
	var out []string
	spelled := map[string]string{}
	for _, a := range alts {
		a = strings.ReplaceAll(trimDecoration(a), `\.`, ".")
		if !symbolLike().MatchString(a) {
			return nil
		}
		if prev, ok := spelled[strings.ToLower(a)]; ok {
			if prev != a {
				return nil // Enabled|enabled: a word in its spellings
			}
			continue
		}
		spelled[strings.ToLower(a)] = a
		if codeShaped().MatchString(a) && !extension().MatchString(a) {
			out = append(out, a)
		}
	}
	return out
}

// alternatives splits a pattern at its top-level | and \| (ERE's and BRE's alternation).
func alternatives(p string) []string {
	var out []string
	var cur strings.Builder
	for i := 0; i < len(p); i++ {
		switch {
		case p[i] == '\\' && i+1 < len(p) && p[i+1] == '|':
			out = append(out, cur.String())
			cur.Reset()
			i++
		case p[i] == '\\' && i+1 < len(p):
			cur.WriteString(p[i : i+2])
			i++
		case p[i] == '|':
			out = append(out, cur.String())
			cur.Reset()
		default:
			cur.WriteByte(p[i])
		}
	}
	return append(out, cur.String())
}

// trimDecoration takes off what a pattern puts around a name: anchors, a group's parens, a
// leading member dot and a call's paren.
func trimDecoration(a string) string {
	a = strings.TrimSpace(a)
	for {
		b := a
		for _, pre := range []string{"^", `\(`, "(", `\.`, "."} {
			a = strings.TrimPrefix(a, pre)
		}
		for _, suf := range []string{"$", `\(`, "(", `\)`, ")", `\.`, "."} {
			a = strings.TrimSuffix(a, suf)
		}
		if a == b {
			return a
		}
	}
}

// nudge is the hook's note for names: the call to copy for each, in one line.
func nudge(names []string) string {
	calls := make([]string, len(names))
	for i, n := range names {
		calls[i] = callform.MCP.Usages(n)
	}
	if len(calls) == 1 {
		return "jk: " + calls[0] + " lists every use the compiler binds, in one call."
	}
	return "jk: " + strings.Join(calls, ", ") + " list every use the compiler binds, one call a name."
}

// sessionKeep is how long a session's record of nudged names is kept after its last nudge.
const sessionKeep = 7 * 24 * time.Hour

// sessionFile is the file keeping the names nudged in session ("" when there is no place or no
// session).
func sessionFile(dir, session string) string {
	if dir == "" || session == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(session))
	return filepath.Join(dir, hex.EncodeToString(sum[:8]))
}

// nudged is the names file records.
func nudged(file string) map[string]bool {
	if file == "" {
		return nil
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	for _, n := range strings.Split(string(b), "\n") {
		if n != "" {
			seen[n] = true
		}
	}
	return seen
}

// remember adds names to file; a session's first record also removes the records of sessions
// idle for sessionKeep. Failing to keep them costs a repeated nudge, never the call.
func remember(file string, names []string) {
	if file == "" {
		return
	}
	_, err := os.Stat(file)
	first := errors.Is(err, os.ErrNotExist)
	dir := filepath.Dir(file)
	if first {
		if os.MkdirAll(dir, 0o700) != nil {
			return
		}
	}
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	_, _ = f.WriteString(strings.Join(names, "\n") + "\n")
	_ = f.Close()
	if !first {
		return
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() && time.Since(info.ModTime()) > sessionKeep {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

func deny(prog, host string) string {
	reason := "This project builds with jk, not `" + prog + "`. Call MCP `build` (`build(kind=build)` builds), else `jk test -a`; " +
		"`deps` or `jk add <package>` / `jk remove <package>` edit dependencies. `skill` has the rest."
	if host == Copilot {
		var b bytes.Buffer
		writeValue(&b, obj("permissionDecision", "deny", "permissionDecisionReason", reason))
		return b.String()
	}
	return reply(map[string]string{"permissionDecision": "deny", "permissionDecisionReason": reason})
}

// reply is the hook's one-line answer in Claude Code's (and Codex's) format, hookEventName first.
func reply(fields map[string]string) string {
	o := obj("hookEventName", "PreToolUse")
	for _, k := range []string{"permissionDecision", "permissionDecisionReason", "additionalContext"} {
		if v, ok := fields[k]; ok {
			o.set(k, v)
		}
	}
	var b bytes.Buffer
	writeValue(&b, obj("hookSpecificOutput", o))
	return b.String()
}
