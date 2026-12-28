// Package gomod reads Go's module and workspace files (go.mod, go.work), and finds the directories
// they name.
package gomod

import (
	"fmt"
	"strconv"
	"strings"
)

// File is what the Go pack reads from a go.mod or go.work file. The native file stays the truth:
// this is a reader, never a writer, and it reads only the directives the pack uses.
type File struct {
	Module    string    // module path (go.mod only)
	Go        string    // the go line: the language version and minimum toolchain ("1.25", "1.25.0")
	Toolchain string    // the toolchain line, without its "go" prefix ("1.27.3"); "" when absent
	Require   []Require // go.mod
	Replace   []Replace // go.mod and go.work
	Use       []string  // go.work: module directories, as written
	Tool      []string  // go.mod tool directives
}

// Require is one require directive.
type Require struct {
	Path     string
	Version  string
	Indirect bool
}

// Replace is one replace directive. NewVersion is empty for a directory replacement.
type Replace struct {
	Old, OldVersion string
	New, NewVersion string
}

// IsLocal reports whether the replacement is a directory (starts with ./ ../ or is absolute).
func (r Replace) IsLocal() bool {
	return r.NewVersion == "" && (strings.HasPrefix(r.New, "./") || strings.HasPrefix(r.New, "../") ||
		r.New == "." || r.New == ".." || strings.HasPrefix(r.New, "/") || isWindowsAbs(r.New))
}

func isWindowsAbs(p string) bool {
	return len(p) >= 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/')
}

// Parse reads go.mod or go.work syntax: line directives and parenthesised blocks,
// // comments, double-quoted and back-quoted strings. Unknown directives are skipped, so a newer
// go.mod still reads.
func Parse(name string, data []byte) (*File, error) {
	mf := &File{}
	lines := strings.Split(string(data), "\n")
	var block string
	for i, raw := range lines {
		lineNo := i + 1
		comment := ""
		if j := commentStart(raw); j >= 0 {
			comment = strings.TrimSpace(raw[j+2:])
			raw = raw[:j]
		}
		toks, err := tokenize(raw)
		if err != nil {
			return nil, fmt.Errorf("%s:%d: %w", name, lineNo, err)
		}
		if len(toks) == 0 {
			continue
		}
		if block != "" {
			if len(toks) == 1 && toks[0] == ")" {
				block = ""
				continue
			}
			if err := mf.directive(block, toks, comment); err != nil {
				return nil, fmt.Errorf("%s:%d: %w", name, lineNo, err)
			}
			continue
		}
		if len(toks) == 2 && toks[1] == "(" {
			block = toks[0]
			continue
		}
		if err := mf.directive(toks[0], toks[1:], comment); err != nil {
			return nil, fmt.Errorf("%s:%d: %w", name, lineNo, err)
		}
	}
	if block != "" {
		return nil, fmt.Errorf("%s: unterminated %s block", name, block)
	}
	return mf, nil
}

func (mf *File) directive(verb string, args []string, comment string) error {
	switch verb {
	case "module":
		if len(args) != 1 {
			return fmt.Errorf("module: want one path")
		}
		mf.Module = args[0]
	case "go":
		if len(args) != 1 {
			return fmt.Errorf("go: want one version")
		}
		mf.Go = args[0]
	case "toolchain":
		if len(args) != 1 {
			return fmt.Errorf("toolchain: want one name")
		}
		mf.Toolchain = strings.TrimPrefix(args[0], "go")
	case "require":
		if len(args) != 2 {
			return fmt.Errorf("require: want path and version")
		}
		mf.Require = append(mf.Require, Require{Path: args[0], Version: args[1], Indirect: comment == "indirect" || strings.HasPrefix(comment, "indirect;")})
	case "replace":
		arrow := -1
		for i, a := range args {
			if a == "=>" {
				arrow = i
			}
		}
		if arrow < 1 || arrow > 2 || len(args)-arrow-1 < 1 || len(args)-arrow-1 > 2 {
			return fmt.Errorf("replace: want old [version] => new [version]")
		}
		r := Replace{Old: args[0], New: args[arrow+1]}
		if arrow == 2 {
			r.OldVersion = args[1]
		}
		if len(args)-arrow-1 == 2 {
			r.NewVersion = args[arrow+2]
		}
		mf.Replace = append(mf.Replace, r)
	case "use":
		if len(args) != 1 {
			return fmt.Errorf("use: want one directory")
		}
		mf.Use = append(mf.Use, args[0])
	case "tool":
		if len(args) == 1 {
			mf.Tool = append(mf.Tool, args[0])
		}
	}
	return nil
}

// commentStart is the index of a // comment outside a string, or -1.
func commentStart(s string) int {
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == '\\' && quote == '"' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '`':
			quote = c
		case c == '/' && i+1 < len(s) && s[i+1] == '/':
			return i
		}
	}
	return -1
}

func tokenize(s string) ([]string, error) {
	var toks []string
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\r':
			i++
		case c == '(' || c == ')':
			toks = append(toks, string(c))
			i++
		case c == '"':
			j := i + 1
			for j < len(s) && s[j] != '"' {
				if s[j] == '\\' {
					j++
				}
				j++
			}
			if j >= len(s) {
				return nil, fmt.Errorf("unterminated string")
			}
			v, err := strconv.Unquote(s[i : j+1])
			if err != nil {
				return nil, err
			}
			toks = append(toks, v)
			i = j + 1
		case c == '`':
			j := strings.IndexByte(s[i+1:], '`')
			if j < 0 {
				return nil, fmt.Errorf("unterminated string")
			}
			toks = append(toks, s[i+1:i+1+j])
			i += j + 2
		default:
			j := i
			for j < len(s) && !strings.ContainsRune(" \t\r()\"`", rune(s[j])) {
				j++
			}
			toks = append(toks, s[i:j])
			i = j
		}
	}
	return toks, nil
}
