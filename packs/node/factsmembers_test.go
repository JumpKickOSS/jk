package nodepack

import (
	"context"
	"slices"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
)

// A property is related to the one it implements however each is written (accessors, a constructor's
// parameter, an optional member, a function kept in one), the accessors of a literal name the
// property of the type it is written for, and the members the language calls by name have the
// library's as what they override.
func TestTSHostFactsMemberFamilies(t *testing.T) {
	t.Parallel()
	forEachCompiler(t, func(t *testing.T, dir, _ string) {
		write(t, dir, map[string]string{"src/m.ts": `export interface Shape { size: number; name?: string; area(): number }
export class Acc implements Shape {
  #s = 1;
  get size() { return this.#s; }
  set size(v: number) { this.#s = v; }
  constructor(public name?: string) {}
  area = () => this.size;
}
export class Sub extends Acc {
  toJSON() { return { n: this.name }; }
  toString() { return "sub"; }
  static valueOf() { return 1; }
}
export const lit: Shape = { get size() { return 1; }, set size(v) {}, area() { return 1; } };
`})
		h := startTSHost(t, 512)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		res, err := h.extract(ctx, dir, "package.json", "src/m.ts")
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Diagnostics) > 0 {
			t.Fatalf("diagnostics on a project that compiles: %+v", res.Diagnostics)
		}
		f := decodeFacts(t, res)["src/m.ts"]
		const m = "ts . . . `src/m`/"
		for to, want := range map[string][]string{
			m + "Shape#size.":   {"overrides@4:7", "overrides@5:7", "write@14:33", "write@14:59"},
			m + "Shape#name.":   {"overrides@6:22"},
			m + "Shape#area().": {"overrides@7:3", "write@14:71"},
		} {
			if got := refsTo(f, to); !slices.Equal(got, want) {
				t.Errorf("%s: %q, want %q", to, got, want)
			}
		}
		var called []string
		for _, r := range f.Refs {
			s, err := graph.ParseSymbol(r.To)
			if err == nil && s.Package == "typescript" && r.Rel == graph.RelOverrides {
				called = append(called, r.From+" > "+s.Qualified())
			}
		}
		slices.Sort(called)
		if want := []string{m + "Sub#toJSON(). > lib/lib.es5.JSON.stringify", m + "Sub#toString(). > lib/lib.es5.Object.toString"}; !slices.Equal(called, want) {
			t.Errorf("called by the language: %q, want %q", called, want)
		}
		if d := declOf(f, m+"Shape#size."); d == nil || d.Subkind != "type-member" {
			t.Errorf("Shape.size: %+v", d)
		}
	})
}
