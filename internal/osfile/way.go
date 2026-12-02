package osfile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// LinkOnTheWay judges p as the kernel walks it from root: it is the first entry strictly below
// root on the way to p (p itself too when self) that is a symbolic link, a Windows junction or
// other reparse point, or anything else that is not a plain directory; "" when there is none, or
// when the way reaches an entry that does not exist yet (what lies beyond is made by the caller,
// as plain directories). p that is not under root by its text is returned whole.
//
// A link is accepted when the directory it resolves to lies inside one of allow (directories the
// user named in their own configuration, never one a repository chose); the walk goes on past it.
//
// Removing, writing or creating p only after this returns "" keeps the operation inside root:
// root's own links are root's (the user chose the directory), and nothing below it carries the
// operation elsewhere. It judges the path's text cleaned (filepath.Join cleans), which is the
// path the caller then opens; a caller holding text with `..` after a possible link judges
// [KernelPath] of it as well.
func LinkOnTheWay(root, p string, self bool, allow []string) string {
	root, p = filepath.Clean(root), filepath.Clean(p)
	rel, err := filepath.Rel(root, p)
	if err != nil || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return p
	}
	if rel == "." {
		return ""
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if !self {
		parts = parts[:len(parts)-1]
	}
	cur := root
	for _, part := range parts {
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return ""
			}
			return cur
		}
		// A link, and on Windows a junction or mount point (name-surrogate reparse points, which
		// Lstat reports without ModeDir since Go 1.23), is no directory here. A reparse point that
		// names nothing (a cloud-file placeholder) stays a directory, as it should.
		if fi.IsDir() || allowed(cur, allow) {
			continue
		}
		return cur
	}
	return ""
}

// allowed reports whether link resolves to a directory inside one of allow.
func allowed(link string, allow []string) bool {
	if len(allow) == 0 {
		return false
	}
	r, err := filepath.EvalSymlinks(link)
	if err != nil {
		return false
	}
	if fi, err := os.Stat(r); err != nil || !fi.IsDir() {
		return false
	}
	for _, a := range allow {
		if a != "" && filepath.IsAbs(a) && Within(a, r) {
			return true
		}
	}
	return false
}

// KernelPath is absolute p as the system opens it. A POSIX kernel walks it: each `..` steps up
// from where the links before it lead, not from the text before it. Windows takes each `..` off
// the text before it walks (Win32 path normalization, for symbolic links and junctions alike:
// `ws\l\..\x` opens ws\x whatever l leads to), so there it is the cleaned path: following the
// link first would judge a path Windows never opens (`l\..\..\x`, l a link to a directory two
// levels down inside the workspace, would be judged inside while Windows opens x beside it).
func KernelPath(p string) string {
	if runtime.GOOS == "windows" {
		return filepath.Clean(p)
	}
	vol := filepath.VolumeName(p)
	cur := vol + string(filepath.Separator)
	for _, seg := range strings.Split(p[len(vol):], string(filepath.Separator)) {
		switch seg {
		case "", ".":
		case "..":
			if r, err := filepath.EvalSymlinks(cur); err == nil {
				cur = r
			}
			cur = filepath.Dir(cur)
		default:
			cur = filepath.Join(cur, seg)
		}
	}
	return cur
}
