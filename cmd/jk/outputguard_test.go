package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/tui"
)

// The guards that keep human output inside the helpers (AGENTS.md, "Output: three audiences"):
// a person's lines go through tui.Console (Out, Hint, Warn, Fail, Diagnostic) or a renderer, which
// apply -q, -O jsonl, --no-ansi and the blank-line envelope. A line written straight to a stream
// skips all of them, so it is refused here unless the call site is on rawWrites with its reason.

// rawWrites is every call in cmd/jk that writes to the process's streams without the console,
// keyed "file.go:func" with the number of such writes in it, and why each is allowed. A payload is
// what a script or another program reads (a path, a token, a script for eval, a protocol stream);
// the console would wrap it in the envelope or rewrite it. Add an entry only for such a payload or
// for a stream the console does not own; a line meant for a person goes through the console.
var rawWrites = map[string]struct {
	n   int
	why string
}{
	// Payloads: what a script, a shell's eval or another program reads.
	"agents.go:cmdAgentHook":        {1, "the hook's reply, read by the agent host"},
	"agents.go:cmdSkill":            {1, "a skill card's text, for an agent to read whole"},
	"auth.go:cmdAuthToken":          {1, "the token, for a script's $(jk auth token)"},
	"daemon.go:commands":            {2, "jk version's lines, a payload scripts parse"},
	"ide.go:cmdIde":                 {1, "the IDE model's JSON"},
	"job.go:finishJob":              {1, "the exit status's terminal sequence (OSC), not text"},
	"journal.go:cmdResults":         {2, "jk results' file, byte for byte; under -v the file's path"},
	"ops.go:cmdCacheDir":            {1, "the cache directory"},
	"shellenv.go:cmdActivate":       {3, "the activation script for eval, its usage line and the line to add to a startup file"},
	"shellenv.go:cmdDeactivate":     {1, "the instructions jk deactivate prints for a shell's user"},
	"shellenv.go:cmdHookEnv":        {2, "the hook's script for eval; its usage error"},
	"tool.go:cmdToolDir":            {2, "the tool's directory; that no such tool is installed"},
	"toolchain.go:cmdToolchainHome": {1, "a toolchain's home"},
	"toolchain.go:toolchainRun":     {1, "a toolchain's home (jk toolchain install --print-home)"},
	"tools.go:cmdCompletion":        {1, "a completion script, in the console's script mode"},
	"tools.go:cmdConfig":            {1, "one setting's value"},
	"tools.go:cmdEnv":               {1, "export lines for eval"},
	"web.go:cmdWeb":                 {1, "the signed address"},
	// Protocol streams: stdout belongs to a protocol, stderr is its log.
	"bsp.go:Answers":  {2, "the BSP server's log on stderr (stdout is the protocol)"},
	"bsp.go:cmdBsp":   {3, "the BSP server's log on stderr (stdout is the protocol)"},
	"tools.go:cmdMcp": {2, "the MCP relay's failure on stderr (stdout is JSON-RPC)"},
	// Streams the console does not own: a program jk starts, a question, a live region's moment.
	"run.go:runProgramEnv":  {2, "the program jk run starts could not start, said beside its own output"},
	"tool.go:cmdToolRun":    {2, "jk tool run's usage and failure, beside the tool's own output"},
	"shellenv.go:cmdShell":  {1, "the shell jk shell starts could not start"},
	"ops.go:ask":            {1, "a question at a terminal, before its answer is read"},
	"client.go:handleStop":  {1, "a Ctrl-Z that could not stop the build, said under the live region"},
	"client.go:run":         {1, "a refusal before the invocation's console exists (-O jsonl gets a record)"},
	"job.go:runJobAt":       {2, "the debugger's address before the job starts; a run job with no program after the renderer closed"},
	"group.go:runGroup":     {1, "a member's stream, replayed in member order: a verb no member has"},
	"release.go:publishTag": {2, "jk release's failure to publish, after its console closed"},
}

// TestNoRawHumanOutput fails when a write to the client's streams appears outside the console and
// the renderers: fmt.Fprint*, io.WriteString or Write on c.stdout, c.stderr, os.Stdout or
// os.Stderr (or a variable holding one) in cmd/jk, or on os.Stdout or os.Stderr in the packages
// that print for jk (the terminal, console and argument layers own theirs).
func TestNoRawHumanOutput(t *testing.T) {
	got := map[string]int{}
	where := map[string][]string{}
	fset := token.NewFileSet()
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range rawStreamWrites(fset, file, true) {
			key := f + ":" + w.fn
			got[key]++
			where[key] = append(where[key], w.pos)
		}
	}
	keys := make([]string, 0, len(got))
	for k := range got {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		allowed, ok := rawWrites[k]
		switch {
		case !ok:
			t.Errorf("%s writes to a stream past the console (%s): print a person's line with tui.Console (Out, Hint, Warn, Fail), or add the call to rawWrites with why it is a payload",
				k, strings.Join(where[k], ", "))
		case got[k] > allowed.n:
			t.Errorf("%s writes to a stream past the console %d times, %d allowed (%s): %s", k, got[k], allowed.n, allowed.why, strings.Join(where[k], ", "))
		}
	}
	for k, a := range rawWrites {
		if got[k] < a.n {
			t.Errorf("rawWrites[%q] allows %d writes, the code has %d: lower or remove the entry", k, a.n, got[k])
		}
	}

	// The packages jk prints through: only their stream owners touch os.Stdout and os.Stderr.
	owners := map[string]bool{
		"internal/cli/output/terminal.go": true, // the terminal facts of each stream
		"internal/term/terminals.go":      true, // the controlling terminal's handles
		"internal/cli/args/app.go":        true, // the argument layer's defaults before a client exists
	}
	for _, dir := range []string{"internal/tui", "internal/tui/form", "internal/cli/output", "internal/cli/args", "internal/term", "internal/agents", "internal/mcpbridge"} {
		paths, _ := filepath.Glob(filepath.Join("..", "..", dir, "*.go"))
		for _, p := range paths {
			if strings.HasSuffix(p, "_test.go") {
				continue
			}
			rel := filepath.ToSlash(strings.TrimPrefix(p, filepath.Join("..", "..")+string(filepath.Separator)))
			file, err := parser.ParseFile(fset, p, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			if owners[rel] {
				continue
			}
			for _, w := range rawStreamWrites(fset, file, false) {
				t.Errorf("%s: %s writes to os.Stdout or os.Stderr: take the writer from the caller", w.pos, w.fn)
			}
			ast.Inspect(file, func(n ast.Node) bool {
				if sel, ok := n.(*ast.SelectorExpr); ok && isOSStream(sel) {
					t.Errorf("%s: %s names os.%s: take the writer from the caller", fset.Position(sel.Pos()), rel, sel.Sel.Name)
				}
				return true
			})
		}
	}
}

type rawWrite struct{ fn, pos string }

// rawStreamWrites finds the writes in file whose writer is a process stream: os.Stdout and
// os.Stderr, and with client also c.stdout and c.stderr, directly or through a local variable
// assigned one.
func rawStreamWrites(fset *token.FileSet, file *ast.File, client bool) []rawWrite {
	var out []rawWrite
	isStream := func(e ast.Expr, held map[string]bool) bool {
		switch x := e.(type) {
		case *ast.SelectorExpr:
			if isOSStream(x) {
				return true
			}
			return client && (x.Sel.Name == "stdout" || x.Sel.Name == "stderr")
		case *ast.Ident:
			return held[x.Name]
		}
		return false
	}
	for _, d := range file.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Body == nil {
			continue
		}
		held := map[string]bool{}
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.AssignStmt:
				for i, r := range x.Rhs {
					if i < len(x.Lhs) && isStream(r, nil) {
						if id, ok := x.Lhs[i].(*ast.Ident); ok {
							held[id.Name] = true
						}
					}
				}
			case *ast.CallExpr:
				var w ast.Expr
				switch fun := x.Fun.(type) {
				case *ast.SelectorExpr:
					pkg, _ := fun.X.(*ast.Ident)
					switch {
					case pkg != nil && pkg.Name == "fmt" && strings.HasPrefix(fun.Sel.Name, "Fprint") && len(x.Args) > 0:
						w = x.Args[0]
					case pkg != nil && pkg.Name == "io" && fun.Sel.Name == "WriteString" && len(x.Args) > 0:
						w = x.Args[0]
					case fun.Sel.Name == "Write" || fun.Sel.Name == "WriteString":
						w = fun.X
					}
				}
				if w != nil && isStream(w, held) {
					out = append(out, rawWrite{fn: fd.Name.Name, pos: fset.Position(x.Pos()).String()})
				}
			}
			return true
		})
	}
	return out
}

func isOSStream(sel *ast.SelectorExpr) bool {
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == "os" && (sel.Sel.Name == "Stdout" || sel.Sel.Name == "Stderr")
}

// verbs is a format's directives, which the copy check measures as nothing.
var verbs = regexp.MustCompile(`%[-+# 0-9.*]*[a-zA-Z%]`)

// TestHumanCopyFitsAHint measures every piece of copy that reaches a person as a hint: each
// argument of a Hint or ErrHint call in cmd/jk, each text a result's Note or Notes takes in cmd/
// and internal/ (the daemon's answers jk prints as hints), and each package constant named for a
// note, hint, notice or legend. A text built at run time is measured by its literal parts and a
// format by its words without its directives: a lower bound, which is what can be checked without
// running it. The texts measured are counted, so a refactor that hides them from the scan fails.
func TestHumanCopyFitsAHint(t *testing.T) {
	fset := token.NewFileSet()
	measured := 0
	var dirs []string
	for _, top := range []string{filepath.Join("..", "..", "cmd"), filepath.Join("..", "..", "internal")} {
		_ = filepath.WalkDir(top, func(p string, d os.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				if d.Name() == "testdata" {
					return filepath.SkipDir
				}
				dirs = append(dirs, p)
			}
			return nil
		})
	}
	for _, dir := range dirs {
		paths, _ := filepath.Glob(filepath.Join(dir, "*.go"))
		var files []*ast.File
		for _, p := range paths {
			if strings.HasSuffix(p, "_test.go") {
				continue
			}
			f, err := parser.ParseFile(fset, p, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			files = append(files, f)
		}
		consts := packageConsts(files)
		check := func(e ast.Expr, what string) {
			s, ok := literalParts(e, consts)
			if !ok {
				return
			}
			measured++
			if why, ok := notHints[filepath.ToSlash(fset.Position(e.Pos()).Filename)+": "+firstWords(s)]; ok && why != "" {
				return
			}
			if !tui.HintFits(s) {
				t.Errorf("%s: %s %q is %d columns as a hint, over %d (its long form belongs in the docs or the agent channel)",
					fset.Position(e.Pos()), what, s, len("  note: ")+len([]rune(s)), tui.HintBudget)
			}
		}
		for _, f := range files {
			ast.Inspect(f, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.CallExpr:
					if sel, ok := x.Fun.(*ast.SelectorExpr); ok && (sel.Sel.Name == "Hint" || sel.Sel.Name == "ErrHint") {
						args := x.Args
						if id, ok := sel.X.(*ast.Ident); ok && id.Name == "tui" && len(args) > 0 {
							args = args[1:] // tui.Hint(theme, text)
						}
						for _, a := range args {
							check(a, "a hint")
						}
					}
					// r.Notes = append(r.Notes, "...")
					if id, ok := x.Fun.(*ast.Ident); ok && id.Name == "append" && len(x.Args) > 1 {
						if sel, ok := x.Args[0].(*ast.SelectorExpr); ok && sel.Sel.Name == "Notes" {
							for _, a := range x.Args[1:] {
								check(a, "a result's note")
							}
						}
					}
				case *ast.AssignStmt:
					for i, l := range x.Lhs {
						if sel, ok := l.(*ast.SelectorExpr); ok && sel.Sel.Name == "Note" && i < len(x.Rhs) {
							check(x.Rhs[i], "a result's note")
						}
					}
				case *ast.KeyValueExpr:
					if k, ok := x.Key.(*ast.Ident); ok && k.Name == "Note" {
						check(x.Value, "a result's note")
					}
				case *ast.ValueSpec:
					for i, name := range x.Names {
						if humanConst.MatchString(name.Name) && i < len(x.Values) {
							check(x.Values[i], "the constant "+name.Name)
						}
					}
				}
				return true
			})
		}
	}
	t.Logf("measured %d texts", measured)
	if measured < 60 {
		t.Errorf("measured %d texts; the scan lost its way (want at least 60)", measured)
	}
}

// notHints is the notes the scan reads that no person sees as a hint, keyed by file and the
// note's first three words, with where they are shown instead.
var notHints = map[string]string{
	"../../internal/front/graph.go: not built here":    "a member row of jk code status, wrapped under itself; MCP's graph status",
	"../../internal/pipeline/explain.go: run (): each": "jk explain's -O jsonl record alone",
}

// firstWords is s's first three words.
func firstWords(s string) string {
	f := strings.Fields(s)
	return strings.Join(f[:min(3, len(f))], " ")
}

// humanConst names a constant that holds copy for a person's terminal.
var humanConst = regexp.MustCompile(`(Note|Hint|Notice|Legend|Pricing)$`)

// packageConsts is the string constants of a package's files whose value the scan can read.
func packageConsts(files []*ast.File) map[string]string {
	out := map[string]string{}
	for range 3 { // constants defined by other constants, a few deep
		for _, f := range files {
			for _, d := range f.Decls {
				gd, ok := d.(*ast.GenDecl)
				if !ok || gd.Tok != token.CONST {
					continue
				}
				for _, s := range gd.Specs {
					vs := s.(*ast.ValueSpec)
					for i, name := range vs.Names {
						if i < len(vs.Values) {
							if v, ok := literalParts(vs.Values[i], out); ok {
								out[name.Name] = v
							}
						}
					}
				}
			}
		}
	}
	return out
}

// literalParts is the words e contributes for certain: a string literal, a known constant, the
// literal parts of a concatenation, and a fmt.Sprintf's format without its directives. ok is false
// when e has no literal part at all.
func literalParts(e ast.Expr, consts map[string]string) (string, bool) {
	switch x := e.(type) {
	case *ast.BasicLit:
		if x.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(x.Value)
		return s, err == nil
	case *ast.Ident:
		s, ok := consts[x.Name]
		return s, ok
	case *ast.ParenExpr:
		return literalParts(x.X, consts)
	case *ast.BinaryExpr:
		if x.Op != token.ADD {
			return "", false
		}
		l, lok := literalParts(x.X, consts)
		r, rok := literalParts(x.Y, consts)
		return l + r, lok || rok
	case *ast.CallExpr:
		if sel, ok := x.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Sprintf" && len(x.Args) > 0 {
			if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "fmt" {
				if f, ok := literalParts(x.Args[0], consts); ok {
					return verbs.ReplaceAllString(f, ""), true
				}
			}
		}
	}
	return "", false
}

// The scans find what they are for and nothing else: a raw write to a stream however it is
// spelled, never a write through the console or to a buffer; a hint's words through constants,
// concatenation and a format.
func TestOutputGuardsScan(t *testing.T) {
	writes := []struct {
		name, body string
		client     bool
		want       int
	}{
		{"a note on c.stderr", `fmt.Fprintln(c.stderr, "note: x")`, true, 1},
		{"a formatted line on c.stdout", `fmt.Fprintf(c.stdout, "%d\n", 1)`, true, 1},
		{"io.WriteString on os.Stderr", `io.WriteString(os.Stderr, "x")`, false, 1},
		{"a held stream", "w := c.stderr\n\tw.Write(nil)", true, 1},
		{"os.Stdout.WriteString", `os.Stdout.WriteString("x")`, false, 1},
		{"the console", `con.Out("x"); con.Hint("y")`, true, 0},
		{"a buffer", `fmt.Fprintln(&b, "x")`, true, 0},
		{"c.stderr outside cmd/jk", `fmt.Fprintln(c.stderr, "x")`, false, 0},
	}
	for _, w := range writes {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, "x.go", "package p\n\nfunc f() {\n\t"+w.body+"\n}\n", 0)
		if err != nil {
			t.Fatalf("%s: %v", w.name, err)
		}
		if got := rawStreamWrites(fset, f, w.client); len(got) != w.want {
			t.Errorf("%s: found %d writes, want %d", w.name, len(got), w.want)
		}
	}

	copies := []struct {
		name, expr, want string
		ok               bool
	}{
		{"a literal", `"a hint"`, "a hint", true},
		{"a constant", `someNote`, "the constant's words", true},
		{"a concatenation", `"pid " + x + " runs outside"`, "pid  runs outside", true},
		{"a format", `fmt.Sprintf("%d cached steps: %s", n, s)`, " cached steps: ", true},
		{"nothing literal", `r.Note`, "", false},
	}
	for _, c := range copies {
		e, err := parser.ParseExpr(c.expr)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		got, ok := literalParts(e, map[string]string{"someNote": "the constant's words"})
		if got != c.want || ok != c.ok {
			t.Errorf("%s: %q %v, want %q %v", c.name, got, ok, c.want, c.ok)
		}
	}
}
