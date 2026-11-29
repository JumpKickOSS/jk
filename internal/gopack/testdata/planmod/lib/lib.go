// Package lib greets.
package lib

import (
	_ "embed"

	"example.com/plan/internal/strs"
)

//go:embed greeting.txt
var greeting string

// Greet greets.
func Greet(name string) string { return strs.Up(greeting) + " " + name }
