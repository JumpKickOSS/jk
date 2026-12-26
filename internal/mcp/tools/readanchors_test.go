package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

// read pushes the anchors named on the lines it returns, with the other side's location, on
// both transports; a range, a symbol or a view that names none carries nothing about anchors.
func TestReadCarriesTheAnchorsOnItsLines(t *testing.T) {
	const cartUse = "Anchors on these lines:\n  L7 env:TOKEN: app.env:1\n"
	both(t, func(t *testing.T, transport string) {
		r := newRig(t)
		c, _ := r.client(t, transport, nil)
		c.Tool("project", map[string]any{"dir": r.dir})
		for _, tc := range []struct {
			name, address, view string
			want                string // "" : the answer says nothing about anchors
		}{
			{"range over the use", "a/Cart.x#line=6,7", "", "6|     shop.run();\n7|     env(\"TOKEN\");\n" + cartUse},
			{"one-line range on the use", "a/Cart.x#line=7", "", "7|     env(\"TOKEN\");\n" + cartUse},
			{"range before the use", "a/Cart.x#line=2,6", "", ""},
			{"range after the use", "a/Cart.x#line=8,9", "", ""},
			{"whole file", "a/Cart.x", "content", "9| }\n" + cartUse},
			{"symbol whose body names it", "Cart.checkout", "", cartUse},
			{"the defining side", "app.env#line=1", "", "1| TOKEN=1\nAnchors on these lines:\n  L1 env:TOKEN (defined here): a/Cart.x:7"},
			{"symbol with none", "Shop.total", "", ""},
			{"file with none", "a/Shop.x", "content", ""},
			{"structure view", "Cart", "structure", ""},
			{"headline view", "Cart.checkout", "headline", ""},
		} {
			args := map[string]any{"address": tc.address}
			if tc.view != "" {
				args["view"] = tc.view
			}
			res := c.Tool("read", args)
			if res.IsError {
				t.Fatalf("%s: %s", tc.name, res.Text)
			}
			if tc.want == "" {
				if strings.Contains(res.Text, "Anchors") || strings.Contains(res.Text, "env:") {
					t.Errorf("%s: an answer with no anchor on its lines mentions one:\n%s", tc.name, res.Text)
				}
				continue
			}
			if !strings.Contains(res.Text, tc.want) {
				t.Errorf("%s: want\n%s\nin\n%s", tc.name, tc.want, res.Text)
			}
			if n := strings.Count(res.Text, "Anchors on these lines:"); n != 1 {
				t.Errorf("%s: %d anchor blocks:\n%s", tc.name, n, res.Text)
			}
		}
	})
}

// A cut answer drops the anchor lines before any source line: they come after the lines they
// are about, so no anchor is ever listed for a line the answer does not show.
func TestReadCutDropsAnchorsFirst(t *testing.T) {
	v := anchoredFile(t, 300, []int{2})
	text := readText(v, "big.x", "content", minTokenBudget)
	if !strings.Contains(text, "TRUNCATED") || strings.Contains(text, "Anchors on these lines") {
		t.Errorf("cut read:\n%s", text)
	}
	if text := readText(v, "big.x#line=1,3", "", minTokenBudget); !strings.Contains(text, "\n  L2 env:NAME_2: big.env:2") {
		t.Errorf("uncut read:\n%s", text)
	}
}

// The heading of a read names the lines it gives, and says when the line cap ended them before the
// range asked for and the file did, with the range to ask for next: an agent must not take the end
// of the answer for the end of the file.
func TestReadSaysWhereItWasCut(t *testing.T) {
	v := anchoredFile(t, 1000, nil) // big.x: 1000 lines, all of them f's extent
	if err := os.WriteFile(filepath.Join(v.Root, "plain.txt"), []byte(strings.Repeat("a line\n", 1000)), 0o644); err != nil {
		t.Fatal(err)
	}
	v.Graph = v.Graph.WithUnread([]graph.UnreadFile{{Path: "plain.txt", Reason: "no graph extractor reads its kind", Unsearched: true}})
	for _, tc := range []struct {
		address, view string
		head          string // the line above the source
		last          int    // the last source line given
	}{
		{"big.x#line=1,1000", "", "big.x:1-400  [!] CUT at 400 lines, more follow: next big.x#line=401,800", 400},
		{"big.x#line=801,1200", "", "big.x:801-1000", 1000},
		{"big.x#line=1,400", "", "big.x:1-400", 400},
		{"big.x#line=1,401", "", "big.x:1-400  [!] CUT at 400 lines, more follow: next big.x#line=401,401", 400},
		{"big.x#line=600,5000", "", "big.x:600-999  [!] CUT at 400 lines, more follow: next big.x#line=1000,1399", 999},
		{"big.x#line=700,5000", "", "big.x:700-1000", 1000},
		{"big.x#line=1200,1300", "", "big.x: no line 1200 (the file ends before it)", 0},
		{"big.x", "content", "big.x  [!] CUT at 400 lines, more follow: next big.x#line=401,800", 400},
		{"f", "content", "big.f()  big.x:1-400  [!] CUT at 400 lines, more follow: next big.x#line=401,800", 400},
		{"plain.txt", "content", "plain.txt  [!] CUT at 400 lines, more follow: next plain.txt#line=401,800", 400},
		{"plain.txt#line=1,1000", "", "plain.txt:1-400  [!] CUT at 400 lines, more follow: next plain.txt#line=401,800", 400},
		{"plain.txt#line=990,1100", "", "plain.txt:990-1000", 1000},
	} {
		text := readText(v, tc.address, tc.view, maxTokenBudget)
		lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
		if !slices.Contains(lines, tc.head) {
			t.Errorf("%s %s: want the heading\n%s\nin\n%s", tc.address, tc.view, tc.head, strings.Join(lines[:min(4, len(lines))], "\n"))
		}
		if tc.last > 0 && !strings.HasPrefix(lines[len(lines)-1], fmt.Sprintf("%d| ", tc.last)) {
			t.Errorf("%s %s: ends with %q, want line %d", tc.address, tc.view, lines[len(lines)-1], tc.last)
		}
	}
	// The budget cuts the lines, never the word that the cap cut them too.
	if text := readText(v, "big.x#line=1,1000", "", minTokenBudget); !strings.Contains(text, "[!] CUT at 400 lines") || !strings.Contains(text, "TRUNCATED") {
		t.Errorf("cut twice:\n%s", text)
	}
}

// anchoredFile is a graph of big.x, n lines in one function, using env:NAME_<line> on each of
// lines, and big.env defining each of them on the same line number.
func anchoredFile(t testing.TB, n int, lines []int) GraphView {
	root := t.TempDir()
	var src, env strings.Builder
	src.WriteString("func f() {\n")
	for i := 2; i <= n; i++ {
		fmt.Fprintf(&src, "  step(%d)\n", i)
	}
	code := frag("big.x", graph.Exact, "code")
	code.Decls = []graph.Decl{{Symbol: "lang . . . big/f().", Kind: graph.KindFunction, Name: "f", Span: graph.SpanOn(1, 6, 7),
		Extent: graph.Span{Start: graph.Pos{Line: 1, Col: 1}, End: graph.Pos{Line: n, Col: 1}}}}
	envf := frag("big.env", graph.Syntactic, "env")
	for i := 1; i <= n; i++ {
		if slices.Contains(lines, i) {
			name := fmt.Sprintf("NAME_%d", i)
			code.Mentions = append(code.Mentions, graph.Mention{From: "lang . . . big/f().", Kind: graph.MentionAnchor, AnchorKind: graph.AnchorEnv, Text: name, Span: graph.SpanOn(i, 3, 7)})
			envf.Anchors = append(envf.Anchors, graph.AnchorFact{Kind: graph.AnchorEnv, Name: name, Rel: graph.RelDefines, Grade: graph.Declared, Span: graph.LineSpan(i)})
			fmt.Fprintf(&env, "%s=1\n", name)
		} else {
			env.WriteString("#\n")
		}
	}
	for p, text := range map[string]string{"big.x": src.String(), "big.env": env.String()} {
		if err := os.WriteFile(filepath.Join(root, p), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	l := graph.NewLinker("tools-test")
	for _, f := range []*graph.Fragment{code, envf} {
		if err := l.Put(f); err != nil {
			t.Fatal(err)
		}
	}
	return GraphView{Graph: l.Graph(), Root: root}
}

// BenchmarkReadAnchors is read's cost on a 400-line file: whole and as a 40-line range, with an
// anchor on every fourth line and with none; bytes/op is the answer's size.
func BenchmarkReadAnchors(b *testing.B) {
	var every4 []int
	for i := 2; i <= 400; i += 4 {
		every4 = append(every4, i)
	}
	for _, g := range []struct {
		name  string
		lines []int
	}{{"many", every4}, {"none", nil}} {
		v := anchoredFile(b, 400, g.lines)
		for _, a := range []string{"big.x", "big.x#line=100,139"} {
			b.Run(g.name+"/"+strings.TrimPrefix(a, "big.x"), func(b *testing.B) {
				var n int
				for b.Loop() {
					n = len(readText(v, a, "content", maxTokenBudget))
				}
				b.ReportMetric(float64(n), "answer-bytes")
			})
		}
	}
}
