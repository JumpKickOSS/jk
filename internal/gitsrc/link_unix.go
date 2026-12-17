//go:build !windows

package gitsrc

import "os"

// linksAreLinks: a tree's symbolic links are made as links here.
const linksAreLinks = true

func makeLink(target, at string) error { return os.Symlink(target, at) }
