package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The signature tool: a function's parameters changed at its declarations and every call in one
// call, from the exact facts and the syntax of the files it edits, proven by the check build and
// the compiler's references, restored when they fail.

const sigTSLib = `export interface Joiner {
  join(sep: string, ...parts: string[]): string;
}

export class Plain implements Joiner {
  join(sep: string, ...parts: string[]): string {
    return parts.join(sep);
  }
}

export class Util {
  static build(
    n: number,
    opts: { j?: string } | undefined,
    ...alias: string[]
  ): string {
    return alias.join(opts?.j ?? "_") + n;
  }
}

export const area = (w: number, h: number): number => w * h;

export function greet(name: string, unused: number): string {
  return "hi " + name;
}

export function label({ max }: { max: number }, ...bits: string[]): string {
  return bits.join("_").slice(0, max);
}
`

const sigTSUse = `import { Plain, Util, area, greet, label, type Joiner } from "./lib.js";

export const a = Util.build(1, undefined, "x", "y");
export const b = Util.build(
  2,
  { j: "-" },
  "z",
);
const j: Joiner = new Plain();
export const c = j.join(", ", "p", "q") + new Plain().join("/", "r");
export const d = area(2, 3) + area(4, area(1, 1));
export const e = greet("ann", 3);
export const pick = area;
export const l = label({ max: 9 }, "a", "b");
`

// sigTSShapes implements an interface's method in every way that no declaration says (JK-7JJPP): the
// compiler takes each, since a function may leave parameters out and strings trade places in silence.
const sigTSShapes = `export interface Mailer { send(to: string, subject: string, body: string): string }
export const typed: Mailer = { send(to, subject, body) { return to + subject + body; } };
export const arrow: Mailer = { send: async_(1) ? (to, subject, body) => to + subject + body : (to) => to };
export const plain: Mailer = { send: (to, subject) => to + subject };
export function make(): Mailer { return { send(to, subject, body) { return body + to + subject; } }; }
export const kept = { send(to: string, subject: string, body: string) { return to + subject + body; } } satisfies Mailer;
export class Fits { send(to: string, subject: string, body: string) { return to + subject + body; } }
export const fits: Mailer = new Fits();
export interface Radio { send(to: string, subject: string, body: string): string; tune(): void }
export const radio: Radio = { send(to, subject, body) { return to + subject + body; }, tune() {} };
export const out = typed.send("t", "s", "b") + kept.send("t", "s", "b");
function async_(n: number): boolean { return n > 0; }
`

// A change of an interface method's parameters edits the objects written for the interface, or names
// them as not done; another type's method of the name stays.
func TestNodeTSSignatureShapes(t *testing.T) {
	seed := tsHostSeed(t)
	e := tsHostEnv(t, seed)
	dir := tsHostProject(t, seed, "shapes", 1, false)
	writeFile(t, filepath.Join(dir, "src", "mail.ts"), sigTSShapes)
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s\n%s", r, e.jkdLogTail())
	}
	e.tsHostLogWith(1)
	r := e.jk(dir, "code", "signature", "Mailer.send", "subject", "to", "body")
	if r.code != 0 {
		t.Fatalf("signature: %s\n%s", r, e.jkdLogTail())
	}
	s := read(t, filepath.Join(dir, "src", "mail.ts"))
	for _, w := range []string{
		"export const typed: Mailer = { send(subject, to, body) {", "{ send: (subject, to) => to + subject }",
		"return { send(subject, to, body) { return body", "send(subject: string, to: string, body: string) { return to + subject + body; } } satisfies Mailer",
		`typed.send("s", "t", "b") + kept.send("s", "t", "b")`,
		"export interface Radio { send(to: string, subject: string, body: string)", "radio: Radio = { send(to, subject, body)",
	} {
		if !strings.Contains(s, w) {
			t.Errorf("mail.ts lacks %q:\n%s", w, s)
		}
	}
	if strings.Contains(r.stdout, "Nothing is left") || !strings.Contains(r.stdout, "src/mail.ts:3") || !strings.Contains(r.stdout, "src/mail.ts:7") {
		t.Errorf("what was not edited is not named:\n%s", r.stdout)
	}
}

func TestNodeTSSignature(t *testing.T) {
	seed := tsHostSeed(t)
	e := tsHostEnv(t, seed)
	built := func(t *testing.T, name string, extra ...string) string {
		t.Helper()
		dir := tsHostProject(t, seed, name, 1, false)
		writeFile(t, filepath.Join(dir, "src", "lib.ts"), sigTSLib)
		writeFile(t, filepath.Join(dir, "src", "use.ts"), sigTSUse+strings.Join(extra, ""))
		if r := e.jk(dir, "build"); r.code != 0 {
			t.Fatalf("build: %s\n%s", r, e.jkdLogTail())
		}
		e.tsHostLogWith(1)
		return dir
	}
	has := func(t *testing.T, dir, p string, want, not []string) {
		t.Helper()
		s := read(t, filepath.Join(dir, filepath.FromSlash(p)))
		for _, w := range want {
			if !strings.Contains(s, w) {
				t.Errorf("%s lacks %q:\n%s", p, w, s)
			}
		}
		for _, w := range not {
			if strings.Contains(s, w) {
				t.Errorf("%s still has %q:\n%s", p, w, s)
			}
		}
	}

	t.Run("the bench's change: a rest parameter to an array, reordered, the options last and optional", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := built(t, "rest")
		r := e.jk(dir, "code", "signature", "Util.build", "n", "alias: string[] <- [alias]", "opts?: { j?: string }")
		if r.code != 0 || !strings.Contains(r.stdout, "Changed the parameters of Util.build to (n: number, alias: string[], opts?: { j?: string }): 1 declaration and 2 calls in 2 files.") ||
			!strings.Contains(e.proven(r.stdout), "Checked by JumpKick: the project type-checks: the TypeScript host checked again the 2 files the change can reach, of 3; the compiler finds Util.build used at every site it was") {
			t.Fatalf("signature: %s\n%s", r, e.jkdLogTail())
		}
		has(t, dir, "src/lib.ts", []string{"    n: number,\n    alias: string[],\n    opts?: { j?: string }\n  ): string {"}, []string{"...alias"})
		has(t, dir, "src/use.ts", []string{`Util.build(1, ["x", "y"], undefined)`, "Util.build(\n  2,\n  [\"z\"],\n  { j: \"-\" },\n)"}, nil)
	})

	// The agent bench's refused guesses for a rest parameter (t8, JK-R4V5D): each spelling with one
	// meaning is taken; a name no call sees is refused with the call that reads the rest parameter,
	// in the asking channel's form (here the code tool's, a client listing it alone).
	t.Run("the bench's guesses for a rest parameter: its name without dots on the command line, its position spread through the code tool", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := built(t, "restguess")
		r := e.jk(dir, "code", "signature", "Util.build", "n", "alias: string[]", "opts?: { j?: string }")
		if r.code != 0 || !strings.Contains(r.stdout, "Changed the parameters of Util.build to (n: number, alias: string[], opts?: { j?: string })") || !strings.Contains(r.stdout, "Checked by JumpKick") {
			t.Fatalf("signature: %s\n%s", r, e.jkdLogTail())
		}
		has(t, dir, "src/use.ts", []string{`Util.build(1, ["x", "y"], undefined)`, "Util.build(\n  2,\n  [\"z\"],\n  { j: \"-\" },\n)"}, nil)

		c := e.mcpFor(t, dir)
		c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
			"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
		c.notify("notifications/initialized")
		lib := read(t, filepath.Join(dir, "src", "lib.ts"))
		out, isErr := c.tool("code", map[string]any{"verb": "signature", "address": "label", "params": []string{"1", "bits: string[] <- [arg]"}, "dir": dir})
		if !isErr || !strings.Contains(out, `If you meant what calls pass for bits: code(verb="signature", address="label", params=["1", "bits: string[] <- [bits]"])`) {
			t.Fatalf("a name no call sees: %v\n%s", isErr, out)
		}
		if read(t, filepath.Join(dir, "src", "lib.ts")) != lib {
			t.Errorf("a refusal edited lib.ts")
		}
		out, isErr = c.tool("code", map[string]any{"verb": "signature", "address": "label", "params": []string{"1", "bits: string[] <- [...2]"}, "dir": dir})
		if isErr || !strings.Contains(out, "1 declaration and 1 call in 2 files") || !strings.Contains(out, "Checked by JumpKick") {
			t.Fatalf("signature: %v\n%s\n%s", isErr, out, e.jkdLogTail())
		}
		has(t, dir, "src/lib.ts", []string{"export function label({ max }: { max: number }, bits: string[]): string {"}, nil)
		has(t, dir, "src/use.ts", []string{`label({ max: 9 }, ["a", "b"])`}, nil)
	})

	// The agent bench's ladder signature in small (JK-KMJDM): a parameter whose calls pass a stated
	// value, threaded through the direct callers in one call over MCP; their caller, past the
	// level asked, passes the value and is named as one a higher propagate reaches (nothing in the
	// workspace calls it, and it would be threaded by default).
	t.Run("a stated argument threaded through the direct callers in one call over MCP", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := built(t, "thread", `
export class Desk {
  open(n: number): string {
    return greet("x", n);
  }
}
export function plan(d: Desk): string {
  return d.open(2);
}
`)
		c := e.mcpFor(t, dir)
		c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
			"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
		c.notify("notifications/initialized")
		out, isErr := c.tool("signature", map[string]any{"address": "greet", "params": []string{"...", `reason: string <- "auto"`}, "propagate": true, "dir": dir})
		if isErr || !containsInOrder(out, "Changed the parameters of greet", "Threaded through Desk.open: given the new parameters too",
			`"auto" (stated) at`, "pass what was stated: use.plan; a higher propagate reaches it.", "Checked by JumpKick", "Nothing is left in the workspace") || strings.Contains(out, "Outside callers") {
			t.Fatalf("signature: %v\n%s\n%s", isErr, out, e.jkdLogTail())
		}
		has(t, dir, "src/lib.ts", []string{"export function greet(name: string, unused: number, reason: string): string {"}, nil)
		has(t, dir, "src/use.ts", []string{`greet("ann", 3, "auto")`, "open(n: number, reason: string): string {\n    return greet(\"x\", n, reason);", `return d.open(2, "auto");`}, nil)
		// The same call again, on the code it left: every call passes an argument for reason
		// already, so nothing is edited (no walk-through, the second review of JK-KMJDM).
		out, isErr = c.tool("signature", map[string]any{"address": "greet", "params": []string{"...", `reason: string <- "auto"`}, "propagate": true, "dir": dir})
		if !isErr || !strings.Contains(out, "already declares these parameters, and no call passes other arguments") {
			t.Fatalf("signature again: %v\n%s\n%s", isErr, out, e.jkdLogTail())
		}
		has(t, dir, "src/use.ts", []string{`return d.open(2, "auto");`}, nil)
	})

	// The bench's elision and hand edit (the coordinator's C and E): "[...]" for an old parameter
	// means what the calls passed, said in the answer; a declaration edited by hand first, then
	// the call, is kept as it is while the calls lacking the parameter are given it.
	t.Run("an elision for an old parameter, and a declaration edited by hand first", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := built(t, "handedit")
		c := e.mcpFor(t, dir)
		c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
			"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
		c.notify("notifications/initialized")
		out, isErr := c.tool("signature", map[string]any{"address": "Util.build", "params": []string{"n", "alias: string[] <- [...]", "opts?: { j?: string }"}, "dir": dir})
		if isErr || !containsInOrder(out, "Changed the parameters of Util.build", `Read "[...]" as what the calls passed for ...alias: string[], kept.`, "Checked by JumpKick") {
			t.Fatalf("signature with an elision: %v\n%s\n%s", isErr, out, e.jkdLogTail())
		}
		has(t, dir, "src/use.ts", []string{`Util.build(1, ["x", "y"], undefined)`}, []string{"[...]"})

		lib := strings.Replace(read(t, filepath.Join(dir, "src", "lib.ts")), "greet(name: string, unused: number): string {\n  return \"hi \" + name;",
			"greet(name: string, unused: number, reason: string): string {\n  return \"hi \" + name + reason;", 1)
		writeFile(t, filepath.Join(dir, "src", "lib.ts"), lib)
		out, isErr = c.tool("signature", map[string]any{"address": "greet", "params": []string{"...", `reason: string <- "auto"`}, "propagate": true, "uncalled": false, "dir": dir})
		if isErr || !containsInOrder(out, "Changed the calls of greet", "greet declares reason already: kept as declared", "Checked by JumpKick") {
			t.Fatalf("signature after a hand edit: %v\n%s\n%s", isErr, out, e.jkdLogTail())
		}
		has(t, dir, "src/use.ts", []string{`greet("ann", 3, "auto")`}, nil)
		if got := read(t, filepath.Join(dir, "src", "lib.ts")); got != lib {
			t.Errorf("the declaration edited by hand was edited again:\n%s", got)
		}
	})

	// The agent bench's ts500 run that wrote the use first (r81): a body reading a name nothing
	// declares (the project did not type-check) takes the new parameter of that name, and the
	// answer says the use named nothing before; one reading an import of the name is refused,
	// naming the import.
	t.Run("a body reading the new name first: refused, saying jk cannot tell or naming what binds it, a shorthand's value included", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := built(t, "usedfirst")
		// As the agent did: usages first (the graph is indexed), then the edit, then the change,
		// which plans from the facts as they are (no build first). A name the facts bind nowhere is
		// not proven to name nothing: refused, with the remedy.
		if r := e.jk(dir, "code", "usages", "greet"); r.code != 0 {
			t.Fatalf("usages: %s", r)
		}
		lib := strings.Replace(read(t, filepath.Join(dir, "src", "lib.ts")), "return \"hi \" + name;", "return \"hi \" + name + reason;", 1)
		writeFile(t, filepath.Join(dir, "src", "lib.ts"), lib)
		r := e.jk(dir, "code", "signature", "greet", "...", `reason: string <- "auto"`)
		line := strings.Count(lib[:strings.Index(lib, "+ reason;")], "\n") + 1
		if r.code == 0 || !strings.Contains(r.stdout+r.stderr, fmt.Sprintf("Nothing was edited: jk cannot tell what reason at src/lib.ts:%d names (greet does not declare it there, and no fact binds it), and the new parameter would take its place there. Take that use out and put it back after this call, or name the new parameter otherwise.", line)) {
			t.Fatalf("signature: %s\n%s", r, e.jkdLogTail())
		}
		if got := read(t, filepath.Join(dir, "src", "lib.ts")); got != lib {
			t.Errorf("a refusal edited lib.ts:\n%s", got)
		}

		// A shorthand property reading an import: the facts read its value, which the refusal
		// names (not the property it sets).
		lib = "import { b as origin } from \"./use.js\";\n" + strings.Replace(lib, "name + reason;", "name + JSON.stringify({ name, origin });", 1)
		writeFile(t, filepath.Join(dir, "src", "lib.ts"), lib)
		if r := e.jk(dir, "code", "usages", "greet"); r.code != 0 {
			t.Fatalf("usages: %s", r)
		}
		r = e.jk(dir, "code", "signature", "greet", "...", `origin: string <- "auto"`)
		if r.code == 0 || !strings.Contains(r.stdout+r.stderr, fmt.Sprintf("Nothing was edited: greet reads origin at src/lib.ts:%d, which names the constant src/use.b at src/use.ts:4: the new parameter would take its place there. Name the new parameter otherwise.", line+1)) {
			t.Fatalf("signature over a shorthand reading an import: %s\n%s", r, e.jkdLogTail())
		}
		if got := read(t, filepath.Join(dir, "src", "lib.ts")); got != lib {
			t.Errorf("a refusal edited lib.ts:\n%s", got)
		}
	})

	// On the command line, the function nothing in the workspace calls (plan) is threaded by
	// default in the one call, named second, as one code outside the workspace must now pass it
	// to, with the flag that keeps it instead.
	t.Run("a stated argument threaded through the uncalled functions too by default, on the command line", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := built(t, "threaduncalled", `
export class Desk {
  open(n: number): string {
    return greet("x", n);
  }
}
export function plan(d: Desk): string {
  return d.open(2);
}
`)
		r := e.jk(dir, "code", "signature", "greet", "...", `reason: string <- "auto"`, "--propagate=2")
		if r.code != 0 || !containsInOrder(r.stdout, "Changed the parameters of greet",
			"Outside callers must change: 1 function nothing in the workspace calls now takes reason: use.plan. Code outside the workspace, or a framework that calls it by reflection or by name, must pass it; nothing in the workspace checks those calls. To keep its parameters instead, ask with --uncalled=false.",
			"Threaded through 2 functions, 1 called in the workspace (Desk.open) and the 1 named above:", "Checked by JumpKick") {
			t.Fatalf("signature: %s\n%s", r, e.jkdLogTail())
		}
		has(t, dir, "src/use.ts", []string{"open(n: number, reason: string): string {\n    return greet(\"x\", n, reason);", "export function plan(d: Desk, reason: string): string {\n  return d.open(2, reason);"}, nil)
	})

	// A file moves by rename: move asked of a file, in any channel, answers with that call (JK-R4V5D).
	t.Run("moving a file asked of move, the code tool's verb move and jk move: each answers with the rename that does it", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := built(t, "movefile")
		c := e.mcpFor(t, dir)
		c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
			"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
		c.notify("notifications/initialized")
		out, isErr := c.tool("code", map[string]any{"verb": "move", "address": "src/lib.ts", "to": "src/sub/lib.ts", "dir": dir})
		if !isErr || !strings.Contains(out, `code: verb: no verb move; a file moves, its imports fixed, by rename: code(verb="rename", address="file:src/lib.ts", to="src/sub/lib.ts").`) {
			t.Fatalf("code verb move: %v\n%s", isErr, out)
		}
		out, isErr = c.tool("move", map[string]any{"address": "file:src/lib.ts", "to": "src/sub/lib.ts", "dir": dir})
		if !isErr || !strings.Contains(out, `a file moves, its imports fixed, by rename: rename(address="file:src/lib.ts", to="src/sub/lib.ts")`) {
			t.Fatalf("move tool: %v\n%s", isErr, out)
		}
		if r := e.jk(dir, "move", "src/lib.ts", "src/sub/lib.ts"); r.code == 0 || !strings.Contains(r.stderr, "jk code rename file:src/lib.ts src/sub/lib.ts") {
			t.Fatalf("jk move: %s", r)
		}
		r := e.jk(dir, "code", "move", "src/lib.ts", "src/sub/lib.ts")
		copied := regexp.MustCompile(`jk code rename .*`).FindString(r.stdout + r.stderr)
		if r.code == 0 || copied != "jk code rename file:src/lib.ts src/sub/lib.ts" {
			t.Fatalf("jk code move: %s", r)
		}
		// The line to copy runs as written.
		if c := e.jk(dir, shellWords(t, copied)[1:]...); c.code != 0 {
			t.Fatalf("the copied call %q: %s\n%s", copied, c, e.jkdLogTail())
		}
		has(t, dir, "src/use.ts", []string{`from "./sub/lib.js"`}, nil)
		if fileExists(filepath.Join(dir, "src", "lib.ts")) || !fileExists(filepath.Join(dir, "src", "sub", "lib.ts")) {
			t.Errorf("src/lib.ts was not moved to src/sub/lib.ts")
		}
	})

	t.Run("an interface method with its implementation and the calls through both, over MCP", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := built(t, "family")
		c := e.mcpFor(t, dir)
		c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
			"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
		c.notify("notifications/initialized")
		// No new_sha: the session read no file, so it holds no sha to pass back.
		out, isErr := c.tool("signature", map[string]any{"address": "Joiner.join", "params": []string{"parts: string[] <- [parts]", "sep"}, "dir": dir, "check": false})
		if isErr || !strings.Contains(out, "2 declarations and 2 calls in 2 files") || !strings.Contains(out, "With it (overrides): Plain.join().") || strings.Contains(out, "new_sha ") {
			t.Fatalf("signature: %v\n%s", isErr, out)
		}
		has(t, dir, "src/lib.ts", []string{"  join(parts: string[], sep: string): string;", "  join(parts: string[], sep: string): string {"}, []string{"...parts"})
		has(t, dir, "src/use.ts", []string{`j.join(["p", "q"], ", ") + new Plain().join(["r"], "/")`}, nil)
	})

	t.Run("a parameter added with a default: the value use is listed as not done and the change kept", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := built(t, "value")
		r := e.jk(dir, "code", "signature", "src/lib.area", "w", "h", "scale = 1 <- 1")
		if r.code != 0 || !containsInOrder(r.stdout, "1 declaration and 3 calls in 2 files", "Not done: edit these by hand (1):", "src/use.ts:13  used as a value", "Checked by JumpKick") {
			t.Fatalf("signature: %s\n%s", r, e.jkdLogTail())
		}
		has(t, dir, "src/lib.ts", []string{"export const area = (w: number, h: number, scale = 1): number"}, nil)
		has(t, dir, "src/use.ts", []string{"area(2, 3, 1) + area(4, area(1, 1, 1), 1)", "export const pick = area;"}, nil)
	})

	t.Run("a required parameter the value use's type refuses: the host's proof fails, every file is restored", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := built(t, "restored", "export const typed: (w: number, h: number) => number = area;\n")
		lib, use := read(t, filepath.Join(dir, "src", "lib.ts")), read(t, filepath.Join(dir, "src", "use.ts"))
		r := e.jk(dir, "code", "signature", "src/lib.area", "w", "h", "scale: number <- 2")
		if r.code == 0 || !containsInOrder(r.stdout+r.stderr, "Nothing was kept: after the edits src/use.ts:15 has an error it did not have: Type '(w: number, h: number, scale: number) => number' is not assignable", "Expected 3 or more, but got 2, so every file was restored", "Not edited, and maybe why (2):", "used as a value") {
			t.Fatalf("signature: %s\n%s", r, e.jkdLogTail())
		}
		if read(t, filepath.Join(dir, "src", "lib.ts")) != lib || read(t, filepath.Join(dir, "src", "use.ts")) != use {
			t.Errorf("the files were not restored")
		}
	})

	t.Run("a destructured parameter: a name it lacks refused with the list, the new parameter as its own argument refused before any edit, then kept by its position", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := built(t, "destructured")
		lib := read(t, filepath.Join(dir, "src", "lib.ts"))
		r := e.jk(dir, "code", "signature", "label", "opts", "bits: string[] <- [bits]")
		if r.code == 0 || !containsInOrder(r.stdout+r.stderr, `opts is a new parameter; say what every call passes for it`, "label declares (keep one by its name or position):",
			"1  { max }: { max: number }  (no name: give 1 or { max })", "2  ...bits: string[]") {
			t.Fatalf("signature: %s", r)
		}
		r = e.jk(dir, "code", "signature", "label", "opts: { max: number } <- opts", "bits: string[] <- [bits]")
		if r.code == 0 || !containsInOrder(r.stdout+r.stderr, `Nothing was edited: 1 call sees nothing to pass for opts: the argument "opts" reads opts, which it does not see: src/use.ts:14.`,
			// The call to copy, as the command line takes it (internal/callform): each parameter one word.
			`jk code signature label 'opts: { max: number } <- opts else <expression>' 'bits: string[] <- [bits]'`) {
			t.Fatalf("signature: %s", r)
		}
		if read(t, filepath.Join(dir, "src", "lib.ts")) != lib {
			t.Errorf("a refusal edited lib.ts")
		}
		// The line to copy runs as written, the placeholder filled in: its words reach the verb as
		// the address and the parameters (the proof then refuses a body that read the old names).
		copied := regexp.MustCompile(`jk code signature .*`).FindString(r.stdout + r.stderr)
		words := shellWords(t, strings.Replace(copied, "<expression>", "{ max: 3 }", 1))
		if c := e.jk(dir, words[1:]...); c.code == 0 || !strings.Contains(c.stdout+c.stderr, "Nothing was kept: after the edits src/lib.ts:28 has an error it did not have: Cannot find name 'max'") {
			t.Fatalf("the copied call %q: %s", words, c)
		}
		if read(t, filepath.Join(dir, "src", "lib.ts")) != lib {
			t.Errorf("a refused change edited lib.ts")
		}
		r = e.jk(dir, "code", "signature", "label", "1", "bits: string[] <- [bits]")
		if r.code != 0 || !containsInOrder(r.stdout, "1 declaration and 1 call in 2 files", "Checked by JumpKick", "Nothing is left: the compiler finds every declaration and call it found before, each edited.") {
			t.Fatalf("signature: %s\n%s", r, e.jkdLogTail())
		}
		has(t, dir, "src/lib.ts", []string{"export function label({ max }: { max: number }, bits: string[]): string {"}, nil)
		has(t, dir, "src/use.ts", []string{`label({ max: 9 }, ["a", "b"])`}, nil)
	})

	t.Run("a parameter removed, and a new one refused without its argument", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := built(t, "removed")
		r := e.jk(dir, "code", "signature", "greet", "name", "loud: boolean")
		if r.code == 0 || !strings.Contains(r.stdout+r.stderr, `loud is a new parameter; say what every call passes for it: "loud: boolean <- <expression>"`) {
			t.Fatalf("signature: %s", r)
		}
		r = e.jk(dir, "code", "signature", "greet", "name")
		if r.code != 0 || !strings.Contains(r.stdout, "Checked by JumpKick") {
			t.Fatalf("signature: %s\n%s", r, e.jkdLogTail())
		}
		has(t, dir, "src/lib.ts", []string{"export function greet(name: string): string {"}, []string{"unused"})
		has(t, dir, "src/use.ts", []string{`greet("ann")`}, nil)
	})
}

func TestGoSignature(t *testing.T) {
	if testing.Short() {
		t.Skip("-short")
	}
	e := newEnv(t)
	start := func(t *testing.T, extra map[string]string) string {
		t.Helper()
		dir := fixture(t, "tiny")
		write(t, filepath.Join(dir, "calc", "shape.go"), "package calc\n\n// Shape has an area.\ntype Shape interface{ Area(scale int) int }\n\n// Sq is a square.\ntype Sq struct{ S int }\n\n// Area is the square's.\nfunc (q Sq) Area(scale int) int { return q.S * q.S * scale }\n\n// Total is s's area.\nfunc Total(s Shape) int { return s.Area(1) + Sq{2}.Area(3) }\n")
		for p, body := range extra {
			if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, filepath.FromSlash(p))), 0o755); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(dir, filepath.FromSlash(p)), body)
		}
		if r := e.jk(dir, "build"); r.code != 0 {
			t.Fatalf("build: %s", r)
		}
		return dir
	}
	src := func(t *testing.T, dir, p string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	// The section names signature beside rename where it is served (a Go workspace); the tool list
	// and the code skill page give its call.
	t.Run("a Go workspace lists it and its skill page gives its call; the AGENTS.md section names it", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := start(t, nil)
		if r := e.jk(dir, "agents", "--all"); r.code != 0 {
			t.Fatalf("jk agents --all: %s", r)
		}
		if guide := src(t, dir, "AGENTS.md"); !strings.Contains(guide, "`signature` (`jk code signature`) to add or drop parameters") || strings.Contains(guide, "no `usages` first") {
			t.Errorf("AGENTS.md does not name signature, served for Go:\n%s", guide)
		}
		c := e.mcpFor(t, dir) // the subtest's: the relay, working in dir, ends before dir is removed
		c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "e2e", "version": "1"}})
		c.notify("notifications/initialized")
		if list, _ := json.Marshal(c.call("tools/list", map[string]any{})); !strings.Contains(string(list), `"name":"signature"`) {
			t.Errorf("the default tools/list of a Go workspace lacks signature:\n%s", list)
		}
		if r := e.jk(dir, "skill", "code"); r.code != 0 || !strings.Contains(r.stdout, "`signature(address=X, params=[…])`") || !strings.Contains(r.stdout, "`jk code signature X p…`") {
			t.Errorf("jk skill code lacks signature's call: %s", r)
		}
	})

	t.Run("a parameter added to a function of grouped parameters, at every call across packages and in its test", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := start(t, nil)
		r := e.jk(dir, "code", "signature", "calc.Add", "a", "b", "c int <- 0")
		if r.code != 0 || !strings.Contains(r.stdout, "Changed the parameters of calc.Add to (a int, b int, c int)") || !strings.Contains(r.stdout, "Checked by JumpKick") {
			t.Fatalf("signature: %s\n%s", r, e.jkdLogTail())
		}
		if s := src(t, dir, "calc/calc.go"); !strings.Contains(s, "func Add(a int, b int, c int) int { return a + b }") {
			t.Errorf("calc.go:\n%s", s)
		}
		if s := src(t, dir, "cmd/tiny/main.go"); !strings.Contains(s, "calc.Add(1, 2, 0)") {
			t.Errorf("main.go:\n%s", s)
		}
	})

	t.Run("an interface method and the method that satisfies it change together, with the calls through each", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := start(t, nil)
		r := e.jk(dir, "code", "signature", "Shape.Area", "base int <- 0", "scale")
		if r.code != 0 || !strings.Contains(r.stdout, "2 declarations and 2 calls in 1 file") || !strings.Contains(r.stdout, "With it (overrides):") {
			t.Fatalf("signature: %s\n%s", r, e.jkdLogTail())
		}
		s := src(t, dir, "calc/shape.go")
		for _, w := range []string{"Area(base int, scale int) int }", "func (q Sq) Area(base int, scale int) int {", "s.Area(0, 1) + Sq{2}.Area(0, 3)"} {
			if !strings.Contains(s, w) {
				t.Errorf("shape.go lacks %q:\n%s", w, s)
			}
		}
	})

	t.Run("an interface method of parameters written as types alone, its implementation and a generated mock, a new parameter needing an import, the address written with an import's name", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := start(t, map[string]string{
			"calc/store.go":       "package calc\n\nimport \"context\"\n\n// Store keeps values.\ntype Store interface {\n\tPut(context.Context, string) error\n}\n\n// Mem is a Store in memory.\ntype Mem struct{ last string }\n\n// Put keeps key.\nfunc (m *Mem) Put(_ context.Context, key string) error { m.last = key; return nil }\n",
			"mocks/mock_store.go": "// Code generated by mockery; DO NOT EDIT.\n\npackage mocks\n\nimport \"context\"\n\n// MockStore is a Store.\ntype MockStore struct{ F any }\n\n// Put calls F.\nfunc (_m *MockStore) Put(ctx context.Context, key string) error {\n\tif f, ok := _m.F.(func(context.Context, string) error); ok {\n\t\treturn f(ctx, key)\n\t}\n\treturn nil\n}\n",
			"cmd/other/keep.go":   "package main\n\nimport (\n\t\"context\"\n\n\tstore \"example.com/tiny/calc\"\n)\n\n// Keep puts key in s.\nfunc Keep(s store.Store, key string) error { return s.Put(context.Background(), key) }\n",
		})
		r := e.jk(dir, "code", "signature", "store.Store.Put", "ctx", "key", "at time.Time <- time.Now()")
		if r.code != 0 || !containsInOrder(r.stdout, "Changed the parameters of store.Store.Put (calc.Store.Put) to (context.Context, string, at time.Time): 3 declarations and 1 call in 3 files.",
			`Imported "time" in 3 files`, "Generated file edited", "mocks/mock_store.go", "Checked by JumpKick") {
			t.Fatalf("signature: %s\n%s", r, e.jkdLogTail())
		}
		for p, want := range map[string][]string{
			"calc/store.go":       {"Put(context.Context, string, time.Time) error", "func (m *Mem) Put(_ context.Context, key string, at time.Time) error", "\"context\"\n\t\"time\"\n)"},
			"mocks/mock_store.go": {"Put(ctx context.Context, key string, at time.Time) error", "(func(context.Context, string, time.Time) error)", "return f(ctx, key, at)"},
			"cmd/other/keep.go":   {"s.Put(context.Background(), key, time.Now())", "\"context\"\n\t\"time\"\n"},
		} {
			s := src(t, dir, p)
			for _, w := range want {
				if !strings.Contains(s, w) {
					t.Errorf("%s lacks %q:\n%s", p, w, s)
				}
			}
		}
	})

	// The agent bench's wp-logstore-ctx in small, over MCP in one call: a context added to every
	// method of a service interface, its implementation and generated mock; callers with a context
	// of their own pass it (a web framework's context, which is one, by the stated alternative), a
	// helper with none is given it and its handler passes the handler's, a goroutine's literal and
	// an RPC method nothing calls get the placeholder, and the test keeps compiling.
	t.Run("a context through an interface, its implementation and mock, handlers and a helper, in one call over MCP", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := start(t, map[string]string{
			"logsvc/service.go":            "package logsvc\n\n// Service keeps steps' logs.\ntype Service interface {\n\tFind(step int) (string, error)\n\tDelete(step int) error\n}\n",
			"logsvc/file.go":               "package logsvc\n\n// File keeps logs in files.\ntype File struct{}\n\n// Find reads step's log.\nfunc (File) Find(step int) (string, error) { return \"\", nil }\n\n// Delete removes step's log.\nfunc (File) Delete(step int) error { return nil }\n",
			"logsvc/mocks/mock_service.go": "// Code generated by mockery; DO NOT EDIT.\n\npackage mocks\n\n// MockService is a Service.\ntype MockService struct{ Err error }\n\n// Find returns Err.\nfunc (m *MockService) Find(step int) (string, error) { return \"\", m.Err }\n\n// Delete returns Err.\nfunc (m *MockService) Delete(step int) error { return m.Err }\n",
			"web/web.go":                   "package web\n\nimport \"context\"\n\n// Context is a request's, and a context.\ntype Context struct {\n\tcontext.Context\n\tStep int\n}\n",
			"api/api.go":                   "package api\n\nimport (\n\t\"context\"\n\n\t\"example.com/tiny/logsvc\"\n\t\"example.com/tiny/web\"\n)\n\n// S is the log service.\nvar S logsvc.Service = logsvc.File{}\n\n// Update reads step's log.\nfunc Update(ctx context.Context, step int) error {\n\t_, err := S.Find(step)\n\treturn err\n}\n\n// Get serves a log.\nfunc Get(c *web.Context) {\n\t_, _ = S.Find(c.Step)\n}\n\n// Routes are the handlers.\nvar Routes = []func(*web.Context){Get, Del}\n\nfunc deleteAll(step int) error {\n\tgo func() { _ = S.Delete(step + 1) }()\n\treturn S.Delete(step)\n}\n\n// Del deletes a log.\nfunc Del(c *web.Context) {\n\t_ = deleteAll(c.Step)\n}\n\n// Server is called by a runtime, by name.\ntype Server struct{}\n\n// Find reads step's log.\nfunc (Server) Find(step int, out *string) (err error) {\n\t*out, err = S.Find(step)\n\treturn err\n}\n",
			"api/api_test.go":              "package api\n\nimport (\n\t\"testing\"\n\n\t\"example.com/tiny/logsvc/mocks\"\n)\n\nfunc TestFind(t *testing.T) {\n\tS = &mocks.MockService{}\n\tif _, err := S.Find(1); err != nil {\n\t\tt.Fatal(err)\n\t}\n}\n",
		})
		c := e.mcpFor(t, dir)
		c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
			"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
		c.notify("notifications/initialized")
		out, isErr := c.tool("signature", map[string]any{
			"address": "logsvc.Service.Find, logsvc.Service.Delete", "params": []string{"ctx context.Context <- ctx else c", "..."},
			"propagate": true, "dir": dir})
		if isErr || !containsInOrder(out, "Changed the parameters of logsvc.Service.Find", "Threaded through api.deleteAll",
			"Passed for ctx:", "context.TODO() at", "in api.Server.Find (a method, which may satisfy an interface checked only at run time; the facts cannot show it satisfies none)", "Checked by JumpKick", "Tests not run: a change of parameters may change behaviour; build() runs them.", "Left: regenerating the generated files above; ") ||
			strings.Contains(out, "uncalled=") {
			t.Fatalf("signature: %v\n%s\n%s", isErr, out, e.jkdLogTail())
		}
		for p, want := range map[string][]string{
			"logsvc/service.go":            {"Find(ctx context.Context, step int) (string, error)", "Delete(ctx context.Context, step int) error", "import \"context\""},
			"logsvc/file.go":               {"func (File) Find(ctx context.Context, step int) (string, error)", "func (File) Delete(ctx context.Context, step int) error"},
			"logsvc/mocks/mock_service.go": {"func (m *MockService) Find(ctx context.Context, step int) (string, error)"},
			"api/api.go": {"func Update(ctx context.Context, step int) error {\n\t_, err := S.Find(ctx, step)", "_, _ = S.Find(c, c.Step)",
				"func deleteAll(ctx context.Context, step int) error {\n\tgo func() { _ = S.Delete(context.TODO(), step + 1) }()\n\treturn S.Delete(ctx, step)",
				"_ = deleteAll(c, c.Step)", "*out, err = S.Find(context.TODO(), step)"},
			"api/api_test.go": {"S.Find(context.TODO(), 1)", "\"context\"\n"},
		} {
			s := src(t, dir, p)
			for _, w := range want {
				if !strings.Contains(s, w) {
					t.Errorf("%s lacks %q:\n%s", p, w, s)
				}
			}
		}
		if r := e.jk(dir, "build"); r.code != 0 {
			t.Errorf("build after: %s", r)
		}
		// Asked again, uncalled=true said: the RPC method is a method, which may satisfy an
		// interface checked only at run time, so it keeps its parameters; every other call passes a
		// context already, so nothing is edited.
		out, isErr = c.tool("signature", map[string]any{
			"address": "logsvc.Service.Find, logsvc.Service.Delete", "params": []string{"ctx context.Context <- ctx else c", "..."},
			"propagate": true, "uncalled": true, "dir": dir})
		if !isErr || !strings.Contains(out, "already declares these parameters, and no call passes other arguments") {
			t.Fatalf("signature again with uncalled: %v\n%s\n%s", isErr, out, e.jkdLogTail())
		}
		if s := src(t, dir, "api/api.go"); !strings.Contains(s, "func (Server) Find(step int, out *string) (err error) {") {
			t.Errorf("api/api.go threaded Server.Find:\n%s", s)
		}
	})

	// A rest parameter redeclared as a slice takes the slice of each call's arguments, a spread one
	// as it is (JK-R4V5D).
	t.Run("a rest parameter to a slice, by its name without dots: each call passes the slice", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := start(t, map[string]string{
			"calc/join.go":      "package calc\n\nimport \"strings\"\n\n// Join joins parts with sep.\nfunc Join(sep string, parts ...string) string { return strings.Join(parts, sep) }\n",
			"cmd/other/join.go": "package main\n\nimport \"example.com/tiny/calc\"\n\n// Joined uses Join three ways.\nfunc Joined(xs []string) string {\n\treturn calc.Join(\",\", \"a\", \"b\") + calc.Join(\",\", xs...) + calc.Join(\",\")\n}\n",
		})
		r := e.jk(dir, "code", "signature", "calc.Join", "parts []string", "sep")
		if r.code != 0 || !strings.Contains(r.stdout, "Changed the parameters of calc.Join to (parts []string, sep string)") || !strings.Contains(r.stdout, "Checked by JumpKick") {
			t.Fatalf("signature: %s\n%s", r, e.jkdLogTail())
		}
		if s := src(t, dir, "cmd/other/join.go"); !strings.Contains(s, `calc.Join([]string{"a", "b"}, ",") + calc.Join(xs, ",") + calc.Join([]string{}, ",")`) {
			t.Errorf("join.go:\n%s", s)
		}
	})

	// The Go pack's facts relate MarshalJSON to encoding/json's Marshaler though calc imports
	// neither encoding/json nor anything that does; only the program's main does.
	t.Run("a method a library calls through its interface is refused, the interface named", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := start(t, map[string]string{
			"calc/doc.go":       "package calc\n\n// Doc is a document.\ntype Doc struct{ N int }\n\n// MarshalJSON writes the document.\nfunc (d Doc) MarshalJSON() ([]byte, error) { return []byte(\"{}\"), nil }\n",
			"cmd/other/json.go": "package main\n\nimport (\n\t\"encoding/json\"\n\n\t\"example.com/tiny/calc\"\n)\n\n// Encoded is a document's JSON.\nfunc Encoded() ([]byte, error) { return json.Marshal(calc.Doc{N: 1}) }\n",
		})
		before := src(t, dir, "calc/doc.go")
		r := e.jk(dir, "code", "signature", "calc.Doc.MarshalJSON", "pretty bool <- false")
		if r.code == 0 || !containsInOrder(r.stdout+r.stderr, "Nothing was edited: Doc.MarshalJSON() overrides or implements encoding/json", ".Marshaler.MarshalJSON(), which is outside the workspace",
			"would stop calling it", "Try:", "usages") {
			t.Fatalf("signature: %s\n%s", r, e.jkdLogTail())
		}
		if src(t, dir, "calc/doc.go") != before {
			t.Errorf("doc.go was edited")
		}
	})

	t.Run("a function value is not done; the build fails and every file is restored", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := start(t, map[string]string{"cmd/other/value.go": "package main\n\nimport \"example.com/tiny/calc\"\n\nvar mul func(int, int) int = calc.Mul\n"})
		before := src(t, dir, "calc/calc.go")
		r := e.jk(dir, "code", "signature", "calc.Mul", "a", "b", "c int <- 1")
		if r.code == 0 || !containsInOrder(r.stdout+r.stderr, "Nothing was kept", "every file was restored", "cmd/other/value.go:5  used as a value") {
			t.Fatalf("signature: %s\n%s", r, e.jkdLogTail())
		}
		if src(t, dir, "calc/calc.go") != before {
			t.Errorf("calc.go was not restored")
		}
	})
}

// shellWords splits a command line as a POSIX shell does for the words jk's answers print: plain
// words, and single-quoted ones ('\” for a quote inside).
func shellWords(t *testing.T, line string) []string {
	t.Helper()
	var out []string
	var w strings.Builder
	in, started := false, false
	for i := 0; i < len(line); i++ {
		switch ch := line[i]; {
		case ch == '\'':
			in, started = !in, true
		case ch == '\\' && !in && i+1 < len(line):
			i++
			w.WriteByte(line[i])
		case ch == ' ' && !in:
			if started {
				out = append(out, w.String())
				w.Reset()
				started = false
			}
		default:
			w.WriteByte(ch)
			started = true
		}
	}
	if in {
		t.Fatalf("an unclosed quote in %q", line)
	}
	if started {
		out = append(out, w.String())
	}
	return out
}
