package nodepack

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"jumpkick.build/jk/protocol"
)

// unionFixture has a property read through a union whose members two files declare: the
// reference names each member's property, in the order the checker met the two types, which
// depends on what the checker resolved before (z.ts resolves B's type when it is walked).
var unionFixture = map[string]string{
	"src/a.ts": "export interface A {\n  p: number;\n  kind: \"a\";\n}\n",
	"src/b.ts": "export interface B {\n  p: number;\n  kind: \"b\";\n}\n",
	"src/u.ts": "import type { A } from \"./a.js\";\nimport type { B } from \"./b.js\";\n\nexport function f(u: A | B): number {\n  return u.p;\n}\n",
	"src/z.ts": "import type { B } from \"./b.js\";\n\nexport const zb: B = { p: 1, kind: \"b\" };\n",
}

// A file's fragment has one byte form whatever order the checker met its facts in: two hosts
// that walk the project's files in two orders write the union reader's fragment alike.
func TestTSHostFactsCanonical(t *testing.T) { forEachCompiler(t, testTSHostFactsCanonical) }

func testTSHostFactsCanonical(t *testing.T, dir, _ string) {
	write(t, dir, unionFixture)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	raw := func(files ...string) json.RawMessage {
		t.Helper()
		h := startTSHost(t, 512)
		res, err := h.extract(ctx, dir, files...)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range res.Fragments {
			f := decodeFacts(t, protocol.ExtractResult{Fragments: []json.RawMessage{r}})
			if f["src/u.ts"] != nil {
				if got := refsTo(f["src/u.ts"], "ts . . . `src/a`/A#p."); len(got) != 1 {
					t.Fatalf("u.ts reads A.p %v", got)
				}
				return r
			}
		}
		t.Fatal("no fragment of u.ts")
		return nil
	}
	first := raw("src/z.ts", "src/u.ts")
	second := raw("src/u.ts", "src/z.ts")
	if !bytes.Equal(first, second) {
		t.Errorf("u.ts's fragment differs with the order of the walk:\n%s\n%s", first, second)
	}
	if !slices.Equal(digests([]json.RawMessage{first}), digests([]json.RawMessage{second})) {
		t.Error("the digests differ")
	}
}
