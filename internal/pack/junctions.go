package pack

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/protocol"
)

// CodeUntrustedJunction is the warning a failed action gets when one of its input trees holds a
// directory junction jkd may not follow (osfile.FollowsOnlyAdminJunctions): its tools made it,
// and the tool that failed most likely could not read through it. Agents get it in the verdict.
const CodeUntrustedJunction = journal.UntrustedJunctionCode

// untrustedJunctionWarning is the warning for junction, a directory jkd may not follow (relative
// to the workspace when it is inside it): why, and the remedy whole, short enough for an agent
// verdict's line.
func untrustedJunctionWarning(junction string) string {
	return "jkd may not follow the junction " + junction + " its tools made: from an elevated ssh login jkd " +
		"runs unelevated, and ssh follows only an administrator's junctions; run jk daemon stop, then jk " +
		"from a desktop terminal"
}

// junctionWalkCap bounds the entries junctionRefused looks at: it runs only for a failed action,
// and only when jkd may follow some junctions and not others, but a tree may be large.
const junctionWalkCap = 200_000

// junctionRefused is the first link (a junction is one on Windows) that may not be followed, as
// refused says of the error following it, in the trees of the input paths: a directory input's
// own, and a file input's directory's (a tool reads around a file it was given: a package
// manager's install marker stands for the tree beside it). "" when there is none. Links are not
// walked into, a tree inside another is walked once, and the walk stops at the first refusal or
// after junctionWalkCap entries.
func junctionRefused(paths []string, refused func(error) bool) string {
	var roots []string
	for _, p := range paths {
		fi, err := os.Lstat(p)
		if err != nil {
			continue
		}
		if !fi.IsDir() {
			p = filepath.Dir(p)
		}
		roots = append(roots, filepath.Clean(p))
	}
	slices.Sort(roots)
	found, seen := "", 0
	for i, root := range roots {
		if i > 0 && inTree(roots[i-1], root) {
			roots[i] = roots[i-1] // so the next is compared with the outer tree
			continue
		}
		_ = filepath.WalkDir(root, func(p string, de fs.DirEntry, err error) error {
			if seen++; seen > junctionWalkCap {
				return filepath.SkipAll
			}
			if err != nil || de.Type()&(fs.ModeSymlink|fs.ModeIrregular) == 0 {
				return nil
			}
			if _, err := os.Stat(p); err != nil && refused(err) {
				found = p
				return filepath.SkipAll
			}
			return nil
		})
		if found != "" || seen > junctionWalkCap {
			return found
		}
	}
	return ""
}

// inTree reports whether p is dir or under it, as written.
func inTree(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// warnUntrustedJunction gives the failed action pa a warning when this jkd may follow only the
// directory junctions an administrator made and one of its input trees holds one it may not.
func (x *Executor) warnUntrustedJunction(pa *PlannedAction, p *prepared) {
	if !osfile.FollowsOnlyAdminJunctions() {
		return
	}
	paths := make([]string, 0, len(p.inputs))
	for _, in := range p.inputs {
		paths = append(paths, in.Path)
	}
	if j := junctionRefused(paths, osfile.UntrustedJunction); j != "" {
		if rel, err := filepath.Rel(pa.Root, j); pa.Root != "" && err == nil && inTree(pa.Root, j) {
			j = rel
		}
		x.opts.Sink.Event(&protocol.DiagnosticEvent{Member: pa.Member, Step: pa.ID, Diagnostic: protocol.Diagnostic{
			Severity: protocol.SeverityWarning, Code: CodeUntrustedJunction, Message: untrustedJunctionWarning(j)}})
	}
}
