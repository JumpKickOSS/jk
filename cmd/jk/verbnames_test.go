package main

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/cli/args"
)

// packWords are the first words after jk that the Java pack serves through its describe file,
// which the core cannot see in a test: its toolchain kind (jk jdk …), the programs it runs (jk
// mvn, jk gradle, jk android) and its verb alias (jk javadoc). When the pack is assembled, every
// one is checked against its describe.json, so the list cannot outlive the pack's answer.
var packWords = []string{"jdk", "mvn", "gradle", "android", "javadoc"}

// commandRef finds `jk <verb> [<word>]` in a text. In backticks (Markdown, or a Go string quoting a
// command) it is always a command; bare, in a Go string, only after the words that lead into a
// command ("or jk …", "see jk …", "(jk …"), so prose about jk ("the jk home") is not read as one.
var (
	quotedRef = regexp.MustCompile("`jk ([a-z][a-z0-9-]*)(?: ([a-z][a-z0-9-]*))?")
	bareRef   = regexp.MustCompile(`(?:\bor |\buse |\btry |\bsee |\()jk ([a-z][a-z0-9-]*)(?: ([a-z][a-z0-9-]*))?`)
)

// TestTextsNameRealVerbs fails when a hint, a note, an MCP tool description or result, the text
// `jk agents` writes into a project, or a page of docs/user tells a user or an agent to run a jk
// command that does not exist (jk graph neighbors, jk node exec): every `jk <verb>` names a verb of
// the command table, an alias, or a word the Java pack serves, and `jk <group> <word>` a subcommand
// of the group. It reads the Go sources' string literals, packs/*/agents and docs/user; the Java
// pack's own messages (packs/java/jvm) are not read here.
func TestTextsNameRealVerbs(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	checkPackWords(t, root)
	a := newHarness(t, nil).c.app()
	top := map[string]*args.Command{}
	for _, c := range a.Commands {
		for _, n := range append([]string{c.Name}, c.Aliases...) {
			top[n] = c
		}
	}
	known := func(verb, sub string) bool {
		if slices.Contains(packWords, verb) {
			return true
		}
		if _, ok := a.VerbAliases[verb]; ok {
			return true
		}
		c, ok := top[verb]
		if !ok {
			return false
		}
		if sub == "" || c.Leaf() {
			return true // a leaf's next word is its argument
		}
		for _, s := range c.Subcommands {
			if s.Name == sub || slices.Contains(s.Aliases, sub) {
				return true
			}
		}
		// A group whose default subcommand takes an argument: the word is that argument.
		return c.Default != nil && len(c.Default.Params) > 0
	}
	var bad []string
	check := func(text, where string, bare bool) {
		refs := quotedRef.FindAllStringSubmatch(text, -1)
		if bare {
			refs = append(refs, bareRef.FindAllStringSubmatch(text, -1)...)
		}
		for _, m := range refs {
			if !known(m[1], m[2]) {
				bad = append(bad, where+": "+strings.TrimSpace(m[0]))
			}
		}
	}
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(strings.TrimPrefix(p, root+string(filepath.Separator)))
		if d.IsDir() {
			switch {
			case d.Name() == ".git" || d.Name() == "node_modules" || d.Name() == "testdata",
				rel == "packs/java/jvm", rel == "e2e", rel == "scripts",
				strings.HasPrefix(rel, "docs/") && !strings.HasPrefix(rel, "docs/user"):
				return filepath.SkipDir
			}
			return nil
		}
		switch {
		case strings.HasSuffix(rel, ".go") && !strings.HasSuffix(rel, "_test.go"):
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, p, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			ast.Inspect(f, func(n ast.Node) bool {
				if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
					if s, err := strconv.Unquote(lit.Value); err == nil {
						check(s, rel+":"+strconv.Itoa(fset.Position(lit.Pos()).Line), true)
					}
				}
				return true
			})
		case strings.HasPrefix(rel, "docs/user/") && strings.HasSuffix(rel, ".md"),
			strings.HasPrefix(rel, "packs/") && strings.Contains(rel, "/agents/"):
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			for i, line := range strings.Split(string(b), "\n") {
				check(line, rel+":"+strconv.Itoa(i+1), false)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(bad) > 0 {
		t.Errorf("texts name a jk command that does not exist:\n%s", strings.Join(bad, "\n"))
	}
}

// checkPackWords holds packWords to the Java pack's describe.json when the pack is assembled.
func checkPackWords(t *testing.T, root string) {
	b, err := os.ReadFile(filepath.Join(root, "packs", "java", "describe.json"))
	if err != nil {
		return // not assembled: the list stands as written
	}
	var d packDescribe
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	served := slices.Clone(d.Programs)
	for _, k := range d.Toolchains {
		served = append(served, k.Kind)
	}
	for _, v := range d.VerbAliases {
		served = append(served, v.Name)
	}
	for _, w := range packWords {
		if !slices.Contains(served, w) {
			t.Errorf("packWords names %q, which the Java pack's describe.json does not serve (%v)", w, served)
		}
	}
}
