package nodepack

import (
	"context"
	"slices"
	"testing"
	"time"
)

// typeKeysFixture names a class's members by string literal types: Pick's keys (alone and in a
// union), an indexed access (one key and a union), generics of the project's own constrained to
// keyof another argument and to keyof the class itself, and Omit, whose keys may be any key.
var typeKeysFixture = map[string]string{
	"tsconfig.json": `{"compilerOptions":{"strict":true,"target":"ES2022","module":"NodeNext","moduleResolution":"NodeNext","types":[],"outDir":"dist"},"include":["src"]}`,
	"src/keys.ts": `export class Col {
  getValue(): number { return 1; }
  other = 2;
}
export type P = Pick<Col, "getValue">;
export type U = Pick<Col, "getValue" | "other">;
export type I = Col["getValue"];
export type O = Omit<Col, "getValue">;
export type Own<T, K extends keyof T> = { [P in K]: T[P] };
export type W = Own<Col, "getValue">;
export const ctx = { getValue: () => 3 } as Pick<Col, "getValue">;
export type IU = Col["getValue" | "other"];
export type Sel<K extends keyof Col> = { [P in K]: Col[P] };
export type S = Sel<"other">;
`,
}

// A string literal type that names a property (a key of Pick or of a generic constrained to
// keyof, an indexed access) is an exact reference to it: the compiler checks it against the
// type's keys, so a rename edits it and its proof expects it. Omit's keys name nothing. On each
// compiler.
func TestTSHostFactsTypeKeys(t *testing.T) {
	t.Parallel()
	forEachCompiler(t, testTSHostFactsTypeKeys)
}

func testTSHostFactsTypeKeys(t *testing.T, dir, _ string) {
	write(t, dir, typeKeysFixture)
	h := startTSHost(t, 512)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := h.extract(ctx, dir, "package.json", "src/keys.ts")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Diagnostics) > 0 {
		t.Fatalf("diagnostics on a project that compiles: %+v", res.Diagnostics)
	}
	keys := decodeFacts(t, res)["src/keys.ts"]
	if keys == nil {
		t.Fatal("no fragment for src/keys.ts")
	}
	const sym = "ts . . . `src/keys`/"
	want := []string{"reference@10:27", "reference@11:56", "reference@12:23", "reference@5:28", "reference@6:28", "reference@7:22", "write@11:22"}
	if got := refsTo(keys, sym+"Col#getValue()."); !slices.Equal(got, want) {
		t.Errorf("references to Col.getValue: %q, want %q", got, want)
	}
	if got := refsTo(keys, sym+"Col#other."); !slices.Equal(got, []string{"reference@12:36", "reference@14:22", "reference@6:41"}) {
		t.Errorf("references to Col.other: %q", got)
	}
}
