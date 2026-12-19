package nodepack

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/protocol"
)

// proofFixture is a class whose method is used by a call (use.ts) and, without its name, by a
// structural assignment to an interface another file declares (duck.ts), and a module none of them
// reaches (far.ts).
var proofFixture = map[string]string{
	"tsconfig.json": `{"compilerOptions":{"strict":true,"target":"ES2022","module":"ESNext","moduleResolution":"Bundler","types":[],"noEmit":true},"include":["src"]}`,
	"src/shape.ts":  "export class Shape {\n  area(): number {\n    return 1;\n  }\n}\n",
	"src/use.ts":    "import { Shape } from \"./shape\";\nexport const a: number = new Shape().area();\n",
	"src/duck.ts":   "import { Shape } from \"./shape\";\ninterface HasArea {\n  area(): number;\n}\nexport const h: HasArea = new Shape();\n",
	"src/far.ts":    "export const far = 1;\n",
}

// at is the edit replacing the nth (from 0) occurrence of old on line (1-based) of text with new.
func at(t *testing.T, path, text string, line int, old, new string, nth int) protocol.SpanEdit {
	t.Helper()
	l := strings.Split(text, "\n")[line-1]
	col := -1
	for i, from := 0, 0; i <= nth; i++ {
		j := strings.Index(l[from:], old)
		if j < 0 {
			t.Fatalf("%s:%d has no %q #%d", path, line, old, nth)
		}
		col, from = from+j, from+j+1
	}
	return protocol.SpanEdit{Path: path, Line: line, Col: col + 1, EndLine: line, EndCol: col + 1 + len(old), Old: old, New: new}
}

// The host proves a change of files it holds the program of: a rename whose every use is edited
// is proven, the files it can reach checked again and no other; one that leaves a structural use
// unedited is refuted at that use, in a file it did not edit; an edit that moves lines keeps an
// error the tree had where it was, and says no new error rather than that the project
// type-checks; a new error in an edited line refutes. Each file is named as the project spells it,
// also where the compiler compares names without case.
func TestTSHostProof(t *testing.T) {
	t.Parallel()
	for _, fold := range []bool{false, true} {
		t.Run(fmt.Sprint("fold case ", fold), func(t *testing.T) { proveEdits(t, fold) })
	}
}

func proveEdits(t *testing.T, fold bool) {
	dir := linked(t, tsProject(t, 1, false))
	if err := os.RemoveAll(filepath.Join(dir, "src")); err != nil {
		t.Fatal(err)
	}
	write(t, dir, proofFixture)
	var env []string
	if fold {
		env = append(env, caseFolding(t))
	}
	h := startTSHost(t, 512, env...)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	shape, use, duck := proofFixture["src/shape.ts"], proofFixture["src/use.ts"], proofFixture["src/duck.ts"]
	rename := []protocol.SpanEdit{at(t, "src/shape.ts", shape, 2, "area", "size", 0), at(t, "src/use.ts", use, 2, "area", "size", 0)}
	const bad = "export const bad: string = 1;\n"
	for _, c := range []struct {
		name   string
		before map[string]string // written before the change, the host's program made from it
		edits  []protocol.SpanEdit
		want   string // verdict
		said   string // in a proven answer's Said, else in Why
	}{
		{"a structural use left as it was", nil, rename, protocol.ProofRefuted,
			"src/duck.ts:5 has an error it did not have: Property 'area' is missing in type 'Shape' but required in type 'HasArea'"},
		{"every use renamed", nil, append(rename, at(t, "src/duck.ts", duck, 3, "area", "size", 0)), protocol.ProofProven,
			"the project type-checks: the TypeScript host checked again the 3 files the change can reach, of 4"},
		{"a structural use in a file that spells neither name", map[string]string{
			"src/iface.ts": "export interface Sized {\n  area(): number;\n}\n",
			"src/duck2.ts": "import { Shape } from \"./shape\";\nimport type { Sized } from \"./iface\";\nexport const s: Sized = new Shape();\n",
		}, append(slices.Clone(rename), at(t, "src/duck.ts", duck, 3, "area", "size", 0)), protocol.ProofRefuted,
			"src/duck2.ts:3 has an error it did not have: Property 'area' is missing in type 'Shape' but required in type 'Sized'"},
		{"a parameter on lines of its own", map[string]string{"src/far.ts": "export const far = 1;\n" + bad},
			[]protocol.SpanEdit{at(t, "src/far.ts", "export const far = 1;\n", 1, "1", "[\n  1,\n]", 0)}, protocol.ProofProven,
			"no new error: the TypeScript host checked again the 1 file the change can reach, of 4"},
		{"a new error in an edited line", nil, []protocol.SpanEdit{at(t, "src/use.ts", use, 2, "number", "string", 0)}, protocol.ProofRefuted,
			"src/use.ts:2 has an error it did not have: Type 'number' is not assignable to type 'string'"},
	} {
		t.Run(c.name, func(t *testing.T) {
			write(t, dir, proofFixture)
			write(t, dir, c.before)
			defer func() {
				for p := range c.before {
					if _, ok := proofFixture[p]; !ok {
						_ = os.Remove(filepath.Join(dir, p))
					}
				}
				write(t, dir, proofFixture)
			}()
			// The tree before, as a check reads it: the host's program.
			if _, _, err := h.check(ctx, dir, `{"op":"check"}`); err != nil {
				t.Fatal(err)
			}
			applyMove(t, dir, c.edits)
			pr := h.prove(ctx, dir, protocol.Change{Edits: c.edits})
			got := pr.Why
			if pr.Verdict == protocol.ProofProven {
				got = pr.Said
			}
			if pr.Verdict != c.want || !strings.Contains(got, c.said) {
				t.Fatalf("proof %+v, want %s with %q", pr, c.want, c.said)
			}
		})
	}

	// A host that holds no program (ended while idle, or that gave its programs back) makes the tree
	// before from the disk with the edits undone.
	write(t, dir, proofFixture)
	cold := startTSHost(t, 512, env...)
	all := append(slices.Clone(rename), at(t, "src/duck.ts", duck, 3, "area", "size", 0))
	applyMove(t, dir, all)
	if pr := cold.prove(ctx, dir, protocol.Change{Edits: all}); pr.Verdict != protocol.ProofProven || !strings.Contains(pr.Said, "no new error: the TypeScript host checked again the 3 files the change can reach, of 4") {
		t.Fatalf("a cold host: %+v", pr)
	}
	write(t, dir, proofFixture)
	applyMove(t, dir, rename)
	if pr := cold.prove(ctx, dir, protocol.Change{Edits: rename}); pr.Verdict != protocol.ProofRefuted {
		t.Fatalf("a cold host, a use left: %+v", pr)
	}

	// Refuted, the change is restored by jkd and tried again with more: the host proves the second
	// from the tree before, as it did the first, with no check between; it still knows the project
	// type-checked. An exact pass between the two changes neither: the graph's refresh, queued behind
	// the first proof on a loaded machine, reads the tree with the second try's edits, and passes
	// over the errors of the files they reach (CI run 49419575797 said "no new error" there). Nor
	// does one that reads the restored tree, before the second try is written (the refresh jkd
	// starts once it restored the first; the proof waits for the host's slot behind it).
	for _, pass := range []string{"none", "of the second try", "of the restored tree"} {
		write(t, dir, proofFixture)
		if _, _, err := h.check(ctx, dir, `{"op":"check"}`); err != nil {
			t.Fatal(err)
		}
		applyMove(t, dir, rename)
		if pr := h.prove(ctx, dir, protocol.Change{Edits: rename}); pr.Verdict != protocol.ProofRefuted {
			t.Fatalf("the first try (a pass between: %s): %+v", pass, pr)
		}
		write(t, dir, proofFixture)
		extract := func() {
			if _, err := h.extract(ctx, dir, "src/shape.ts", "src/use.ts", "src/duck.ts", "src/far.ts"); err != nil {
				t.Fatal(err)
			}
		}
		if pass == "of the restored tree" {
			extract()
		}
		applyMove(t, dir, all)
		if pass == "of the second try" {
			extract()
		}
		if pr := h.prove(ctx, dir, protocol.Change{Edits: all}); pr.Verdict != protocol.ProofProven ||
			!strings.Contains(pr.Said, "the project type-checks: the TypeScript host checked again the 3 files the change can reach, of 4") {
			t.Fatalf("the second try (a pass between: %s): %+v", pass, pr)
		}
	}
}

// What the proof reads of edits: the text before with them applied, the text after with them
// undone, and each line before or after them mapped to the same line on the other side, a line an
// edit spans to that edit.
func TestTSHostProofLines(t *testing.T) {
	t.Parallel()
	script := `const { applied, undone, lineMap } = require(process.argv[1]);
const es = [
  { line: 2, col: 5, endLine: 2, endCol: 8, old: 'old', new: 'a\nb\nc' },
  { line: 4, col: 1, endLine: 5, endCol: 3, old: 'x\nyy', new: 'z' },
];
const before = 'one\nab  old!\nthree\nx\nyy tail\nsix\n';
const after = applied(before, es);
const b = lineMap(before, es, 'before');
const a = lineMap(after, es, 'after');
console.log(JSON.stringify({ after, before: [1, 2, 3, 4, 5, 6].map(b), after_: [1, 2, 3, 4, 5, 6, 7].map(a),
  wrong: applied(before, [{ line: 1, col: 1, endLine: 1, endCol: 4, old: 'two', new: '2' }]) === undefined,
  bytes: applied('é = old;\n', [{ line: 1, col: 6, endLine: 1, endCol: 9, old: 'old', new: 'new' }]),
  undone: undone(after, es) === before, notThere: undone(before, es) === undefined,
  undoneBytes: undone('é = new;\n', [{ line: 1, col: 6, endLine: 1, endCol: 9, old: 'old', new: 'new' }]) }));
`
	node := needNodeOnPath(t)
	host, err := writeTSHost(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b, err := exec.Command(node, "-e", script, filepath.Join(filepath.Dir(host), "proof.cjs")).Output()
	if err != nil {
		t.Fatal(err)
	}
	out := strings.TrimSpace(string(b))
	want := `{"after":"one\nab  a\nb\nc!\nthree\nz tail\nsix\n","before":["1","e0","3","e1","e1","6"],"after_":["1","e0","e0","e0","3","e1","6"],"wrong":true,"bytes":"é = new;\n","undone":true,"notThere":true,"undoneBytes":"é = old;\n"}`
	if out != want {
		t.Fatalf("got  %s\nwant %s", out, want)
	}
}
