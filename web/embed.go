// Package web holds the dashboard's static files (static/) and their `node --test` suites
// (test/, run with `npm test` or `node --test test/*.test.mjs` here). The daemon serves Files
// through internal/httpapi; nothing here is Go but this file.
package web

import (
	"embed"
	"io/fs"
)

// Files is the embedded tree; its files sit under static/.
//
//go:embed static
var Files embed.FS

// Static is the dashboard tree with index.html at its root, as httpapi.Options.Web takes it.
func Static() fs.FS {
	sub, err := fs.Sub(Files, "static")
	if err != nil {
		panic(err) // the directory is embedded above; Sub cannot fail on it
	}
	return sub
}
