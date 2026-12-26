// Package web holds the dashboard: a Solid application (src/, a member of the jk workspace:
// AGENTS.md here), whose build in dist/ the daemon serves through internal/httpapi. Nothing here is
// Go but the embedding.
package web

import (
	"embed"
	"io/fs"
)

// files is what `jk build` made of src/. In a tree where nothing did, it holds a .gitkeep alone: the
// program builds without Node, and jkd answers that its dashboard was not built.
//
//go:embed all:dist
var files embed.FS

// Files is the dashboard as httpapi.Options.Web takes it: index.html at its root when it was built.
func Files() fs.FS {
	dist, err := fs.Sub(files, "dist")
	if err != nil {
		panic(err) // the directory is embedded above; Sub cannot fail on it
	}
	return dist
}
