// Command cgoref parses the same corpus with the C tree-sitter runtime through
// cgo (github.com/tree-sitter/go-tree-sitter), as the reference the pure-Go
// runtime is compared against: ERROR/MISSING counts, declaration counts from
// the same queries, and parse time. It needs a C compiler (CGO_ENABLED=1).
//
//	go run .            # parse time, ERROR/MISSING, declaration counts
//	go run . dump DIR   # write every named node (type start end) per file into DIR
//	go run . recover    # the same damage experiment as the pure-Go spike
//
// The corpus is read from $TS_SPIKE_CORPUS (default /var/tmp/jkd-ts-spike/corpus).
package main

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
	"unsafe"

	sitter "github.com/tree-sitter/go-tree-sitter"
	csharp "github.com/tree-sitter/tree-sitter-c-sharp/bindings/go"
	golang "github.com/tree-sitter/tree-sitter-go/bindings/go"
	java "github.com/tree-sitter/tree-sitter-java/bindings/go"
	typescript "github.com/tree-sitter/tree-sitter-typescript/bindings/go"
)

type spec struct {
	name, dir string
	lang      unsafe.Pointer
	query     string
}

// The queries are the ones in ../langs.go.
var specs = []spec{
	{"java", "java", java.Language(), `
(class_declaration name: (identifier) @type)
(interface_declaration name: (identifier) @type)
(enum_declaration name: (identifier) @type)
(record_declaration name: (identifier) @type)
(annotation_type_declaration name: (identifier) @type)
(method_declaration name: (identifier) @method)
(constructor_declaration name: (identifier) @method)
(compact_constructor_declaration name: (identifier) @method)
(annotation_type_element_declaration name: (identifier) @method)
`},
	{"go", "go", golang.Language(), `
(source_file (function_declaration name: (identifier) @method))
(source_file (method_declaration name: (field_identifier) @method))
(source_file (type_declaration (type_spec name: (type_identifier) @type)))
(source_file (type_declaration (type_alias name: (type_identifier) @type)))
`},
	{"typescript", "ts", typescript.LanguageTypescript(), `
(class_declaration name: (type_identifier) @type)
(abstract_class_declaration name: (type_identifier) @type)
(interface_declaration name: (type_identifier) @type)
(enum_declaration name: (identifier) @type)
(type_alias_declaration name: (type_identifier) @type)
(function_declaration name: (identifier) @method)
(generator_function_declaration name: (identifier) @method)
(function_signature name: (identifier) @method)
(method_definition name: (_) @method)
(method_signature name: (_) @method)
(abstract_method_signature name: (_) @method)
`},
	{"csharp", "cs", csharp.Language(), `
(class_declaration name: (identifier) @type)
(struct_declaration name: (identifier) @type)
(interface_declaration name: (identifier) @type)
(enum_declaration name: (identifier) @type)
(record_declaration name: (identifier) @type)
(method_declaration name: (identifier) @method)
(constructor_declaration name: (identifier) @method)
`},
}

func problems(n *sitter.Node) (e, m int) {
	c := n.Walk()
	defer c.Close()
	for {
		node := c.Node()
		if node.IsError() {
			e++
		}
		if node.IsMissing() {
			m++
		}
		if c.GotoFirstChild() {
			continue
		}
		for !c.GotoNextSibling() {
			if !c.GotoParent() {
				return
			}
		}
	}
}

func corpusDir() string {
	if d := os.Getenv("TS_SPIKE_CORPUS"); d != "" {
		return d
	}
	return "/var/tmp/jkd-ts-spike/corpus"
}

func main() {
	mode := "check"
	if len(os.Args) > 1 {
		mode = os.Args[1]
	}
	switch mode {
	case "check":
		check(corpusDir())
	case "dump":
		dump(corpusDir(), os.Args[2])
	case "recover":
		recoverCheck(corpusDir())
	}
}

func check(dir string) {
	for _, s := range specs {
		lang := sitter.NewLanguage(s.lang)
		q, qerr := sitter.NewQuery(lang, s.query)
		if qerr != nil {
			fmt.Println(s.name, "query error:", qerr)
			continue
		}
		files, _ := filepath.Glob(filepath.Join(dir, s.dir, "*"))
		sort.Strings(files)
		p := sitter.NewParser()
		p.SetLanguage(lang)
		var total int
		var totalDur time.Duration
		for _, f := range files {
			src, _ := os.ReadFile(f)
			total += len(src)
			// best of 5 to drop warm-up
			var best time.Duration
			var tree *sitter.Tree
			for i := 0; i < 5; i++ {
				t0 := time.Now()
				t := p.Parse(src, nil)
				d := time.Since(t0)
				if tree != nil {
					tree.Close()
				}
				tree = t
				if i == 0 || d < best {
					best = d
				}
			}
			totalDur += best
			root := tree.RootNode()
			e, m := problems(root)
			qc := sitter.NewQueryCursor()
			n := 0
			matches := qc.Matches(q, root, src)
			for mt := matches.Next(); mt != nil; mt = matches.Next() {
				n += len(mt.Captures)
			}
			qc.Close()
			fmt.Printf("%-10s %-28s %7d B  parse %7.2fms  ERROR %d  MISSING %d  decls %d\n",
				s.name, filepath.Base(f), len(src), float64(best.Microseconds())/1000, e, m, n)
			tree.Close()
		}
		fmt.Printf("%-10s total %d B in %.2fms = %.1f MB/s (sum of best-of-5 per file)\n",
			s.name, total, float64(totalDur.Microseconds())/1000, float64(total)/1e6/totalDur.Seconds())
		p.Close()
		q.Close()
	}
}

// dump writes every named node, pre-order, as "type start end" lines.
func dump(dir, out string) {
	for _, s := range specs {
		lang := sitter.NewLanguage(s.lang)
		p := sitter.NewParser()
		p.SetLanguage(lang)
		files, _ := filepath.Glob(filepath.Join(dir, s.dir, "*"))
		for _, f := range files {
			src, _ := os.ReadFile(f)
			tree := p.Parse(src, nil)
			w, _ := os.Create(filepath.Join(out, filepath.Base(f)+".c.txt"))
			bw := bufio.NewWriter(w)
			c := tree.Walk()
			for {
				n := c.Node()
				if n.IsNamed() {
					fmt.Fprintf(bw, "%s %d %d\n", n.Kind(), n.StartByte(), n.EndByte())
				}
				if c.GotoFirstChild() {
					continue
				}
				done := false
				for !c.GotoNextSibling() {
					if !c.GotoParent() {
						done = true
						break
					}
				}
				if done {
					break
				}
			}
			c.Close()
			bw.Flush()
			w.Close()
			tree.Close()
		}
		p.Close()
	}
}

func midBrace(src []byte) int {
	mid := len(src) / 2
	i := bytes.Index(src[mid:], []byte("{\n"))
	if i < 0 {
		return mid
	}
	return mid + i
}

// damages mirrors ../main.go.
var damages = []struct {
	name  string
	apply func([]byte) ([]byte, int)
}{
	{"delete-open-brace", func(src []byte) ([]byte, int) {
		at := midBrace(src)
		return append(append([]byte{}, src[:at]...), src[at+1:]...), at
	}},
	{"insert-garbage", func(src []byte) ([]byte, int) {
		at := midBrace(src) + 2
		g := []byte(" @@@ ))) %%% let 1 = ; \"unterminated\n")
		return append(append(append([]byte{}, src[:at]...), g...), src[at:]...), at
	}},
	{"truncate-mid-method", func(src []byte) ([]byte, int) {
		end := min(midBrace(src)+2+40, len(src))
		return append([]byte{}, src[:end]...), end
	}},
}

type posDecl struct {
	key string
	off int
}

func declsWithPos(q *sitter.Query, root *sitter.Node, src []byte) []posDecl {
	var out []posDecl
	qc := sitter.NewQueryCursor()
	defer qc.Close()
	names := q.CaptureNames()
	ms := qc.Matches(q, root, src)
	for m := ms.Next(); m != nil; m = ms.Next() {
		for _, c := range m.Captures {
			out = append(out, posDecl{names[c.Index] + "\t" + c.Node.Utf8Text(src), int(c.Node.StartByte())})
		}
	}
	return out
}

func recoverCheck(dir string) {
	for _, s := range specs {
		lang := sitter.NewLanguage(s.lang)
		q, _ := sitter.NewQuery(lang, s.query)
		p := sitter.NewParser()
		p.SetLanguage(lang)
		files, _ := filepath.Glob(filepath.Join(dir, s.dir, "*"))
		sort.Strings(files)
		for _, f := range files {
			src, _ := os.ReadFile(f)
			bt := p.Parse(src, nil)
			base := declsWithPos(q, bt.RootNode(), src)
			bt.Close()
			for _, d := range damages {
				bad, at := d.apply(src)
				t0 := time.Now()
				tree := p.Parse(bad, nil)
				dt := time.Since(t0)
				got := map[string]int{}
				for _, g := range declsWithPos(q, tree.RootNode(), bad) {
					got[g.key]++
				}
				e, m := problems(tree.RootNode())
				var bw, aw, bg, ag int
				for _, b := range base {
					if b.off < at {
						bw++
						if got[b.key] > 0 {
							got[b.key]--
							bg++
						}
					} else if d.name != "truncate-mid-method" {
						aw++
						if got[b.key] > 0 {
							got[b.key]--
							ag++
						}
					}
				}
				fmt.Printf("%-10s %-26s %-20s before %3d/%3d  after %3d/%3d  ERROR %d MISSING %d  parse %.1fms\n",
					s.name, filepath.Base(f), d.name, bg, bw, ag, aw, e, m, float64(dt.Microseconds())/1000)
				tree.Close()
			}
		}
		p.Close()
		q.Close()
	}
}
