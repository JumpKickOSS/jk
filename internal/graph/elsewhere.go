package graph

import (
	"slices"
	"strings"
)

// Place is a line of a workspace file.
type Place struct {
	File string `json:"file"`
	Line int    `json:"line"`
}

// Elsewhere finds what the code in files no extractor reads whole writes (a page's scripts, another
// format's components), by its text, read when it is asked.
type Elsewhere interface {
	// Names are the places code that may use symbols of scheme writes one of names.
	Names(scheme string, names []string) []Place
	// Paths are the places code names one of files by its path.
	Paths(files []string) []Place
}

// WithElsewhere is g with what finds the uses in files no extractor reads, sharing g's indices.
func (g *Graph) WithElsewhere(e Elsewhere) *Graph {
	c := *g
	c.elsewhere = e
	return &c
}

// WrittenElsewhere are the places the code in files no extractor reads writes the name of one of
// ns, and so may use it: no answer about one that has any is complete. A name nothing outside its
// file can see (a local, a module's own declaration) is written there for another.
func (g *Graph) WrittenElsewhere(ns ...Node) []Place {
	if g.elsewhere == nil {
		return nil
	}
	names := map[string][]string{} // by scheme
	var files []string
	for _, n := range ns {
		if n.Type != SymbolNode || !n.Declared() {
			continue
		}
		s, err := ParseSymbol(n.ID)
		if err != nil || s.Local != "" || n.Kind == KindParameter || n.Visibility == "private" && g.isModule(n.File) {
			continue
		}
		name := strings.TrimPrefix(n.Name, "#")
		switch {
		case n.Kind == KindModule || name == "default":
			files = append(files, n.File) // named by its file
		case n.Kind == KindConstructor:
			if o, ok := g.Node(n.Parent); ok && !slices.Contains(names[s.Scheme], o.Name) {
				names[s.Scheme] = append(names[s.Scheme], o.Name)
			}
		case name != "" && !slices.Contains(names[s.Scheme], name):
			names[s.Scheme] = append(names[s.Scheme], name)
		}
	}
	var out []Place
	for scheme, of := range names {
		out = append(out, g.elsewhere.Names(scheme, of)...)
	}
	if len(files) > 0 {
		out = append(out, g.elsewhere.Paths(files)...)
	}
	return sortedPlaces(out)
}

// NamedElsewhere are the places the code in files no extractor reads names one of files by its path.
func (g *Graph) NamedElsewhere(files ...string) []Place {
	if g.elsewhere == nil || len(files) == 0 {
		return nil
	}
	return sortedPlaces(g.elsewhere.Paths(files))
}

func sortedPlaces(ps []Place) []Place {
	slices.SortFunc(ps, func(a, b Place) int {
		if c := strings.Compare(a.File, b.File); c != 0 {
			return c
		}
		return a.Line - b.Line
	})
	return slices.Compact(ps)
}

// isModule reports whether the file at p shows only what it says: it declares something others see,
// or imports. A script's declarations are every script's of the page.
func (g *Graph) isModule(p string) bool {
	return slices.ContainsFunc(g.FileEdges(p), func(e Edge) bool {
		if e.Rel == RelImport || e.Rel == RelExports {
			return true
		}
		n, ok := g.Node(e.To)
		return e.Rel == RelContains && ok && n.Visibility == "public" && n.File == p && !strings.HasPrefix(n.ID, "local ") && (n.Parent == "" || n.Parent == FileID(p))
	})
}
