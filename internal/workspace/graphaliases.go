package workspace

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// GraphAliases are the [graph.aliases] of the jk.toml at root: a term (a name in the code) and the
// outside words that mean it, which a question about the code may say instead. None when root has
// no jk.toml or the table is absent; an error names a table that is not a term to a list of words.
func GraphAliases(root string) (map[string][]string, error) {
	file := filepath.Join(root, ManifestName)
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	doc, err := parseDocument(file, data)
	if err != nil {
		return nil, err
	}
	g, _ := doc.root["graph"].(map[string]any)
	raw, ok := g["aliases"]
	if !ok {
		return nil, nil
	}
	table, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s: [graph.aliases] is a table of terms, each a list of the words that mean it", file)
	}
	out := map[string][]string{}
	terms := make([]string, 0, len(table))
	for term := range table {
		terms = append(terms, term)
	}
	slices.Sort(terms)
	for _, term := range terms {
		list, ok := table[term].([]any)
		if !ok {
			return nil, fmt.Errorf("%s: [graph.aliases] %s is a list of the words that mean it", file, term)
		}
		for _, w := range list {
			s, ok := w.(string)
			if !ok {
				return nil, fmt.Errorf("%s: [graph.aliases] %s lists %v, not a word", file, term, w)
			}
			out[term] = append(out[term], s)
		}
	}
	return out, nil
}
