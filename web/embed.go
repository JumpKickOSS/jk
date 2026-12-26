// Package web holds the dashboard, twice while the second takes over from the first: the Vue one
// (static/, with its `node --test` suites in test/), served at "/", and the Solid application
// (src/, a member of the jk workspace: AGENTS.md here), whose build in dist/ is served at "/next/".
// The daemon serves both through internal/httpapi; nothing here is Go but the embedding.
package web

import (
	"embed"
	"io/fs"
)

//go:embed static
var vueFiles embed.FS

// appFiles is what `jk build` made of src/. In a tree where nothing did, it holds a .gitkeep alone:
// the program builds without Node, and jkd answers that its dashboard was not built.
//
//go:embed all:dist
var appFiles embed.FS

// Static is the Vue dashboard with index.html at its root, as httpapi.Options.Web takes it.
func Static() fs.FS { return sub(vueFiles, "static") }

// App is the Solid application as httpapi.Options.App takes it: index.html at its root when it was
// built.
func App() fs.FS { return sub(appFiles, "dist") }

func sub(tree embed.FS, dir string) fs.FS {
	s, err := fs.Sub(tree, dir)
	if err != nil {
		panic(err) // the directory is embedded above; Sub cannot fail on it
	}
	return s
}
