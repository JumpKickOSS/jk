//go:build !unix

package osfile

import "io/fs"

func hardLinkID(fs.FileInfo) (LinkID, bool) { return LinkID{}, false }
