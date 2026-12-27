// Package callform says a follow-up call, the next call an answer names, in the form of the
// channel that asked: a tool call for an agent on MCP (usages(address="Shop.total")), a command
// line for one in a shell (jk code usages Shop.total). An answer is composed once; only the
// calls it names differ by channel, and every composer names them through a Form.
package callform

import (
	"context"
	"strconv"
	"strings"
)

// Form is how a channel's agent makes a call.
type Form uint8

const (
	// MCP is a tool call: build(kind=test, tests=["x"]). The default: every answer composed
	// without a channel (jk-results.md, the dashboard) names tool calls.
	MCP Form = iota
	// CLI is a command line: jk test -S x.
	CLI
	// Code is a tool call through the code tool, for a client that lists it in place of the tools
	// it faces: code(verb="usages", address="Shop.total"). A call of a tool it does not face is
	// said as MCP says it.
	Code
)

type ctxKey struct{}

// With is ctx asking for answers whose follow-up calls are in form f.
func With(ctx context.Context, f Form) context.Context { return context.WithValue(ctx, ctxKey{}, f) }

// Of is the form ctx asks for; MCP when none is set.
func Of(ctx context.Context) Form {
	f, _ := ctx.Value(ctxKey{}).(Form)
	return f
}

// Arg is one argument of a call: its MCP name and its value as the tool takes it (a string, a
// Bare word, []string, bool or int).
type Arg struct {
	Name  string
	Value any
}

// Bare is a string value a tool call writes unquoted: a word of a closed set (kind=type).
type Bare string

// Usages lists every use of address.
func (f Form) Usages(address string) string {
	switch f {
	case CLI:
		return "jk code usages " + Word(address)
	case Code:
		return `code(verb="usages", address=` + strconv.Quote(address) + `)`
	}
	return `usages(address=` + strconv.Quote(address) + `)`
}

// UsagesBudget lists every use of address under a budget of tokens.
func (f Form) UsagesBudget(address string, tokens int) string {
	if f == CLI {
		return f.Usages(address) + " --budget " + strconv.Itoa(tokens)
	}
	return strings.TrimSuffix(f.Usages(address), ")") + ", token_budget=" + strconv.Itoa(tokens) + ")"
}

// Find lists the declarations whose name matches glob, with the other filters (kind,
// visibility, extends, implements, annotated) as the find tool takes them; glob "" names none.
func (f Form) Find(glob string, filters ...Arg) string {
	if f == CLI {
		parts := []string{"jk code find"}
		if glob != "" {
			parts = append(parts, Word(glob))
		} else {
			parts = append(parts, "'*'")
		}
		for _, a := range filters {
			parts = append(parts, "--"+a.Name, Word(text(a.Value)))
		}
		return strings.Join(parts, " ")
	}
	args := []string{}
	if f == Code && len(filters) == 0 {
		args = append(args, `verb="find"`)
	}
	if glob != "" {
		args = append(args, "name="+strconv.Quote(glob))
	}
	if f == Code && len(filters) == 0 {
		return "code(" + strings.Join(args, ", ") + ")"
	}
	for _, a := range filters {
		args = append(args, a.Name+"="+mcpValue(a.Value))
	}
	return "find(" + strings.Join(args, ", ") + ")"
}

// Suites are the test suites a call runs, as jk test's -s, -A and -g choose them; the zero value
// is the default suite.
type Suites struct {
	Named      []string
	All, Guard bool
}

// Tests runs the tests named (test ids as the build tool takes them: container#case), which are
// looked for in the suites in alone. "" where the channel cannot choose those suites: the build
// tool takes them by name only.
func (f Form) Tests(ids []string, in Suites) string {
	if f == CLI {
		call := "jk test"
		if in.Guard {
			call += " -g"
		}
		if in.All {
			call += " -A"
		}
		if len(in.Named) > 0 {
			call += " -s " + Word(strings.Join(in.Named, ","))
		}
		return call + " -S " + Word(strings.Join(ids, ","))
	}
	if in.All || in.Guard {
		return ""
	}
	call := "build(kind=test, tests=" + mcpValue(ids)
	if len(in.Named) > 0 {
		call += ", suites=" + mcpValue(in.Named)
	}
	return call + ")"
}

// AllTests builds and runs the tests: every one whose inputs changed, the others replayed.
func (f Form) AllTests() string {
	if f == CLI {
		return "jk test"
	}
	return "build()"
}

// Await waits for job jid to end and answers its verdict; "" where the channel has no such call
// (a shell's `jk` starts its own run).
func (f Form) Await(jid int64) string {
	if f == CLI {
		return ""
	}
	return "build(jid=" + strconv.FormatInt(jid, 10) + ")"
}

// Also applies the uses a refactoring listed and did not edit (ids: c1,c2 / comments / all).
func (f Form) Also(ids string) string {
	if f == CLI {
		return "--also " + Word(ids)
	}
	return "also=" + strconv.Quote(ids)
}

// AlsoName is the name of the argument Also sets, as a sentence names it.
func (f Form) AlsoName() string {
	if f == CLI {
		return "--also"
	}
	return "also"
}

// Propagate is the signature option that threads a new parameter up the callers, levels deep.
func (f Form) Propagate(levels int) string {
	if f == CLI {
		return "--propagate=" + strconv.Itoa(levels)
	}
	if levels == 1 {
		return "propagate=true"
	}
	return "propagate=" + strconv.Itoa(levels)
}

// Move moves address to the type to. The move tool is off the default list, so a tool call
// reaches it through call.
func (f Form) Move(address, to string) string {
	if f == CLI {
		return "jk code move " + Word(address) + " " + Word(to)
	}
	return `call(tool="move", args={"address": ` + strconv.Quote(address) + `, "to": ` + strconv.Quote(to) + `})`
}

// Signature sets address's parameters to params at its declarations and every call.
func (f Form) Signature(address string, params []string) string {
	if f == CLI {
		parts := []string{"jk code signature", Word(address)}
		for _, p := range params {
			parts = append(parts, Word(p))
		}
		return strings.Join(parts, " ")
	}
	qs := make([]string, len(params))
	for i, s := range params {
		qs[i] = strconv.Quote(s)
	}
	if f == Code {
		return `code(verb="signature", address=` + strconv.Quote(address) + ", params=[" + strings.Join(qs, ", ") + "])"
	}
	return "signature(address=" + strconv.Quote(address) + ", params=[" + strings.Join(qs, ", ") + "])"
}

// KeepUncalled is the signature option that keeps the parameters of the functions nothing in the
// workspace calls where a new parameter is threaded up the callers (they pass what was stated);
// without it they take the parameter too.
func (f Form) KeepUncalled() string {
	if f == CLI {
		return "--uncalled=false"
	}
	return "uncalled=false"
}

// SignatureThreaded is Signature that also threads the new parameters levels up the callers
// (Propagate), keeping the functions nothing in the workspace calls when keepUncalled
// (KeepUncalled); with levels 0, Signature.
func (f Form) SignatureThreaded(address string, params []string, levels int, keepUncalled bool) string {
	call := f.Signature(address, params)
	if levels <= 0 {
		return call
	}
	opts := []string{f.Propagate(levels)}
	if keepUncalled {
		opts = append(opts, f.KeepUncalled())
	}
	if f == CLI {
		return call + " " + strings.Join(opts, " ")
	}
	return strings.TrimSuffix(call, ")") + ", " + strings.Join(opts, ", ") + ")"
}

// Rename renames address to to; a file: address moves the file to the path to.
func (f Form) Rename(address, to string) string {
	switch f {
	case CLI:
		return "jk code rename " + Word(address) + " " + Word(to)
	case Code:
		return `code(verb="rename", address=` + strconv.Quote(address) + ", to=" + strconv.Quote(to) + ")"
	}
	return "rename(address=" + strconv.Quote(address) + ", to=" + strconv.Quote(to) + ")"
}

// MoveFile moves the file at path (a file: address, or a path) to the path to and fixes its
// imports: a rename of its file: address. A placeholder stands for either where it is none, or
// where path is no path (a module's name, which reads as Type.member does).
func (f Form) MoveFile(path, to string) string {
	path, to = strings.TrimSpace(path), strings.TrimSpace(to)
	switch {
	case strings.HasPrefix(path, "file:"):
	case strings.ContainsAny(path, `/\`):
		path = "file:" + path
	default:
		path = "file:<path>"
	}
	if to == "" {
		to = "<new path or package>"
	}
	return f.Rename(path, to)
}

// MovesFile reports whether verb is one agents ask to move a file by (move, mv, move_file,
// relocate): where it names no verb, or one that moves no file, the answer is the rename that
// does (MoveFile).
func MovesFile(verb string) bool {
	switch strings.NewReplacer("_", "", "-", "", " ", "").Replace(strings.ToLower(strings.TrimSpace(verb))) {
	case "move", "mv", "movefile", "relocate":
		return true
	}
	return false
}

// Diagnostics lists every problem of the latest run with its source lines: of file only when
// file is not "", at most limit when limit > 0. A shell's form lists them all.
func (f Form) Diagnostics(file string, limit int) string {
	if f == CLI {
		return "jk results -A"
	}
	var args []string
	if file != "" {
		args = append(args, `"file":`+strconv.Quote(file))
	}
	if limit > 0 {
		args = append(args, `"limit":`+strconv.Itoa(limit))
	}
	return `skill(tool="diagnostics", args={` + strings.Join(args, ",") + `})`
}

// Guard runs the guards and their tests.
func (f Form) Guard() string {
	if f == CLI {
		return "jk guard"
	}
	return "build(kind=guard)"
}

// StartApp starts the project's program.
func (f Form) StartApp() string {
	if f == CLI {
		return "jk run"
	}
	return "run(action=start)"
}

// Word is s as one word of a POSIX shell's command line: as it is when it holds only characters
// no shell reads, else single-quoted (a case name with spaces, a glob).
func Word(s string) string {
	plain := s != ""
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_./:@#,=+%-", r)) {
			plain = false
			break
		}
	}
	if plain {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func text(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case Bare:
		return string(x)
	case []string:
		return strings.Join(x, ",")
	case bool:
		return strconv.FormatBool(x)
	case int:
		return strconv.Itoa(x)
	}
	return ""
}

func mcpValue(v any) string {
	switch x := v.(type) {
	case string:
		return strconv.Quote(x)
	case []string:
		qs := make([]string, len(x))
		for i, s := range x {
			qs[i] = strconv.Quote(s)
		}
		return "[" + strings.Join(qs, ",") + "]"
	}
	return text(v)
}
