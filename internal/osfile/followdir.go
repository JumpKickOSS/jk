package osfile

import "os"

// FollowDir is p, or the directory p leads to when p itself is a link to one (a symbolic link, a
// Windows junction): filepath.WalkDir does not enter a root that is a link.
func FollowDir(p string) string {
	fi, err := os.Lstat(p)
	if err != nil || fi.IsDir() || fi.Mode().IsRegular() {
		return p
	}
	if ti, err := os.Stat(p); err != nil || !ti.IsDir() {
		return p
	}
	real, err := EvalLinks(p)
	if err != nil {
		return p
	}
	return real
}
