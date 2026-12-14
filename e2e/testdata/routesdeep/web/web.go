// Package web serves the built UI, as Woodpecker's web/web.go embeds it: a Go file inside the
// node member, which the Go member's exact pass reads.
package web

import page "example.com/deep/server/web"

// Script is the page script the UI is served with.
func Script() string { return page.Template() }
