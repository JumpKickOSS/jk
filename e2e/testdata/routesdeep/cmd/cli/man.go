//go:build man

// A main of its own beside main.go, built as go run -tags man man.go app.go.
package main

import (
	"fmt"

	page "example.com/deep/server/web"
)

func main() { fmt.Print(newApp(), page.Template()) }
