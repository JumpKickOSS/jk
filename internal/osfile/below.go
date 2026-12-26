package osfile

import (
	"os"
	"path/filepath"
)

// Below is p relative to root (in the host's separators, "." for root itself), and whether p is
// root or lies under it as the two are spelled: each is cleaned, either of Windows' separators
// serves, and there the comparison folds case as its file systems do. No file is looked at, so a
// link on the way does not count, and neither need exist. A name a Windows device answers to (NUL)
// is under nothing. What a repository or another program chose, and jk would write, delete or
// read, is judged by [Within], or by [LinkOnTheWay] where a link itself may be removed.
func Below(root, p string) (rel string, ok bool) {
	rel, err := filepath.Rel(root, p)
	if err != nil || !filepath.IsLocal(rel) {
		return "", false
	}
	return rel, true
}

// Holds reports whether p is root or lies under it, by [Below]'s rule.
func Holds(root, p string) bool {
	_, ok := Below(root, p)
	return ok
}

// BelowReal is Below by the two's spelling, else by their real paths ([RealPath]): jkd names every
// directory by its real path (a workspace is one directory however it is reached), while the other
// of the two may be as a person's shell or a tool spells it ($PWD, through a link such as macOS's
// /var). For what is said or looked up, never for what may be written: a link inside root that
// leads out of it is below root here.
func BelowReal(root, p string) (rel string, ok bool) {
	if rel, ok := Below(root, p); ok {
		return rel, true
	}
	return Below(RealPath(root), RealPath(p))
}

// IsFile reports whether p, its links followed, is a regular file.
func IsFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}
