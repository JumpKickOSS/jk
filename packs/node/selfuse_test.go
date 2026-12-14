package nodepack

import (
	"context"
	"slices"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
)

// selfUseFixture holds uses of a declaration inside its own body: a method calling itself through
// this, through another receiver of its class and from a closure in its body, a function calling
// itself, an overloaded function calling itself, and a caller outside each.
var selfUseFixture = map[string]string{
	"tsconfig.json": `{"compilerOptions":{"strict":true,"target":"ES2022","module":"NodeNext","moduleResolution":"NodeNext","types":[],"outDir":"dist"},"include":["src"]}`,
	"src/chain.ts": `export class Link {
  next?: Link;
  depth(n: number): number {
    if (n <= 0) return 0;
    const other: Link = new Link();
    const later = () => this.depth(n - 2);
    return this.depth(n - 1) + other.depth(n - 1) + (this.next ? this.next.depth(n) : 0) + later();
  }
}

export function count(n: number): number {
  return n <= 0 ? 0 : 1 + count(n - 1);
}

export function pick(s: string): string;
export function pick(n: number): number;
export function pick(x: string | number): string | number {
  return typeof x === "string" ? pick(x.length) : x;
}
`,
	"src/use.ts": `import { Link, count, pick } from "./chain.js";

export function run(): number {
  return new Link().depth(3) + count(2) + pick(1);
}
`,
}

const symChain = "ts . . . `src/chain`/"

// A use of a declaration inside its own body is a use: the fragment records it, the linked graph
// keeps its edge and usages lists it, so a rename edits it. On each compiler.
func TestTSHostFactsSelfUses(t *testing.T) {
	t.Parallel()
	forEachCompiler(t, testTSHostFactsSelfUses)
}

func testTSHostFactsSelfUses(t *testing.T, dir, _ string) {
	write(t, dir, selfUseFixture)
	h := startTSHost(t, 512)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := h.extract(ctx, dir, "package.json", "src/chain.ts", "src/use.ts")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Diagnostics) > 0 {
		t.Fatalf("diagnostics on a project that compiles: %+v", res.Diagnostics)
	}
	frags := decodeFacts(t, res)
	chain := frags["src/chain.ts"]
	if chain == nil || frags["src/use.ts"] == nil {
		t.Fatalf("fragments: %v", slices.Sorted(mapKeys(frags)))
	}
	cases := []struct {
		sym   string
		facts []string // the references in chain.ts
		lines []int    // every line usages lists, both files
	}{
		// this.depth in a closure (6), this.depth, other.depth and this.next.depth (7).
		{symChain + "Link#depth().", []string{"call@6:30", "call@7:17", "call@7:38", "call@7:76"}, []int{4, 6, 7}},
		{symChain + "count().", []string{"call@12:27"}, []int{1, 4, 12}},
		{symChain + "pick().", []string{"call@18:34"}, []int{1, 4, 18}},
	}
	for _, c := range cases {
		if got := refsTo(chain, c.sym); !slices.Equal(got, c.facts) {
			t.Errorf("references to %s in chain.ts: %q, want %q", c.sym, got, c.facts)
		}
	}

	l := graph.NewLinker("")
	for _, f := range frags {
		if err := l.Put(f); err != nil {
			t.Fatal(err)
		}
	}
	g := l.Graph()
	for _, c := range cases {
		u := query.Usages(g, c.sym)
		var lines []int
		for _, s := range u.Sites {
			if !slices.Contains(lines, s.Span.Line()) {
				lines = append(lines, s.Span.Line())
			}
		}
		slices.Sort(lines)
		if !slices.Equal(lines, c.lines) {
			t.Errorf("usages of %s on lines %v, want %v (sites %+v)", c.sym, lines, c.lines, u.Sites)
		}
	}
}
