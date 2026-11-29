package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"

	toml "github.com/pelletier/go-toml/v2"
)

// The split between the workbench and a harness's own tool (docs/roadmap.md, "Two products, one
// engine"): one binary serves both, the neutral verbs are always listed, and the verbs that exist
// only through a harness (packaging, publishing, dependency editing, IDE files, …) are listed
// only in a project of a harness that declares them (pack.json "verbs"), under that harness's
// product name. Unlisted, they still run: the daemon says what it can do with them.

// harnessVerbs are the client's verbs that only a harness can serve. A pack's "verbs" names those
// of them it serves; one no installed pack names is never listed.
var harnessVerbs = []string{
	"install", "publish", "native", "docs", "assemble", "image", "release",
	"add", "remove", "lock", "sync", "deps", "why", "outdated", "update", "audit", "deny",
	"export", "repo", "ide", "vscode", "bsp",
}

// packManifest is what the client reads of a pack's pack.json.
type packManifest struct {
	Pack    string   `json:"pack"`
	Verbs   []string `json:"verbs"`
	Product string   `json:"product"`
}

// packManifests are the pack.json files of the packs on disk ($JK_PACKS, then <home>/packs), the
// first of each id.
func (c *client) packManifests() []packManifest {
	var dirs []string
	for _, d := range filepath.SplitList(c.envLookup()("JK_PACKS")) {
		if d != "" {
			dirs = append(dirs, d)
		}
	}
	dirs = append(dirs, filepath.Join(c.jkHome(), "packs"))
	var out []packManifest
	for _, dir := range dirs {
		ents, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range ents {
			var m packManifest
			b, err := os.ReadFile(filepath.Join(dir, e.Name(), "pack.json"))
			if err != nil || json.Unmarshal(b, &m) != nil || m.Pack == "" {
				continue
			}
			if !slices.ContainsFunc(out, func(x packManifest) bool { return x.Pack == m.Pack }) {
				out = append(out, m)
			}
		}
	}
	return out
}

// projectPacks is the packs whose tables the jk.toml files from dir up to the workspace root
// write (`[<pack>]`, `[workspace.<pack>]`, `pack = "<pack>"`), of the ids given: what makes a
// directory a project of that pack's harness (docs/manifest.md, "A pack's table").
func projectPacks(dir string, ids []string) []string {
	var out []string
	add := func(id string) {
		if slices.Contains(ids, id) && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	for d := dir; ; {
		if b, err := os.ReadFile(filepath.Join(d, "jk.toml")); err == nil {
			var m map[string]any
			if toml.Unmarshal(b, &m) == nil {
				for k := range m {
					add(k)
				}
				if p, ok := m["pack"].(string); ok {
					add(p)
				}
				if ws, ok := m["workspace"].(map[string]any); ok {
					for k := range ws {
						add(k)
					}
					break // a workspace root: nothing above it is this project's
				}
			}
		}
		up := filepath.Dir(d)
		if up == d {
			break
		}
		d = up
	}
	slices.Sort(out)
	return out
}

// listedVerbs is the help screens' Listed for the project at dir: a harness verb is listed only
// when a pack of the project declares it, under that pack's product.
func (c *client) listedVerbs(dir string) func(name string) (bool, string) {
	var once bool
	headings := map[string]string{}
	return func(name string) (bool, string) {
		if !slices.Contains(harnessVerbs, name) {
			return true, ""
		}
		if !once {
			once = true
			manifests := c.packManifests()
			var ids []string
			for _, m := range manifests {
				ids = append(ids, m.Pack)
			}
			project := projectPacks(dir, ids)
			for _, m := range manifests {
				if !slices.Contains(project, m.Pack) {
					continue
				}
				product := m.Product
				if product == "" {
					product = "JumpKick " + m.Pack
				}
				for _, v := range m.Verbs {
					if _, taken := headings[v]; !taken && slices.Contains(harnessVerbs, v) {
						headings[v] = product + " commands:"
					}
				}
			}
		}
		h, ok := headings[name]
		return ok, h
	}
}
