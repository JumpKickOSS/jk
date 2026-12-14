package e2e

import (
	"os"
	"path/filepath"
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
		r := e.jk(dir, "code", "signature", "Util.build", "n", "alias: string[] <- [alias]", "opts?: { j?: string }", "--no-check")
		if r.code != 0 || !strings.Contains(r.stdout, "Changed the parameters of Util.build to (n: number, alias: string[], opts?: { j?: string }): 1 declaration and 2 calls in 2 files.") ||
			!strings.Contains(r.stdout, "Checked by JumpKick: the project type-checks: the TypeScript host checked again the 2 files the change can reach, of 3; the compiler finds Util.build used at every site it was") {
			t.Fatalf("signature: %s\n%s", r, e.jkdLogTail())
		}
		has(t, dir, "src/lib.ts", []string{"    n: number,\n    alias: string[],\n    opts?: { j?: string }\n  ): string {"}, []string{"...alias"})
		has(t, dir, "src/use.ts", []string{`Util.build(1, ["x", "y"], undefined)`, "Util.build(\n  2,\n  [\"z\"],\n  { j: \"-\" },\n)"}, nil)
	})

	t.Run("an interface method with its implementation and the calls through both, over MCP", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := built(t, "family")
		c := e.mcpFor(t, dir)
		c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
			"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
		c.notify("notifications/initialized")
		out, isErr := c.tool("signature", map[string]any{"address": "Joiner.join", "params": []string{"parts: string[] <- [parts]", "sep"}, "dir": dir, "check": false})
		if isErr || !strings.Contains(out, "2 declarations and 2 calls in 2 files") || !strings.Contains(out, "With it (overrides): Plain.join().") || !strings.Contains(out, "new_sha ") {
			t.Fatalf("signature: %v\n%s", isErr, out)
		}
		has(t, dir, "src/lib.ts", []string{"  join(parts: string[], sep: string): string;", "  join(parts: string[], sep: string): string {"}, []string{"...parts"})
		has(t, dir, "src/use.ts", []string{`j.join(["p", "q"], ", ") + new Plain().join(["r"], "/")`}, nil)
	})

	t.Run("a parameter added with a default: the value use is listed as not done and the change kept", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := built(t, "value")
		r := e.jk(dir, "code", "signature", "src/lib.area", "w", "h", "scale = 1 <- 1", "--no-check")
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
		r := e.jk(dir, "code", "signature", "src/lib.area", "w", "h", "scale: number <- 2", "--no-check")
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
		r := e.jk(dir, "code", "signature", "label", "opts", "bits: string[] <- [bits]", "--no-check")
		if r.code == 0 || !containsInOrder(r.stdout+r.stderr, `opts is a new parameter; say what every call passes for it`, "label declares (keep one by its name or position):",
			"1  { max }: { max: number }  (no name: give 1 or { max })", "2  ...bits: string[]") {
			t.Fatalf("signature: %s", r)
		}
		r = e.jk(dir, "code", "signature", "label", "opts: { max: number } <- opts", "bits: string[] <- [bits]", "--no-check")
		if r.code == 0 || !strings.Contains(r.stdout+r.stderr, `the argument "opts" reads opts, the new parameter itself, which 1 file whose calls would pass it cannot see (src/use.ts).`) {
			t.Fatalf("signature: %s", r)
		}
		if read(t, filepath.Join(dir, "src", "lib.ts")) != lib {
			t.Errorf("a refusal edited lib.ts")
		}
		r = e.jk(dir, "code", "signature", "label", "1", "bits: string[] <- [bits]", "--no-check")
		if r.code != 0 || !containsInOrder(r.stdout, "1 declaration and 1 call in 2 files", "Checked by JumpKick", "Nothing is left: the compiler finds every declaration and call it found before, each edited.") {
			t.Fatalf("signature: %s\n%s", r, e.jkdLogTail())
		}
		has(t, dir, "src/lib.ts", []string{"export function label({ max }: { max: number }, bits: string[]): string {"}, nil)
		has(t, dir, "src/use.ts", []string{`label({ max: 9 }, ["a", "b"])`}, nil)
	})

	t.Run("a parameter removed, and a new one refused without its argument", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := built(t, "removed")
		r := e.jk(dir, "code", "signature", "greet", "name", "loud: boolean", "--no-check")
		if r.code == 0 || !strings.Contains(r.stdout+r.stderr, `loud is a new parameter; say what every call passes for it: "loud: boolean <- <expression>"`) {
			t.Fatalf("signature: %s", r)
		}
		r = e.jk(dir, "code", "signature", "greet", "name", "--no-check")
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

	t.Run("a Go workspace's AGENTS.md section names it, in its one-request form", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := start(t, nil)
		if r := e.jk(dir, "agents", "--all"); r.code != 0 {
			t.Fatalf("jk agents --all: %s", r)
		}
		if guide := src(t, dir, "AGENTS.md"); !strings.Contains(guide, "`call(tool=\"signature\",args={address,params:[") {
			t.Errorf("AGENTS.md lacks the signature line:\n%s", guide)
		}
	})

	t.Run("a parameter added to a function of grouped parameters, at every call across packages and in its test", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := start(t, nil)
		r := e.jk(dir, "code", "signature", "calc.Add", "a", "b", "c int <- 0", "--no-check")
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
		r := e.jk(dir, "code", "signature", "Shape.Area", "base int <- 0", "scale", "--no-check")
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
		r := e.jk(dir, "code", "signature", "store.Store.Put", "ctx", "key", "at time.Time <- time.Now()", "--no-check")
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

	t.Run("a function value is not done; the build fails and every file is restored", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := start(t, map[string]string{"cmd/other/value.go": "package main\n\nimport \"example.com/tiny/calc\"\n\nvar mul func(int, int) int = calc.Mul\n"})
		before := src(t, dir, "calc/calc.go")
		r := e.jk(dir, "code", "signature", "calc.Mul", "a", "b", "c int <- 1", "--no-check")
		if r.code == 0 || !containsInOrder(r.stdout+r.stderr, "Nothing was kept", "every file was restored", "cmd/other/value.go:5  used as a value") {
			t.Fatalf("signature: %s\n%s", r, e.jkdLogTail())
		}
		if src(t, dir, "calc/calc.go") != before {
			t.Errorf("calc.go was not restored")
		}
	})
}
