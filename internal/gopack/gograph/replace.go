package gograph

import (
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/tools/go/packages"

	"jumpkick.build/jk/internal/gopack/gomod"
	"jumpkick.build/jk/internal/graph"
)

// A module replaced by one of another path (replace example.com/old => ../new, whose go.mod says
// example.com/new) is one set of declarations under two names: its importers', and the one its own
// source is read under, as its module's listing names it. Its packages take the second, so a use is
// of the symbol the source declares whatever path it is imported by; the import tells the first
// (graph.RelAlias).

// declarePaths names every package of roots, dependencies included, whose module is replaced by the
// path its source's go.mod declares, and that module so. mod is the directory the listing ran in.
// It returns what it renamed, which the facts depend on beside the listing.
func declarePaths(roots []*packages.Package, mod string) string {
	declared := map[string]string{} // by go.mod
	var renamed []string
	packages.Visit(roots, nil, func(p *packages.Package) {
		m := p.Module
		if m == nil || m.Replace == nil {
			return
		}
		file := m.Replace.GoMod
		if file == "" {
			if file = m.GoMod; file == "" && m.Replace.Version == "" {
				file = filepath.Join(gomod.At(mod, m.Replace.Path), "go.mod")
			}
		}
		path, ok := declared[file]
		if !ok && file != "" {
			// One the go command read and this does not is named as it is imported.
			if f, err := gomod.Read(file); err == nil {
				path = f.Module
			}
			declared[file] = path
		}
		rest, in := strings.CutPrefix(p.PkgPath, m.Path)
		if path == "" || path == m.Path || !in {
			return
		}
		if line := m.Path + " => " + path; !slices.Contains(renamed, line) {
			renamed = append(renamed, line)
		}
		as := *m
		as.Path = path
		p.PkgPath, p.Module = path+rest, &as
	})
	slices.Sort(renamed)
	return strings.Join(renamed, "\n")
}

// listedPath is the path the listing gave p, which its importers and export data name it by.
func listedPath(p *packages.Package) string {
	path, _, _ := strings.Cut(p.ID, " ")
	return path
}

// aliasSymbol is the symbol of a package under a path its source does not declare.
func aliasSymbol(path string) string {
	return graph.Symbol{Scheme: "go", Manager: "gomod", Package: ".", Version: ".", Descriptors: []graph.Descriptor{{Kind: graph.Namespace, Name: path}}}.String()
}
