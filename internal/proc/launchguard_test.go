package proc

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// launches is what starts a process or says how Windows creates one, by import path. Only this
// package may use them (console.go): anywhere else a program could open a console window on the
// user's desktop. There is no list of exceptions; call Command, CommandContext, Start or Detach.
var launches = map[string][]string{
	"os/exec":                  {"Command", "CommandContext"},
	"os":                       {"StartProcess", "ProcAttr{}"},
	"syscall":                  {"StartProcess", "ForkExec", "CreateProcess", "CreateProcessAsUser", "SysProcAttr{}"},
	"golang.org/x/sys/windows": {"CreateProcess", "CreateProcessAsUser", "ShellExecute"},
	"golang.org/x/sys/unix":    {"ForkExec"},
	"golang.org/x/sys/execabs": {"Command", "CommandContext"},
}

// launchProcs are the system calls that start a process or make a console, by the name a DLL is
// asked for.
var launchProcs = regexp.MustCompile(`^(CreateProcess(AsUser|WithToken|WithLogon)?|ShellExecute(Ex)?|WinExec|AllocConsole(WithOptions)?)[AW]?$`)

// launchFields are the fields that say how a process is created.
var launchFields = []string{"SysProcAttr", "CreationFlags", "HideWindow"}

// launchesIn lists the launches in one Go file, "line: what".
func launchesIn(fset *token.FileSet, f *ast.File) []string {
	names := map[string]string{} // the file's name for a package → its path
	for _, im := range f.Imports {
		path, _ := strconv.Unquote(im.Path.Value)
		if _, ok := launches[path]; !ok {
			continue
		}
		name := path[strings.LastIndexByte(path, '/')+1:]
		if im.Name != nil {
			name = im.Name.Name
		}
		names[name] = path
	}
	var out []string
	say := func(n ast.Node, what string) {
		out = append(out, strconv.Itoa(fset.Position(n.Pos()).Line)+": "+what)
	}
	if path, ok := names["."]; ok {
		out = append(out, "1: a dot import of "+path)
	}
	of := func(x ast.Expr, suffix string) (string, bool) {
		sel, ok := x.(*ast.SelectorExpr)
		if !ok {
			return "", false
		}
		id, ok := sel.X.(*ast.Ident)
		if !ok {
			return "", false
		}
		return id.Name + "." + sel.Sel.Name, slices.Contains(launches[names[id.Name]], sel.Sel.Name+suffix)
	}
	// A command is made by Command or CommandContext and passed as *exec.Cmd; the type anywhere else
	// is a command of one's own (a literal, a variable, an embedded field, another name for it).
	pointed := map[ast.Expr]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.StarExpr:
			pointed[n.X] = true
		case *ast.BasicLit:
			if v, err := strconv.Unquote(n.Value); n.Kind == token.STRING && err == nil && launchProcs.MatchString(v) {
				say(n, v)
			}
		case *ast.CompositeLit:
			if what, ok := of(n.Type, "{}"); ok {
				say(n, what+"{}")
			}
		case *ast.CallExpr:
			if id, ok := n.Fun.(*ast.Ident); ok && id.Name == "new" && len(n.Args) == 1 {
				if what, ok := of(n.Args[0], "{}"); ok {
					say(n, "new("+what+")")
				}
			}
		case *ast.ValueSpec:
			if what, ok := of(n.Type, "{}"); ok {
				say(n, "var "+what)
			}
		case *ast.SelectorExpr:
			if id, ok := n.X.(*ast.Ident); ok && names[id.Name] == "os/exec" && n.Sel.Name == "Cmd" {
				if !pointed[n] {
					say(n, id.Name+".Cmd")
				}
			} else if what, ok := of(n, ""); ok {
				say(n, what)
			} else if slices.Contains(launchFields, n.Sel.Name) {
				if id, ok := n.X.(*ast.Ident); !ok || names[id.Name] == "" {
					say(n, "."+n.Sel.Name)
				}
			}
		}
		return true
	})
	return out
}

// TestEveryLaunchIsHere: no file of the product outside this package starts a process or sets how
// Windows creates one, on any platform's files.
func TestEveryLaunchIsHere(t *testing.T) {
	root := filepath.Join("..", "..")
	// Not the product: tests, their fixtures, documents, spikes, build scripts.
	left := []string{"docs", "e2e", "scripts", "spikes", "internal/proc"}
	seen := 0
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if slices.Contains(left, rel) || d.Name() == "testdata" || d.Name() == "node_modules" || strings.HasPrefix(d.Name(), ".") && rel != "." {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		seen++
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, p, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		for _, l := range launchesIn(fset, f) {
			t.Errorf("%s:%s: starts a process outside internal/proc, so it can open a console window on Windows; use proc.Command, proc.CommandContext, proc.Start or proc.Detach", rel, l)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if seen < 300 {
		t.Fatalf("read only %d files: the guard is not looking at the product", seen)
	}
}

// TestLaunchesHereAreQuiet: every function of this package that makes a command decides its console.
func TestLaunchesHereAreQuiet(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	made := 0
	for _, p := range files {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), p, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok {
				continue
			}
			makes, quiets := false, false
			ast.Inspect(fn, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.SelectorExpr:
					if id, ok := n.X.(*ast.Ident); ok && id.Name == "exec" && strings.HasPrefix(n.Sel.Name, "Command") {
						makes = true
					}
				case *ast.CallExpr:
					if id, ok := n.Fun.(*ast.Ident); ok && id.Name == "quietConsole" {
						quiets = true
					}
				}
				return true
			})
			if makes {
				made++
			}
			if makes && !quiets {
				t.Errorf("%s: %s makes a command and does not call quietConsole", p, fn.Name.Name)
			}
		}
	}
	if made < 3 {
		t.Fatalf("found %d functions that make a command", made)
	}
}

func TestLaunchesIn(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		{"a command", `import "os/exec"; func f() { exec.Command("git") }`, "1: exec.Command"},
		{"with a context", `import "os/exec"; func f() { exec.CommandContext(nil, "git") }`, "1: exec.CommandContext"},
		{"renamed import", `import x "os/exec"; func f() { x.Command("git") }`, "1: x.Command"},
		{"dot import", `import . "os/exec"; func f() { Command("git") }`, "1: a dot import of os/exec"},
		{"as a value", `import "os/exec"; var run = exec.Command`, "1: exec.Command"},
		{"a literal", `import "os/exec"; var c = &exec.Cmd{Path: "git"}`, "1: exec.Cmd"},
		{"literals", `import "os/exec"; var c = []exec.Cmd{{Path: "git"}}`, "1: exec.Cmd"},
		{"new", `import "os/exec"; var c = new(exec.Cmd)`, "1: exec.Cmd"},
		{"a variable", `import "os/exec"; var c exec.Cmd`, "1: exec.Cmd"},
		{"embedded", `import "os/exec"; type c struct{ exec.Cmd }`, "1: exec.Cmd"},
		{"another name", `import "os/exec"; type c = exec.Cmd`, "1: exec.Cmd"},
		{"a system call", `func f(d dll) { d.NewProc("CreateProcessW") }`, "1: CreateProcessW"},
		{"a pointer", `import "os/exec"; type c struct{ *exec.Cmd }`, ""},
		{"os", `import "os"; func f() { os.StartProcess("git", nil, nil) }`, "1: os.StartProcess"},
		{"a flag", `import "os/exec"; func f(c *exec.Cmd) { c.SysProcAttr.CreationFlags = 8 }`, "1: .CreationFlags,1: .SysProcAttr"},
		{"using a command", `import "os/exec"; func f(c *exec.Cmd) error { return c.Run() }`, ""},
		{"looking one up", `import "os/exec"; func f() { exec.LookPath("git") }`, ""},
		{"another Command", `import "x/proc"; func f() { proc.Command("git") }`, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, "f.go", "package p; "+c.src, 0)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(launchesIn(fset, f), ","); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}
