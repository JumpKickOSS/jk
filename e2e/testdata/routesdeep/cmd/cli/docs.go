//go:build generate

// A main of its own beside main.go, built as go run docs.go app.go.
package main

import "fmt"

func main() { fmt.Print(newApp()) }
