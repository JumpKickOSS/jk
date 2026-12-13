package nodepack

import (
	"context"
	"slices"
	"testing"
	"time"
)

// typeKeysFixture names a class's members by string literal types: Pick's keys (alone and in a
// union), an indexed access, a generic of the project's own constrained to keyof, and Omit, whose
// keys may be any key.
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
`,
}

// A string literal type that names a property (a key of Pick or of a generic constrained to
// keyof, an indexed access) is a lead to it, as a string key is: rename lists it, and the check
// rejects the old name if it stays. Omit's keys name nothing. On each compiler.
func TestTSHostFactsTypeKeys(t *testing.T) { forEachCompiler(t, testTSHostFactsTypeKeys) }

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
	want := []string{"reference@10:27 inferred", "reference@11:56 inferred", "reference@5:28 inferred", "reference@6:28 inferred", "reference@7:22 inferred", "write@11:22"}
	if got := refsTo(keys, sym+"Col#getValue()."); !slices.Equal(got, want) {
		t.Errorf("references to Col.getValue: %q, want %q", got, want)
	}
	if got := refsTo(keys, sym+"Col#other."); !slices.Equal(got, []string{"reference@6:41 inferred"}) {
		t.Errorf("references to Col.other: %q", got)
	}
}
