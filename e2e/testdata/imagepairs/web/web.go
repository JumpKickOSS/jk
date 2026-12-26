// Package web holds the front end's build.
package web

import "embed"

//go:embed all:site/dist
var Site embed.FS
