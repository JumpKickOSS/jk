package nodepack

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/protocol"
	"jumpkick.build/jk/protocol/graphwire"
)

// seedFixture is factsFixture (a class, re-exports, a namespace import, plain JavaScript) with a
// module nothing else imports (holes.ts) and a pair the move case moves one of (dates.ts, which
// when.ts imports).
var seedFixture = func() map[string]string {
	out := maps.Clone(factsFixture)
	out["tsconfig.json"] = `{"compilerOptions":{"strict":true,"target":"ES2022","module":"NodeNext","moduleResolution":"NodeNext","types":[],"allowJs":true,"noEmit":true},"include":["src"]}`
	out["src/dates.ts"] = "export function day(d: Date): string {\n  return String(d.getDate());\n}\n"
	out["src/when.ts"] = "import { day } from \"./dates.js\";\nexport const when: string = day(new Date());\n"
	return out
}()

// A host that has just started (ended while idle, trimmed, or never started on this daemon) takes
// the facts jkd holds of a file, without reading it, where they were read under the identity of
// the program it made first (protocol FactBasis) and nothing the file reads changed between that
// program and this pass's; it reads again every file the change reaches, every file once the
// options or the compiler changed, and none of what it holds under another identity. Each
// held digest here is made up, so a file answered by one was not read; every file's facts, read
// or held, are those a host with nothing held gives the same tree.
func TestTSHostFactsSeed(t *testing.T) {
	t.Parallel()
	dir := tsProject(t, 1, false)
	if err := os.RemoveAll(filepath.Join(dir, "src")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	write(t, dir, seedFixture)
	files := codeFiles(t, dir)
	first, err := startTSHost(t, 512).extract(ctx, dir, files...)
	if err != nil {
		t.Fatal(err)
	}
	held := rawByPath(t, first)
	if len(first.Bases) != 1 || first.Bases[0].ID == "" || !slices.Equal(slices.Sorted(slices.Values(first.Bases[0].Files)), files) {
		t.Fatalf("the first answer's bases %+v, want one naming %v", first.Bases, files)
	}
	basis := first.Bases[0].ID

	shapes, use := seedFixture["src/shapes.ts"], seedFixture["src/use.ts"]
	edits := func(es ...protocol.SpanEdit) func(t *testing.T, h *tsHost) {
		return func(t *testing.T, h *tsHost) {
			applyMove(t, dir, es)
			if pr := h.prove(ctx, dir, protocol.Change{Edits: es}); pr.Verdict != protocol.ProofProven {
				t.Fatalf("proof %+v", pr)
			}
		}
	}
	all := []string{"src/dates.ts", "src/holes.ts", "src/index.ts", "src/legacy.js", "src/shapes.ts", "src/use.ts", "src/when.ts"}
	for _, c := range []struct {
		name   string
		basis  string                        // under which the fragments are held ("": the first answer's)
		change func(t *testing.T, h *tsHost) // what the tree goes through on the host before the pass
		read   []string                      // the files the pass reads again
	}{
		{name: "nothing changed", change: func(*testing.T, *tsHost) {}},
		{name: "held under another identity", basis: "0123456789abcdef0123456789abcdef", change: func(*testing.T, *tsHost) {}, read: all},
		{name: "a body edit", change: edits(at(t, "src/use.ts", use, 9, `table["total"]`, `table["total"] * 2`, 0)), read: []string{"src/use.ts"}},
		{name: "a changed export: its importers, and theirs where a declaration file names it",
			change: edits(at(t, "src/shapes.ts", shapes, 13, "shapes: Shape[]", "shapes: Shape[], scale = 1", 0)),
			read:   []string{"src/index.ts", "src/legacy.js", "src/shapes.ts", "src/use.ts"}},
		{name: "a re-export retargeted: a file that did not change binds elsewhere",
			change: edits(at(t, "src/shapes.ts", shapes, 13, "export function total(", "export function total2(shapes: Shape[]): number {\n  return shapes.length;\n}\n\nexport function total(", 0),
				at(t, "src/index.ts", seedFixture["src/index.ts"], 2, "total as sum", "total2 as sum", 0)),
			read: []string{"src/index.ts", "src/legacy.js", "src/shapes.ts", "src/use.ts"}},
		{name: "a moved file: it and its referrers", change: func(t *testing.T, h *tsHost) {
			mv := protocol.PathMove{From: "src/dates.ts", To: "src/time/dates.ts"}
			res, err := h.moveEdits(ctx, dir, mv)
			if err != nil {
				t.Fatal(err)
			}
			applyMove(t, dir, res.Edits, mv)
			if pr := h.prove(ctx, dir, protocol.Change{Edits: res.Edits, Moves: []protocol.PathMove{mv}}); pr.Verdict != protocol.ProofProven {
				t.Fatalf("proof %+v", pr)
			}
		}, read: []string{"src/time/dates.ts", "src/when.ts"}},
		{name: "other options", change: func(t *testing.T, _ *tsHost) {
			write(t, dir, map[string]string{"tsconfig.json": strings.Replace(seedFixture["tsconfig.json"], `"noEmit":true`, `"noEmit":true,"noImplicitOverride":true`, 1)})
		}, read: all},
		{name: "another compiler", change: func(t *testing.T, _ *tsHost) {
			// node_modules is the seed's tree by hard links: the manifest is replaced, never written through.
			pj := filepath.Join(dir, "node_modules", "typescript", "package.json")
			b, err := os.ReadFile(pj)
			if err != nil {
				t.Fatal(err)
			}
			var m map[string]any
			if err := json.Unmarshal(b, &m); err != nil {
				t.Fatal(err)
			}
			m["version"] = m["version"].(string) + "-jk"
			if b, err = json.Marshal(m); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(pj); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(pj, b, 0o644); err != nil {
				t.Fatal(err)
			}
		}, read: all},
	} {
		t.Run(c.name, func(t *testing.T) {
			write(t, dir, seedFixture)
			_ = os.RemoveAll(filepath.Join(dir, "src", "time"))
			pj := filepath.Join(dir, "node_modules", "typescript", "package.json")
			manifest, err := os.ReadFile(pj)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				write(t, dir, seedFixture)
				_ = os.RemoveAll(filepath.Join(dir, "src", "time"))
				if c.name == "another compiler" {
					_ = os.Remove(pj)
					if err := os.WriteFile(pj, manifest, 0o644); err != nil {
						t.Fatal(err)
					}
				}
			}()
			cold := startTSHost(t, 512)
			c.change(t, cold)
			now := codeFiles(t, dir)
			id := c.basis
			if id == "" {
				id = basis
			}
			made := map[string]string{} // a made-up digest for each held file
			hb := protocol.HeldBasis{ID: id, Files: map[string]string{}}
			for p := range held {
				sum := sha256.Sum256([]byte("made up " + p))
				made[p] = hex.EncodeToString(sum[:])
				hb.Files[p] = made[p]
			}
			got, err := cold.extractBased(ctx, dir, slices.Sorted(maps.Values(made)), []protocol.HeldBasis{hb}, now...)
			if err != nil {
				t.Fatal(err)
			}
			read := slices.Sorted(maps.Keys(rawByPath(t, got)))
			if !slices.Equal(read, c.read) {
				t.Errorf("read again %v, want %v (by digest %d)", read, c.read, len(got.Same))
			}
			for _, d := range got.Same {
				if !slices.Contains(slices.Collect(maps.Values(made)), d) {
					t.Errorf("answered by %s, which was not held", d)
				}
			}
			if len(got.Same)+len(read) != len(now) {
				t.Errorf("%d by digest and %d read of %d files", len(got.Same), len(read), len(now))
			}
			if len(got.Bases) != 1 || !slices.Equal(slices.Sorted(slices.Values(got.Bases[0].Files)), now) {
				t.Errorf("bases %+v, want one naming %v", got.Bases, now)
			}
			if c.name == "nothing changed" && got.Bases[0].ID != basis {
				t.Errorf("the same tree under basis %s, first %s", got.Bases[0].ID, basis)
			}
			// What a host holding nothing answers for the same tree: each file read again is that,
			// and each held one's first fragment is.
			fresh, err := startTSHost(t, 512).extract(ctx, dir, now...)
			if err != nil {
				t.Fatal(err)
			}
			want, mine := rawByPath(t, fresh), rawByPath(t, got)
			for _, p := range now {
				have, ok := mine[p]
				if !ok {
					have = held[p]
				}
				if string(have) != string(want[p]) {
					t.Errorf("%s (read again %v): its facts differ from a fresh host's\n%s\n%s", p, ok, have, want[p])
				}
			}
		})
	}
}

// The native compiler names no basis: a host that has just started reads every file.
func TestTSHostFactsSeedNative(t *testing.T) {
	t.Parallel()
	dir := seededProject(t, "ts", 1, false)
	if err := os.RemoveAll(filepath.Join(dir, "src")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	write(t, dir, seedFixture)
	files := codeFiles(t, dir)
	first, err := startTSHost(t, 512).extract(ctx, dir, files...)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Bases) != 0 || len(first.Fragments) != len(files) {
		t.Fatalf("%d fragments of %d files, bases %+v", len(first.Fragments), len(files), first.Bases)
	}
	hb := protocol.HeldBasis{ID: "0123456789abcdef0123456789abcdef", Files: map[string]string{}}
	var heldSums []string
	for p, raw := range rawByPath(t, first) {
		sum := sha256.Sum256(raw)
		hb.Files[p] = hex.EncodeToString(sum[:])
		heldSums = append(heldSums, hb.Files[p])
	}
	got, err := startTSHost(t, 512).extractBased(ctx, dir, heldSums, []protocol.HeldBasis{hb}, files...)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Same) != len(files) || len(got.Bases) != 0 {
		t.Errorf("a new host: %d by digest of %d (each read and found the same), bases %+v", len(got.Same), len(files), got.Bases)
	}
}

// codeFiles are the project's source files under src, workspace-relative, sorted.
func codeFiles(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(filepath.Join(dir, "src"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		out = append(out, filepath.ToSlash(rel))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

// rawByPath are an answer's fragments, each as it came, by the file it covers.
func rawByPath(t *testing.T, res protocol.ExtractResult) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	for _, raw := range res.Fragments {
		f, err := graphwire.Decode(raw)
		if err != nil {
			t.Fatal(err)
		}
		out[f.Files[0].Path] = raw
	}
	return out
}
