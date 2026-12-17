//go:build windows

package gitsrc

import "os"

// linksAreLinks: on Windows a tree's symbolic link is a file holding its target, as git writes it
// there without the privilege to make links (core.symlinks=false): nothing is followed.
const linksAreLinks = false

func makeLink(target, at string) error {
	f, err := os.OpenFile(at, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, werr := f.WriteString(target)
	if err := f.Close(); werr == nil {
		werr = err
	}
	if werr != nil {
		return werr
	}
	return os.Chtimes(at, laidTime, laidTime)
}
