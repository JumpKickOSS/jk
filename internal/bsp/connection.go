package bsp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/protocol"
)

// WriteConnection writes <root>/.bsp/jk.json, how a BSP client (IntelliJ's BSP plugin, Metals)
// starts `argv0 bsp serve` on stdio, listing the languages the workspace compiles.
func WriteConnection(root, argv0, version string, languages []string) (string, error) {
	if languages == nil {
		languages = []string{}
	}
	doc := map[string]any{
		"name": "jk", "version": version, "bspVersion": Version, "languages": languages,
		"argv": []string{argv0, "bsp", "serve"},
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", err
	}
	path := filepath.Join(root, ".bsp", "jk.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	return path, cas.WriteFileAtomic(path, append(b, '\n'), 0o644)
}

// Root is the workspace root the models name (the first model's "wsRoot"), else "".
func Root(models []protocol.IdeModel) string {
	for _, m := range models {
		var w struct {
			WsRoot string `json:"wsRoot"`
		}
		if json.Unmarshal(m.Model, &w) == nil && w.WsRoot != "" {
			return w.WsRoot
		}
	}
	return ""
}

// Languages are the languages the models' BSP answers name, in order, each once.
func Languages(models []protocol.IdeModel) []string {
	var out []string
	for _, m := range models {
		var b struct {
			Languages []string `json:"languages"`
		}
		if json.Unmarshal(m.Bsp, &b) == nil {
			for _, l := range b.Languages {
				if !slices.Contains(out, l) {
					out = append(out, l)
				}
			}
		}
	}
	return out
}
