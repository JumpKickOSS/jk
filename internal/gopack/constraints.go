package gopack

import (
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/gopack/gograph"
	"jumpkick.build/jk/protocol"
)

// excludedNames says, of a compile error "undefined: name", what is true and cheap to know: a file
// of the same package directory declares name at its top level, and its build constraint
// excludes it from the build with the member's tags while some custom tags of its constraint
// would build it. The error then names the file and the tags, and [go] tags, where the member
// gives them (Woodpecker's test helpers are behind //go:build test, which its Makefile sets). No
// tag is guessed: an error no such file explains is left as it is. dir is the directory the go
// command ran in (the diagnostics' paths are relative to it), tags the member's.
func excludedNames(dir string, tags []string, diags []protocol.Diagnostic) []protocol.Diagnostic {
	type found struct{ file, tags string }
	byDir := map[string]map[string]found{}
	scan := func(d string) map[string]found {
		if m, ok := byDir[d]; ok {
			return m
		}
		m := map[string]found{}
		byDir[d] = m
		entries, err := os.ReadDir(d)
		if err != nil {
			return m
		}
		ctx := build.Default
		ctx.BuildTags = tags
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !strings.HasSuffix(name, ".go") {
				continue
			}
			if ok, err := ctx.MatchFile(d, name); err != nil || ok {
				continue // built (or unreadable): not why a name is undefined
			}
			custom := gograph.BuildTags(d, map[string]bool{name: true})
			custom = slices.DeleteFunc(custom, func(t string) bool { return slices.Contains(tags, t) })
			if len(custom) == 0 || slices.Contains(custom, "ignore") {
				continue // excluded by its platform or Go version, which no tag changes, or never built
			}
			with := ctx
			with.BuildTags = append(slices.Clone(tags), custom...)
			if ok, err := with.MatchFile(d, name); err != nil || !ok {
				continue
			}
			f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(d, name), nil, parser.SkipObjectResolution)
			if err != nil {
				continue
			}
			for _, n := range topLevelNames(f) {
				if _, had := m[n]; !had {
					m[n] = found{name, strings.Join(custom, ",")}
				}
			}
		}
		return m
	}
	for i, d := range diags {
		name, ok := strings.CutPrefix(d.Message, "undefined: ")
		if d.Severity != protocol.SeverityError || !ok || d.Location == nil || d.Location.File == "" || strings.ContainsAny(name, " .") {
			continue
		}
		file := filepath.FromSlash(d.Location.File)
		if !filepath.IsAbs(file) {
			file = filepath.Join(dir, file)
		}
		if f, ok := scan(filepath.Dir(file))[name]; ok {
			at := filepath.ToSlash(filepath.Join(filepath.Dir(filepath.FromSlash(d.Location.File)), f.file))
			diags[i].Message = d.Message + " (" + at + " declares it, but its build constraint needs -tags " + f.tags +
				"; [go] tags in jk.toml sets the member's tags)"
		}
	}
	return diags
}

// topLevelNames are the names a file declares at its top level: functions (not methods), types,
// variables and constants.
func topLevelNames(f *ast.File) []string {
	var out []string
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil {
				out = append(out, d.Name.Name)
			}
		case *ast.GenDecl:
			for _, s := range d.Specs {
				switch s := s.(type) {
				case *ast.TypeSpec:
					out = append(out, s.Name.Name)
				case *ast.ValueSpec:
					for _, n := range s.Names {
						out = append(out, n.Name)
					}
				}
			}
		}
	}
	return out
}
