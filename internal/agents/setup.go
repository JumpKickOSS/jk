package agents

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/release"
)

// The agents jk wires, by the name a client detects them under.
const (
	Claude   = "claude"
	Cursor   = "cursor"
	VSCode   = "vscode"
	Gemini   = "gemini"
	OpenCode = "opencode"
	Agy      = "agy"
	Codex    = "codex"
)

// Hosts is every agent jk wires, in the order a report lists them.
var Hosts = []string{Claude, Cursor, VSCode, Gemini, OpenCode, Agy, Codex, Copilot, Windsurf, Zed, Cline, Kilo, Continue, Kiro}

// HostCommands are the CLIs whose presence on PATH says an agent is on this machine (VS Code is
// wired only where the project has .vscode/). Claude Code is also present inside its own shell
// (CLAUDECODE set); the hosts without a CLI (Cline, Kilo Code, Continue) and the others too are
// present when their directory is under the home ([PresentAt]).
var HostCommands = map[string]string{Claude: "claude", Cursor: "cursor-agent", Gemini: "gemini", OpenCode: "opencode", Agy: "agy", Codex: "codex",
	Copilot: "copilot", Windsurf: "windsurf", Zed: "zed", Kiro: "kiro"}

// Mode is which agents a setup wires.
type Mode string

// Modes.
const (
	Detect Mode = "detect" // the agents on this machine, and those the project already has files for
	All    Mode = "all"    // every agent
	None   Mode = "none"   // AGENTS.md only
)

// Files jk writes or merges.
const (
	mcpJSON        = ".mcp.json"
	claudeMD       = "CLAUDE.md"
	claudeSettings = ".claude/settings.json"
	cursorMCP      = ".cursor/mcp.json"
	cursorRulesF   = ".cursor/rules/jk.mdc"
	vscodeMCP      = ".vscode/mcp.json"
	geminiSettings = ".gemini/settings.json"
	opencodeJSON   = "opencode.json"
	opencodeJSONC  = "opencode.jsonc"
	agyRulesF      = ".agents/rules/jk.md"
	geminiMD       = "GEMINI.md"
)

// Server is the MCP server's name in every agent's configuration.
const Server = "jk"

// Notes a setup adds.
const (
	TrustNote = "Agents ignore AGENTS.md and .mcp.json until you trust this folder"
	// AllowNote is what a host's settings let an agent run unasked; which verbs always ask is in
	// .claude/settings.json and docs/user/agents.md.
	AllowNote = "Claude Code may run jk's read, build, test and code verbs unasked"
)

// AllowedVerbs are the jk verbs a host may run unasked: reading reports, building, checking,
// testing and asking the code graph. What they change stays in the workspace, its build outputs
// and jk's caches.
var AllowedVerbs = []string{
	"build", "test", "check", "compile", "vet", "lint", "format", "verify", "lock",
	"package", "dist", "docs", "assemble", "native", "guard", "audit", "deny",
	"results", "details", "history", "flaky", "slowest", "stats", "explain", "jobs", "selective", "tasks",
	"code", "deps", "why", "outdated", "status", "ping", "doctor", "version", "skill",
}

// AskVerbs are the jk verbs a host asks about even where a broader rule of the user's allows jk:
// their effects reach beyond this machine's build outputs (publish, release, install, uninstall,
// image), or they hand out authority (self updates jk, repo and auth log in, decide answers the
// decisions an agent's own calls wait on, trust admits code to run, daemon installs a service,
// tool runs code by coordinate, agents rewrites these rules).
var AskVerbs = []string{"publish", "release", "install", "uninstall", "image", "self", "repo", "auth", "decide", "trust", "daemon", "tool", "agents"}

// bashRules is each verb's two Claude Code rules: the bare verb and the verb with arguments.
func bashRules(verbs []string) []any {
	out := make([]any, 0, 2*len(verbs))
	for _, v := range verbs {
		out = append(out, "Bash(jk "+v+")", "Bash(jk "+v+" *)")
	}
	return out
}

// claudeRule reports whether v is a permission rule jk writes.
func claudeRule(v any) bool {
	return v == "mcp__jk" || slices.Contains(bashRules(AllowedVerbs), v) || slices.Contains(bashRules(AskVerbs), v)
}

// Options is one setup.
type Options struct {
	Mode Mode
	// Present is the agents found on this machine (the client's PATH and environment).
	Present []string
	Caps    Caps
	Packs   []Pack
}

// FileChange is one file a setup touched.
type FileChange struct {
	File   string `json:"file"` // relative to the root, slash-separated
	Change Change `json:"change"`
}

// Result is what a setup or a removal did.
type Result struct {
	Changes []FileChange `json:"changes,omitempty"`
	// Wired is the agents wired (or, removing, unwired).
	Wired []string `json:"wired,omitempty"`
	Notes []string `json:"notes,omitempty"`
	// Dirs is the directories a setup created (relative to the root, slash-separated), which a
	// removal takes out again when they are empty.
	Dirs []string `json:"dirs,omitempty"`

	root string // where step looks for the directories a write creates
	w    writer // how its files are written: Regenerate's guard every write with the marker
	// left, when set, is a write the guard left (leftError): no step runs after it.
	left *leftError
	// Facts are what a job's regeneration left on purpose and says at info level (a file that is
	// a symlink out of the project, a wiring a newer jk wrote meanwhile).
	Facts []string `json:"-"`
	errs  []error  // the files left alone, each error naming its file (Regenerate fails on them)
	// only, when set, is the files a step may write (Regenerate: those holding jk's entry); a
	// step for any other is skipped.
	only map[string]bool
}

func (r *Result) add(file string, c Change) {
	if c != Unchanged && c != "" {
		r.Changes = append(r.Changes, FileChange{File: file, Change: c})
	}
}

// step runs one file's change; a file jk cannot read as it expects is left alone with a note.
func (r *Result) step(file string, f func() (Change, error)) {
	if r.only != nil && !r.only[file] || r.left != nil {
		return
	}
	var missing []string
	if r.root != "" {
		missing = missingDirs(r.root, file)
	}
	c, err := f()
	if left := (*leftError)(nil); errors.As(err, &left) {
		r.left = left
		return
	}
	for _, d := range missing {
		if exists(r.root, d) {
			r.Dirs = appendOnce(r.Dirs, d)
		}
	}
	if err != nil {
		r.Notes = append(r.Notes, fmt.Sprintf("Left %s alone: %v", file, err))
		r.errs = append(r.errs, fmt.Errorf("%s: %w", file, err))
		return
	}
	r.add(file, c)
}

func exists(root, rel string) bool {
	_, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
	return err == nil
}

// Wanted is the agents a setup in mode wires at root.
func Wanted(root string, mode Mode, present []string) []string {
	if mode == None {
		return nil
	}
	has := func(h string) bool { return mode == All || slices.Contains(present, h) }
	var out []string
	for _, h := range Hosts {
		var marked bool
		switch h {
		case Claude:
			marked = exists(root, ".claude") || exists(root, claudeMD)
		case Cursor:
			marked = exists(root, ".cursor")
		case VSCode:
			marked = exists(root, ".vscode") || mode == All
		case Gemini:
			marked = exists(root, ".gemini") || exists(root, "GEMINI.md")
		case OpenCode:
			marked = exists(root, opencodeJSON) || exists(root, opencodeJSONC) || exists(root, ".opencode")
		case Agy:
			marked = exists(root, ".agents/rules")
		default:
			marked = hostMarked(root, h)
		}
		if (h != VSCode && has(h)) || marked {
			out = append(out, h)
		}
	}
	return out
}

// Install writes jk's section of AGENTS.md, then each wanted agent's MCP registration, hook and
// rules. A second run with nothing new changes no file.
// It never writes over a wiring a newer jk wrote, read again before each write (installGuard).
func Install(root string, o Options) (Result, error) {
	r, err := install(root, writer{guard: installGuard(root)}, o, Wanted(root, o.Mode, o.Present), nil)
	if err == nil && r.left != nil {
		err = r.left
	}
	return r, err
}

// Regenerate writes root's wiring again in this jk's form, touching only what is jk's already
// (docs/design/project-form.md): jk's section of AGENTS.md, and each file of an agent the project
// is wired for (WiredHosts) that holds jk's entry. A file that is not there, or holds nothing of
// jk's, is not written: a deleted file stays deleted, and an agent the project has a directory or
// a file for but no entry of jk's in is not wired. jk agents is the one way a file appears. A file
// it would rewrite that cannot be written is an error naming it, and nothing is written.
//
// It is the job's write, which nobody asked for: only a well-formed marker of an older form is
// regenerated; markers that are not one pair, or a form jk does not read, are left with a fact
// (Result.Facts), as is a file that is a symlink to one outside root (git would show nothing to
// commit). Each write lands only while the marker read again says so (regenGuard): what a newer jk
// wrote meanwhile is left, with a fact, and what another job of this form wrote is nothing to do.
func Regenerate(root string, caps Caps, packs []Pack) (Result, error) {
	m := ReadMarker(root)
	switch {
	case !m.Wired:
		return Result{}, nil // no section of jk's: nothing here is jk's to rewrite
	case m.Fault != "":
		return Result{Facts: []string{m.Fault}}, nil
	case m.Form > release.Form:
		return Result{Facts: []string{NewerFact(m.Form)}}, nil
	case !m.Older():
		return Result{}, nil
	}
	if outside(root, GuideFile) {
		return Result{Facts: []string{outsideFact(GuideFile)}}, nil
	}
	hosts := WiredHosts(root)
	var facts []string
	only := map[string]bool{}
	files := []string{GuideFile}
	for _, h := range hosts {
		for _, f := range hostFiles[h] {
			if !holdsJK(root, f) {
				continue
			}
			if outside(root, f) {
				facts = append(facts, outsideFact(f))
				continue
			}
			only[f] = true
			files = append(files, f)
		}
	}
	// Every file there is to rewrite must take a write, or none is written: a read-only checkout,
	// or one read-only file in it.
	for _, f := range files {
		fh, err := os.OpenFile(filepath.Join(root, filepath.FromSlash(f)), os.O_WRONLY, 0)
		if err == nil {
			fh.Close()
		} else if !errors.Is(err, fs.ErrNotExist) {
			var pe *fs.PathError
			if errors.As(err, &pe) {
				err = pe.Err // the file is named: not its whole path again
			}
			return Result{}, fmt.Errorf("%s cannot be written (%w)", f, err)
		}
	}
	r, err := install(root, writer{guard: regenGuard(root)}, Options{Caps: caps, Packs: packs}, hosts, only)
	var left *leftError
	if errors.As(err, &left) || r.left != nil {
		if left == nil {
			left = r.left
		}
		// Left whole: the files a newer jk is writing are its own, and none is this job's to name.
		out := Result{Facts: facts}
		if left.fact != "" {
			out.Facts = append(out.Facts, left.fact)
		}
		return out, nil
	}
	if err != nil {
		return r, err
	}
	r.Facts = facts
	return r, errors.Join(r.errs...)
}

// outside reports whether root/rel is a symlink to a file outside root: a job does not write
// through it (git would show nothing to commit); jk agents, asked, does.
func outside(root, rel string) bool {
	path := filepath.Join(root, filepath.FromSlash(rel))
	if !isSymlink(path) {
		return false
	}
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return true
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return true
	}
	r, err := filepath.Rel(realRoot, target)
	return err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) || filepath.IsAbs(r)
}

// outsideFact is the fact of a file left because it links out of the project.
func outsideFact(rel string) string {
	return rel + " is a symlink to a file outside the project, and jk leaves it as it is (jk agents writes through it)"
}

// hostFiles is, per agent, the project files jk writes for it (Install).
var hostFiles = map[string][]string{
	Claude: {claudeMD, mcpJSON, claudeSettings}, Cursor: {cursorMCP, cursorRulesF}, VSCode: {vscodeMCP},
	Gemini: {geminiSettings}, OpenCode: {opencodeJSON, opencodeJSONC}, Agy: {agyRulesF},
	Codex: {codexConfig, codexHooks}, Copilot: {copilotHooks}, Windsurf: {windsurfRulesF}, Zed: {zedSettings},
	Cline: {clineRulesF}, Kilo: {kiloMCP, kiloRulesF}, Continue: {continueMCP, continueRulesF}, Kiro: {kiroMCP, kiroSteeringF},
}

// WiredHosts is the agents root is wired for: those with a project file holding jk's own entry
// (holdsJK), in Hosts' order.
func WiredHosts(root string) []string {
	var out []string
	for _, h := range Hosts {
		if slices.ContainsFunc(hostFiles[h], func(f string) bool { return holdsJK(root, f) }) {
			out = append(out, h)
		}
	}
	return out
}

// jkServerKey is jk's MCP server's key in a JSON file.
var jkServerKey = regexp.MustCompile(`"` + Server + `"\s*:`)

// holdsJK reports whether the project file rel holds jk's own entry: a file named for jk (a rule
// file, a hook file, a server file jk owns), CLAUDE.md's import of AGENTS.md, a TOML table of jk's
// server, a JSON key of jk's server, or jk's hook command.
func holdsJK(root, rel string) bool {
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return false
	}
	switch base := path.Base(rel); {
	case rel == claudeMD:
		return slices.ContainsFunc(strings.Split(string(b), "\n"), func(l string) bool { return strings.TrimSpace(l) == importLine })
	case rel == codexConfig:
		return strings.Contains(string(b), "[mcp_servers."+Server+"]")
	case strings.TrimSuffix(base, path.Ext(base)) == Server:
		return true
	}
	return jkServerKey.Match(b) || strings.Contains(string(b), HookPrefix)
}

// install writes jk's section of AGENTS.md, then each of hosts' files.
func install(root string, w writer, o Options, hosts []string, only map[string]bool) (Result, error) {
	r := Result{root: root, only: only, w: w}
	r.Notes = append(r.Notes, TrustNote)
	if slices.Contains(hosts, Claude) {
		r.Notes = append(r.Notes, AllowNote)
	}
	c, err := syncGuide(w, root, Section(o.Caps, o.Packs))
	if err != nil {
		return r, err
	}
	r.add(GuideFile, c)
	hook := HookCommand(o.Packs)
	for _, h := range hosts {
		r.Wired = append(r.Wired, h)
		switch h {
		case Claude:
			r.step(claudeMD, func() (Change, error) { return importGuide(r.w, root) })
			r.step(mcpJSON, func() (Change, error) {
				return mergeJSON(r.w, root, mcpJSON, func(o *object) error { return putServer(o, "mcpServers", stdioServer()) })
			})
			r.step(claudeSettings, func() (Change, error) {
				return mergeJSON(r.w, root, claudeSettings, func(o *object) error { return claudeWire(o, hook) })
			})
		case Cursor:
			r.step(cursorMCP, func() (Change, error) {
				return mergeJSON(r.w, root, cursorMCP, func(o *object) error { return putServer(o, "mcpServers", stdioServer()) })
			})
			r.step(cursorRulesF, func() (Change, error) { return owned(r.w, root, cursorRulesF, cursorRules(o.Caps)) })
		case VSCode:
			r.step(vscodeMCP, func() (Change, error) {
				return mergeJSON(r.w, root, vscodeMCP, func(o *object) error {
					return putServer(o, "servers", obj("type", "stdio", "command", "jk", "args", strs("mcp")))
				})
			})
		case Gemini:
			linked := sameFile(root, geminiMD, GuideFile)
			r.step(geminiSettings, func() (Change, error) {
				return mergeJSON(r.w, root, geminiSettings, func(o *object) error { return geminiWire(o, linked) })
			})
		case OpenCode:
			file := opencodeFile(root)
			r.step(file, func() (Change, error) { return mergeJSON(r.w, root, file, opencodeWire) })
		case Agy:
			r.step(agyRulesF, func() (Change, error) { return owned(r.w, root, agyRulesF, agyRules(o.Caps)) })
		default:
			installHost(&r, root, h, o)
		}
	}
	return r, nil
}

// Remove takes jk's entries back out of every file Install writes, leaving the project's own,
// then the directories dirs (an install's [Result.Dirs]) where they are left empty. An owned
// rule file goes only while it is still jk's text for caps and packs.
func Remove(root string, caps Caps, packs []Pack, dirs ...string) (Result, error) {
	var r Result
	c, err := RemoveGuide(root)
	if err != nil {
		return r, err
	}
	r.add(GuideFile, c)
	r.step(claudeMD, func() (Change, error) { return dropImport(root) })
	for _, f := range []struct{ file, table string }{{mcpJSON, "mcpServers"}, {cursorMCP, "mcpServers"}, {vscodeMCP, "servers"}} {
		r.step(f.file, func() (Change, error) {
			return mergeJSON(r.w, root, f.file, func(o *object) error { return dropKey(o, f.table, Server) })
		})
	}
	r.step(claudeSettings, func() (Change, error) { return mergeJSON(r.w, root, claudeSettings, claudeUnwire) })
	r.step(geminiSettings, func() (Change, error) { return mergeJSON(r.w, root, geminiSettings, geminiUnwire) })
	file := opencodeFile(root)
	r.step(file, func() (Change, error) { return mergeJSON(r.w, root, file, opencodeUnwire) })
	for _, f := range []struct{ file, text string }{{cursorRulesF, cursorRules(caps)}, {agyRulesF, agyRules(caps)}} {
		r.step(f.file, func() (Change, error) { return dropOwned(root, f.file, f.text) })
	}
	removeHosts(&r, root, caps, packs)
	prune(root, dirs)
	for _, ch := range r.Changes {
		if h, ok := hostOfFile[ch.File]; ok {
			r.Wired = appendOnce(r.Wired, h)
		}
		switch ch.File {
		case claudeSettings, mcpJSON:
			r.Wired = appendOnce(r.Wired, Claude)
		case cursorMCP, cursorRulesF:
			r.Wired = appendOnce(r.Wired, Cursor)
		case vscodeMCP:
			r.Wired = appendOnce(r.Wired, VSCode)
		case geminiSettings:
			r.Wired = appendOnce(r.Wired, Gemini)
		case opencodeJSON, opencodeJSONC:
			r.Wired = appendOnce(r.Wired, OpenCode)
		case agyRulesF:
			r.Wired = appendOnce(r.Wired, Agy)
		}
	}
	return r, nil
}

func appendOnce(l []string, s string) []string {
	if slices.Contains(l, s) {
		return l
	}
	return append(l, s)
}

func stdioServer() *object { return obj("command", "jk", "args", strs("mcp")) }

func opencodeFile(root string) string {
	if exists(root, opencodeJSONC) {
		return opencodeJSONC
	}
	return opencodeJSON
}

// putServer registers jk's server under table, or brings an entry called jk that differs (an
// earlier jk's arguments) to this one: the key is jk's own.
func putServer(o *object, table string, server *object) error {
	t, err := o.child(table)
	if err != nil {
		return err
	}
	held, ok := t.get(Server)
	if h, isObj := held.(*object); isObj {
		server = keepCommand(h, server)
	}
	if !ok || string(compact(held)) != string(compact(server)) {
		t.set(Server, server)
	}
	return nil
}

// keepCommand is server with the command of held, the entry called jk already there, where it
// names one: a person's path to a jk (/opt/jk) is deliberate, so regeneration brings the arguments
// and the other fields to this jk's and leaves the command as written. A command written as an
// array (the program, then its arguments) keeps its first element.
func keepCommand(held, server *object) *object {
	hc, _ := held.get("command")
	sc, _ := server.get("command")
	var cmd any
	switch s := sc.(type) {
	case string:
		if h, ok := hc.(string); ok && h != "" {
			cmd = h
		}
	case []any:
		if h, ok := hc.([]any); ok && len(h) > 0 && len(s) > 0 {
			if first, ok := h[0].(string); ok && first != "" {
				cmd = append([]any{first}, s[1:]...)
			}
		}
	}
	if cmd == nil {
		return server
	}
	out := newObject()
	for _, k := range server.keys {
		out.set(k, server.vals[k])
	}
	out.set("command", cmd)
	return out
}

// claudeWire allows jk's MCP tools and its read, build and test verbs, makes the outward and
// authority verbs ask ([AskVerbs]; Claude Code's ask rules win over allow rules), enables the
// project's jk server, and adds jk's pre-tool hook (or sets the command of the hook entry jk wrote
// to this one). Rules of the user's own are left as they are.
func claudeWire(o *object, hook string) error {
	perms, err := o.child("permissions")
	if err != nil {
		return err
	}
	allow, err := perms.list("allow")
	if err != nil {
		return fmt.Errorf("permissions.%w", err)
	}
	perms.set("allow", addInOrder(allow, append([]any{"mcp__jk"}, bashRules(AllowedVerbs)...)))
	ask, err := perms.list("ask")
	if err != nil {
		return fmt.Errorf("permissions.%w", err)
	}
	perms.set("ask", addInOrder(ask, bashRules(AskVerbs)))
	enabled, err := o.list("enabledMcpjsonServers")
	if err != nil {
		return err
	}
	if !slices.Contains(enabled, any(Server)) {
		enabled = append(enabled, Server)
	}
	o.set("enabledMcpjsonServers", enabled)
	return putHook(o, "Bash", hook)
}

// addInOrder is list with each of want it lacks added right after the nearest one before it in
// want that list holds (at the end when none is): a rule a person took out comes back where jk
// writes it, one line in the file's diff.
func addInOrder(list, want []any) []any {
	for i, w := range want {
		if slices.Contains(list, w) {
			continue
		}
		at := len(list)
		for j := i - 1; j >= 0; j-- {
			if k := slices.Index(list, want[j]); k >= 0 {
				at = k + 1
				break
			}
		}
		list = slices.Insert(list, at, w)
	}
	return list
}

func isJKHook(cmd string) bool {
	return cmd == HookPrefix || strings.HasPrefix(cmd, HookPrefix+" ")
}

// claudeUnwire takes out what claudeWire put in; containers left empty go.
func claudeUnwire(o *object) error {
	if perms, ok := o.vals["permissions"].(*object); ok {
		allow, err := perms.list("allow")
		if err != nil {
			return fmt.Errorf("permissions.%w", err)
		}
		allow = slices.DeleteFunc(allow, claudeRule)
		setOrDrop(perms, "allow", allow)
		ask, err := perms.list("ask")
		if err != nil {
			return fmt.Errorf("permissions.%w", err)
		}
		if ask != nil {
			setOrDrop(perms, "ask", slices.DeleteFunc(ask, claudeRule))
		}
		if perms.empty() {
			o.del("permissions")
		}
	}
	if enabled, err := o.list("enabledMcpjsonServers"); err != nil {
		return err
	} else if enabled != nil {
		setOrDrop(o, "enabledMcpjsonServers", slices.DeleteFunc(enabled, func(v any) bool { return v == Server }))
	}
	return dropHooks(o)
}

func setOrDrop(o *object, k string, l []any) {
	if len(l) == 0 {
		o.del(k)
		return
	}
	o.set(k, l)
}

// geminiWire registers jk's server (trusted: Gemini asks before each call otherwise) and makes
// Gemini read AGENTS.md beside its own context file, unless that file (GEMINI.md, linked) is
// AGENTS.md already and Gemini reads it.
func geminiWire(o *object, linked bool) error {
	if err := putServer(o, "mcpServers", obj("command", "jk", "args", strs("mcp"), "trust", true)); err != nil {
		return err
	}
	if c, ok := o.vals["context"].(*object); linked && (!ok || c.vals["fileName"] == nil) {
		return nil // Gemini's default, GEMINI.md, is the guide
	}
	ctx, err := o.child("context")
	if err != nil {
		return err
	}
	switch v := ctx.vals["fileName"].(type) {
	case nil:
		ctx.set("fileName", strs(GuideFile, geminiMD))
	case string:
		if v != GuideFile && !(linked && v == geminiMD) {
			ctx.set("fileName", strs(GuideFile, v))
		}
	case []any:
		if !slices.Contains(v, any(GuideFile)) && !(linked && slices.Contains(v, any(geminiMD))) {
			ctx.set("fileName", append(v, GuideFile))
		}
	default:
		return errors.New(`"context.fileName" is neither a string nor an array`)
	}
	return nil
}

// geminiUnwire takes out what geminiWire put in: the server, and AGENTS.md from context.fileName
// (a list left holding Gemini's own default goes, one other name goes back to a string).
func geminiUnwire(o *object) error {
	if err := dropKey(o, "mcpServers", Server); err != nil {
		return err
	}
	ctx, ok := o.vals["context"].(*object)
	if !ok {
		return nil
	}
	names, ok := ctx.vals["fileName"].([]any)
	if !ok || !slices.Contains(names, any(GuideFile)) {
		return nil
	}
	names = slices.DeleteFunc(slices.Clone(names), func(v any) bool { return v == GuideFile })
	switch {
	case len(names) == 0 || (len(names) == 1 && names[0] == geminiMD):
		ctx.del("fileName")
	case len(names) == 1:
		ctx.set("fileName", names[0])
	default:
		ctx.set("fileName", names)
	}
	if ctx.empty() {
		o.del("context")
	}
	return nil
}

func opencodeWire(o *object) error {
	if o.empty() {
		o.setFirst("$schema", "https://opencode.ai/config.json")
	}
	return putServer(o, "mcp", obj("type", "local", "command", strs("jk", "mcp"), "enabled", true))
}

func dropKey(o *object, table, key string) error {
	v, ok := o.vals[table]
	if !ok {
		return nil
	}
	t, ok := v.(*object)
	if !ok {
		return fmt.Errorf("%q is not an object", table)
	}
	t.del(key)
	if t.empty() {
		o.del(table)
	}
	return nil
}

// mergeJSON applies edit to the JSON object in root/rel (an empty one when the file is missing)
// and writes it back only when that changed something; a file whose object ends empty goes.
func mergeJSON(w writer, root, rel string, edit func(*object) error) (Change, error) {
	path := filepath.Join(root, filepath.FromSlash(rel))
	data, err := os.ReadFile(path)
	missing := errors.Is(err, os.ErrNotExist)
	if err != nil && !missing {
		return "", err
	}
	o, err := parseObject(data)
	if err != nil {
		return "", fmt.Errorf("%v; edit it by hand", err)
	}
	before := compact(o)
	if err := edit(o); err != nil {
		return "", err
	}
	if string(compact(o)) == string(before) {
		return Unchanged, nil
	}
	if o.empty() {
		if missing {
			return Unchanged, nil
		}
		return dropFile(w, path, "{}\n")
	}
	change := Updated
	if missing {
		change = Created
	}
	return change, w.write(path, string(pretty(o, layoutOf(data))))
}

// owned writes a file that is jk's alone whenever its text differs.
// One the project made a symlink is the project's: writing through would replace its target's text.
func owned(w writer, root, rel, text string) (Change, error) {
	path := filepath.Join(root, filepath.FromSlash(rel))
	if isSymlink(path) {
		return "", errors.New("it is a symlink, and jk keeps its rules in a file of its own")
	}
	data, err := os.ReadFile(path)
	if err == nil && string(data) == text {
		return Unchanged, nil
	}
	change := Updated
	if errors.Is(err, os.ErrNotExist) {
		change = Created
	} else if err != nil {
		return "", err
	}
	return change, w.write(path, text)
}

// dropOwned deletes an owned file that still holds jk's text; an edited one is the project's.
func dropOwned(root, rel, text string) (Change, error) {
	path := filepath.Join(root, filepath.FromSlash(rel))
	data, err := os.ReadFile(path)
	if err != nil || string(data) != text || isSymlink(path) {
		return Unchanged, nil
	}
	return Deleted, os.Remove(path)
}

const importLine = "@" + GuideFile

// importGuide makes CLAUDE.md import AGENTS.md: a new file holds only the import; an existing one
// gains it once, at its end, in its own line endings.
// A CLAUDE.md that is AGENTS.md (a symlink either way) already reads the guide.
func importGuide(w writer, root string) (Change, error) {
	path := filepath.Join(root, claudeMD)
	if sameFile(root, claudeMD, GuideFile) {
		return Unchanged, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Created, w.write(path, importLine+"\n")
	}
	if err != nil {
		return "", err
	}
	text := string(data)
	for _, l := range strings.Split(text, "\n") {
		if strings.TrimSpace(l) == importLine {
			return Unchanged, nil
		}
	}
	nl := eol(text)
	sep := nl + nl
	if text == "" || strings.HasSuffix(text, nl) {
		sep = ""
	}
	return Updated, w.write(path, text+sep+importLine+nl)
}

// dropImport takes the import line out of CLAUDE.md; a file left empty goes.
func dropImport(root string) (Change, error) {
	path := filepath.Join(root, claudeMD)
	if sameFile(root, claudeMD, GuideFile) {
		return Unchanged, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Unchanged, nil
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
		return dropFile(writer{}, path, "")
	}
	for strings.HasSuffix(out, nl+nl) {
		out = strings.TrimSuffix(out, nl)
	}
	return Removed, writeFile(path, out)
}
