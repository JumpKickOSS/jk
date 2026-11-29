// Command treesitter is the measured spike for the jkd syntactic tier: it
// checks github.com/odvcencio/gotreesitter on Java, Go, TypeScript and C#.
//
//	go run . check     # ERROR/MISSING nodes on valid files, declarations vs an oracle
//	go run . recover   # declarations kept after deliberate damage
//	go run . incr      # incremental reparse after a one-byte edit vs full parse
//	go run . mem       # heap retained by a parsed tree
//	go run . dump DIR  # every named node (type start end) per file, to diff against cgoref
//	go run . load      # first Language() call (blob decode) and first parse, per language
//
// The corpus is read from $TS_SPIKE_CORPUS (default /var/tmp/jkd-ts-spike/corpus).
package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	ts "github.com/odvcencio/gotreesitter"
	grammarruntime "github.com/odvcencio/gotreesitter/grammars/runtime"
)

func main() {
	mode := "check"
	if len(os.Args) > 1 {
		mode = os.Args[1]
	}
	switch mode {
	case "check":
		check()
	case "recover":
		recoverCheck()
	case "incr":
		incr()
	case "mem":
		mem()
	case "load":
		loadTimes()
	case "dump":
		dump(os.Args[2])
	default:
		fmt.Fprintln(os.Stderr, "usage: treesitter check|recover|incr|mem|load|dump DIR")
		os.Exit(2)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func parse(s spec, src []byte) *ts.Tree {
	return must(ts.NewParser(s.lang()).Parse(src))
}

// parseJavaTokenSource parses with the hand-written Java token source the
// grammars catalog registers, instead of the DFA lexer.
func parseJavaTokenSource(lang *ts.Language, src []byte) *ts.Tree {
	f := grammarruntime.TokenSourceFactory("java")
	if f == nil {
		return nil
	}
	return must(ts.NewParser(lang).ParseWithTokenSource(src, f(src, lang)))
}

func lineOf(src []byte, off uint32) int { return bytes.Count(src[:off], []byte{'\n'}) + 1 }

func snippet(src []byte, n *ts.Node) string {
	a, b := n.StartByte(), n.EndByte()
	if b-a > 60 {
		b = a + 60
	}
	return strings.ReplaceAll(string(src[a:b]), "\n", "⏎")
}

func check() {
	for _, s := range specs {
		lang := s.lang()
		q, err := ts.NewQuery(s.query, lang)
		if err != nil {
			fmt.Printf("%s: query error: %v\n", s.name, err)
			continue
		}
		for _, f := range s.files() {
			src := must(os.ReadFile(f))
			t0 := time.Now()
			tree := parse(s, src)
			dt := time.Since(t0)
			root := tree.RootNode()
			nErr, nMiss, first := problems(root, lang)
			t1 := time.Now()
			got := decls(q, tree, lang, src)
			qt := time.Since(t1)
			fmt.Printf("%-10s %-28s %7d B  parse %7.2fms  nodes %6d  ERROR %d  MISSING %d  hasError %v  stop=%v  decls %d (query %.2fms)\n",
				s.name, filepath.Base(f), len(src), ms(dt), countNodes(root), nErr, nMiss, root.HasError(),
				tree.ParseStopReason(), len(got), ms(qt))
			for _, n := range first {
				fmt.Printf("    problem %s at line %d: %q\n", n.Type(lang), lineOf(src, n.StartByte()), snippet(src, n))
			}
			if s.name == "java" {
				if jt := parseJavaTokenSource(lang, src); jt != nil {
					e, m, fs := problems(jt.RootNode(), lang)
					fmt.Printf("    java token source: ERROR %d MISSING %d", e, m)
					for _, n := range fs {
						fmt.Printf("  [%s line %d]", n.Type(lang), lineOf(src, n.StartByte()))
					}
					fmt.Println()
					jt.Release()
				}
			}
			if want, oracle := oracleDecls(s, f, src); want != nil {
				compare(oracle, got, want)
			}
			tree.Release()
		}
	}
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// oracleDecls returns the declarations an independent parser finds.
func oracleDecls(s spec, file string, src []byte) ([]string, string) {
	switch s.name {
	case "go":
		return goDecls(file, src), "go/parser"
	case "java":
		java := "java"
		if h := os.Getenv("JAVA_HOME"); h != "" {
			java = filepath.Join(h, "bin", "java")
		}
		out, err := exec.Command(java, "oracle/Count.java", file).Output()
		if err != nil {
			fmt.Println("    javac oracle unavailable:", err)
			return nil, ""
		}
		return lines(out), "javac"
	case "typescript":
		if os.Getenv("TS_LIB") == "" {
			fmt.Println("    tsc oracle skipped: TS_LIB unset")
			return nil, ""
		}
		out, err := exec.Command("node", "oracle/count.js", file).Output()
		if err != nil {
			fmt.Println("    tsc oracle unavailable:", err)
			return nil, ""
		}
		return lines(out), "tsc"
	case "csharp":
		return csharpRegex(src), "regex (rough)"
	}
	return nil, ""
}

func lines(b []byte) []string {
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}

func goDecls(file string, src []byte) []string {
	f, err := parser.ParseFile(token.NewFileSet(), file, src, parser.SkipObjectResolution)
	if err != nil {
		panic(err)
	}
	var out []string
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			out = append(out, "method\t"+d.Name.Name)
		case *ast.GenDecl:
			for _, sp := range d.Specs {
				if ts, ok := sp.(*ast.TypeSpec); ok {
					out = append(out, "type\t"+ts.Name.Name)
				}
			}
		}
	}
	return out
}

var (
	csType   = regexp.MustCompile(`(?m)^\s*(?:\[[^\]]*\]\s*)*(?:(?:public|private|protected|internal|static|sealed|abstract|partial|readonly|unsafe|ref|new)\s+)*(?:class|struct|interface|enum|record)\s+(\w+)`)
	csMethod = regexp.MustCompile(`(?m)^\s*(?:(?:public|private|protected|internal|static|virtual|override|abstract|sealed|unsafe|extern|async|new|readonly)\s+)+[\w<>\[\],.? ]+?\s+(\w+)\s*(?:<[^>]*>)?\s*\(`)
)

// csharpRegex is a rough line-based count: no C# parser is on this machine.
func csharpRegex(src []byte) []string {
	var out []string
	for _, m := range csType.FindAllSubmatch(src, -1) {
		out = append(out, "type\t"+string(m[1]))
	}
	for _, m := range csMethod.FindAllSubmatch(src, -1) {
		out = append(out, "method\t"+string(m[1]))
	}
	return out
}

// compare prints the multiset difference between tree-sitter and the oracle.
func compare(oracle string, got, want []string) {
	cnt := map[string]int{}
	for _, g := range got {
		cnt[g]++
	}
	for _, w := range want {
		cnt[w]--
	}
	var extra, missing []string
	for k, v := range cnt {
		for ; v > 0; v-- {
			extra = append(extra, k)
		}
		for ; v < 0; v++ {
			missing = append(missing, k)
		}
	}
	sort.Strings(extra)
	sort.Strings(missing)
	status := "MATCH"
	if len(extra)+len(missing) > 0 {
		status = "DIFF"
	}
	fmt.Printf("    vs %s: %s  tree-sitter %d, oracle %d, only-ts %d, only-oracle %d\n",
		oracle, status, len(got), len(want), len(extra), len(missing))
	show := func(label string, xs []string) {
		if len(xs) == 0 {
			return
		}
		if len(xs) > 8 {
			xs = append(xs[:8:8], fmt.Sprintf("... +%d", len(xs)-8))
		}
		fmt.Printf("      %s: %s\n", label, strings.ReplaceAll(strings.Join(xs, ", "), "\t", ":"))
	}
	show("only tree-sitter", extra)
	show("only oracle", missing)
}

// damage is one way of breaking a valid file.
type damage struct {
	name  string
	apply func(src []byte) ([]byte, int) // returns broken source and the byte offset of the damage
}

// methodStart finds the byte offset of a line in the middle of the file that
// opens a block, so the damage lands inside a body with declarations on both sides.
func midBrace(src []byte) int {
	mid := len(src) / 2
	i := bytes.Index(src[mid:], []byte("{\n"))
	if i < 0 {
		return mid
	}
	return mid + i
}

var damages = []damage{
	{"delete-open-brace", func(src []byte) ([]byte, int) {
		at := midBrace(src)
		return append(append([]byte{}, src[:at]...), src[at+1:]...), at
	}},
	{"insert-garbage", func(src []byte) ([]byte, int) {
		at := midBrace(src) + 2
		g := []byte(" @@@ ))) %%% let 1 = ; \"unterminated\n")
		out := append(append(append([]byte{}, src[:at]...), g...), src[at:]...)
		return out, at
	}},
	{"truncate-mid-method", func(src []byte) ([]byte, int) {
		at := midBrace(src) + 2
		// cut after the opening line plus a few bytes of the body
		end := at + 40
		if end > len(src) {
			end = len(src)
		}
		return append([]byte{}, src[:end]...), end
	}},
}

func recoverCheck() {
	for _, s := range specs {
		lang := s.lang()
		q := must(ts.NewQuery(s.query, lang))
		for _, f := range s.files() {
			src := must(os.ReadFile(f))
			base := parse(s, src)
			baseDecls := declsWithPos(q, base, lang, src)
			base.Release()
			for _, d := range damages {
				bad, at := d.apply(src)
				t0 := time.Now()
				tree := parse(s, bad)
				dt := time.Since(t0)
				got := declsWithPos(q, tree, lang, bad)
				nErr, nMiss, _ := problems(tree.RootNode(), lang)
				// Expected: every valid declaration that starts before the damage,
				// plus (when the file was not truncated) every declaration after it.
				var beforeWant, afterWant, beforeGot, afterGot int
				var lost []string
				gotSet := map[string]int{}
				for _, g := range got {
					gotSet[g.key]++
				}
				for _, b := range baseDecls {
					if b.off < at {
						beforeWant++
						if gotSet[b.key] > 0 {
							gotSet[b.key]--
							beforeGot++
						} else {
							lost = append(lost, fmt.Sprintf("%s@%d", b.key, lineOf(src, uint32(b.off))))
						}
					} else if d.name != "truncate-mid-method" {
						afterWant++
						if gotSet[b.key] > 0 {
							gotSet[b.key]--
							afterGot++
						}
					}
				}
				fmt.Printf("%-10s %-26s %-20s line %5d  before %3d/%3d  after %3d/%3d  ERROR %d MISSING %d  parse %.1fms\n",
					s.name, filepath.Base(f), d.name, lineOf(bad, uint32(min(at, len(bad)))),
					beforeGot, beforeWant, afterGot, afterWant, nErr, nMiss, ms(dt))
				if os.Getenv("TS_SPIKE_VERBOSE") != "" && len(lost) > 0 {
					fmt.Printf("    lost before damage: %s\n", strings.ReplaceAll(strings.Join(lost[:min(len(lost), 6)], ", "), "\t", ":"))
				}
				tree.Release()
			}
		}
	}
}

type posDecl struct {
	key string
	off int
}

func declsWithPos(q *ts.Query, tree *ts.Tree, lang *ts.Language, src []byte) []posDecl {
	var out []posDecl
	cur := q.Exec(tree.RootNode(), lang, src)
	for {
		m, ok := cur.NextMatch()
		if !ok {
			break
		}
		for _, c := range m.Captures {
			out = append(out, posDecl{c.Name + "\t" + c.Node.Text(src), int(c.Node.StartByte())})
		}
	}
	return out
}

// pointAt returns the row/column of a byte offset.
func pointAt(src []byte, off int) ts.Point {
	row := bytes.Count(src[:off], []byte{'\n'})
	col := off - (bytes.LastIndexByte(src[:off], '\n') + 1)
	return ts.Point{Row: uint32(row), Column: uint32(col)}
}

// editOnce inserts one character inside an identifier in the middle of the
// file and returns the new source and the matching InputEdit.
func editOnce(src []byte) ([]byte, ts.InputEdit) {
	at := midBrace(src)
	// step back to the identifier before the brace line's last word
	for at > 0 && !isIdent(src[at]) {
		at--
	}
	ns := append(append(append([]byte{}, src[:at]...), 'x'), src[at:]...)
	p := pointAt(src, at)
	return ns, ts.InputEdit{
		StartByte: uint32(at), OldEndByte: uint32(at), NewEndByte: uint32(at + 1),
		StartPoint: p, OldEndPoint: p, NewEndPoint: ts.Point{Row: p.Row, Column: p.Column + 1},
	}
}

func isIdent(b byte) bool {
	return b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
}

func incr() {
	const reps = 20
	for _, s := range specs {
		lang := s.lang()
		for _, f := range s.files() {
			src := must(os.ReadFile(f))
			ns, edit := editOnce(src)
			p := ts.NewParser(lang)
			// warm up
			w := must(p.Parse(src))
			w.Release()
			var full, inc time.Duration
			same := true
			for i := 0; i < reps; i++ {
				old := must(p.Parse(src))
				old.Edit(edit)
				t0 := time.Now()
				nt := must(p.ParseIncremental(ns, old))
				inc += time.Since(t0)
				t1 := time.Now()
				ft := must(p.Parse(ns))
				full += time.Since(t1)
				if i == 0 {
					same = nt.RootNode().SExpr(lang) == ft.RootNode().SExpr(lang)
				}
				ft.Release()
				nt.Release()
				old.Release()
			}
			fmt.Printf("%-10s %-28s full %7.2fms  incremental %7.2fms  speedup %5.1fx  same-tree %v\n",
				s.name, filepath.Base(f), ms(full/reps), ms(inc/reps), float64(full)/float64(inc), same)
		}
	}
}

func heap() uint64 {
	runtime.GC()
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc
}

func mem() {
	for _, s := range specs {
		lang := s.lang()
		var total int
		var srcs [][]byte
		for _, f := range s.files() {
			b := must(os.ReadFile(f))
			srcs = append(srcs, b)
			total += len(b)
		}
		p := ts.NewParser(lang)
		w := must(p.Parse(srcs[0]))
		w.Release()
		h0 := heap()
		var trees []*ts.Tree
		for _, b := range srcs {
			trees = append(trees, must(p.Parse(b)))
		}
		h1 := heap()
		nodes := 0
		for _, t := range trees {
			nodes += countNodes(t.RootNode())
		}
		fmt.Printf("%-10s %d files, %d B source: retained %.2f MB (%.1f B per source byte, %.0f B per node, %d nodes)\n",
			s.name, len(srcs), total, float64(h1-h0)/1e6, float64(h1-h0)/float64(total), float64(h1-h0)/float64(nodes), nodes)
		runtime.KeepAlive(trees)
		for _, t := range trees {
			t.Release()
		}
	}
}

func loadTimes() {
	for _, s := range specs {
		h0 := heap()
		t0 := time.Now()
		lang := s.lang()
		dl := time.Since(t0)
		h1 := heap()
		t1 := time.Now()
		tr := must(ts.NewParser(lang).Parse([]byte("x")))
		dp := time.Since(t1)
		tr.Release()
		t2 := time.Now()
		s.lang()
		again := time.Since(t2)
		fmt.Printf("%-10s first Language() %7.2fms (retained %.1f MB)  first tiny parse %6.2fms  second Language() %v\n",
			s.name, ms(dl), float64(h1-h0)/1e6, ms(dp), again)
	}
}

// dump writes every named node, pre-order, as "type start end" lines, in the
// same format as cgoref's dump.
func dump(out string) {
	for _, s := range specs {
		lang := s.lang()
		for _, f := range s.files() {
			src := must(os.ReadFile(f))
			tree := parse(s, src)
			var b strings.Builder
			stack := []*ts.Node{tree.RootNode()}
			for len(stack) > 0 {
				n := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				if n.IsNamed() {
					fmt.Fprintf(&b, "%s %d %d\n", n.Type(lang), n.StartByte(), n.EndByte())
				}
				for i := n.ChildCount() - 1; i >= 0; i-- {
					stack = append(stack, n.Child(i))
				}
			}
			must(0, os.WriteFile(filepath.Join(out, filepath.Base(f)+".go.txt"), []byte(b.String()), 0o644))
			tree.Release()
		}
	}
}
