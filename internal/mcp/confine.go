package mcp

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Confinement is where the path arguments of the agent channel may point: inside the session's
// workspace or one of Roots. A session's workspace is the project it was pinned to (stdio `jk mcp`,
// the Jk-Project header), else the first dir it bound; the bind tool may move the bind only
// within it. A call with no session has no workspace: its paths must lie in Roots.
//
// Paths are compared after symbolic links are resolved (of the longest prefix that exists), so a
// link inside the workspace that points out of it does not carry a path out.
type Confinement struct {
	// Off lets a path argument name any directory the daemon's user can reach.
	Off bool
	// Roots are more directories every session may name (absolute).
	Roots []string
	// Hint is how the operator changes this, appended to a refusal ("" for none).
	Hint string
}

// errOutside is a refused path; its text is the refusal.
type errOutside struct{ msg string }

func (e *errOutside) Error() string { return e.msg }

// IsOutside reports whether err is a path refused by the confinement.
func IsOutside(err error) bool {
	var o *errOutside
	return errors.As(err, &o)
}

// check is nil when path (absolute) may be used by a call whose workspace is root ("" for none).
func (cf Confinement) check(root, path string) error {
	if cf.Off {
		return nil
	}
	if root != "" && within(root, path) {
		return nil
	}
	for _, r := range cf.Roots {
		if within(r, path) {
			return nil
		}
	}
	var msg string
	if root == "" {
		msg = "refused: " + path + " is outside the roots an agent may name, and this call has no workspace (open a session with initialize; its first dir becomes its workspace)"
	} else {
		msg = "refused: " + path + " is outside this session's workspace " + root + "; paths from an agent stay inside it"
	}
	if len(cf.Roots) > 0 {
		msg += " or " + strings.Join(cf.Roots, ", ")
	}
	if cf.Hint != "" {
		msg += ". " + cf.Hint
	}
	return &errOutside{msg: msg}
}

// within reports whether p is root or lies under it, once both are resolved through links.
func within(root, p string) bool {
	root, p = realPath(root), realPath(p)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		// The usual file systems there fold case.
		root, p = strings.ToLower(root), strings.ToLower(p)
	}
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return false
	}
	return rel == "." || rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// realPath is p clean and with links resolved in its longest prefix that exists; the rest (what
// a call may be about to create) is joined on as written.
func realPath(p string) string {
	p = filepath.Clean(p)
	var rest []string
	for cur := p; ; {
		if r, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(append([]string{r}, rest...)...)
		} else if !errors.Is(err, os.ErrNotExist) && !isNotDir(err) {
			return p
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		rest = append([]string{filepath.Base(cur)}, rest...)
		cur = parent
	}
}

// isNotDir reports a lookup that went through a file as if it were a directory.
func isNotDir(err error) bool {
	var pe *os.PathError
	return errors.As(err, &pe) && strings.Contains(strings.ToLower(pe.Err.Error()), "not a directory")
}
