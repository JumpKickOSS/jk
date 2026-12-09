package syntactic

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// goFacts extracts src at p/x.go and returns the fragment's global
// declarations (short symbol, tags), refs and mentions as strings.
func goFacts(t *testing.T, src string) (partial bool, decls, refs, mentions []string) {
	t.Helper()
	f := extract(t, testOptions, "p/x.go", []byte(src))
	for _, d := range f.Decls {
		if !strings.HasPrefix(d.Symbol, "local ") {
			s := short(d.Symbol)
			if len(d.Tags) > 0 {
				s += " " + strings.Join(d.Tags, ",")
			}
			decls = append(decls, s)
		} else {
			decls = append(decls, fmt.Sprintf("local %s %s ^%s", d.Name, d.Span, short(d.Parent)))
		}
	}
	return f.Files[0].Partial, decls, strs(f.Refs, refString), strs(f.Mentions, mentionString)
}

func TestGoBrokenFiles(t *testing.T) {
	for _, tc := range []struct {
		name               string
		src                string
		decls, refs, ments []string // must be present
		absent             []string // declarations that must not be
	}{
		{
			// A function whose opening brace is lost: go/parser ends it at
			// its signature; the statements after it are its body.
			name:  "lost opening brace",
			src:   "package p\n\nfunc F(x int) int\n\tif x > 0 {\n\t\treturn G(x)\n\t}\n\treturn 0\n}\n\nfunc G(v int) int { return v }\n",
			decls: []string{"F().", "G().", "local x 3:8-9 ^F()."},
			refs:  []string{"F(). -> G(). call 5:10-11"},
		},
		{
			// A lost closing brace: the next declaration starts in column 1,
			// so it is read on its own and keeps its facts.
			name:  "lost closing brace",
			src:   "package p\n\nfunc F(x int) int {\n\tif x > 0 {\n\t\treturn G(x)\n\t}\n\treturn 0\n\nfunc G(v int) int { return H(v) }\n\nfunc H(v int) int { return v }\n",
			decls: []string{"F().", "G().", "H()."},
			refs:  []string{"F(). -> G(). call 5:10-11", "G(). -> H(). call 9:28-29"},
		},
		{
			// A stray brace closes F early: what follows is still F's (an
			// indented var is a local, not a package-level variable).
			name:   "stray closing brace",
			src:    "package p\n\nfunc F(x int) int {\n\tif x > 0 {\n\t\tx++\n\t}}\n\tvar y = x\n\treturn G(y)\n}\n\nfunc G(v int) int { return v }\n",
			decls:  []string{"F().", "G().", "local y 7:6-7 ^F()."},
			refs:   []string{"F(). -> G(). call 8:9-10"},
			absent: []string{"y."},
		},
		{
			// Lines inside a raw string are not declarations.
			name:   "raw string",
			src:    "package p\n\nvar src = `\nfunc Fake() {}\ntype Bogus int\n`\n\nfunc Broken( {\n}\n\nfunc Next() {}\n",
			decls:  []string{"src.", "Next()."},
			absent: []string{"Fake().", "Bogus#"},
		},
		{
			name:  "broken parameter list",
			src:   "package p\n\nfunc (c *Cart) Add(x int, {\n\treturn\n}\n\ntype Cart struct{}\n",
			decls: []string{"Cart#Add().", "Cart#", "local c 3:7-8 ^Cart#Add()."},
		},
		{
			// A name of a const group the parser lost is declared from its
			// line.
			name:  "broken const group",
			src:   "package p\n\nconst (\n\tA = iota\n\tB  @@ %% ]] )) \"\n\tC\n)\n\nfunc F() {}\n",
			decls: []string{"A.", "B.", "C. recovered", "F()."},
		},
		{
			name:  "no package clause",
			src:   "func F() { G() }\n\nfunc G() {}\n",
			decls: []string{"F().", "G()."},
			refs:  []string{"F(). -> G(). call 1:12-13"},
		},
		{
			name:  "garbage between declarations",
			src:   "package p\n\nimport \"fmt\"\n\n@@ %% ]] ))\n\nfunc F() { fmt.Println(G()) }\n\nfunc G() int { return 1 }\n",
			decls: []string{"<pkg>", "F().", "G()."},
			refs:  []string{"F(). -> G(). call 7:24-25"},
			ments: []string{"F(). qualified fmt.Println call 7:16-23"},
		},
		{
			name:  "truncated",
			src:   "package p\n\ntype T struct{ A int }\n\nfunc F(t T) int {\n\tn := t.A\n\treturn G(n",
			decls: []string{"T#", "T#A.", "F().", "local n 6:2-3 ^F()."},
			ments: []string{"F(). member example.com/m/p.T#A read 6:9-10"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			partial, decls, refs, ments := goFacts(t, tc.src)
			if !partial {
				t.Error("a file with syntax errors is not marked partial")
			}
			contains(t, "declarations", decls, tc.decls)
			contains(t, "refs", refs, tc.refs)
			contains(t, "mentions", ments, tc.ments)
			for _, a := range tc.absent {
				if slices.Contains(decls, a) {
					t.Errorf("declares %s: %v", a, decls)
				}
			}
		})
	}
}

// A large broken Go file is read whole and fast: every declaration is kept
// and the file is marked partial for its syntax error alone.
func TestGoBrokenLargeFile(t *testing.T) {
	// The same file whole, extracted first under the same conditions: the broken one is held to
	// a multiple of it, so a loaded machine (CI's four vCPUs beside a nested e2e suite: 2.7 and
	// 4.2 s against 0.15 s here) slows both alike, and an error recovery gone superlinear still
	// fails. Under the race detector, which slows the parser tenfold and unevenly, only what is
	// read from a smaller file is checked: the timing is the run without it.
	n := 3000
	if raceEnabled {
		n = 300
	}
	var whole time.Duration
	if !raceEnabled {
		start := time.Now()
		extract(t, Options{Deadline: 20 * time.Millisecond}, "big/big.go", wholeGo(n))
		whole = time.Since(start)
	}
	src := brokenGo(n)
	start := time.Now()
	f := extract(t, Options{Deadline: 20 * time.Millisecond}, "big/big.go", src)
	took := time.Since(start)
	if !f.Files[0].Partial {
		t.Error("broken file not marked partial")
	}
	types, methods := 0, 0
	for _, d := range f.Decls {
		switch {
		case strings.HasPrefix(d.Signature, "type T"):
			types++
		case strings.HasPrefix(d.Signature, "func (t *T") && len(d.Tags) == 0:
			methods++
		}
	}
	if types != n || methods != n {
		t.Errorf("%d types and %d methods read from the trees, want %d each", types, methods, n)
	}
	if bound := max(2*time.Second, 4*whole); !raceEnabled && took > bound {
		t.Errorf("extract took %v, bound %v (the whole file %v)", took, bound, whole)
	}
	t.Logf("%d bytes: %v (the whole file %v), %d declarations", len(src), took, whole, len(f.Decls))
}

// Positions are 1-based lines and byte columns of the file as written:
// //line directives do not move them, and a multi-byte rune counts its
// bytes.
func TestGoPositions(t *testing.T) {
	src := "package p\n\n//line other.go:100\nfunc F() { _ = \"ééé\"; G() }\n\nfunc G() {}\n"
	partial, decls, refs, _ := goFacts(t, src)
	if partial {
		t.Error("valid file marked partial")
	}
	col := bytes.Index([]byte(strings.Split(src, "\n")[3]), []byte("G()")) + 1
	contains(t, "refs", refs, []string{fmt.Sprintf("F(). -> G(). call 4:%d-%d", col, col+1)})
	contains(t, "declarations", decls, []string{"F().", "G()."})
	f := extract(t, testOptions, "p/x.go", []byte(src))
	for _, d := range f.Decls {
		if d.Name == "F" && (d.Span.String() != "4:6-7" || d.Extent.String() != "4:1-31") {
			t.Errorf("F at %s extent %s", d.Span, d.Extent)
		}
	}
}

// Valid files: the empty file and odd input still give a valid fragment;
// a valid file is never partial.
func TestGoValidNotPartial(t *testing.T) {
	for _, src := range []string{"package p\n", "package p\n\nfunc init() {}\n", "// doc\npackage p_test\n"} {
		if partial, _, _, _ := goFacts(t, src); partial {
			t.Errorf("%q marked partial", src)
		}
	}
}
