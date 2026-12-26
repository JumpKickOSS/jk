// Package srctree is what of a project's directory is its source: the rule the code graph's walk
// (internal/graphsvc) and the web UI's file viewer (internal/httpapi) share. Out are the hidden
// directories but a forge's ([Hidden]), jkd's output directory ([OutputDir]) and what the
// project's ignore files name ([Ignores]).
//
// [Tree] reads such a directory for someone who may see the source and nothing else.
package srctree

import "strings"

// OutputDir is the workspace root's directory jkd writes build outputs under
// (<root>/target/<member>/): no source is in it.
const OutputDir = "target"

// forgeDirs are the hidden directories that are source: a forge's workflows, templates and owners
// live there, and the graph's outline tier reads them.
var forgeDirs = map[string]bool{".github": true, ".gitlab": true}

// Hidden reports whether the directory named name is left out for its name: a dot directory but a
// forge's.
func Hidden(name string) bool { return strings.HasPrefix(name, ".") && !forgeDirs[name] }
